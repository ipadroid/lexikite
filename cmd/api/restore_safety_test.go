package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func restoreSafetyLearnerID(t *testing.T, s *store, userID string) string {
	t.Helper()
	learners, err := s.listLearners(userID)
	if err != nil || len(learners) == 0 {
		t.Fatalf("list learners for %s: %v (%+v)", userID, err, learners)
	}
	for _, item := range learners {
		if !item.Archived {
			return item.ID
		}
	}
	return learners[0].ID
}

func restoreSafetyCount(t *testing.T, s *store, owner, kind string) int {
	t.Helper()
	var n int
	if err := s.QueryRow("SELECT COUNT(*) FROM user_records WHERE owner=? AND kind=?", owner, kind).Scan(&n); err != nil {
		t.Fatalf("count user_records owner=%s kind=%s: %v", owner, kind, err)
	}
	return n
}

func restoreSafetyAttemptLearner(t *testing.T, s *store, owner, attemptID string) (string, bool) {
	t.Helper()
	var body string
	err := s.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind='attempts' AND id=?", owner, attemptID).Scan(&body)
	if err != nil {
		return "", false
	}
	var attempt Attempt
	if err := json.Unmarshal([]byte(body), &attempt); err != nil {
		t.Fatalf("decode stored attempt %s: %v", attemptID, err)
	}
	return attempt.LearnerID, true
}

func restoreSafetyPayload(cardID, attemptID, learnerID string) map[string]any {
	return map[string]any{
		"version": 1,
		"cards": []Card{
			{ID: cardID, Word: "cat", Meaning: "猫", Type: "word"},
		},
		"attempts": []Attempt{
			{ID: attemptID, CardID: cardID, LearnerID: learnerID, Mode: "translate", Answer: "cat", Result: "correct", RuleVersion: 1, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)},
		},
	}
}

// 未知（他家庭）learnerId 必须 409 且目标账号零写入，不得静默置空混入。
func TestRestoreRejectsUnknownLearnerWithZeroWrites(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "r01_unknown_a")
	userB := registerAccount(t, b, "r01_unknown_b")
	learnerA := restoreSafetyLearnerID(t, s, userA.ID)
	beforeCards := restoreSafetyCount(t, s, userB.ID, "cards")
	beforeAttempts := restoreSafetyCount(t, s, userB.ID, "attempts")

	payload := restoreSafetyPayload("r01-card-unknown", "r01-att-unknown", learnerA)
	status, body, _ := b.request("POST", "/api/restore", payload)
	if status != http.StatusConflict {
		t.Fatalf("unknown learner restore: expected 409, got %d %s", status, body)
	}
	if got := restoreSafetyCount(t, s, userB.ID, "cards"); got != beforeCards {
		t.Fatalf("cards written on rejected restore: before %d after %d", beforeCards, got)
	}
	if got := restoreSafetyCount(t, s, userB.ID, "attempts"); got != beforeAttempts {
		t.Fatalf("attempts written on rejected restore: before %d after %d", beforeAttempts, got)
	}
	if learnerID, ok := restoreSafetyAttemptLearner(t, s, userB.ID, "r01-att-unknown"); ok {
		t.Fatalf("unknown-learner attempt persisted with learnerId %q", learnerID)
	}
}

// 同家庭已知 learnerId 正常合并。
func TestRestoreAllowsKnownLearnerInSameFamily(t *testing.T) {
	s, _, b := accountServer(t)
	userB := registerAccount(t, b, "r01_known_b")
	learnerB := restoreSafetyLearnerID(t, s, userB.ID)

	payload := restoreSafetyPayload("r01-card-known", "r01-att-known", learnerB)
	status, body, _ := b.request("POST", "/api/restore", payload)
	if status != http.StatusOK {
		t.Fatalf("known learner restore: expected 200, got %d %s", status, body)
	}
	learnerID, ok := restoreSafetyAttemptLearner(t, s, userB.ID, "r01-att-known")
	if !ok || learnerID != learnerB {
		t.Fatalf("known-learner attempt = %q ok=%v, want %q", learnerID, ok, learnerB)
	}
}

// 空 learnerId：未显式确认拒绝；legacyLearnerId 显式确认后归入指定档案；
// legacy 指向他家庭/已归档/不存在档案时同样拒绝。
func TestRestoreEmptyLearnerRequiresExplicitLegacyTarget(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "r01_empty_a")
	userB := registerAccount(t, b, "r01_empty_b")
	learnerA := restoreSafetyLearnerID(t, s, userA.ID)
	learnerB := restoreSafetyLearnerID(t, s, userB.ID)

	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
		VALUES('r01-archived-learner',?,'已归档孩子','#000000','child',1,?,?)`, userB.ID, now, now); err != nil {
		t.Fatalf("seed archived learner: %v", err)
	}

	// 未确认：空 learnerId 直接拒绝且零写入（同载荷卡片也不落库）。
	beforeCards := restoreSafetyCount(t, s, userB.ID, "cards")
	beforeAttempts := restoreSafetyCount(t, s, userB.ID, "attempts")
	status, body, _ := b.request("POST", "/api/restore", restoreSafetyPayload("r01-card-empty", "r01-att-empty", ""))
	if status != http.StatusConflict {
		t.Fatalf("empty learner without legacy target: expected 409, got %d %s", status, body)
	}
	if restoreSafetyCount(t, s, userB.ID, "cards") != beforeCards || restoreSafetyCount(t, s, userB.ID, "attempts") != beforeAttempts {
		t.Fatal("rejected empty-learner restore wrote records")
	}

	// 显式确认到本家庭未归档档案：正常导入并改写空 ID。
	payload := restoreSafetyPayload("r01-card-legacy", "r01-att-legacy", "")
	payload["legacyLearnerId"] = learnerB
	status, body, _ = b.request("POST", "/api/restore", payload)
	if status != http.StatusOK {
		t.Fatalf("legacy-confirmed restore: expected 200, got %d %s", status, body)
	}
	if learnerID, ok := restoreSafetyAttemptLearner(t, s, userB.ID, "r01-att-legacy"); !ok || learnerID != learnerB {
		t.Fatalf("legacy attempt learnerId = %q ok=%v, want %q", learnerID, ok, learnerB)
	}

	// legacy 指向不合法目标：他家庭、已归档、不存在，均拒绝。
	for _, tc := range []struct{ name, legacy, cardID, attemptID string }{
		{"foreign", learnerA, "r01-card-legacy-foreign", "r01-att-legacy-foreign"},
		{"archived", "r01-archived-learner", "r01-card-legacy-archived", "r01-att-legacy-archived"},
		{"missing", "r01-no-such-learner", "r01-card-legacy-missing", "r01-att-legacy-missing"},
	} {
		payload := restoreSafetyPayload(tc.cardID, tc.attemptID, "")
		payload["legacyLearnerId"] = tc.legacy
		status, body, _ := b.request("POST", "/api/restore", payload)
		if status != http.StatusConflict {
			t.Fatalf("legacy target %s: expected 409, got %d %s", tc.name, status, body)
		}
		if _, ok := restoreSafetyAttemptLearner(t, s, userB.ID, tc.attemptID); ok {
			t.Fatalf("legacy target %s: attempt persisted", tc.name)
		}
	}
}

// contentOnly=true 只导入内容，不处理 attempts（未知/空 learnerId 的 attempts 也不写入、不拦截）。
func TestRestoreContentOnlySkipsAttempts(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "r01_content_a")
	userB := registerAccount(t, b, "r01_content_b")
	learnerA := restoreSafetyLearnerID(t, s, userA.ID)

	payload := map[string]any{
		"version":     1,
		"contentOnly": true,
		"cards": []Card{
			{ID: "r01-card-content-only", Word: "dog", Meaning: "狗", Type: "word"},
		},
		"attempts": []Attempt{
			{ID: "r01-att-content-foreign", CardID: "r01-card-content-only", LearnerID: learnerA, Mode: "translate", Answer: "dog", Result: "correct", RuleVersion: 1, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)},
			{ID: "r01-att-content-empty", CardID: "r01-card-content-only", LearnerID: "", Mode: "translate", Answer: "dog", Result: "correct", RuleVersion: 1, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)},
		},
	}
	status, body, _ := b.request("POST", "/api/restore", payload)
	if status != http.StatusOK {
		t.Fatalf("contentOnly restore: expected 200, got %d %s", status, body)
	}
	if got := restoreSafetyCount(t, s, userB.ID, "cards"); got == 0 {
		t.Fatal("contentOnly restore did not import cards")
	}
	for _, attemptID := range []string{"r01-att-content-foreign", "r01-att-content-empty"} {
		if _, ok := restoreSafetyAttemptLearner(t, s, userB.ID, attemptID); ok {
			t.Fatalf("contentOnly restore wrote attempt %s", attemptID)
		}
	}
}

// 无 owner 的旧全局恢复路径不可达：直接挂载根 store 路由（无登录上下文）必须 fail-closed 且不写全局表。
func TestRestoreWithoutOwnerIsFailClosed(t *testing.T) {
	s, _ := testStore(t)
	mux := http.NewServeMux()
	s.routes(mux)

	body, _ := json.Marshal(restoreSafetyPayload("r01-global-card", "r01-global-att", ""))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(body)))
	if rec.Code == http.StatusOK {
		t.Fatalf("no-owner restore unexpectedly succeeded: %d %s", rec.Code, rec.Body.String())
	}
	var card Card
	if err := s.get("cards", "r01-global-card", &card); err == nil {
		t.Fatalf("no-owner restore wrote global card %+v", card)
	}
	var attempt Attempt
	if err := s.get("attempts", "r01-global-att", &attempt); err == nil {
		t.Fatalf("no-owner restore wrote global attempt %+v", attempt)
	}
}

// learners 查询失败必须回滚并返回 500，不能当作“没有档案”继续导入。
func TestRestoreLearnerQueryFailureRollsBack(t *testing.T) {
	s, _ := testStore(t)
	if _, err := s.Exec("DROP TABLE learners"); err != nil {
		t.Fatalf("drop learners: %v", err)
	}
	scoped := s.scope("r01-query-fail-owner")
	mux := http.NewServeMux()
	scoped.routes(mux)

	body, _ := json.Marshal(restoreSafetyPayload("r01-card-qfail", "r01-att-qfail", "some-learner"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("learner query failure: expected 500, got %d %s", rec.Code, rec.Body.String())
	}
	var n int
	if err := s.QueryRow("SELECT COUNT(*) FROM user_records WHERE owner='r01-query-fail-owner'").Scan(&n); err != nil {
		t.Fatalf("count after failed restore: %v", err)
	}
	if n != 0 {
		t.Fatalf("failed restore left %d user_records", n)
	}
}
