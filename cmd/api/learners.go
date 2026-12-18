package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	sessionModeParent  = "parent"
	sessionModeStudent = "student"
)

// Learner 表示家庭账号下的一个学习档案。
type Learner struct {
	ID            string `json:"id"`
	UserID        string `json:"userId"`
	Name          string `json:"name"`
	AvatarOrColor string `json:"avatarOrColor"`
	RoleType      string `json:"roleType"`
	Archived      bool   `json:"archived"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
}

func (s *store) initLearners() error {
	if _, err := s.Exec(`CREATE TABLE IF NOT EXISTS learners(
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL,
		name TEXT NOT NULL,
		avatar_or_color TEXT NOT NULL DEFAULT '',
		role_type TEXT NOT NULL DEFAULT 'child',
		archived INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS learners_user_id ON learners(user_id, created_at, id);`); err != nil {
		return err
	}
	if err := s.ensureSessionColumn("mode", "TEXT NOT NULL DEFAULT 'parent'"); err != nil {
		return err
	}
	if err := s.ensureSessionColumn("active_learner_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return nil
}

func (s *store) ensureSessionColumn(name, definition string) error {
	rows, err := s.Query("PRAGMA table_info(sessions)")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return err
		}
		if colName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.Exec("ALTER TABLE sessions ADD COLUMN " + name + " " + definition)
	return err
}

func normalizeSessionMode(mode string) string {
	if mode == sessionModeStudent {
		return sessionModeStudent
	}
	return sessionModeParent
}

func validateLearnerInput(name, avatarOrColor, roleType string) (string, string, string, error) {
	name = strings.TrimSpace(name)
	avatarOrColor = strings.TrimSpace(avatarOrColor)
	roleType = strings.TrimSpace(roleType)
	if roleType == "" {
		roleType = "child"
	}
	if name == "" || utf8.RuneCountInString(name) > 40 {
		return "", "", "", errors.New("学习档案名称必填且不超过40字")
	}
	if utf8.RuneCountInString(avatarOrColor) > 64 {
		return "", "", "", errors.New("头像或颜色标识不超过64字符")
	}
	if roleType != "child" && roleType != "self" {
		return "", "", "", errors.New("学习档案类型仅支持 child 或 self")
	}
	return name, avatarOrColor, roleType, nil
}

func (s *store) rootStore() *store {
	if s.root != nil {
		return s.root
	}
	return s
}

func (s *store) listLearners(userID string) ([]Learner, error) {
	return s.listLearnersFrom(context.Background(), s.DB, userID)
}

// listLearnersContext 为纯读路径的 Context 变体（走读池）。
func (s *store) listLearnersContext(ctx context.Context, userID string) ([]Learner, error) {
	return s.listLearnersFrom(ctx, s.reader(), userID)
}

func (s *store) listLearnersFrom(ctx context.Context, db *sql.DB, userID string) ([]Learner, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at
		FROM learners WHERE user_id=? ORDER BY created_at ASC, id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Learner{}
	for rows.Next() {
		var item Learner
		var archived int
		if err := rows.Scan(&item.ID, &item.UserID, &item.Name, &item.AvatarOrColor, &item.RoleType, &archived, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Archived = archived != 0
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *store) getLearner(userID, learnerID string) (Learner, bool, error) {
	return s.getLearnerFrom(context.Background(), s.DB, userID, learnerID)
}

// getLearnerContext 为纯读路径的 Context 变体（走读池）；可能补建默认档案的
// resolveActiveLearner/ensureDefaultLearner 链仍用写池版本。
func (s *store) getLearnerContext(ctx context.Context, userID, learnerID string) (Learner, bool, error) {
	return s.getLearnerFrom(ctx, s.reader(), userID, learnerID)
}

func (s *store) getLearnerFrom(ctx context.Context, db *sql.DB, userID, learnerID string) (Learner, bool, error) {
	var item Learner
	var archived int
	err := db.QueryRowContext(ctx, `SELECT id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at
		FROM learners WHERE id=? AND user_id=?`, learnerID, userID).
		Scan(&item.ID, &item.UserID, &item.Name, &item.AvatarOrColor, &item.RoleType, &archived, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, false, nil
	}
	if err != nil {
		return item, false, err
	}
	item.Archived = archived != 0
	return item, true, nil
}

// ensureDefaultLearner 确保家庭账号至少拥有一个初始学习档案，不迁移老用户历史数据。
func (s *store) ensureDefaultLearner(userID, displayName string) (Learner, error) {
	root := s.rootStore()
	learners, err := root.listLearners(userID)
	if err != nil {
		return Learner{}, err
	}
	for _, item := range learners {
		if !item.Archived {
			return item, nil
		}
	}
	if len(learners) > 0 {
		return learners[0], nil
	}
	name := strings.TrimSpace(displayName)
	if name == "" || utf8.RuneCountInString(name) > 40 {
		name = "默认学习者"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	learner := Learner{
		ID:            randomID(),
		UserID:        userID,
		Name:          name,
		AvatarOrColor: "#4f46e5",
		RoleType:      "self",
		Archived:      false,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if _, err := root.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
		VALUES(?,?,?,?,?,0,?,?)`,
		learner.ID, learner.UserID, learner.Name, learner.AvatarOrColor, learner.RoleType, learner.CreatedAt, learner.UpdatedAt); err != nil {
		return Learner{}, err
	}
	return learner, nil
}

// resolveActiveLearner 解析当前会话激活的学习档案；若未设置或已失效则回退到默认未归档档案。
func (s *store) resolveActiveLearner(u *User) (Learner, error) {
	root := s.rootStore()
	if u.ActiveLearnerID != "" {
		if item, found, err := root.getLearner(u.ID, u.ActiveLearnerID); err != nil {
			return Learner{}, err
		} else if found && !item.Archived {
			return item, nil
		}
	}
	return root.ensureDefaultLearner(u.ID, u.DisplayName)
}

// defaultLearnerID 返回该家庭最早创建的初始学习档案 ID，用于兼容历史无 learnerId 的作答记录。
func (s *store) defaultLearnerID(userID string) (string, error) {
	var id string
	err := s.rootStore().QueryRow(`SELECT id FROM learners WHERE user_id=? ORDER BY created_at ASC, id ASC LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// studentModeAllowed 判断受限学习模式（student）下是否允许该请求。
// 采用白名单策略，所有家长管理写操作、导入导出、备份恢复、公共库添加等均返回 403。
func studentModeAllowed(r *http.Request) bool {
	path := r.URL.Path
	switch r.Method {
	case http.MethodGet:
		switch path {
		case "/api/sync-revision",
			"/api/sync/v2/meta",
			"/api/sync/v2/changes",
			"/api/review/today",
			"/api/review/progress",
			"/api/cards",
			"/api/collections",
			"/api/attempts",
			"/api/courses",
			"/api/course-sections",
			"/api/course-catalog",
			"/api/practice-runs",
			"/api/dictionary",
			"/api/engine",
			"/api/media",
			"/api/learners",
			"/api/assignments",
			"/api/reports/course-coverage":
			return true
		}
		if strings.HasPrefix(path, "/api/assignments/") && !strings.Contains(strings.TrimPrefix(path, "/api/assignments/"), "/") {
			return true
		}
		// 学生入口需读取当前档案的每日新词个数（只读，写接口不入白名单）。
		if strings.HasPrefix(path, "/api/learners/") && strings.HasSuffix(path, "/daily-settings") {
			return true
		}
		// 学生入口需读取当前档案的卡片收藏列表（切换收藏的 POST 见下方白名单，handler 再校验归属）。
		if strings.HasPrefix(path, "/api/learners/") && strings.HasSuffix(path, "/favorites") {
			return true
		}
		if strings.HasPrefix(path, "/api/practice-runs/") && !strings.Contains(strings.TrimPrefix(path, "/api/practice-runs/"), "/") {
			return true
		}
		if strings.HasPrefix(path, "/api/media/") {
			rest := strings.TrimPrefix(path, "/api/media/")
			if rest != "" && (!strings.Contains(rest, "/") || strings.HasSuffix(rest, "/file") && strings.Count(rest, "/") == 1) {
				return true
			}
		}
		return false
	case http.MethodPost:
		switch path {
		case "/api/attempts",
			"/api/sync/v2/mutations",
			"/api/practice-papers/preview",
			"/api/practice-papers",
			"/api/media/resolve",
			"/api/session/learner",
			"/api/session/unlock":
			return true
		}
		if strings.HasPrefix(path, "/api/practice-runs/") {
			rest := strings.TrimPrefix(path, "/api/practice-runs/")
			if (strings.HasSuffix(rest, "/answers") || strings.HasSuffix(rest, "/retry")) && strings.Count(rest, "/") == 1 {
				return true
			}
		}
		if strings.HasPrefix(path, "/api/assignments/") {
			rest := strings.TrimPrefix(path, "/api/assignments/")
			if strings.HasSuffix(rest, "/start") && strings.Count(rest, "/") == 1 {
				return true
			}
		}
		// 学生可切换自己当前档案的卡片收藏（handler 内校验 learner 为当前激活档案，跨档案仍拒绝）。
		if strings.HasPrefix(path, "/api/learners/") && strings.HasSuffix(path, "/favorites/toggle") {
			return true
		}
		return false
	default:
		return false
	}
}

func (a *authService) sessionHash(r *http.Request) string {
	c, err := r.Cookie(a.cookieName)
	if err != nil || len(c.Value) > 100 {
		return ""
	}
	return tokenHash(c.Value)
}

func (a *authService) learnerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/learners", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		active, err := a.store.resolveActiveLearner(u)
		if err != nil {
			http.Error(w, "无法读取学习档案", 500)
			return
		}
		// resolveActiveLearner 可能补建默认档案（写池，已提交）；其后的纯列表走读池。
		learners, err := a.store.listLearnersContext(r.Context(), u.ID)
		if err != nil {
			http.Error(w, "无法读取学习档案", 500)
			return
		}
		writeJSON(w, 200, map[string]any{
			"learners":        learners,
			"activeLearnerId": active.ID,
			"sessionMode":     normalizeSessionMode(u.SessionMode),
		})
	})

	mux.HandleFunc("POST /api/learners", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		var input struct {
			Name          string `json:"name"`
			AvatarOrColor string `json:"avatarOrColor"`
			RoleType      string `json:"roleType"`
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "学习档案格式无效", 400)
			return
		}
		name, avatarOrColor, roleType, err := validateLearnerInput(input.Name, input.AvatarOrColor, input.RoleType)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		// 确保先有初始档案
		if _, err := a.store.ensureDefaultLearner(u.ID, u.DisplayName); err != nil {
			http.Error(w, "创建学习档案失败", 500)
			return
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		learner := Learner{
			ID:            randomID(),
			UserID:        u.ID,
			Name:          name,
			AvatarOrColor: avatarOrColor,
			RoleType:      roleType,
			Archived:      false,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		a.store.writerMutex().Lock()
		tx, err := a.store.Begin()
		if err != nil {
			a.store.writerMutex().Unlock()
			http.Error(w, "创建学习档案失败", 500)
			return
		}
		_, err = tx.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
			VALUES(?,?,?,?,?,0,?,?)`,
			learner.ID, learner.UserID, learner.Name, learner.AvatarOrColor, learner.RoleType, learner.CreatedAt, learner.UpdatedAt)
		if err == nil {
			if actor, ok := auditActorFromRequest(r); ok {
				changed := []string{"name", "roleType"}
				if learner.AvatarOrColor != "" {
					changed = append(changed, "avatarOrColor")
				}
				err = insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          "personal",
					Module:        "learners",
					Action:        "create",
					TargetType:    "learner",
					TargetID:      learner.ID,
					TargetLabel:   "学习档案",
					Summary:       "新建学习档案",
					ChangedFields: changed,
					Details: map[string]any{
						"changes": map[string]auditFieldChange{
							"roleType": {From: nil, To: learner.RoleType},
							"archived": {From: nil, To: false},
						},
					},
				})
			}
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		a.store.writerMutex().Unlock()
		if err != nil {
			http.Error(w, "创建学习档案失败", 500)
			return
		}
		writeJSON(w, 201, learner)
	})

	updateLearner := func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		id := r.PathValue("id")
		var input struct {
			Name          *string `json:"name"`
			AvatarOrColor *string `json:"avatarOrColor"`
			RoleType      *string `json:"roleType"`
			Archived      *bool   `json:"archived"`
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "学习档案格式无效", 400)
			return
		}
		existing, found, err := a.store.getLearner(u.ID, id)
		if err != nil {
			http.Error(w, "更新学习档案失败", 500)
			return
		}
		if !found {
			http.Error(w, "学习档案不存在", 404)
			return
		}
		name := existing.Name
		if input.Name != nil {
			name = *input.Name
		}
		avatarOrColor := existing.AvatarOrColor
		if input.AvatarOrColor != nil {
			avatarOrColor = *input.AvatarOrColor
		}
		roleType := existing.RoleType
		if input.RoleType != nil {
			roleType = *input.RoleType
		}
		archived := existing.Archived
		if input.Archived != nil {
			archived = *input.Archived
		}
		name, avatarOrColor, roleType, err = validateLearnerInput(name, avatarOrColor, roleType)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		a.store.writerMutex().Lock()
		defer a.store.writerMutex().Unlock()
		tx, err := a.store.Begin()
		if err != nil {
			http.Error(w, "更新学习档案失败", 500)
			return
		}
		defer tx.Rollback()
		if archived && !existing.Archived {
			var activeCount int
			if err := tx.QueryRow("SELECT COUNT(*) FROM learners WHERE user_id=? AND archived=0 AND id!=?", u.ID, id).Scan(&activeCount); err != nil {
				http.Error(w, "更新学习档案失败", 500)
				return
			}
			if activeCount == 0 {
				http.Error(w, "至少需要保留一个未归档的学习档案", 400)
				return
			}
		}
		archivedInt := 0
		if archived {
			archivedInt = 1
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.Exec(`UPDATE learners SET name=?,avatar_or_color=?,role_type=?,archived=?,updated_at=? WHERE id=? AND user_id=?`,
			name, avatarOrColor, roleType, archivedInt, now, id, u.ID); err != nil {
			http.Error(w, "更新学习档案失败", 500)
			return
		}
		if archived && u.ActiveLearnerID == id {
			var fallbackID string
			if err := tx.QueryRow("SELECT id FROM learners WHERE user_id=? AND archived=0 ORDER BY created_at ASC, id ASC LIMIT 1", u.ID).Scan(&fallbackID); err == nil && fallbackID != "" {
				if hash := a.sessionHash(r); hash != "" {
					_, _ = tx.Exec("UPDATE sessions SET active_learner_id=? WHERE hash=?", fallbackID, hash)
				}
			}
		}
		updatedLearner := existing
		updatedLearner.Name = name
		updatedLearner.AvatarOrColor = avatarOrColor
		updatedLearner.RoleType = roleType
		updatedLearner.Archived = archived
		updatedLearner.UpdatedAt = now
		ignoreLearner := map[string]bool{"id": true, "userId": true, "createdAt": true, "updatedAt": true}
		changedFields, changes := diffAuditStruct(existing, updatedLearner, ignoreLearner, learnerPrivateSafeFields)
		if len(changedFields) > 0 {
			if actor, ok := auditActorFromRequest(r); ok {
				action := "update"
				if !existing.Archived && archived {
					action = "archive"
				} else if existing.Archived && !archived {
					action = "unarchive"
				}
				details := map[string]any{}
				if len(changes) > 0 {
					details["changes"] = changes
				}
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          "personal",
					Module:        "learners",
					Action:        action,
					TargetType:    "learner",
					TargetID:      existing.ID,
					TargetLabel:   "学习档案",
					Summary:       auditActionVerb(action) + "学习档案",
					ChangedFields: changedFields,
					Details:       details,
				}); err != nil {
					http.Error(w, "更新学习档案失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "更新学习档案失败", 500)
			return
		}
		writeJSON(w, 200, updatedLearner)
	}
	mux.HandleFunc("PATCH /api/learners/{id}", updateLearner)
	mux.HandleFunc("POST /api/learners/{id}", updateLearner)

	mux.HandleFunc("POST /api/learners/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		id := r.PathValue("id")
		var input struct {
			Archived *bool `json:"archived"`
		}
		if r.ContentLength > 0 {
			if readJSON(w, r, &input) != nil {
				http.Error(w, "参数无效", 400)
				return
			}
		}
		archived := true
		if input.Archived != nil {
			archived = *input.Archived
		}
		existing, found, err := a.store.getLearner(u.ID, id)
		if err != nil {
			http.Error(w, "操作失败", 500)
			return
		}
		if !found {
			http.Error(w, "学习档案不存在", 404)
			return
		}
		a.store.writerMutex().Lock()
		defer a.store.writerMutex().Unlock()
		tx, err := a.store.Begin()
		if err != nil {
			http.Error(w, "操作失败", 500)
			return
		}
		defer tx.Rollback()
		if archived && !existing.Archived {
			var activeCount int
			if err := tx.QueryRow("SELECT COUNT(*) FROM learners WHERE user_id=? AND archived=0 AND id!=?", u.ID, id).Scan(&activeCount); err != nil {
				http.Error(w, "操作失败", 500)
				return
			}
			if activeCount == 0 {
				http.Error(w, "至少需要保留一个未归档的学习档案", 400)
				return
			}
		}
		archivedInt := 0
		if archived {
			archivedInt = 1
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.Exec("UPDATE learners SET archived=?,updated_at=? WHERE id=? AND user_id=?", archivedInt, now, id, u.ID); err != nil {
			http.Error(w, "操作失败", 500)
			return
		}
		if archived && u.ActiveLearnerID == id {
			var fallbackID string
			if err := tx.QueryRow("SELECT id FROM learners WHERE user_id=? AND archived=0 ORDER BY created_at ASC, id ASC LIMIT 1", u.ID).Scan(&fallbackID); err == nil && fallbackID != "" {
				if hash := a.sessionHash(r); hash != "" {
					_, _ = tx.Exec("UPDATE sessions SET active_learner_id=? WHERE hash=?", fallbackID, hash)
				}
			}
		}
		if existing.Archived != archived {
			if actor, ok := auditActorFromRequest(r); ok {
				action := "archive"
				if !archived {
					action = "unarchive"
				}
				if err := insertAuditLogTx(tx, auditEntry{
					Actor:         actor,
					Area:          "personal",
					Module:        "learners",
					Action:        action,
					TargetType:    "learner",
					TargetID:      existing.ID,
					TargetLabel:   "学习档案",
					Summary:       auditActionVerb(action) + "学习档案",
					ChangedFields: []string{"archived"},
					Details: map[string]any{
						"changes": map[string]auditFieldChange{
							"archived": {From: existing.Archived, To: archived},
						},
					},
				}); err != nil {
					http.Error(w, "操作失败", 500)
					return
				}
			}
		}
		if err := tx.Commit(); err != nil {
			http.Error(w, "操作失败", 500)
			return
		}
		existing.Archived = archived
		existing.UpdatedAt = now
		writeJSON(w, 200, existing)
	})

	// 切换当前学习档案与进入学生模式（无需密码；学生模式下不能直接切回家长模式）
	mux.HandleFunc("POST /api/session/learner", func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		var input struct {
			LearnerID string `json:"learnerId"`
			Mode      string `json:"mode"`
		}
		if readJSON(w, r, &input) != nil {
			http.Error(w, "参数无效", 400)
			return
		}
		currentMode := normalizeSessionMode(u.SessionMode)
		targetMode := currentMode
		if input.Mode != "" {
			if input.Mode != sessionModeParent && input.Mode != sessionModeStudent {
				http.Error(w, "会话模式无效", 400)
				return
			}
			if currentMode == sessionModeStudent && input.Mode == sessionModeParent {
				http.Error(w, "请通过家长密码解锁以切回家长模式", 403)
				return
			}
			targetMode = input.Mode
		}
		var learner Learner
		var err error
		if strings.TrimSpace(input.LearnerID) != "" {
			var found bool
			learner, found, err = a.store.getLearner(u.ID, strings.TrimSpace(input.LearnerID))
			if err != nil {
				http.Error(w, "切换学习档案失败", 500)
				return
			}
			if !found || learner.Archived {
				http.Error(w, "学习档案不存在或已归档", 404)
				return
			}
		} else {
			learner, err = a.store.resolveActiveLearner(u)
			if err != nil {
				http.Error(w, "切换学习档案失败", 500)
				return
			}
		}
		hash := a.sessionHash(r)
		if hash == "" {
			http.Error(w, "请先登录", 401)
			return
		}
		if _, err := a.store.Exec("UPDATE sessions SET mode=?,active_learner_id=? WHERE hash=?", targetMode, learner.ID, hash); err != nil {
			http.Error(w, "更新会话失败", 500)
			return
		}
		writeJSON(w, 200, map[string]any{
			"sessionMode":     targetMode,
			"activeLearnerId": learner.ID,
			"learner":         learner,
		})
	})

	// 从学生模式解锁切回家长模式（必须服务端校验当前家庭账号密码）
	mux.HandleFunc("POST /api/session/unlock", func(w http.ResponseWriter, r *http.Request) {
		if a.unlockLimited(r) {
			http.Error(w, "尝试过于频繁，请稍后再试", 429)
			return
		}
		u := currentUser(r)
		var input struct {
			Password string `json:"password"`
		}
		if readJSON(w, r, &input) != nil || input.Password == "" || len(input.Password) > 72 {
			http.Error(w, "家长密码错误", 401)
			return
		}
		var hash []byte
		err := a.store.QueryRow("SELECT password_hash FROM users WHERE id=?", u.ID).Scan(&hash)
		if err != nil {
			hash = a.dummy
		}
		valid := bcrypt.CompareHashAndPassword(hash, []byte(input.Password)) == nil
		if err != nil || !valid {
			http.Error(w, "家长密码错误", 401)
			return
		}
		sessionHash := a.sessionHash(r)
		if sessionHash == "" {
			http.Error(w, "请先登录", 401)
			return
		}
		if _, err := a.store.Exec("UPDATE sessions SET mode=? WHERE hash=?", sessionModeParent, sessionHash); err != nil {
			http.Error(w, "解锁失败", 500)
			return
		}
		active, err := a.store.resolveActiveLearner(u)
		activeID := u.ActiveLearnerID
		if err == nil {
			activeID = active.ID
		}
		writeJSON(w, 200, map[string]any{
			"sessionMode":     sessionModeParent,
			"activeLearnerId": activeID,
		})
	})
}
