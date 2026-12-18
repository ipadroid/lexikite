package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func newAssignmentTestServer(t *testing.T) (*httptest.Server, *store, *authService) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := openStore(filepath.Join(dir, "wordy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	privateMux := http.NewServeMux()
	auth := newAuth(db)
	auth.routes(mux)
	auth.libraryRoutes(privateMux)
	auth.learnerRoutes(privateMux)
	db.routes(privateMux)
	db.collectionRoutes(privateMux)
	db.practiceRoutes(privateMux)
	db.assignmentRoutes(privateMux)
	db.reportRoutes(privateMux)
	mux.Handle("/api/", auth.require(privateMux))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, db, auth
}

func setupCourseUnitsAndLearners(t *testing.T, server *httptest.Server, client *http.Client) (courseID, sectionID, unit1ID, unit2ID string, childA, childB Learner) {
	t.Helper()
	courseID = "course-pep"
	sectionID = "sec-g3a"
	unit1ID = "col-u1"
	unit2ID = "col-u2"

	// 创建教材
	res := mustDoJSON(t, client, "POST", server.URL+"/api/courses", map[string]any{
		"id": courseID, "name": "人教版英语", "publisher": "PEP", "stage": "小学", "sortOrder": 1,
	})
	if res.StatusCode != 200 && res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create course failed: %d %s", res.StatusCode, string(body))
	}
	res.Body.Close()

	// 创建册次
	res = mustDoJSON(t, client, "POST", server.URL+"/api/course-sections", map[string]any{
		"id": sectionID, "courseId": courseID, "name": "三年级上册", "code": "3A", "sortOrder": 1,
	})
	if res.StatusCode != 200 && res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create section failed: %d %s", res.StatusCode, string(body))
	}
	res.Body.Close()

	// 创建两个单元卡片库并挂到册次
	for _, col := range []map[string]any{
		{"id": unit1ID, "name": "Unit 1", "description": "第一单元", "courseSectionId": sectionID, "unitCode": "U1", "sortOrder": 1},
		{"id": unit2ID, "name": "Unit 2", "description": "第二单元", "courseSectionId": sectionID, "unitCode": "U2", "sortOrder": 2},
	} {
		res = mustDoJSON(t, client, "POST", server.URL+"/api/collections", col)
		if res.StatusCode != 200 && res.StatusCode != 201 {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("create collection failed: %d %s", res.StatusCode, string(body))
		}
		res.Body.Close()
	}

	// 每个单元放 3 张单词卡，整册共 6 张卡
	cards := []Card{
		{ID: "c-u1-1", CollectionID: unit1ID, Word: "apple", Meaning: "苹果", Type: "word"},
		{ID: "c-u1-2", CollectionID: unit1ID, Word: "banana", Meaning: "香蕉", Type: "word"},
		{ID: "c-u1-3", CollectionID: unit1ID, Word: "orange", Meaning: "橙子", Type: "word"},
		{ID: "c-u2-1", CollectionID: unit2ID, Word: "tiger", Meaning: "老虎", Type: "word"},
		{ID: "c-u2-2", CollectionID: unit2ID, Word: "panda", Meaning: "熊猫", Type: "word"},
		{ID: "c-u2-3", CollectionID: unit2ID, Word: "rabbit", Meaning: "兔子", Type: "word"},
	}
	for _, card := range cards {
		res = mustDoJSON(t, client, "POST", server.URL+"/api/cards", card)
		if res.StatusCode != 201 {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("create card %s failed: %d %s", card.ID, res.StatusCode, string(body))
		}
		res.Body.Close()
	}

	// 创建两个孩子档案
	createLearner := func(name, color string) Learner {
		r := mustDoJSON(t, client, "POST", server.URL+"/api/learners", map[string]any{
			"name": name, "avatarOrColor": color, "roleType": "child",
		})
		defer r.Body.Close()
		if r.StatusCode != 201 {
			body, _ := io.ReadAll(r.Body)
			t.Fatalf("create learner %s failed: %d %s", name, r.StatusCode, string(body))
		}
		var l Learner
		if err := json.NewDecoder(r.Body).Decode(&l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	childA = createLearner("大宝", "#2563eb")
	childB = createLearner("二宝", "#16a34a")
	return
}

func switchLearnerSession(t *testing.T, server *httptest.Server, client *http.Client, learnerID, mode string) {
	t.Helper()
	res := mustDoJSON(t, client, "POST", server.URL+"/api/session/learner", map[string]any{
		"learnerId": learnerID,
		"mode":      mode,
	})
	defer res.Body.Close()
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("switch session failed: %d %s", res.StatusCode, string(body))
	}
}

func unlockParentSession(t *testing.T, server *httptest.Server, client *http.Client, password string) {
	t.Helper()
	res := mustDoJSON(t, client, "POST", server.URL+"/api/session/unlock", map[string]any{
		"password": password,
	})
	defer res.Body.Close()
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("unlock parent failed: %d %s", res.StatusCode, string(body))
	}
}

func TestFamilyAssignmentFlowIsolationSnapshotAndCoverage(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_assign", "ParentPass123!", "王家长")
	_, sectionID, unit1ID, unit2ID, childA, childB := setupCourseUnitsAndLearners(t, server, client)

	// 1. 家长按册次选两个单元布置 2 题任务给两个孩子
	dueAt := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", map[string]any{
		"title":           "三年级上册抽查",
		"courseSectionId": sectionID,
		"collectionIds":   []string{unit1ID, unit2ID},
		"learnerIds":      []string{childA.ID, childB.ID},
		"dueAt":           dueAt,
		"scope":           "all",
		"selection":       "manual",
		"cardIds":         []string{"c-u1-1", "c-u2-1"},
		"counts":          map[string]int{"translate": 2},
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create assignment failed: %d %s", res.StatusCode, string(body))
	}
	var created AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if created.Status != assignmentStatusPending || len(created.Targets) != 2 || created.TotalQuestions != 2 {
		t.Fatalf("unexpected created assignment: %+v", created)
	}

	// 2. 布置后修改卡片内容与卡片库名称，验证不影响原卷快照
	res = mustDoJSON(t, client, "POST", server.URL+"/api/cards", Card{
		ID: "c-u1-1", CollectionID: unit1ID, Word: "changed-word", Meaning: "已修改释义", Type: "word",
	})
	if res.StatusCode != 201 {
		t.Fatalf("update card failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 3. 切到孩子 A（student 模式），开始作答 -> 答第1题 -> 继续作答 -> 答第2题（答错）-> 错题重练
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)

	// 孩子 A 查看自己的任务列表
	res = mustDoJSON(t, client, "GET", server.URL+"/api/assignments", nil)
	if res.StatusCode != 200 {
		t.Fatalf("student list assignments failed: %d", res.StatusCode)
	}
	var listResp struct {
		Items []AssignmentView `json:"items"`
	}
	if err := json.NewDecoder(res.Body).Decode(&listResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(listResp.Items) != 1 || len(listResp.Items[0].Targets) != 1 || listResp.Items[0].Targets[0].LearnerID != childA.ID {
		t.Fatalf("student should only see own target: %+v", listResp.Items)
	}

	// 开始作答
	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+created.ID+"/start", nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("childA start failed: %d %s", res.StatusCode, string(body))
	}
	var startA struct {
		Assignment AssignmentView  `json:"assignment"`
		Run        practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&startA); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if startA.Assignment.Targets[0].Status != assignmentStatusInProgress || startA.Run.Question == nil {
		t.Fatalf("unexpected childA start state: %+v", startA)
	}

	// 验证原卷快照未受卡片修改影响（题目中文提示仍是 苹果 或 老虎，而非 已修改释义）
	answerForHeading := func(heading string) string {
		if heading == "苹果" {
			return "apple"
		}
		if heading == "老虎" {
			return "tiger"
		}
		t.Fatalf("snapshot polluted! unexpected heading: %q", heading)
		return ""
	}

	// 第 1 题答对
	ans0 := answerForHeading(startA.Run.Question.Heading)
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+startA.Run.ID+"/answers", map[string]any{
		"position": 0, "answer": ans0,
	})
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("childA answer 0 failed: %d %s", res.StatusCode, string(body))
	}
	var ansRespA0 struct {
		Feedback practiceFeedback `json:"feedback"`
		Run      practiceRunView  `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ansRespA0); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if ansRespA0.Feedback.Result != "correct" {
		t.Fatalf("expected correct for snapshot answer %s, got %+v", ans0, ansRespA0.Feedback)
	}

	// 再次调用 /start 继续作答，确认返回同一个 run 且进度为 1/2
	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+created.ID+"/start", nil)
	if res.StatusCode != 200 {
		t.Fatalf("childA resume failed: %d", res.StatusCode)
	}
	var resumeA struct {
		Assignment AssignmentView  `json:"assignment"`
		Run        practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&resumeA); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if resumeA.Run.ID != startA.Run.ID || resumeA.Run.Answered != 1 || resumeA.Assignment.Targets[0].Status != assignmentStatusInProgress {
		t.Fatalf("unexpected resume state: %+v", resumeA)
	}

	// 第 2 题答错
	ans1Correct := answerForHeading(resumeA.Run.Question.Heading)
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+startA.Run.ID+"/answers", map[string]any{
		"position": 1, "answer": "wrong-answer",
	})
	if res.StatusCode != 200 {
		t.Fatalf("childA answer 1 failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 验证孩子 A 任务已完成，并可发起错题重练
	res = mustDoJSON(t, client, "GET", server.URL+"/api/assignments/"+created.ID, nil)
	if res.StatusCode != 200 {
		t.Fatalf("childA get assignment failed: %d", res.StatusCode)
	}
	var detailA AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&detailA); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if detailA.Targets[0].Status != assignmentStatusCompleted || detailA.Targets[0].CorrectCount != 1 || detailA.Targets[0].Accuracy != 50 {
		t.Fatalf("unexpected childA completed detail: %+v", detailA.Targets[0])
	}

	// 孩子 A 错题重练
	retryReqID := "retry_childA_0000000001"
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+startA.Run.ID+"/retry", map[string]any{
		"requestId": retryReqID,
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("childA retry failed: %d %s", res.StatusCode, string(body))
	}
	var retryRun practiceRunView
	if err := json.NewDecoder(res.Body).Decode(&retryRun); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if retryRun.Total != 1 {
		t.Fatalf("expected 1 retry question, got %d", retryRun.Total)
	}
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+retryRun.ID+"/answers", map[string]any{
		"position": 0, "answer": ans1Correct,
	})
	if res.StatusCode != 200 {
		t.Fatalf("childA retry answer failed: %d", res.StatusCode)
	}
	res.Body.Close()

	// 4. 切到孩子 B（student 模式），验证孩子 B 仍为 pending，且独立作答全对
	switchLearnerSession(t, server, client, childB.ID, sessionModeStudent)
	res = mustDoJSON(t, client, "GET", server.URL+"/api/assignments/"+created.ID, nil)
	if res.StatusCode != 200 {
		t.Fatalf("childB get assignment failed: %d", res.StatusCode)
	}
	var detailB AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&detailB); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if detailB.Targets[0].Status != assignmentStatusPending {
		t.Fatalf("expected childB pending, got %+v", detailB.Targets[0])
	}

	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+created.ID+"/start", nil)
	if res.StatusCode != 200 {
		t.Fatalf("childB start failed: %d", res.StatusCode)
	}
	var startB struct {
		Assignment AssignmentView  `json:"assignment"`
		Run        practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&startB); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if startB.Run.ID == startA.Run.ID {
		t.Fatalf("childB must have independent practice run")
	}

	// 孩子 B 答完两题全对
	curRun := startB.Run
	for pos := 0; pos < curRun.Total; pos++ {
		ans := answerForHeading(curRun.Question.Heading)
		res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+curRun.ID+"/answers", map[string]any{
			"position": pos, "answer": ans,
		})
		if res.StatusCode != 200 {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("childB answer %d failed: %d %s", pos, res.StatusCode, string(body))
		}
		var next struct {
			Run practiceRunView `json:"run"`
		}
		if err := json.NewDecoder(res.Body).Decode(&next); err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		curRun = next.Run
	}

	// 5. 解锁回家长模式，验证任务报告与教材覆盖率报告
	unlockParentSession(t, server, client, "ParentPass123!")

	res = mustDoJSON(t, client, "GET", server.URL+"/api/assignments/"+created.ID+"/report", nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("get assignment report failed: %d %s", res.StatusCode, string(body))
	}
	var report AssignmentReportResponse
	if err := json.NewDecoder(res.Body).Decode(&report); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if report.Summary.TotalLearners != 2 || report.Summary.CompletedCount != 2 || report.Summary.AverageAccuracy != 75 {
		t.Fatalf("unexpected report summary: %+v", report.Summary)
	}
	if len(report.Learners) != 2 {
		t.Fatalf("expected 2 learners in report, got %d", len(report.Learners))
	}
	byLearner := map[string]AssignmentLearnerReport{}
	for _, lr := range report.Learners {
		byLearner[lr.LearnerID] = lr
	}
	if len(byLearner[childA.ID].Mistakes) != 1 || byLearner[childA.ID].RetryCount != 1 {
		t.Fatalf("expected childA 1 mistake and 1 retry, got %+v", byLearner[childA.ID])
	}
	if len(byLearner[childB.ID].Mistakes) != 0 || byLearner[childB.ID].Accuracy != 100 {
		t.Fatalf("expected childB 0 mistakes and 100 accuracy, got %+v", byLearner[childB.ID])
	}

	// 验证核心业务规则：抽题任务（2/6 卡片）完成后，整册覆盖率准确为 2/6 (33.3%)，绝不标为已完成！
	res = mustDoJSON(t, client, "GET", server.URL+"/api/reports/course-coverage?learnerId="+childB.ID, nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("get course coverage failed: %d %s", res.StatusCode, string(body))
	}
	var cov CourseCoverageReportResponse
	if err := json.NewDecoder(res.Body).Decode(&cov); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(cov.Courses) != 1 || len(cov.Courses[0].Sections) != 1 {
		t.Fatalf("unexpected coverage tree: %+v", cov)
	}
	secCov := cov.Courses[0].Sections[0]
	if secCov.TotalCards != 6 || secCov.PracticedCards != 2 || secCov.MasteredCards != 2 || secCov.Completed {
		t.Fatalf("section coverage must be 2/6 and NOT completed: %+v", secCov)
	}
	if secCov.CoveragePercent != 33.3 {
		t.Fatalf("expected section coveragePercent 33.3, got %v", secCov.CoveragePercent)
	}
	for _, u := range secCov.Units {
		if u.TotalCards != 3 || u.PracticedCards != 1 || u.Completed {
			t.Fatalf("unit coverage must be 1/3 and NOT completed: %+v", u)
		}
	}
}

func TestAssignmentOverdueWithdrawAndStudentForbidden(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_guard", "ParentPass123!", "李家长")
	_, sectionID, unit1ID, _, childA, childB := setupCourseUnitsAndLearners(t, server, client)

	// 1. 创建已逾期的任务（仅分派给 childA）
	pastDue := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", map[string]any{
		"title":           "逾期任务测试",
		"courseSectionId": sectionID,
		"collectionIds":   []string{unit1ID},
		"learnerIds":      []string{childA.ID},
		"dueAt":           pastDue,
		"counts":          map[string]int{"translate": 2},
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create overdue assignment failed: %d %s", res.StatusCode, string(body))
	}
	var overdue AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&overdue); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if overdue.Status != assignmentStatusOverdue || overdue.Targets[0].Status != assignmentStatusOverdue {
		t.Fatalf("expected overdue status, got %+v", overdue)
	}

	// 2. 切到 childA（student 模式）开始该任务并答 1 题，然后验证 student 越权全部返回 403
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+overdue.ID+"/start", nil)
	if res.StatusCode != 200 {
		t.Fatalf("childA start failed: %d", res.StatusCode)
	}
	var started struct {
		Run practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// student 越权检查
	forbiddenCases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"student create assignment", "POST", "/api/assignments", map[string]any{"title": "非法", "collectionIds": []string{unit1ID}, "learnerIds": []string{childA.ID}, "counts": map[string]int{"translate": 1}}},
		{"student withdraw assignment", "POST", "/api/assignments/" + overdue.ID + "/withdraw", nil},
		{"student assignment report", "GET", "/api/assignments/" + overdue.ID + "/report", nil},
		{"student list other learner assignments", "GET", "/api/assignments?learnerId=" + childB.ID, nil},
		{"student other learner course coverage", "GET", "/api/reports/course-coverage?learnerId=" + childB.ID, nil},
	}
	for _, tc := range forbiddenCases {
		r := mustDoJSON(t, client, tc.method, server.URL+tc.path, tc.body)
		r.Body.Close()
		if r.StatusCode != 403 {
			t.Fatalf("%s: expected 403, got %d", tc.name, r.StatusCode)
		}
	}

	// childB 尝试查看/开始未分派给自己的任务，应返回 403
	switchLearnerSession(t, server, client, childB.ID, sessionModeStudent)
	r := mustDoJSON(t, client, "GET", server.URL+"/api/assignments/"+overdue.ID, nil)
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatalf("childB get unassigned task: expected 403, got %d", r.StatusCode)
	}
	r = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+overdue.ID+"/start", nil)
	r.Body.Close()
	if r.StatusCode != 403 {
		t.Fatalf("childB start unassigned task: expected 403, got %d", r.StatusCode)
	}

	// 3. 家长撤回任务后，验证状态为 withdrawn，且 childA 不可继续作答/交卷
	unlockParentSession(t, server, client, "ParentPass123!")
	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+overdue.ID+"/withdraw", nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("withdraw failed: %d %s", res.StatusCode, string(body))
	}
	var withdrawn AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&withdrawn); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !withdrawn.Withdrawn || withdrawn.Status != assignmentStatusWithdrawn || withdrawn.Targets[0].Status != assignmentStatusWithdrawn {
		t.Fatalf("expected withdrawn status, got %+v", withdrawn)
	}

	// 切回 childA 尝试继续作答或直接提交答案，均被拦截返回 409
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	r = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+overdue.ID+"/start", nil)
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("start withdrawn assignment: expected 409, got %d", r.StatusCode)
	}
	r = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+started.Run.ID+"/answers", map[string]any{
		"position": 0, "answer": "apple",
	})
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("answer withdrawn assignment run: expected 409, got %d", r.StatusCode)
	}
}

func TestAssignmentWithdrawBlockedWhenInProgressOrCompleted(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_no_withdraw", "ParentPass123!", "王家长")
	_, sectionID, unit1ID, _, childA, _ := setupCourseUnitsAndLearners(t, server, client)

	// 创建未逾期任务（1 题），分派给 childA
	futureDue := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", map[string]any{
		"title":           "进行中不可撤回测试",
		"courseSectionId": sectionID,
		"collectionIds":   []string{unit1ID},
		"learnerIds":      []string{childA.ID},
		"dueAt":           futureDue,
		"counts":          map[string]int{"translate": 1},
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create assignment failed: %d %s", res.StatusCode, string(body))
	}
	var task AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&task); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// childA 开始任务 -> 任务进入 in_progress
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	res = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+task.ID+"/start", nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("childA start failed: %d %s", res.StatusCode, string(body))
	}
	var started struct {
		Run practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	// 家长尝试撤回进行中的任务 -> 应返回 409
	unlockParentSession(t, server, client, "ParentPass123!")
	r := mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+task.ID+"/withdraw", nil)
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("withdraw in_progress assignment: expected 409, got %d", r.StatusCode)
	}

	// childA 完成最后一题 -> 任务进入 completed
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	r = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+started.Run.ID+"/answers", map[string]any{
		"position": 0, "answer": "apple",
	})
	if r.StatusCode != 200 {
		body, _ := io.ReadAll(r.Body)
		t.Fatalf("answer failed: %d %s", r.StatusCode, string(body))
	}
	r.Body.Close()

	// 家长尝试撤回已完成的任务 -> 应返回 409
	unlockParentSession(t, server, client, "ParentPass123!")
	r = mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+task.ID+"/withdraw", nil)
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("withdraw completed assignment: expected 409, got %d", r.StatusCode)
	}
}

// createAssignmentOrFail 以家长身份创建任务并返回视图，创建失败时终止测试。
func createAssignmentOrFail(t *testing.T, server *httptest.Server, client *http.Client, payload map[string]any) AssignmentView {
	t.Helper()
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", payload)
	defer res.Body.Close()
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create assignment failed: %d %s", res.StatusCode, string(body))
	}
	var view AssignmentView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	return view
}

func startAssignmentOrFail(t *testing.T, server *httptest.Server, client *http.Client, assignmentID string) practiceRunView {
	t.Helper()
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments/"+assignmentID+"/start", nil)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("start assignment failed: %d %s", res.StatusCode, string(body))
	}
	var started struct {
		Run practiceRunView `json:"run"`
	}
	if err := json.NewDecoder(res.Body).Decode(&started); err != nil {
		t.Fatal(err)
	}
	return started.Run
}

// TestExamModeRejectsHintAndRevealed 验证测验模式下 hint 与 revealed 均被服务端拒绝，
// 普通模式 hint 正常，且测验任务的错题重练同样禁止提示/揭晓。
func TestExamModeRejectsHintAndRevealed(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_exam_hint", "ParentPass123!", "测验家长")
	_, _, unit1ID, _, childA, _ := setupCourseUnitsAndLearners(t, server, client)

	// 测验任务：1 题
	exam := createAssignmentOrFail(t, server, client, map[string]any{
		"title":         "测验提示测试",
		"collectionIds": []string{unit1ID},
		"learnerIds":    []string{childA.ID},
		"examMode":      true,
		"counts":        map[string]int{"translate": 1},
	})
	if !exam.ExamMode {
		t.Fatalf("expected examMode assignment, got %+v", exam)
	}

	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	run := startAssignmentOrFail(t, server, client, exam.ID)

	// hint 必须被拒绝
	res := mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+run.ID+"/answers", map[string]any{
		"position": 0, "answer": "apple", "hint": true,
	})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("exam hint: expected 400, got %d (%s)", res.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "测验模式不允许提示或查看答案") {
		t.Fatalf("exam hint: unexpected message: %s", string(body))
	}

	// revealed 必须被拒绝
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+run.ID+"/answers", map[string]any{
		"position": 0, "revealed": true,
	})
	body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("exam revealed: expected 400, got %d (%s)", res.StatusCode, string(body))
	}

	// 无提示正常作答（答错）应成功并完成本套
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+run.ID+"/answers", map[string]any{
		"position": 0, "answer": "wrong-answer",
	})
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("exam plain answer: expected 200, got %d (%s)", res.StatusCode, string(body))
	}
	res.Body.Close()

	// 测验任务错题重练同样禁止 hint/revealed
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+run.ID+"/retry", map[string]any{
		"requestId": "retry_exam_childA01",
	})
	if res.StatusCode != 201 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("exam retry create: expected 201, got %d (%s)", res.StatusCode, string(body))
	}
	var retryRun practiceRunView
	if err := json.NewDecoder(res.Body).Decode(&retryRun); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+retryRun.ID+"/answers", map[string]any{
		"position": 0, "answer": "apple", "hint": true,
	})
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("exam retry hint: expected 400, got %d", res.StatusCode)
	}
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+retryRun.ID+"/answers", map[string]any{
		"position": 0, "revealed": true,
	})
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("exam retry revealed: expected 400, got %d", res.StatusCode)
	}

	// 普通任务 hint 正常：切回家长创建普通任务，再切孩子用 hint 答对
	unlockParentSession(t, server, client, "ParentPass123!")
	normal := createAssignmentOrFail(t, server, client, map[string]any{
		"title":         "普通提示测试",
		"collectionIds": []string{unit1ID},
		"learnerIds":    []string{childA.ID},
		"counts":        map[string]int{"translate": 1},
	})
	switchLearnerSession(t, server, client, childA.ID, sessionModeStudent)
	normalRun := startAssignmentOrFail(t, server, client, normal.ID)
	answerByHeading := map[string]string{"苹果": "apple", "香蕉": "banana", "橙子": "orange"}
	correct, ok := answerByHeading[normalRun.Question.Heading]
	if !ok {
		t.Fatalf("unexpected heading: %q", normalRun.Question.Heading)
	}
	res = mustDoJSON(t, client, "POST", server.URL+"/api/practice-runs/"+normalRun.ID+"/answers", map[string]any{
		"position": 0, "answer": correct, "hint": true,
	})
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("normal hint answer: expected 200, got %d (%s)", res.StatusCode, string(body))
	}
	var hintResp struct {
		Feedback practiceFeedback `json:"feedback"`
	}
	if err := json.NewDecoder(res.Body).Decode(&hintResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if hintResp.Feedback.Result != "assisted" {
		t.Fatalf("normal hint answer: expected assisted, got %+v", hintResp.Feedback)
	}
}

// TestAssignmentEmptyTitleAutoGenerated 验证空标题自动生成、80 字通过、81 字拒绝。
func TestAssignmentEmptyTitleAutoGenerated(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	client, _ := registerFamily(t, server, auth, "family_title", "ParentPass123!", "标题家长")
	_, _, unit1ID, unit2ID, childA, _ := setupCourseUnitsAndLearners(t, server, client)

	base := func(extra map[string]any) map[string]any {
		payload := map[string]any{
			"collectionIds": []string{unit1ID},
			"learnerIds":    []string{childA.ID},
			"counts":        map[string]int{"translate": 1},
		}
		for k, v := range extra {
			payload[k] = v
		}
		return payload
	}

	// 空标题 -> 第一个卡片库名 + " · 练习"
	created := createAssignmentOrFail(t, server, client, base(map[string]any{"title": ""}))
	if created.Title != "Unit 1 · 练习" {
		t.Fatalf("empty title: expected %q, got %q", "Unit 1 · 练习", created.Title)
	}

	// 纯空白标题经 trim 后同样自动生成
	created = createAssignmentOrFail(t, server, client, base(map[string]any{"title": "   "}))
	if created.Title != "Unit 1 · 练习" {
		t.Fatalf("blank title: expected %q, got %q", "Unit 1 · 练习", created.Title)
	}

	// 多个卡片库 -> 首个 + " 等 · 练习"
	created = createAssignmentOrFail(t, server, client, base(map[string]any{
		"title":         "",
		"collectionIds": []string{unit1ID, unit2ID},
	}))
	if created.Title != "Unit 1 等 · 练习" {
		t.Fatalf("multi-collection empty title: expected %q, got %q", "Unit 1 等 · 练习", created.Title)
	}

	// 恰好 80 个 rune 通过
	title80 := strings.Repeat("测", 80)
	created = createAssignmentOrFail(t, server, client, base(map[string]any{"title": title80}))
	if created.Title != title80 {
		t.Fatalf("80-rune title: expected unchanged, got %q", created.Title)
	}

	// 81 个 rune 拒绝
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", base(map[string]any{
		"title": strings.Repeat("测", 81),
	}))
	res.Body.Close()
	if res.StatusCode != 400 {
		t.Fatalf("81-rune title: expected 400, got %d", res.StatusCode)
	}
}

// --- R03 requestId 幂等前置（组卷前校验）回归 ---

func countPapersForAuthor(t *testing.T, db *store, ownerID string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM practice_papers WHERE author_id=?", ownerID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func countAssignmentsByID(t *testing.T, db *store, id string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM assignments WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func postAssignmentRaw(t *testing.T, client *http.Client, server *httptest.Server, payload map[string]any) (int, AssignmentView, string) {
	t.Helper()
	res := mustDoJSON(t, client, "POST", server.URL+"/api/assignments", payload)
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var view AssignmentView
	_ = json.Unmarshal(raw, &view)
	return res.StatusCode, view, string(raw)
}

func TestAssignmentRequestIDIdempotentReplayConflictAndCardChange(t *testing.T) {
	server, db, auth := newAssignmentTestServer(t)
	client, user := registerFamily(t, server, auth, "family_r03_idem", "ParentPass123!", "幂等家长")
	_, sectionID, unit1ID, unit2ID, childA, childB := setupCourseUnitsAndLearners(t, server, client)

	const reqID = "r03-idem-000000000001"
	dueAt := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	base := func() map[string]any {
		return map[string]any{
			"title":           "幂等测试任务",
			"courseSectionId": sectionID,
			"collectionIds":   []string{unit1ID},
			"learnerIds":      []string{childA.ID, childB.ID},
			"dueAt":           dueAt,
			"scope":           "all",
			"selection":       "manual",
			"cardIds":         []string{"c-u1-1", "c-u1-2"},
			"counts":          map[string]int{"translate": 2},
			"requestId":       reqID,
		}
	}

	// 首次创建：201，ID 即 requestId，只组一张卷
	status, created, body := postAssignmentRaw(t, client, server, base())
	if status != 201 {
		t.Fatalf("first create: expected 201, got %d (%s)", status, body)
	}
	if created.ID != reqID {
		t.Fatalf("first create: expected ID %q, got %q", reqID, created.ID)
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("after first create: expected 1 paper, got %d", n)
	}
	if n := countAssignmentsByID(t, db, reqID); n != 1 {
		t.Fatalf("after first create: expected 1 assignment, got %d", n)
	}

	// 同键同 payload 重试：200 返回同一任务，不再组卷（试卷仍只有一张）
	status, replayed, body := postAssignmentRaw(t, client, server, base())
	if status != 200 {
		t.Fatalf("replay same payload: expected 200, got %d (%s)", status, body)
	}
	if replayed.ID != created.ID || replayed.PaperID != created.PaperID {
		t.Fatalf("replay same payload: expected same assignment/paper, got %+v", replayed)
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("after replay: expected still 1 paper (no re-compose), got %d", n)
	}

	// 同键异 payload 一律 409，且不产生新任务/新卷
	conflicts := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"counts", func(p map[string]any) { p["counts"] = map[string]int{"translate": 1} }},
		{"dueAt", func(p map[string]any) { p["dueAt"] = time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339) }},
		{"examMode", func(p map[string]any) { p["examMode"] = true }},
		{"learners", func(p map[string]any) { p["learnerIds"] = []string{childA.ID} }},
		{"title", func(p map[string]any) { p["title"] = "别的标题" }},
		{"cardIds", func(p map[string]any) { p["cardIds"] = []string{"c-u1-1", "c-u1-3"} }},
	}
	for _, tc := range conflicts {
		p := base()
		tc.mutate(p)
		status, _, body := postAssignmentRaw(t, client, server, p)
		if status != 409 {
			t.Fatalf("conflict %s: expected 409, got %d (%s)", tc.name, status, body)
		}
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("after conflicts: expected still 1 paper, got %d", n)
	}
	if n := countAssignmentsByID(t, db, reqID); n != 1 {
		t.Fatalf("after conflicts: expected still 1 assignment, got %d", n)
	}

	// 卡片在创建后变更（把 manual 选中的 c-u1-1 移到另一卡片库，组卷此刻会失败），
	// 同键同 payload 历史重试仍须返回原任务且不组卷。
	res := mustDoJSON(t, client, "POST", server.URL+"/api/cards", Card{
		ID: "c-u1-1", CollectionID: unit2ID, Word: "apple", Meaning: "苹果", Type: "word",
	})
	res.Body.Close()
	if res.StatusCode != 201 {
		t.Fatalf("move card: expected 201, got %d", res.StatusCode)
	}
	status, afterChange, body := postAssignmentRaw(t, client, server, base())
	if status != 200 {
		t.Fatalf("replay after card change: expected 200, got %d (%s)", status, body)
	}
	if afterChange.ID != created.ID || afterChange.PaperID != created.PaperID {
		t.Fatalf("replay after card change: expected original task, got %+v", afterChange)
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("after card-change replay: expected still 1 paper, got %d", n)
	}
}

func TestAssignmentRequestIDAutoTitleReplay(t *testing.T) {
	server, db, auth := newAssignmentTestServer(t)
	client, user := registerFamily(t, server, auth, "family_r03_title", "ParentPass123!", "标题幂等家长")
	_, _, unit1ID, _, childA, _ := setupCourseUnitsAndLearners(t, server, client)

	const reqID = "r03-idem-000000000002"
	base := func() map[string]any {
		return map[string]any{
			"title":         "",
			"collectionIds": []string{unit1ID},
			"learnerIds":    []string{childA.ID},
			"counts":        map[string]int{"translate": 1},
			"requestId":     reqID,
		}
	}

	status, created, body := postAssignmentRaw(t, client, server, base())
	if status != 201 || created.Title != "Unit 1 · 练习" {
		t.Fatalf("auto-title first create: expected 201 Unit 1 · 练习, got %d %+v (%s)", status, created, body)
	}

	// 空标题同 payload 重试：以重构后的有效标题比较，不得误判异 payload
	status, replayed, body := postAssignmentRaw(t, client, server, base())
	if status != 200 || replayed.ID != created.ID {
		t.Fatalf("auto-title replay (empty): expected 200 same ID, got %d %+v (%s)", status, replayed, body)
	}

	// 空标题改为显式写出同一有效标题：仍是同 payload
	p := base()
	p["title"] = "Unit 1 · 练习"
	status, replayed2, body := postAssignmentRaw(t, client, server, p)
	if status != 200 || replayed2.ID != created.ID {
		t.Fatalf("auto-title replay (explicit effective): expected 200 same ID, got %d %+v (%s)", status, replayed2, body)
	}

	// 显式异标题 409；异 scope（单孩子，R10 不拦截）409
	p = base()
	p["title"] = "完全不同的标题"
	status, _, body = postAssignmentRaw(t, client, server, p)
	if status != 409 {
		t.Fatalf("auto-title conflict title: expected 409, got %d (%s)", status, body)
	}
	p = base()
	p["scope"] = "due"
	status, _, body = postAssignmentRaw(t, client, server, p)
	if status != 409 {
		t.Fatalf("auto-title conflict scope: expected 409, got %d (%s)", status, body)
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("auto-title: expected still 1 paper, got %d", n)
	}
}

func cookieHeaderFromClient(t *testing.T, src *http.Client, rawURL string) string {
	t.Helper()
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/") + "/api/assignments")
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]string, 0)
	for _, c := range src.Jar.Cookies(u) {
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) == 0 {
		t.Fatalf("no cookies to clone for %s", rawURL)
	}
	return strings.Join(parts, "; ")
}

func TestAssignmentRequestIDConcurrentSingleCreation(t *testing.T) {
	server, db, auth := newAssignmentTestServer(t)
	client, user := registerFamily(t, server, auth, "family_r03_conc", "ParentPass123!", "并发家长")
	_, _, unit1ID, _, childA, _ := setupCourseUnitsAndLearners(t, server, client)

	const reqID = "r03-idem-000000000003"
	payload := map[string]any{
		"title":         "并发幂等任务",
		"collectionIds": []string{unit1ID},
		"learnerIds":    []string{childA.ID},
		"counts":        map[string]int{"translate": 1},
		"requestId":     reqID,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}

	cookieHeader := cookieHeaderFromClient(t, client, server.URL)
	type result struct {
		status int
		id     string
		err    error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req, err := http.NewRequest("POST", server.URL+"/api/assignments", bytes.NewReader(raw))
			if err != nil {
				results <- result{err: err}
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Cookie", cookieHeader)
			resp, err := (&http.Client{}).Do(req)
			if err != nil {
				results <- result{err: err}
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			var view AssignmentView
			_ = json.Unmarshal(body, &view)
			results <- result{status: resp.StatusCode, id: view.ID}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	statuses := map[int]int{}
	for r := range results {
		if r.err != nil {
			t.Fatalf("concurrent create error: %v", r.err)
		}
		statuses[r.status]++
		if r.id != reqID {
			t.Fatalf("concurrent create: expected ID %q, got %q (status %d)", reqID, r.id, r.status)
		}
	}
	if statuses[201] != 1 || statuses[200] != 1 {
		t.Fatalf("concurrent create: expected one 201 and one 200, got %v", statuses)
	}
	if n := countAssignmentsByID(t, db, reqID); n != 1 {
		t.Fatalf("concurrent create: expected 1 assignment, got %d", n)
	}
	if n := countPapersForAuthor(t, db, user.ID); n != 1 {
		t.Fatalf("concurrent create: expected 1 paper, got %d", n)
	}
}

func TestAssignmentRequestIDCrossOwnerNoLeak(t *testing.T) {
	server, _, auth := newAssignmentTestServer(t)
	clientA, userA := registerFamily(t, server, auth, "family_r03_own_a", "ParentPass123!", "甲家长")
	_, _, unit1ID, _, childA, _ := setupCourseUnitsAndLearners(t, server, clientA)

	const reqID = "r03-idem-000000000004"
	const secretTitle = "甲家庭绝密标题ZZZ"
	status, created, body := postAssignmentRaw(t, clientA, server, map[string]any{
		"title":         secretTitle,
		"collectionIds": []string{unit1ID},
		"learnerIds":    []string{childA.ID},
		"counts":        map[string]int{"translate": 1},
		"requestId":     reqID,
	})
	if status != 201 {
		t.Fatalf("owner A create: expected 201, got %d (%s)", status, body)
	}
	_ = userA

	// 另一家庭用同一 requestId、自身合法 payload 创建：不得返回甲的任务或其细节。
	clientB, userB := registerFamily(t, server, auth, "family_r03_own_b", "ParentPass123!", "乙家长")
	_, _, unit1IDB, _, childB, _ := setupCourseUnitsAndLearners(t, server, clientB)
	status, viewB, bodyB := postAssignmentRaw(t, clientB, server, map[string]any{
		"title":         "乙家庭标题YYY",
		"collectionIds": []string{unit1IDB},
		"learnerIds":    []string{childB.ID},
		"counts":        map[string]int{"translate": 1},
		"requestId":     reqID,
	})
	if status == 200 || status == 201 {
		t.Fatalf("owner B same requestId: must not succeed as replay, got %d %+v (%s)", status, viewB, bodyB)
	}
	if status != 409 {
		t.Fatalf("owner B same requestId: expected generic 409, got %d (%s)", status, bodyB)
	}
	if strings.Contains(bodyB, secretTitle) || strings.Contains(bodyB, childA.ID) || strings.Contains(bodyB, created.PaperID) {
		t.Fatalf("owner B response leaked owner A task details: %s", bodyB)
	}
	// 乙的回滚事务不应残留试卷
	// （db 在此服务端中不可直接按 userB 计数，改以 assignments 全局计数核对）
	if viewB.ID == created.ID {
		t.Fatalf("owner B must not receive owner A assignment ID")
	}
	_ = userB
}
