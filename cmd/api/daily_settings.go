package main

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// 按学习档案维度的每日学习数量设置：今日复习题数上限与每日新词个数。
// 未配置时与改造前现状一致：复习默认最多 8 题（review_routes.go 原硬编码），
// 新词默认每天 5 个（前端 pickNewWordIds 的上限 5 与 StudentToday 的 Math.min(5, ...)）。
const (
	defaultDailyReviewLimit  = 8
	defaultDailyNewWordCount = 5
	minDailyReviewLimit      = 1
	maxDailyReviewLimit      = 50
	minDailyNewWordCount     = 1
	maxDailyNewWordCount     = 30
)

type dailyPlanSettings struct {
	ReviewLimit  int `json:"reviewLimit"`
	NewWordCount int `json:"newWordCount"`
}

func (s *store) initDailySettings() error {
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS learner_daily_settings (
	 owner_id TEXT NOT NULL, learner_id TEXT NOT NULL,
	 review_limit INTEGER NOT NULL, new_word_count INTEGER NOT NULL,
	 updated_at TEXT NOT NULL, PRIMARY KEY(owner_id, learner_id))`)
	return err
}

// dailySettingsDefaults 返回未配置档案的默认设置（与改造前现状一致）。
func dailySettingsDefaults() dailyPlanSettings {
	return dailyPlanSettings{ReviewLimit: defaultDailyReviewLimit, NewWordCount: defaultDailyNewWordCount}
}

// loadDailySettings 在事务内读取档案设置；无行时返回默认值（今日计划生成与设置页共用口径）。
func loadDailySettings(tx *sql.Tx, owner, learner string) (dailyPlanSettings, error) {
	settings := dailySettingsDefaults()
	err := tx.QueryRow(`SELECT review_limit,new_word_count FROM learner_daily_settings
		WHERE owner_id=? AND learner_id=?`, owner, learner).Scan(&settings.ReviewLimit, &settings.NewWordCount)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	// 历史脏数据兜底：越界值回退默认，避免计划生成拿到不可用上限。
	if settings.ReviewLimit < minDailyReviewLimit || settings.ReviewLimit > maxDailyReviewLimit {
		settings.ReviewLimit = defaultDailyReviewLimit
	}
	if settings.NewWordCount < minDailyNewWordCount || settings.NewWordCount > maxDailyNewWordCount {
		settings.NewWordCount = defaultDailyNewWordCount
	}
	return settings, nil
}

// learnerArchiveIdentity 解析按档案读写归属（每日设置与卡片收藏共用）：
// 学生会话只能访问当前激活档案，且档案必须属于当前家庭账号（getLearner 按 user_id 过滤，跨家庭恒不命中）。
func learnerArchiveIdentity(s *store, r *http.Request) (string, string, error) {
	u := currentUser(r)
	if u == nil {
		return "", "", practiceIssue{401, "请先登录"}
	}
	learnerID := r.PathValue("id")
	if u.SessionMode == sessionModeStudent {
		if u.ActiveLearnerID == "" || learnerID != u.ActiveLearnerID {
			return "", "", practiceIssue{403, "只能访问当前学习档案的设置"}
		}
	}
	learner, found, err := s.getLearner(u.ID, learnerID)
	if err != nil {
		return "", "", err
	}
	if !found || learner.Archived {
		return "", "", practiceIssue{403, "学习档案不可用"}
	}
	return u.ID, learner.ID, nil
}

func validateDailySettings(reviewLimit, newWordCount *int) error {
	if reviewLimit != nil && (*reviewLimit < minDailyReviewLimit || *reviewLimit > maxDailyReviewLimit) {
		return errors.New("今日复习题数上限须为 1~50 的整数")
	}
	if newWordCount != nil && (*newWordCount < minDailyNewWordCount || *newWordCount > maxDailyNewWordCount) {
		return errors.New("每日新词个数须为 1~30 的整数")
	}
	return nil
}

func (s *store) dailySettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/learners/{id}/daily-settings", func(w http.ResponseWriter, r *http.Request) {
		owner, learner, err := learnerArchiveIdentity(s, r)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		tx, err := s.BeginTx(r.Context(), nil)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		defer tx.Rollback()
		settings, err := loadDailySettings(tx, owner, learner)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		writeJSON(w, 200, settings)
	})

	// 写接口不进入 studentModeAllowed 白名单（中间件先行拒绝），handler 再显式拒绝学生会话，双重兜底。
	mux.HandleFunc("PUT /api/learners/{id}/daily-settings", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		if u != nil && u.SessionMode == sessionModeStudent {
			writeJSON(w, 403, map[string]string{"error": "学生会话不可修改学习设置"})
			return
		}
		owner, learner, err := learnerArchiveIdentity(s, r)
		if err != nil {
			writePracticeError(w, err)
			return
		}
		var input struct {
			ReviewLimit  *int `json:"reviewLimit"`
			NewWordCount *int `json:"newWordCount"`
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "每日学习数量设置格式无效", 400)
			return
		}
		if err := validateDailySettings(input.ReviewLimit, input.NewWordCount); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		s.writerMutex().Lock()
		defer s.writerMutex().Unlock()
		tx, err := s.Begin()
		if err != nil {
			http.Error(w, "保存每日学习数量设置失败", 500)
			return
		}
		defer tx.Rollback()
		settings, err := loadDailySettings(tx, owner, learner)
		if err != nil {
			http.Error(w, "保存每日学习数量设置失败", 500)
			return
		}
		if input.ReviewLimit != nil {
			settings.ReviewLimit = *input.ReviewLimit
		}
		if input.NewWordCount != nil {
			settings.NewWordCount = *input.NewWordCount
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.Exec(`INSERT INTO learner_daily_settings(owner_id,learner_id,review_limit,new_word_count,updated_at)
			VALUES(?,?,?,?,?) ON CONFLICT(owner_id,learner_id) DO UPDATE SET
			review_limit=excluded.review_limit,new_word_count=excluded.new_word_count,updated_at=excluded.updated_at`,
			owner, learner, settings.ReviewLimit, settings.NewWordCount, now); err != nil {
			http.Error(w, "保存每日学习数量设置失败", 500)
			return
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "保存每日学习数量设置失败", 500)
			return
		}
		writeJSON(w, 200, settings)
	})
}
