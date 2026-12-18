package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 每日数量设置（按学习档案维度）既有模式：家长读写自己家庭档案的设置，学生只读自己档案。
type dailySettingsFixture struct {
	t    *testing.T
	s    *store
	mux  *http.ServeMux
	now  time.Time
	user User
}

func newDailySettingsFixture(t *testing.T) *dailySettingsFixture {
	f := &dailySettingsFixture{t: t, s: practiceCandidateStore(t), mux: http.NewServeMux(),
		now:  time.Date(2026, 12, 4, 7, 0, 0, 0, reviewLocation(defaultReviewTimezone)),
		user: User{ID: "family", ActiveLearnerID: "child"}}
	f.s.dailySettingsRoutes(f.mux)
	f.s.reviewRoutes(f.mux, func() time.Time { return f.now })
	f.s.practiceRoutes(f.mux)
	f.exec("INSERT INTO learners(id,user_id,name,created_at,updated_at) VALUES ('child','family','甲','1','1'),('sibling','family','乙','2','2'),('foreign-child','other','丙','1','1')")
	return f
}

func (f *dailySettingsFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.s.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

// rawRequest 不做学生白名单断言（reviewFixture.request 有该 Fatal 门禁），
// 学生写拒绝需在 handler 层显式断言。
func (f *dailySettingsFixture) rawRequest(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, &f.user))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *dailySettingsFixture) settings(t *testing.T, learnerID string) dailyPlanSettings {
	t.Helper()
	w := f.rawRequest("GET", "/api/learners/"+learnerID+"/daily-settings", "")
	if w.Code != 200 {
		t.Fatalf("GET %s daily-settings: %d %s", learnerID, w.Code, w.Body.String())
	}
	var got dailyPlanSettings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *dailySettingsFixture) put(t *testing.T, learnerID, body string, want int) dailyPlanSettings {
	t.Helper()
	w := f.rawRequest("PUT", "/api/learners/"+learnerID+"/daily-settings", body)
	if w.Code != want {
		t.Fatalf("PUT %s daily-settings %s: got %d want %d, body %s", learnerID, body, w.Code, want, w.Body.String())
	}
	var got dailyPlanSettings
	if want == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	return got
}

func (f *dailySettingsFixture) card(id string) {
	f.t.Helper()
	card := Card{ID: id, Word: "apple", Meaning: "苹果", Type: "word", Example: "An apple."}
	putPracticeCandidateFixture(f.t, f.s, f.user.ID, "cards", id, card)
}

func (f *dailySettingsFixture) attempt(id, cardID, learner string, when time.Time) {
	f.t.Helper()
	putPracticeCandidateFixture(f.t, f.s, f.user.ID, "attempts", id, Attempt{
		ID: id, CardID: cardID, Mode: "translate", Result: "correct", LearnerID: learner, CreatedAt: when.Format(time.RFC3339Nano),
	})
}

func TestDailySettingsDefaultsAndIsolation(t *testing.T) {
	f := newDailySettingsFixture(t)
	// 未配置档案保持改造前现状：复习默认 8 题、新词默认 5 个。
	if got := f.settings(t, "child"); got.ReviewLimit != defaultDailyReviewLimit || got.NewWordCount != defaultDailyNewWordCount {
		t.Fatalf("默认设置错误：%+v", got)
	}
	f.put(t, "child", `{"reviewLimit":12,"newWordCount":15}`, 200)
	if got := f.settings(t, "child"); got.ReviewLimit != 12 || got.NewWordCount != 15 {
		t.Fatalf("保存后设置错误：%+v", got)
	}
	// 同一家家庭的另一档案不受影响。
	if got := f.settings(t, "sibling"); got.ReviewLimit != defaultDailyReviewLimit || got.NewWordCount != defaultDailyNewWordCount {
		t.Fatalf("同家庭另一档案被串值：%+v", got)
	}
	// 部分更新只改一项，另一项保持已保存值。
	f.put(t, "child", `{"newWordCount":9}`, 200)
	if got := f.settings(t, "child"); got.ReviewLimit != 12 || got.NewWordCount != 9 {
		t.Fatalf("部分更新错误：%+v", got)
	}
}

func TestDailySettingsValidation(t *testing.T) {
	f := newDailySettingsFixture(t)
	for _, body := range []string{
		`{"reviewLimit":0}`, `{"reviewLimit":51}`, `{"reviewLimit":-1}`,
		`{"newWordCount":0}`, `{"newWordCount":31}`, `{"newWordCount":-2}`,
		`{"reviewLimit":1.5}`, `{"newWordCount":"5"}`, `{"reviewLimit":true}`,
	} {
		f.put(t, "child", body, 400)
	}
	// 边界值合法。
	if got := f.put(t, "child", `{"reviewLimit":1,"newWordCount":30}`, 200); got.ReviewLimit != 1 || got.NewWordCount != 30 {
		t.Fatalf("边界值保存错误：%+v", got)
	}
	if got := f.put(t, "child", `{"reviewLimit":50,"newWordCount":1}`, 200); got.ReviewLimit != 50 || got.NewWordCount != 1 {
		t.Fatalf("边界值保存错误：%+v", got)
	}
	// 越界拒绝不应写坏已存设置。
	f.put(t, "child", `{"reviewLimit":0}`, 400)
	if got := f.settings(t, "child"); got.ReviewLimit != 50 || got.NewWordCount != 1 {
		t.Fatalf("越界值污染已存设置：%+v", got)
	}
}

func TestDailySettingsStudentAccess(t *testing.T) {
	f := newDailySettingsFixture(t)
	f.put(t, "child", `{"reviewLimit":12,"newWordCount":15}`, 200)
	f.user.SessionMode = sessionModeStudent
	// 学生会话写被拒绝，设置保持不变（真实链路还由 studentModeAllowed 白名单兜底）。
	f.put(t, "child", `{"reviewLimit":3}`, 403)
	if got := f.settings(t, "child"); got.ReviewLimit != 12 {
		t.Fatalf("学生写入污染设置：%+v", got)
	}
	// 学生只能读自己当前档案。
	if w := f.rawRequest("GET", "/api/learners/sibling/daily-settings", ""); w.Code != 403 {
		t.Fatalf("学生读他人档案设置：%d", w.Code)
	}
}

func TestDailySettingsCrossFamilyRejected(t *testing.T) {
	f := newDailySettingsFixture(t)
	if w := f.rawRequest("GET", "/api/learners/foreign-child/daily-settings", ""); w.Code != 403 {
		t.Fatalf("跨家庭读：%d %s", w.Code, w.Body.String())
	}
	if w := f.rawRequest("PUT", "/api/learners/foreign-child/daily-settings", `{"reviewLimit":12}`); w.Code != 403 {
		t.Fatalf("跨家庭写：%d %s", w.Code, w.Body.String())
	}
	if w := f.rawRequest("GET", "/api/learners/nonexistent/daily-settings", ""); w.Code != 403 {
		t.Fatalf("不存在档案读：%d", w.Code)
	}
}

func TestDailyPlanRespectsReviewLimit(t *testing.T) {
	f := newDailySettingsFixture(t)
	yesterday := f.now.Add(-11 * time.Hour)
	for i := range 12 {
		id := fmt.Sprintf("card-%d", i)
		f.card(id)
		f.attempt(id+"-child", id, "child", yesterday)
		f.attempt(id+"-sibling", id, "sibling", yesterday)
	}
	todayCount := func(path string) int {
		t.Helper()
		var result reviewTodayResponse
		w := f.rawRequest("GET", path, "")
		if w.Code != 200 {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return len(result.Items)
	}
	// 未配置的 sibling 档案保持默认最多 8 题。
	if n := todayCount("/api/review/today?learnerId=sibling"); n != 8 {
		t.Fatalf("sibling 默认计划题数=%d want 8", n)
	}
	// 设置上限 3 后，新生成的 child 今日计划最多 3 题。
	f.put(t, "child", `{"reviewLimit":3}`, 200)
	if n := todayCount("/api/review/today?learnerId=child"); n != 3 {
		t.Fatalf("child 设置上限 3 后计划题数=%d want 3", n)
	}
	// 上限 1 的边界：只出一题且不 panic（保留旧题名额逻辑不得越界）。
	f.put(t, "sibling", `{"reviewLimit":1}`, 200)
	// sibling 今日计划已生成（冻结）不回溯：仍是 8 题。
	if n := todayCount("/api/review/today?learnerId=sibling"); n != 8 {
		t.Fatalf("已生成计划被回溯改写：题数=%d want 8", n)
	}
}
