package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type testPracticePreview struct {
	PreviewHash string         `json:"previewHash"`
	Questions   []practicePick `json:"questions"`
}

type testPracticeAnswerResult struct {
	Feedback practiceFeedback
	Run      practiceRunView
}

func TestPracticePaperScopesUseProgressForRequestedMode(t *testing.T) {
	s, learner, _ := accountServer(t)
	user := registerAccount(t, learner, "learner")
	card := seedCards[0]
	if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	config := practiceConfig{Title: "错题练习", CollectionID: "all", Scope: "due", Selection: "random",
		Counts: map[string]int{"translate": 1}}
	preview := func(status int) {
		t.Helper()
		if got, body, _ := learner.request("POST", "/api/practice-papers/preview", config); got != status {
			t.Fatalf("scope %s for %v: %d %s", config.Scope, config.Counts, got, body)
		}
	}
	record := func(mode, result string) {
		t.Helper()
		id := randomID()
		attempt := Attempt{ID: id, CardID: card.ID, Mode: mode, Result: result, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		if err := s.scope(user.ID).put("attempts", id, attempt); err != nil {
			t.Fatal(err)
		}
	}
	preview(200)
	record("translate", "correct")
	preview(422)
	config.Counts = map[string]int{"dictation": 1}
	preview(200)
	config.Scope = "mistakes"
	preview(422)
	record("dictation", "assisted")
	preview(200)
	config.Counts = map[string]int{"translate": 1}
	preview(422)
}

func expectPractice[T any](t *testing.T, client accountClient, method, path string, input any, status int) T {
	t.Helper()
	got, body, _ := client.request(method, path, input)
	if got != status {
		t.Fatalf("%s %s: %d %s", method, path, got, body)
	}
	var data T
	if err := json.Unmarshal(body, &data); err != nil {
		t.Fatal(err)
	}
	return data
}

func expectPracticeAnswerConflict(t *testing.T, client accountClient, path string, input practiceAnswerInput) {
	t.Helper()
	status, body, _ := client.request("POST", path, input)
	if status != http.StatusConflict || !strings.Contains(string(body), "这道题已提交") || !strings.Contains(string(body), "请返回任务列表后继续") {
		t.Fatalf("expected an answer conflict for %+v, got %d %s", input, status, body)
	}
}

func TestPracticePaperSnapshotResumeAndRetry(t *testing.T) {
	s, author, stranger := accountServer(t)
	user := registerAccount(t, author, "author")
	registerAccount(t, stranger, "stranger")
	fixtures := []Card{seedCards[0], seedCards[1], seedCards[5]}
	for _, card := range fixtures {
		if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
			t.Fatal(err)
		}
	}
	config := practiceConfig{Title: "周末练习", CollectionID: "all", Scope: "all", Selection: "manual",
		CardIDs: []string{fixtures[0].ID, fixtures[1].ID, fixtures[2].ID},
		Counts:  map[string]int{"translate": 1, "order": 1, "typing": 1}}
	short := config
	short.Counts = map[string]int{"order": 2}
	if status, body, _ := author.request("POST", "/api/practice-papers/preview", short); status != 422 || !strings.Contains(string(body), "句子排序少 1 题") {
		t.Fatalf("shortage not reported: %d %s", status, body)
	}
	if status, _, _ := stranger.request("POST", "/api/practice-papers/preview", config); status != 400 {
		t.Fatalf("foreign cards accepted: %d", status)
	}
	preview := expectPractice[testPracticePreview](t, author, "POST", "/api/practice-papers/preview", config, 200)
	if len(preview.Questions) != 3 || len(preview.PreviewHash) != 64 {
		t.Fatal(preview)
	}
	seen := map[string]bool{}
	var translation Card
	for _, question := range preview.Questions {
		if seen[question.CardID] {
			t.Fatal("duplicate card")
		}
		seen[question.CardID] = true
		if question.Mode == "order" && question.CardID != fixtures[2].ID {
			t.Fatal("sentence slot stolen by flexible mode")
		}
		if question.Mode == "translate" {
			if err := s.scope(user.ID).get("cards", question.CardID, &translation); err != nil {
				t.Fatal(err)
			}
		}
	}
	input := practiceCreateInput{Config: config, Questions: preview.Questions, PreviewHash: preview.PreviewHash, RequestID: randomID()}
	tampered := input
	tampered.PreviewHash = strings.Repeat("0", 64)
	if status, _, _ := author.request("POST", "/api/practice-papers", tampered); status != 409 {
		t.Fatal("stale preview accepted")
	}
	run := expectPractice[practiceRunView](t, author, "POST", "/api/practice-papers", input, 201)
	path := "/api/practice-runs/" + run.ID
	repeat := expectPractice[practiceRunView](t, author, "POST", "/api/practice-papers", input, 201)
	if run.ID != repeat.ID || run.Total != 3 {
		t.Fatal("paper creation not idempotent")
	}
	if status, _, _ := stranger.request("GET", path, nil); status != 404 {
		t.Fatal("foreign run readable")
	}
	changed := translation
	changed.Word, changed.Meaning = "changed", "更新释义"
	if err := s.scope(user.ID).put("cards", changed.ID, changed); err != nil {
		t.Fatal(err)
	}
	answersPath := path + "/answers"
	for position := range 3 {
		snapshot := expectPractice[practiceRunView](t, author, "GET", path, nil, 200)
		if snapshot.Answered != position || snapshot.Question.Mode != run.Question.Mode {
			t.Fatal("run did not resume at its saved position")
		}
		answer, result := fixtures[2].Word, "correct"
		switch run.Question.Mode {
		case "translate":
			if run.Question.Heading != translation.Meaning {
				t.Fatal("paper changed after creation")
			}
			answer, result = "wrong", "incorrect"
		case "typing":
			answer, result = run.Question.Heading, "completed"
		}
		input := practiceAnswerInput{Position: &position, Answer: answer}
		if status, _, _ := stranger.request("POST", answersPath, input); status != 404 {
			t.Fatal("foreign answer accepted")
		}
		if result == "completed" {
			bad := input
			bad.Answer = "wrong typing answer"
			if status, _, _ := author.request("POST", answersPath, bad); status != 400 {
				t.Fatal("incorrect follow-along accepted")
			}
		}
		reply := expectPractice[testPracticeAnswerResult](t, author, "POST", answersPath, input, 200)
		if reply.Feedback.Result != result || reply.Run.Answered != position+1 {
			t.Fatalf("incorrect answer reply: %+v", reply)
		}
		changedAnswer, changedHint, changedReveal := input, input, input
		changedAnswer.Answer += " changed"
		changedHint.Hint = true
		changedReveal.Revealed = true
		for _, conflict := range []practiceAnswerInput{changedAnswer, changedHint, changedReveal} {
			expectPracticeAnswerConflict(t, author, answersPath, conflict)
		}
		input.DurationMS, input.Replays = 250, 2
		again := expectPractice[testPracticeAnswerResult](t, author, "POST", answersPath, input, 200)
		if !reflect.DeepEqual(reply, again) {
			t.Fatalf("resubmission changed feedback or run: got %+v, want %+v", again, reply)
		}
		if result == "incorrect" && reply.Feedback.Reference != translation.Word {
			t.Fatal("snapshot reference was not used")
		}
		run = reply.Run
	}
	var attempts int
	if err := s.QueryRow("SELECT count(*) FROM user_records WHERE owner=? AND kind='attempts'", user.ID).Scan(&attempts); err != nil || attempts != 2 {
		t.Fatalf("practice progress duplicated or typing counted: %d %v", attempts, err)
	}
	var responses int
	if err := s.QueryRow("SELECT count(*) FROM practice_responses WHERE run_id=?", run.ID).Scan(&responses); err != nil || responses != 3 {
		t.Fatalf("practice responses duplicated: %d %v", responses, err)
	}
	if run.Question != nil || run.Retry != 1 || len(run.Scores) != 3 || len(run.Review) != 3 {
		t.Fatalf("incorrect report: %+v", run)
	}
	retryID := randomID()
	retry := expectPractice[practiceRunView](t, author, "POST", path+"/retry", map[string]string{"requestId": retryID}, 201)
	if retry.ID != retryID || retry.RetryOf != run.ID || retry.Total != 1 || retry.Question.Heading != translation.Meaning {
		t.Fatalf("wrong retry: %+v", retry)
	}
	list := expectPractice[struct{ Items []practiceRunSummary }](t, author, "GET", "/api/practice-runs", nil, 200)
	if len(list.Items) != 2 {
		t.Fatal("saved rounds missing", list)
	}
}

func TestPracticeAnswerResubmissionWithLegacyResponse(t *testing.T) {
	s, learner, _ := accountServer(t)
	user := registerAccount(t, learner, "learner")
	card := seedCards[0]
	if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, mode, result string
		input              practiceAnswerInput
		hintConflict       bool
	}{
		{"assisted", "translate", "assisted", practiceAnswerInput{Answer: card.Word, Hint: true}, true},
		{"incorrect", "translate", "incorrect", practiceAnswerInput{Answer: "wrong"}, false},
		{"revealed", "translate", "revealed", practiceAnswerInput{Revealed: true}, false},
		{"typing", "typing", "completed", practiceAnswerInput{Answer: card.Word}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := practiceConfig{Title: "历史答题", CollectionID: "all", Scope: "all", Selection: "random",
				Counts: map[string]int{tt.mode: 1}}
			preview := expectPractice[testPracticePreview](t, learner, "POST", "/api/practice-papers/preview", config, 200)
			create := practiceCreateInput{Config: config, Questions: preview.Questions, PreviewHash: preview.PreviewHash, RequestID: randomID()}
			run := expectPractice[practiceRunView](t, learner, "POST", "/api/practice-papers", create, 201)
			path := "/api/practice-runs/" + run.ID + "/answers"
			position := 0
			input := tt.input
			input.Position = &position
			saved := expectPractice[testPracticeAnswerResult](t, learner, "POST", path, input, 200)
			if saved.Feedback.Result != tt.result {
				t.Fatalf("unexpected initial result: %+v", saved)
			}
			if _, err := s.Exec("UPDATE practice_responses SET body=json_remove(body,'$.grading') WHERE run_id=?", run.ID); err != nil {
				t.Fatal(err)
			}
			changedAnswer, changedHint, changedReveal := input, input, input
			changedAnswer.Answer += " changed"
			changedHint.Hint = !input.Hint
			changedReveal.Revealed = !input.Revealed
			expectPracticeAnswerConflict(t, learner, path, changedAnswer)
			expectPracticeAnswerConflict(t, learner, path, changedReveal)
			if tt.hintConflict {
				expectPracticeAnswerConflict(t, learner, path, changedHint)
			} else {
				input = changedHint
			}
			input.DurationMS = 500
			if again := expectPractice[testPracticeAnswerResult](t, learner, "POST", path, input, 200); !reflect.DeepEqual(saved, again) {
				t.Fatalf("legacy resubmission changed feedback or run: got %+v, want %+v", again, saved)
			}
		})
	}
	var attempts int
	if err := s.QueryRow("SELECT count(*) FROM user_records WHERE owner=? AND kind='attempts'", user.ID).Scan(&attempts); err != nil || attempts != 3 {
		t.Fatalf("legacy practice progress duplicated or typing counted: %d %v", attempts, err)
	}
}

// 组卷创建与错题重练的 requestId 幂等口径（R03 遗留补测）：
// 同键同载荷回放只建一个、同键异载荷 409、跨 learner 同键不泄漏且冲突。
func TestPracticeRequestIDReplayConflictAndCrossLearner(t *testing.T) {
	s, author, stranger := accountServer(t)
	user := registerAccount(t, author, "author")
	strangerUser := registerAccount(t, stranger, "stranger")
	card := seedCards[0]
	if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	if err := s.scope(strangerUser.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	configFor := func(title string) practiceConfig {
		return practiceConfig{Title: title, CollectionID: "all", Scope: "all", Selection: "manual",
			CardIDs: []string{card.ID}, Counts: map[string]int{"translate": 1}}
	}
	// makeCompletedRun 用给定请求 ID 建一张单题卷并以错答完成，返回 run ID 与创建载荷。
	makeCompletedRun := func(client accountClient, title, requestID string) (string, practiceCreateInput) {
		t.Helper()
		config := configFor(title)
		preview := expectPractice[testPracticePreview](t, client, "POST", "/api/practice-papers/preview", config, 200)
		input := practiceCreateInput{Config: config, Questions: preview.Questions, PreviewHash: preview.PreviewHash, RequestID: requestID}
		run := expectPractice[practiceRunView](t, client, "POST", "/api/practice-papers", input, 201)
		position := 0
		expectPractice[testPracticeAnswerResult](t, client, "POST", "/api/practice-runs/"+run.ID+"/answers",
			practiceAnswerInput{Position: &position, Answer: "__wrong__"}, 200)
		return run.ID, input
	}
	const createReqID = "paper-replay-req-0001"
	const retryReqID = "retry-replay-req-0001"
	runID, createInput := makeCompletedRun(author, "甲卷绝密标题ZZZ", createReqID)

	// 同键同载荷回放命中原 run；同键异 previewHash 必须 409。
	if status, body, _ := author.request("POST", "/api/practice-papers", createInput); status != 201 || !strings.Contains(string(body), createReqID) {
		t.Fatalf("create replay should return existing run: %d %s", status, body)
	}
	conflictInput := createInput
	conflictInput.PreviewHash = strings.Repeat("0", 64)
	if status, body, _ := author.request("POST", "/api/practice-papers", conflictInput); status != 409 {
		t.Fatalf("same requestId different previewHash: expected 409, got %d %s", status, body)
	}

	// 错题重练：同键重试回放同一个重练 run，不重复建卷。
	retry := expectPractice[practiceRunView](t, author, "POST", "/api/practice-runs/"+runID+"/retry", map[string]string{"requestId": retryReqID}, 201)
	if retry.ID != retryReqID || retry.RetryOf != runID {
		t.Fatalf("unexpected retry run: %+v", retry)
	}
	retryAgain := expectPractice[practiceRunView](t, author, "POST", "/api/practice-runs/"+runID+"/retry", map[string]string{"requestId": retryReqID}, 201)
	if retryAgain.ID != retry.ID {
		t.Fatalf("retry replay should return same run: %+v vs %+v", retryAgain, retry)
	}
	list := expectPractice[struct{ Items []practiceRunSummary }](t, author, "GET", "/api/practice-runs", nil, 200)
	if len(list.Items) != 2 {
		t.Fatalf("retry replay duplicated runs: %+v", list.Items)
	}

	// 同一 retry requestId 用于另一套练习的重试必须 409。
	secondRunID, _ := makeCompletedRun(author, "第二套练习", "paper-replay-req-0002")
	if status, body, _ := author.request("POST", "/api/practice-runs/"+secondRunID+"/retry", map[string]string{"requestId": retryReqID}); status != 409 {
		t.Fatalf("retry requestId reused for another run: expected 409, got %d %s", status, body)
	}

	// 跨 learner：乙用甲已用过的创建 requestId 建自己合法的卷不得成功、不得泄漏甲卷细节。
	strangerConfig := configFor("乙卷标题YYY")
	strangerPreview := expectPractice[testPracticePreview](t, stranger, "POST", "/api/practice-papers/preview", strangerConfig, 200)
	strangerInput := practiceCreateInput{Config: strangerConfig, Questions: strangerPreview.Questions, PreviewHash: strangerPreview.PreviewHash, RequestID: createReqID}
	if status, body, _ := stranger.request("POST", "/api/practice-papers", strangerInput); status != 409 || strings.Contains(string(body), "甲卷绝密标题ZZZ") {
		t.Fatalf("cross-learner create same requestId: expected generic 409 without leak, got %d %s", status, body)
	}
	// 跨 learner：乙用甲的 retry requestId 重练自己的卷同样冲突。
	strangerRunID, _ := makeCompletedRun(stranger, "乙的练习", "paper-replay-req-0003")
	if status, body, _ := stranger.request("POST", "/api/practice-runs/"+strangerRunID+"/retry", map[string]string{"requestId": retryReqID}); status != 409 || strings.Contains(string(body), "甲卷绝密标题ZZZ") {
		t.Fatalf("cross-learner retry same requestId: expected generic 409 without leak, got %d %s", status, body)
	}

	// 并发双提交同一创建意图：只建一张卷、两个响应都拿到同一 run。
	const concReqID = "paper-conc-req-00001"
	concConfig := configFor("并发组卷")
	concPreview := expectPractice[testPracticePreview](t, author, "POST", "/api/practice-papers/preview", concConfig, 200)
	concInput := practiceCreateInput{Config: concConfig, Questions: concPreview.Questions, PreviewHash: concPreview.PreviewHash, RequestID: concReqID}
	raw, err := json.Marshal(concInput)
	if err != nil {
		t.Fatal(err)
	}
	type concResult struct {
		status int
		id     string
		err    error
	}
	results := make(chan concResult, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req, err := http.NewRequest("POST", author.base+"/api/practice-papers", bytes.NewReader(raw))
			if err != nil {
				results <- concResult{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := author.client.Do(req)
			if err != nil {
				results <- concResult{err: err}
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			var view practiceRunView
			_ = json.Unmarshal(body, &view)
			results <- concResult{status: resp.StatusCode, id: view.ID}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for r := range results {
		if r.err != nil {
			t.Fatalf("concurrent create error: %v", r.err)
		}
		if r.status != 201 || r.id != concReqID {
			t.Fatalf("concurrent create: expected 201 with ID %q, got %d %q", concReqID, r.status, r.id)
		}
	}
	var papers, runs int
	if err := s.QueryRow("SELECT count(*) FROM practice_papers WHERE id=?", concReqID).Scan(&papers); err != nil || papers != 1 {
		t.Fatalf("concurrent create duplicated papers: %d (%v)", papers, err)
	}
	if err := s.QueryRow("SELECT count(*) FROM practice_runs WHERE id=?", concReqID).Scan(&runs); err != nil || runs != 1 {
		t.Fatalf("concurrent create duplicated runs: %d (%v)", runs, err)
	}
}
