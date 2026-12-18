package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

type reviewFixture struct {
	t    *testing.T
	s    *store
	mux  *http.ServeMux
	now  time.Time
	user User
}

func newReviewFixture(t *testing.T) *reviewFixture {
	f := &reviewFixture{t: t, s: practiceCandidateStore(t), mux: http.NewServeMux(),
		now:  time.Date(2026, 12, 4, 7, 0, 0, 0, reviewLocation(defaultReviewTimezone)),
		user: User{ID: "family", ActiveLearnerID: "child"}}
	f.s.reviewRoutes(f.mux, func() time.Time { return f.now })
	f.s.practiceRoutes(f.mux)
	f.exec("INSERT INTO learners(id,user_id,name,created_at,updated_at) VALUES ('child','family','甲','1','1'),('sibling','family','乙','2','2'),('foreign-child','other','丙','1','1')")
	return f
}

func (f *reviewFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.s.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reviewFixture) request(method, path, body string, status int, dest any) {
	f.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), userContextKey{}, &f.user))
	w := httptest.NewRecorder()
	if f.user.SessionMode == sessionModeStudent && !studentModeAllowed(r) {
		f.t.Fatal("学生模式白名单缺少接口")
	}
	f.mux.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	if dest != nil {
		if err := json.Unmarshal(w.Body.Bytes(), dest); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *reviewFixture) today() reviewTodayResponse {
	f.t.Helper()
	var result reviewTodayResponse
	f.request("GET", "/api/review/today", "", 200, &result)
	return result
}

func (f *reviewFixture) card(id string) Card {
	card := Card{ID: id, Word: "apple", Meaning: "苹果", Type: "word", Example: "An apple."}
	putPracticeCandidateFixture(f.t, f.s, f.user.ID, "cards", id, card)
	return card
}

func (f *reviewFixture) attempt(id, card, mode, result, learner string, when time.Time) {
	putPracticeCandidateFixture(f.t, f.s, f.user.ID, "attempts", id, Attempt{
		ID: id, CardID: card, Mode: mode, Result: result, LearnerID: learner, CreatedAt: when.Format(time.RFC3339Nano),
	})
}

func TestReviewMorningAndEveningSamePlan(t *testing.T) {
	f := newReviewFixture(t)
	yesterday := f.now.Add(-11 * time.Hour)
	for i := range 6 {
		id := fmt.Sprintf("card-%d", i)
		f.card(id)
		f.attempt(id, id, "translate", "correct", "", yesterday)
	}
	morning := f.today()
	f.user.SessionMode = sessionModeStudent
	f.now = f.now.Add(13*time.Hour + 30*time.Minute)
	evening := f.today()
	if len(morning.Items) != 6 || !reflect.DeepEqual(morning, evening) {
		t.Fatalf("早晚计划不同：%+v / %+v", morning, evening)
	}
}

func TestReviewAssignmentAnswersCompletePlan(t *testing.T) {
	f := newReviewFixture(t)
	f.now = time.Now().In(f.now.Location())
	start := time.Date(f.now.Year(), f.now.Month(), f.now.Day(), 0, 0, 0, 0, f.now.Location())
	paper := practicePaper{}
	for i := range 8 {
		id := fmt.Sprintf("card-%d", i)
		card := f.card(id)
		f.attempt(id, id, "translate", "correct", "child", start.Add(-time.Hour))
		if i < 3 {
			paper.Questions = append(paper.Questions, practicePaperQuestion{Card: card, Mode: "translate"})
		}
	}
	if before := f.today(); before.Summary.Remaining != 8 {
		t.Fatalf("%+v", before.Summary)
	}
	body, err := json.Marshal(paper)
	if err != nil {
		t.Fatal(err)
	}
	f.exec("INSERT INTO practice_papers(id,author_id,body) VALUES('paper','family',?)", string(body))
	f.exec("INSERT INTO practice_runs(id,paper_id,learner_id,positions,updated_at) VALUES('run','paper','child','[0,1,2]','')")
	f.exec("INSERT INTO assignments(id,owner_id,paper_id,title,created_at,updated_at) VALUES('assignment','family','paper','作业','','')")
	f.exec("INSERT INTO assignment_targets(id,assignment_id,owner_id,learner_id,run_id,created_at,updated_at) VALUES('target','assignment','family','child','run','','')")
	f.user.SessionMode = sessionModeStudent
	for i := range 3 {
		f.request("POST", "/api/practice-runs/run/answers", fmt.Sprintf(`{"position":%d,"answer":"apple"}`, i), 200, nil)
	}
	f.now = time.Now().In(f.now.Location())
	result := f.today()
	if sum := result.Summary; sum.Completed != 3 || sum.Remaining != 5 || sum.CompletedViaAssignment != 3 || sum.Retained != 3 {
		t.Fatalf("%+v", sum)
	}
}

func TestReviewFirstAnswerRetryAndStageGate(t *testing.T) {
	f := newReviewFixture(t)
	f.now = f.now.Add(time.Hour)
	for _, id := range []string{"retry", "improve", "gate"} {
		f.card(id)
		prev := "correct"
		if id == "improve" {
			prev = "assisted"
		}
		f.attempt(id, id, "translate", prev, "child", f.now.Add(-9*time.Hour))
	}
	if before := f.today(); before.Summary.Remaining != 3 {
		t.Fatalf("%+v", before.Summary)
	}
	f.attempt("first", "retry", "translate", "incorrect", "child", f.now)
	f.attempt("improved", "improve", "translate", "correct", "child", f.now)
	f.attempt("early", "gate", "translate", "correct", "child", f.now)
	first := f.today()
	if first.Summary.Completed != 3 || first.Summary.NeedsSupport != 1 || first.Summary.Improved != 1 ||
		len(first.ShortTermRetries) != 1 || first.ShortTermRetries[0].IsReady {
		t.Fatalf("%+v", first)
	}
	for _, item := range first.Items {
		if item.CardID == "gate" && (!item.Completed || item.StageAdvanced || item.Stage != 1) {
			t.Fatalf("%+v", item)
		}
	}
	f.now = f.now.Add(10 * time.Minute)
	if retries := f.today().ShortTermRetries; len(retries) != 1 || !retries[0].IsReady {
		t.Fatalf("%+v", retries)
	}
	f.attempt("retry-correct", "retry", "translate", "correct", "child", f.now)
	after := f.today()
	if after.Summary.Completed != 3 || after.Summary.NeedsSupportRetriedCorrect != 1 || len(after.ShortTermRetries) != 0 {
		t.Fatalf("%+v", after)
	}
	for _, item := range after.Items {
		if item.CardID == "retry" && (item.FirstResult != "incorrect" || !item.RetriedCorrect || item.Outcome != "needs_support") {
			t.Fatalf("%+v", item)
		}
	}
	putPracticeCandidateFixture(t, f.s, f.user.ID, "cards", "retry", Card{ID: "retry", Deleted: true})
	if deleted := f.today(); deleted.Summary.Completed != 3 {
		t.Fatalf("%+v", deleted)
	}
}

func TestReviewPlanReservesOldCardsAndGroupsModes(t *testing.T) {
	f := newReviewFixture(t)
	for i := range 12 {
		id := fmt.Sprintf("card-%02d", i)
		f.card(id)
		when := f.now.Add(-24 * time.Hour)
		if i < 4 {
			when = when.Add(-5 * 24 * time.Hour)
		}
		mode := reviewModes[i%4]
		f.attempt(id, id, mode, "correct", "child", when)
		if i == 0 {
			f.attempt("duplicate", id, "cloze", "correct", "child", when)
		}
	}
	result := f.today()
	seen := map[string]bool{}
	rank := map[string]int{"dictation": 0, "translate": 1, "en-to-zh": 2, "cloze": 3}
	old, last := 0, 0
	for _, item := range result.Items {
		if seen[item.CardID] || rank[item.Mode] < last || (item.CardID == "card-00" && item.Mode != "dictation") {
			t.Fatalf("%+v", result.Items)
		}
		seen[item.CardID] = true
		last = rank[item.Mode]
		if item.OverdueDays == 5 {
			old++
		}
	}
	if len(result.Items) != 8 || old < 2 {
		t.Fatalf("%+v", result.Items)
	}
}

func TestReviewPermissionsAndPracticeDueIsolation(t *testing.T) {
	f := newReviewFixture(t)
	f.now = time.Now().In(f.now.Location())
	dayStart := time.Date(f.now.Year(), f.now.Month(), f.now.Day(), 0, 0, 0, 0, f.now.Location())
	f.card("shared")
	f.attempt("legacy", "shared", "translate", "correct", "", dayStart.Add(-2*time.Hour))
	f.attempt("sibling-before", "shared", "translate", "correct", "sibling", dayStart.Add(-27*time.Hour))
	f.attempt("sibling-after", "shared", "translate", "correct", "sibling", dayStart.Add(-time.Hour))
	f.user.SessionMode = sessionModeStudent
	f.request("GET", "/api/review/today?learnerId=sibling", "", 403, nil)
	f.request("GET", "/api/review/progress?learnerId=sibling", "", 403, nil)
	f.user.SessionMode = sessionModeParent
	f.request("GET", "/api/review/today?learnerId=foreign-child", "", 403, nil)
	if own := f.today(); len(own.Items) != 1 {
		t.Fatalf("%+v", own)
	}
	var sibling reviewTodayResponse
	f.request("GET", "/api/review/today?learnerId=sibling", "", 200, &sibling)
	if len(sibling.Items) != 0 {
		t.Fatalf("%+v", sibling)
	}
	for _, learner := range []string{"child", "sibling"} {
		f.user.ActiveLearnerID = learner
		var progress reviewProgressResponse
		f.request("GET", "/api/review/progress?collectionId=unassigned", "", 200, &progress)
		if len(progress.Items) != 1 {
			t.Fatalf("%+v", progress)
		}
		wantDue := learner == "child"
		entry := progress.Items[0].Modes[1]
		if entry.Mode != "translate" || entry.IsDueToday != wantDue || entry.InTodayPlan != wantDue {
			t.Fatalf("%+v", entry)
		}
		tx, err := f.s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		_, _, candidates, err := practiceCandidates(tx, f.user.ID, practiceConfig{CollectionID: "all", Scope: "due", Counts: map[string]int{"translate": 1}}, learner)
		tx.Rollback()
		if err != nil || (len(candidates["translate"]) == 1) != wantDue {
			t.Fatalf("%+v %v", candidates, err)
		}
	}
	f.user.ID, f.user.ActiveLearnerID = "other", "foreign-child"
	f.request("GET", "/api/review/progress?learnerId=child", "", 403, nil)
	var foreign reviewProgressResponse
	f.request("GET", "/api/review/progress", "", 200, &foreign)
	if len(foreign.Items) != 0 {
		t.Fatalf("%+v", foreign)
	}
}

func TestReviewPlanUsesFamilyDayAndExcludesSameDayAttempts(t *testing.T) {
	f := newReviewFixture(t)
	f.exec("INSERT INTO users(id,username,display_name,password_hash,role,created_at,timezone) VALUES('family','family','家长',X'00','user','','America/New_York')")
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// 夏令时开始当天只有 23 小时，次日零点仍是下一个学习日。
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	f.now = start.AddDate(0, 0, 1).Add(-time.Minute)
	f.card("prior")
	f.card("new")
	f.attempt("prior", "prior", "translate", "correct", "child", start.Add(-2*time.Hour))
	f.attempt("today", "prior", "translate", "correct", "child", start.Add(20*time.Hour))
	f.attempt("new", "new", "translate", "incorrect", "child", start)
	f.attempt("tomorrow", "new", "translate", "correct", "child", start.AddDate(0, 0, 1))
	result := f.today()
	if result.PlanDate != "2026-03-08" || result.Timezone != loc.String() || len(result.Items) != 1 ||
		result.Items[0].CardID != "prior" || !result.Items[0].StageAdvanced || result.Summary.Completed != 1 ||
		len(result.ShortTermRetries) != 1 || result.ShortTermRetries[0].Card.ID != "new" {
		t.Fatalf("%+v", result)
	}
	f.exec("UPDATE users SET timezone='Invalid/Timezone' WHERE id='family'")
	if fallback := f.today(); fallback.Timezone != defaultReviewTimezone {
		t.Fatalf("%+v", fallback)
	}
}
