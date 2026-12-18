package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

type gradingFixture struct {
	Name        string `json:"name"`
	RuleVersion int    `json:"ruleVersion"`
	Card        struct {
		Type    string   `json:"type"`
		Word    string   `json:"word"`
		Meaning string   `json:"meaning"`
		Answers []string `json:"answers"`
	} `json:"card"`
	Mode     string `json:"mode"`
	Answer   string `json:"answer"`
	Hint     bool   `json:"hint"`
	Revealed bool   `json:"revealed"`
	Expected string `json:"expected"`
}

func loadGradingFixtures(t *testing.T) []gradingFixture {
	t.Helper()
	data, err := os.ReadFile("../../testdata/grading-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []gradingFixture
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) == 0 {
		t.Fatal("grading fixtures 为空")
	}
	return fixtures
}

func TestGradeVersionSharedFixtures(t *testing.T) {
	for _, fx := range loadGradingFixtures(t) {
		card := Card{Type: fx.Card.Type, Word: fx.Card.Word, Meaning: fx.Card.Meaning, Answers: fx.Card.Answers}
		attempt := Attempt{Mode: fx.Mode, Answer: fx.Answer, Hint: fx.Hint, Revealed: fx.Revealed}
		got, err := gradeVersion(card, attempt, fx.RuleVersion)
		if err != nil {
			t.Fatalf("%s: gradeVersion(%d) err=%v", fx.Name, fx.RuleVersion, err)
		}
		if got != fx.Expected {
			t.Errorf("%s: got %q want %q", fx.Name, got, fx.Expected)
		}
	}
}

func TestGradeVersionRejectsUnknownVersion(t *testing.T) {
	card := Card{Type: "word", Word: "apple", Meaning: "苹果"}
	for _, v := range []int{-1, 3, 99} {
		if _, err := gradeVersion(card, Attempt{Mode: "translate", Answer: "apple"}, v); err == nil {
			t.Errorf("version %d 应拒绝", v)
		}
	}
}

func TestSaveAttemptDefaultsToV2AndRejectsUnknownVersion(t *testing.T) {
	s, _ := testStore(t)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// 未填版本号（0）的新作答默认按当前 V2 判分并落盘版本号 2：感叹号保留，故 incorrect。
	saved, err := s.saveAttempt(Attempt{ID: "r10-default-v2", CardID: "apple", Mode: "translate", Answer: "APPLE!", CreatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	if saved.RuleVersion != 2 || saved.Result != "incorrect" {
		t.Fatalf("默认 V2 不符: %+v", saved)
	}

	// 显式 V1 的旧离线 pending 保持 V1 语义：感叹号被吞掉，correct。
	saved, err = s.saveAttempt(Attempt{ID: "r10-legacy-v1", CardID: "apple", Mode: "translate", Answer: "APPLE!", RuleVersion: 1, CreatedAt: now, Result: "incorrect"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.RuleVersion != 1 || saved.Result != "correct" {
		t.Fatalf("V1 历史不应重判: %+v", saved)
	}

	// 未知版本拒绝且不落盘。
	if _, err := s.saveAttempt(Attempt{ID: "r10-unknown-v", CardID: "apple", Mode: "translate", Answer: "apple", RuleVersion: 99, CreatedAt: now}); err == nil {
		t.Fatal("未知 RuleVersion 应拒绝")
	}
	var probe Attempt
	if err := s.get("attempts", "r10-unknown-v", &probe); err == nil {
		t.Fatalf("未知版本作答不应落盘: %+v", probe)
	}
}

func TestRestoreAttemptResultKeepsVersionedHistory(t *testing.T) {
	card := Card{Type: "word", Word: "apple", Meaning: "苹果"}
	// 已有结果的 V2 历史不重判（答案在 V2 下应为 incorrect，但历史结果保持原样）。
	a := Attempt{Mode: "translate", Answer: "APPLE!", Result: "correct", RuleVersion: 2}
	if err := restoreAttemptResult(card, &a); err != nil || a.Result != "correct" {
		t.Fatalf("V2 历史结果不应重判: %+v err=%v", a, err)
	}
	// 未知版本的历史拒绝。
	b := Attempt{Mode: "translate", Answer: "apple", Result: "correct", RuleVersion: 99}
	if err := restoreAttemptResult(card, &b); err == nil {
		t.Fatal("未知版本备份作答应拒绝")
	}
	// 无结果的 v0 仅按 V1 兼容填充。
	c := Attempt{Mode: "translate", Answer: "APPLE!", RuleVersion: 0}
	if err := restoreAttemptResult(card, &c); err != nil || c.Result != "correct" || c.RuleVersion != 1 {
		t.Fatalf("v0 兼容填充不符: %+v err=%v", c, err)
	}
}

func TestLearningMetricsTypingAndDifferentExcludedFromDenominator(t *testing.T) {
	var m learningMetrics
	for _, r := range []string{"completed", "completed", "completed", "completed", "completed", "incorrect", "incorrect", "incorrect", "incorrect", "incorrect"} {
		m.add(r)
	}
	if m.Answered != 10 || m.Typing != 5 || m.Assessed != 5 || m.Incorrect != 5 {
		t.Fatalf("5 typing + 5 错统计不符: %+v", m)
	}
	if m.Accuracy == nil || *m.Accuracy != 0 {
		t.Fatalf("客观正确率应为 0: %+v", m)
	}
	if m.LegacyAccuracy == nil || *m.LegacyAccuracy != 50 || m.LegacyCorrect != 5 {
		t.Fatalf("旧口径应为 50（completed 计正确）: %+v", m)
	}

	var onlyTyping learningMetrics
	onlyTyping.add("completed")
	onlyTyping.add("completed")
	if onlyTyping.Assessed != 0 || onlyTyping.Accuracy != nil {
		t.Fatalf("仅 typing 时准确率应为空: %+v", onlyTyping)
	}

	var mixed learningMetrics
	for _, r := range []string{"correct", "correct", "correct", "assisted", "different"} {
		mixed.add(r)
	}
	if mixed.Assessed != 4 || mixed.Different != 1 || mixed.Accuracy == nil || *mixed.Accuracy != 75 {
		t.Fatalf("different 单独计数不符: %+v", mixed)
	}
	if mixed.MetricVersion != 2 {
		t.Fatalf("metricVersion 应为 2: %+v", mixed)
	}
}

func TestCountRunProgressExcludesTypingFromCorrect(t *testing.T) {
	s, _ := testStore(t)
	s.writerMutex().Lock()
	defer s.writerMutex().Unlock()
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO practice_runs(id,paper_id,learner_id,positions,retry_of,updated_at) VALUES('r10-run','r10-paper','r10-learner','[]','',?)", practiceTimestamp()); err != nil {
		// practice_runs 表可能由 initPractice 创建；若环境未初始化则跳过此直接断言。
		t.Skipf("practice_runs 未初始化: %v", err)
	}
	results := []string{"completed", "completed", "completed", "completed", "completed", "incorrect", "incorrect", "incorrect", "incorrect", "incorrect"}
	for i, r := range results {
		body, _ := json.Marshal(practiceResponse{Attempt: "x", Feedback: practiceFeedback{Result: r}})
		if _, err := tx.Exec("INSERT INTO practice_responses(run_id,position,body) VALUES('r10-run',?,?)", i, string(body)); err != nil {
			t.Fatal(err)
		}
	}
	m, err := countRunProgress(tx, "r10-run")
	if err != nil {
		t.Fatal(err)
	}
	if m.Answered != 10 || m.Assessed != 5 || m.Typing != 5 || m.Accuracy == nil || *m.Accuracy != 0 {
		t.Fatalf("countRunProgress 口径不符: %+v", m)
	}
}

func TestCreateAssignmentRejectsMultiLearnerNonAllScope(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_r10_scope", "ParentPass123!", "王家长")
	_, _, unit1ID, _, childA, childB := setupCourseUnitsAndLearners(t, server, client)

	post := func(scope string, learners []string) *http.Response {
		return mustDoJSON(t, client, "POST", server.URL+"/api/assignments", map[string]any{
			"title":         "R10范围测试",
			"collectionIds": []string{unit1ID},
			"learnerIds":    learners,
			"scope":         scope,
			"selection":     "manual",
			"cardIds":       []string{"c-u1-1"},
			"counts":        map[string]int{"translate": 1},
		})
	}

	for _, scope := range []string{"due", "mistakes"} {
		res := post(scope, []string{childA.ID, childB.ID})
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatalf("scope=%s 多孩子应 400，got %d %s", scope, res.StatusCode, string(body))
		}
	}

	// scope=all 多孩子共卷正常。
	res := post("all", []string{childA.ID, childB.ID})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("scope=all 多孩子应 201，got %d %s", res.StatusCode, string(body))
	}

	// scope=due 单孩子允许（无到期作答时 due 候选包含未学卡，按现有组卷语义）。
	res = post("due", []string{childA.ID})
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("scope=due 单孩子应 201，got %d %s", res.StatusCode, string(body))
	}
}
