package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// backupV2RawRequest 发送原始请求体（ZIP 二进制），返回状态、响应体与响应头。
func backupV2RawRequest(t *testing.T, c accountClient, method, path string, body []byte, headers map[string]string) (int, []byte, http.Header) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	r, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	res, err := c.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return res.StatusCode, data, res.Header
}

type backupV2FixtureIDs struct {
	OwnerA, Learner1, Learner2 string
	Course, Section, Coll      string
	Card1, Card2               string
	Att1, Att2                 string
	Paper, Run, RunRetry       string
	Assignment, Target1        string
	Plan                       string
	MediaID                    string
}

func backupV2Snapshot(t *testing.T, s *store, owner string) map[string]int {
	t.Helper()
	out := map[string]int{}
	q := func(name, query string, args ...any) {
		var n int
		if err := s.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatalf("snapshot %s: %v", name, err)
		}
		out[name] = n
	}
	q("learners", "SELECT COUNT(*) FROM learners WHERE user_id=?", owner)
	q("user_records", "SELECT COUNT(*) FROM user_records WHERE owner=?", owner)
	q("papers", "SELECT COUNT(*) FROM practice_papers WHERE author_id=?", owner)
	q("runs", "SELECT COUNT(*) FROM practice_runs r JOIN learners l ON l.id=r.learner_id WHERE l.user_id=?", owner)
	q("assignments", "SELECT COUNT(*) FROM assignments WHERE owner_id=?", owner)
	q("daily_plans", "SELECT COUNT(*) FROM daily_review_plans WHERE owner_id=?", owner)
	q("media_overrides", "SELECT COUNT(*) FROM media_overrides WHERE user_id=?", owner)
	q("import_requests_backup", "SELECT COUNT(*) FROM import_requests WHERE owner=? AND request_id LIKE 'backup-v2:%'", owner)
	return out
}

func backupV2Seed(t *testing.T, s *store, ownerA string) backupV2FixtureIDs {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	learner1 := restoreSafetyLearnerID(t, s, ownerA)
	learner2 := "learner2-src"
	if _, err := s.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at)
		VALUES(?,?,?,?, 'child',0,?,?)`, learner2, ownerA, "二号孩子", "#00aa00", now, now); err != nil {
		t.Fatalf("seed learner2: %v", err)
	}
	fx := backupV2FixtureIDs{
		OwnerA: ownerA, Learner1: learner1, Learner2: learner2,
		Course: "course-src", Section: "section-src", Coll: "coll-src",
		Card1: "card1-src", Card2: "card2-src", Att1: "att1-src", Att2: "att2-src",
		Paper: "paper-src", Run: "run-src", RunRetry: "run-retry-src",
		Assignment: "assign-src", Target1: "target1-src", Plan: "plan-src",
	}
	putRecord := func(kind, id string, value any) {
		body, _ := json.Marshal(value)
		if _, err := s.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)", ownerA, kind, id, string(body)); err != nil {
			t.Fatalf("seed %s %s: %v", kind, id, err)
		}
	}
	putRecord("courses", fx.Course, Course{ID: fx.Course, Name: "教材一", SortOrder: 1})
	putRecord("course_sections", fx.Section, CourseSection{ID: fx.Section, CourseID: fx.Course, Name: "册一"})
	putRecord("collections", fx.Coll, Collection{ID: fx.Coll, Name: "卡片库一", CourseSectionID: fx.Section})
	card1 := Card{ID: fx.Card1, Word: "apple", IPA: "/ˈæp.əl/", Meaning: "苹果", Example: "I eat an apple.", Translation: "我吃一个苹果。", Type: "word", Emoji: "🍎", CollectionID: fx.Coll}
	card2 := Card{ID: fx.Card2, Word: "cat", Meaning: "猫", Type: "word", CollectionID: fx.Coll}
	putRecord("cards", card1.ID, card1)
	putRecord("cards", card2.ID, card2)

	// attempts 走统一双写入口种入（与真实写入路径一致）。
	tx, err := s.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, att := range []Attempt{
		{ID: fx.Att1, CardID: fx.Card1, LearnerID: learner1, Mode: "translate", Answer: "apple", Result: "correct", RuleVersion: 1, CreatedAt: now},
		{ID: fx.Att2, CardID: fx.Card2, LearnerID: learner2, Mode: "en-to-zh", Answer: "猫", Result: "correct", RuleVersion: 2, CreatedAt: now},
	} {
		if _, inserted, err := insertAttemptTx(context.Background(), tx, ownerA, att); err != nil || !inserted {
			tx.Rollback()
			t.Fatalf("seed attempt %s: inserted=%v err=%v", att.ID, inserted, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("seed attempts commit: %v", err)
	}

	paper := practicePaper{
		Config: practiceConfig{
			Title: "家庭练习卷", CollectionID: fx.Coll, CollectionIDs: []string{fx.Coll},
			Scope: "all", Selection: "manual", CardIDs: []string{fx.Card1, fx.Card2},
			Counts: map[string]int{"translate": 1, "typing": 1},
		},
		CollectionName: "卡片库一",
		Questions: []practicePaperQuestion{
			{Card: card1, Mode: "translate"},
			{Card: card2, Mode: "typing"},
		},
		PreviewHash:        "preview-hash-fixture",
		GradingRuleVersion: 1,
	}
	paperBody, _ := json.Marshal(paper)
	if _, err := s.Exec("INSERT INTO practice_papers(id,author_id,body) VALUES(?,?,?)", fx.Paper, ownerA, string(paperBody)); err != nil {
		t.Fatalf("seed paper: %v", err)
	}
	for _, run := range []struct {
		id, paper, learner, retryOf string
		positions                   []int
	}{
		{fx.Run, fx.Paper, learner1, "", []int{0, 1}},
		{fx.RunRetry, fx.Paper, learner1, fx.Run, []int{1}},
	} {
		pos, _ := json.Marshal(run.positions)
		if _, err := s.Exec("INSERT INTO practice_runs(id,paper_id,learner_id,positions,retry_of,updated_at) VALUES(?,?,?,?,?,?)",
			run.id, run.paper, run.learner, string(pos), run.retryOf, now); err != nil {
			t.Fatalf("seed run %s: %v", run.id, err)
		}
	}
	for _, resp := range []struct {
		runID string
		pos   int
		body  practiceResponse
	}{
		{fx.Run, 0, practiceResponse{AttemptID: fx.Att1, Attempt: "apple", Feedback: practiceFeedback{Result: "correct", Reference: "apple", English: "apple"}}},
		{fx.Run, 1, practiceResponse{AttemptID: fx.Att2, Attempt: "cat", Feedback: practiceFeedback{Result: "completed", Reference: "cat", English: "cat"}}},
	} {
		body, _ := json.Marshal(resp.body)
		if _, err := s.Exec("INSERT INTO practice_responses(run_id,position,body) VALUES(?,?,?)", resp.runID, resp.pos, string(body)); err != nil {
			t.Fatalf("seed response %s/%d: %v", resp.runID, resp.pos, err)
		}
	}
	collIDs, _ := json.Marshal([]string{fx.Coll})
	collNames, _ := json.Marshal([]string{"卡片库一"})
	if _, err := s.Exec(`INSERT INTO assignments(id,owner_id,paper_id,title,course_id,course_section_id,collection_ids,collection_names,due_at,exam_mode,withdrawn,withdrawn_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,'',0,0,'',?,?)`, fx.Assignment, ownerA, fx.Paper, "周一作业", fx.Course, fx.Section, string(collIDs), string(collNames), now, now); err != nil {
		t.Fatalf("seed assignment: %v", err)
	}
	if _, err := s.Exec(`INSERT INTO assignment_targets(id,assignment_id,owner_id,learner_id,run_id,started_at,completed_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, fx.Target1, fx.Assignment, ownerA, learner1, fx.Run, now, "", now, now); err != nil {
		t.Fatalf("seed target1: %v", err)
	}
	if _, err := s.Exec(`INSERT INTO assignment_targets(id,assignment_id,owner_id,learner_id,run_id,started_at,completed_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, "target2-src", fx.Assignment, ownerA, learner2, "", "", "", now, now); err != nil {
		t.Fatalf("seed target2: %v", err)
	}
	items, _ := json.Marshal([]reviewPlanItem{{
		practicePick:  practicePick{CardID: fx.Card1, Mode: "dictation"},
		CollectionID:  fx.Coll,
		PrevResult:    "correct",
		PrevStage:     1,
		PrevAttemptAt: now,
		DueDate:       "2026-12-09",
		Reason:        "fixture",
	}})
	if _, err := s.Exec(`INSERT INTO daily_review_plans(id,owner_id,learner_id,plan_date,scheduler_version,items_json,created_at)
		VALUES(?,?,?,?,?,?,?)`, fx.Plan, ownerA, learner1, "2026-12-09", "v1", string(items), now); err != nil {
		t.Fatalf("seed daily plan: %v", err)
	}
	svc := s.rootStore().backup
	if svc == nil || svc.media == nil {
		t.Fatal("backup service not registered in test server")
	}
	media, err := svc.media.saveUpload(ownerA, "apple", "normal", wave())
	if err != nil {
		t.Fatalf("seed custom recording: %v", err)
	}
	fx.MediaID = media.ID
	return fx
}

func backupV2ReadZipEntries(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("read exported zip: %v", err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open entry %s: %v", f.Name, err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = b
	}
	return out
}

type backupV2Preview struct {
	Token             string           `json:"token"`
	Digest            string           `json:"digest"`
	Counts            map[string]int64 `json:"counts"`
	Conflicts         map[string]int64 `json:"conflicts"`
	BlockingConflicts int64            `json:"blockingConflicts"`
}

func backupV2ExportZip(t *testing.T, c accountClient) []byte {
	t.Helper()
	status, body, header := backupV2RawRequest(t, c, "POST", "/api/backup/v2", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("export v2: expected 200, got %d %s", status, body)
	}
	if ct := header.Get("Content-Type"); !strings.HasPrefix(ct, "application/zip") {
		t.Fatalf("export content-type = %q, want application/zip", ct)
	}
	if header.Get("Cache-Control") != "no-store" {
		t.Fatalf("export cache-control = %q, want no-store", header.Get("Cache-Control"))
	}
	return body
}

func backupV2PreviewZip(t *testing.T, c accountClient, zipBytes []byte) (int, backupV2Preview, []byte) {
	t.Helper()
	status, body, _ := backupV2RawRequest(t, c, "POST", "/api/restore/v2/preview", zipBytes, map[string]string{"Content-Type": "application/zip"})
	var preview backupV2Preview
	if status == http.StatusOK {
		if err := json.Unmarshal(body, &preview); err != nil {
			t.Fatalf("decode preview: %v (%s)", err, body)
		}
	}
	return status, preview, body
}

func backupV2ApplyZip(t *testing.T, c accountClient, zipBytes []byte, token string) (int, []byte) {
	t.Helper()
	headers := map[string]string{"Content-Type": "application/zip"}
	if token != "" {
		headers["X-Backup-Restore-Token"] = token
	}
	status, body, _ := backupV2RawRequest(t, c, "POST", "/api/restore/v2/apply", zipBytes, headers)
	return status, body
}

// 完整往返：两档案、卡片、作答、试卷+响应、作业、复习计划、自定义录音导出后恢复到新账号，计数与引用一致且 ID 全部重映射。
func TestFamilyBackupV2RoundTrip(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "v2_src")
	userB := registerAccount(t, b, "v2_dst")
	fx := backupV2Seed(t, s, userA.ID)

	zipBytes := backupV2ExportZip(t, a)
	entries := backupV2ReadZipEntries(t, zipBytes)
	// manifest 契约：条目 SHA256/字节数与实际内容一致，格式与时区符合规格。
	var manifest familyBackupManifest
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	if manifest.Format != "wordy-family" || manifest.Version != 2 {
		t.Fatalf("manifest = %+v, want wordy-family v2", manifest)
	}
	if manifest.Timezone != "Asia/Shanghai" {
		t.Fatalf("manifest timezone = %q", manifest.Timezone)
	}
	if len(manifest.Entries) == 0 {
		t.Fatal("manifest entries empty")
	}
	for _, e := range manifest.Entries {
		content, ok := entries[e.Path]
		if !ok {
			t.Fatalf("manifest entry %s missing from zip", e.Path)
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != e.SHA256 || int64(len(content)) != e.Bytes {
			t.Fatalf("manifest entry %s sha/bytes mismatch", e.Path)
		}
	}
	var srcCounts map[string]int64
	countsByPath := map[string]int64{}
	for _, e := range manifest.Entries {
		countsByPath[e.Path] = e.Count
	}
	srcCounts = countsByPath
	if srcCounts["records/learners.jsonl"] != 2 || srcCounts["records/cards.jsonl"] != 2 || srcCounts["records/attempts.jsonl"] != 2 ||
		srcCounts["records/practice_papers.jsonl"] != 1 || srcCounts["records/practice_runs.jsonl"] != 2 || srcCounts["records/practice_responses.jsonl"] != 2 ||
		srcCounts["records/assignments.jsonl"] != 1 || srcCounts["records/assignment_targets.jsonl"] != 2 || srcCounts["records/daily_review_plans.jsonl"] != 1 ||
		srcCounts["records/media_overrides.jsonl"] != 1 {
		t.Fatalf("export counts = %+v", srcCounts)
	}
	if bytes.Contains(zipBytes, []byte("Test-pass-2026")) {
		t.Fatal("export leaked password")
	}

	dstBefore := backupV2Snapshot(t, s, userB.ID)
	// 预览不得写入任何数据。
	status, preview, body := backupV2PreviewZip(t, b, zipBytes)
	if status != http.StatusOK || preview.Token == "" {
		t.Fatalf("preview: %d %s", status, body)
	}
	if preview.Counts["learners"] != 2 || preview.Counts["cards"] != 2 {
		t.Fatalf("preview counts = %+v", preview.Counts)
	}
	afterPreview := backupV2Snapshot(t, s, userB.ID)
	if len(afterPreview) != len(dstBefore) {
		t.Fatalf("preview changed snapshot shape: %+v vs %+v", dstBefore, afterPreview)
	}
	for k, v := range dstBefore {
		if afterPreview[k] != v {
			t.Fatalf("preview wrote data: %s %d -> %d", k, v, afterPreview[k])
		}
	}

	status, applyBody := backupV2ApplyZip(t, b, zipBytes, preview.Token)
	if status != http.StatusOK {
		t.Fatalf("apply: %d %s", status, applyBody)
	}
	dstID := userB.ID
	assertBackupV2Restored(t, s, dstID, fx)

	// 重复 apply（同令牌同文件）幂等返回同一结果且不重复写入。
	snapBefore := backupV2Snapshot(t, s, dstID)
	status2, applyBody2 := backupV2ApplyZip(t, b, zipBytes, preview.Token)
	if status2 != http.StatusOK || string(applyBody2) != string(applyBody) {
		t.Fatalf("repeat apply: %d %s (first %s)", status2, applyBody2, applyBody)
	}
	snapAfter := backupV2Snapshot(t, s, dstID)
	for k, v := range snapBefore {
		if snapAfter[k] != v {
			t.Fatalf("repeat apply changed %s: %d -> %d", k, v, snapAfter[k])
		}
	}
}

func assertBackupV2Restored(t *testing.T, s *store, dstID string, fx backupV2FixtureIDs) {
	t.Helper()
	// 两档案：目标原有默认档案 + 恢复的两个 = 3；恢复档案名与源一致且不复用源 ID。
	learners, err := s.listLearners(dstID)
	if err != nil || len(learners) != 3 {
		t.Fatalf("restored learners = %+v err=%v, want 3", learners, err)
	}
	learnerByName := map[string]Learner{}
	for _, l := range learners {
		learnerByName[l.Name] = l
		if l.ID == fx.Learner1 || l.ID == fx.Learner2 {
			t.Fatalf("restored learner reused source id %s", l.ID)
		}
	}
	child1, ok1 := learnerByName["二号孩子"]
	if !ok1 {
		t.Fatalf("restored second learner missing: %+v", learners)
	}
	_ = child1

	countKind := func(kind string) int {
		var n int
		if err := s.QueryRow("SELECT COUNT(*) FROM user_records WHERE owner=? AND kind=?", dstID, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for kind, want := range map[string]int{"courses": 1, "course_sections": 1, "collections": 1, "cards": 2, "attempts": 2} {
		if got := countKind(kind); got != want {
			t.Fatalf("restored %s = %d, want %d", kind, got, want)
		}
	}
	// attempts_v2 双写行存在且归属为目标家庭恢复出的档案。
	var attV2 int
	if err := s.QueryRow("SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=?", dstID).Scan(&attV2); err != nil {
		t.Fatal(err)
	}
	if attV2 != 2 {
		t.Fatalf("attempts_v2 rows = %d, want 2", attV2)
	}
	dstLearnerIDs := map[string]bool{}
	for _, l := range learners {
		dstLearnerIDs[l.ID] = true
	}
	// 试卷冻结题面 cardId 与配置引用必须指向目标卡片新 ID。
	var paperBody string
	if err := s.QueryRow("SELECT body FROM practice_papers WHERE author_id=?", dstID).Scan(&paperBody); err != nil {
		t.Fatalf("restored paper: %v", err)
	}
	var paper practicePaper
	if err := json.Unmarshal([]byte(paperBody), &paper); err != nil {
		t.Fatal(err)
	}
	if len(paper.Questions) != 2 {
		t.Fatalf("paper questions = %d", len(paper.Questions))
	}
	dstCardIDs := map[string]bool{}
	dstCards := map[string]Card{}
	rows, err := s.Query("SELECT body FROM user_records WHERE owner=? AND kind='cards'", dstID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var raw string
		_ = rows.Scan(&raw)
		var card Card
		_ = json.Unmarshal([]byte(raw), &card)
		dstCardIDs[card.ID] = true
		dstCards[card.Word] = card
	}
	rows.Close()
	if dstCardIDs[fx.Card1] || dstCardIDs[fx.Card2] {
		t.Fatal("restored cards reused source ids")
	}
	for _, q := range paper.Questions {
		if !dstCardIDs[q.Card.ID] {
			t.Fatalf("paper question card %q not a restored card", q.Card.ID)
		}
	}
	for _, id := range paper.Config.CardIDs {
		if !dstCardIDs[id] {
			t.Fatalf("paper config cardId %q not restored", id)
		}
	}
	// runs / retry_of / responses.attemptId 全部重映射且可达。
	runIDs := map[string]string{} // old marker via updated order not needed; collect ids
	runRows, err := s.Query("SELECT id,retry_of,learner_id,paper_id FROM practice_runs WHERE learner_id IN (SELECT id FROM learners WHERE user_id=?)", dstID)
	if err != nil {
		t.Fatal(err)
	}
	type runInfo struct{ retryOf, learner, paper string }
	runs := map[string]runInfo{}
	for runRows.Next() {
		var id string
		var info runInfo
		_ = runRows.Scan(&id, &info.retryOf, &info.learner, &info.paper)
		runs[id] = info
		runIDs[id] = id
	}
	runRows.Close()
	if len(runs) != 2 {
		t.Fatalf("restored runs = %d, want 2 (%+v)", len(runs), runs)
	}
	retrySeen := false
	for id, info := range runs {
		if id == fx.Run || id == fx.RunRetry {
			t.Fatalf("run reused source id %s", id)
		}
		if !dstLearnerIDs[info.learner] {
			t.Fatalf("run learner %q not in target family", info.learner)
		}
		if info.retryOf != "" {
			retrySeen = true
			if _, ok := runs[info.retryOf]; !ok || info.retryOf == fx.Run {
				t.Fatalf("run retry_of %q does not point to restored main run", info.retryOf)
			}
		}
	}
	if !retrySeen {
		t.Fatal("restored retry_of link missing")
	}
	var respCount int
	if err := s.QueryRow("SELECT COUNT(*) FROM practice_responses WHERE run_id IN (SELECT id FROM practice_runs WHERE learner_id IN (SELECT id FROM learners WHERE user_id=?))", dstID).Scan(&respCount); err != nil {
		t.Fatal(err)
	}
	if respCount != 2 {
		t.Fatalf("restored responses = %d, want 2", respCount)
	}
	// responses 的 attemptId 必须指向目标 attempts 新 ID。
	// 单连接池：先把响应体读完并关闭行集，再查 attempts，避免行集占用唯一连接死等。
	respRows, err := s.Query("SELECT body FROM practice_responses WHERE run_id IN (SELECT id FROM practice_runs WHERE learner_id IN (SELECT id FROM learners WHERE user_id=?))", dstID)
	if err != nil {
		t.Fatal(err)
	}
	var respBodies []string
	for respRows.Next() {
		var raw string
		_ = respRows.Scan(&raw)
		respBodies = append(respBodies, raw)
	}
	respRows.Close()
	dstAttIDs := map[string]bool{}
	attRows, _ := s.Query("SELECT id FROM user_records WHERE owner=? AND kind='attempts'", dstID)
	for attRows.Next() {
		var id string
		_ = attRows.Scan(&id)
		dstAttIDs[id] = true
	}
	attRows.Close()
	for _, raw := range respBodies {
		var resp practiceResponse
		_ = json.Unmarshal([]byte(raw), &resp)
		if resp.AttemptID != "" && !dstAttIDs[resp.AttemptID] {
			t.Fatalf("response attemptId %q not a restored attempt", resp.AttemptID)
		}
	}

	// assignments / targets / daily plan 引用一致。
	var assignCount, targetCount, planCount int
	if err := s.QueryRow("SELECT COUNT(*) FROM assignments WHERE owner_id=?", dstID).Scan(&assignCount); err != nil {
		t.Fatal(err)
	}
	if err := s.QueryRow("SELECT COUNT(*) FROM assignment_targets WHERE owner_id=?", dstID).Scan(&targetCount); err != nil {
		t.Fatal(err)
	}
	if err := s.QueryRow("SELECT COUNT(*) FROM daily_review_plans WHERE owner_id=?", dstID).Scan(&planCount); err != nil {
		t.Fatal(err)
	}
	if assignCount != 1 || targetCount != 2 || planCount != 1 {
		t.Fatalf("assignments=%d targets=%d plans=%d, want 1/2/1", assignCount, targetCount, planCount)
	}
	var itemsJSON string
	if err := s.QueryRow("SELECT items_json FROM daily_review_plans WHERE owner_id=?", dstID).Scan(&itemsJSON); err != nil {
		t.Fatal(err)
	}
	var items []reviewPlanItem
	if err := json.Unmarshal([]byte(itemsJSON), &items); err != nil || len(items) != 1 {
		t.Fatalf("daily plan items: %v %+v", err, items)
	}
	if !dstCardIDs[items[0].CardID] {
		t.Fatalf("daily plan item cardId %q not restored", items[0].CardID)
	}
	// 自定义录音：override 键归目标账号，媒体行就绪且文件内容与源一致。
	var mediaID string
	if err := s.QueryRow("SELECT media_id FROM media_overrides WHERE user_id=? AND text='apple' AND speed='normal'", dstID).Scan(&mediaID); err != nil {
		t.Fatalf("restored media override: %v", err)
	}
	if mediaID != uploadMediaID(dstID, "apple", "normal") {
		t.Fatalf("restored media id = %q, want deterministic upload id for target", mediaID)
	}
	svc := s.rootStore().backup
	if svc == nil || svc.media == nil {
		t.Fatal("backup service missing")
	}
	var media Media
	if err := svc.media.store.get("media", mediaID, &media); err != nil {
		t.Fatalf("restored media row: %v", err)
	}
	data, err := os.ReadFile(svc.media.filename(media))
	if err != nil {
		t.Fatalf("restored media file: %v", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != media.SHA256 || !bytes.Equal(data, wave()) {
		t.Fatal("restored media content mismatch")
	}
}

func backupV2MakeZip(t *testing.T, entries map[string][]byte, extra []backupV2ZipEntry) []byte {
	t.Helper()
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range extra {
		var w io.Writer
		var err error
		if e.symlink {
			header := &zip.FileHeader{Name: e.path, Method: zip.Deflate}
			header.SetMode(os.ModeSymlink | 0o777)
			w, err = zw.CreateHeader(header)
		} else {
			w, err = zw.Create(e.path)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type backupV2ZipEntry struct {
	path    string
	data    []byte
	symlink bool
}

// 恶意 ZIP：路径穿越、重复条目、未知路径、哈希不符、条目超限均拒绝且零写入。
func TestFamilyBackupV2RejectsMaliciousZip(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "v2_evil_src")
	userB := registerAccount(t, b, "v2_evil_dst")
	backupV2Seed(t, s, userA.ID)
	zipBytes := backupV2ExportZip(t, a)
	baseEntries := backupV2ReadZipEntries(t, zipBytes)
	before := backupV2Snapshot(t, s, userB.ID)

	cases := []struct {
		name  string
		build func() []byte
	}{
		{"path traversal", func() []byte {
			return backupV2MakeZip(t, baseEntries, []backupV2ZipEntry{{path: "../evil.jsonl", data: []byte("{}\n")}})
		}},
		{"duplicate entry", func() []byte {
			return backupV2MakeZip(t, baseEntries, []backupV2ZipEntry{{path: "records/cards.jsonl", data: baseEntries["records/cards.jsonl"]}})
		}},
		{"unknown path", func() []byte {
			return backupV2MakeZip(t, baseEntries, []backupV2ZipEntry{{path: "records/unknown.jsonl", data: []byte("{}\n")}})
		}},
		{"symlink entry", func() []byte {
			return backupV2MakeZip(t, baseEntries, []backupV2ZipEntry{{path: "records/evil-link.jsonl", data: []byte("/etc/passwd"), symlink: true}})
		}},
		{"hash mismatch", func() []byte {
			mutated := map[string][]byte{}
			for k, v := range baseEntries {
				mutated[k] = v
			}
			mutated["records/cards.jsonl"] = append(append([]byte{}, mutated["records/cards.jsonl"]...), '\n')
			return backupV2MakeZip(t, mutated, nil)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, body := backupV2PreviewZip(t, b, tc.build())
			if status == http.StatusOK {
				t.Fatalf("malicious zip %s accepted: %s", tc.name, body)
			}
			after := backupV2Snapshot(t, s, userB.ID)
			for k, v := range before {
				if after[k] != v {
					t.Fatalf("malicious zip %s wrote %s: %d -> %d", tc.name, k, v, after[k])
				}
			}
		})
	}

	// 超限：临时调小单条上限与条目数上限后预览必须拒绝，恢复原值。
	oldSingle, oldEntries := backupV2MaxEntryBytes, backupV2MaxEntries
	backupV2MaxEntryBytes = 16
	status, _, _ := backupV2PreviewZip(t, b, zipBytes)
	backupV2MaxEntryBytes = oldSingle
	if status == http.StatusOK {
		t.Fatal("oversize entry accepted")
	}
	backupV2MaxEntries = 2
	status, _, _ = backupV2PreviewZip(t, b, zipBytes)
	backupV2MaxEntries = oldEntries
	if status == http.StatusOK {
		t.Fatal("entry-count overflow accepted")
	}
	after := backupV2Snapshot(t, s, userB.ID)
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("oversize zip wrote %s: %d -> %d", k, v, after[k])
		}
	}
}

// 令牌跨账号与过期拒绝且零写入。
func TestFamilyBackupV2TokenGuards(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "v2_tok_src")
	userB := registerAccount(t, b, "v2_tok_dst")
	backupV2Seed(t, s, userA.ID)
	zipBytes := backupV2ExportZip(t, a)

	status, preview, body := backupV2PreviewZip(t, b, zipBytes)
	if status != http.StatusOK || preview.Token == "" {
		t.Fatalf("preview: %d %s", status, body)
	}
	// 跨账号：A 用 B 的令牌应用必须拒绝，A 的行数不变。
	beforeA := backupV2Snapshot(t, s, userA.ID)
	status, _ = backupV2ApplyZip(t, a, zipBytes, preview.Token)
	if status == http.StatusOK {
		t.Fatal("cross-account token accepted")
	}
	// 过期：把令牌到期时间拨到过去后应用必须拒绝，B 行数不变。
	svc := s.rootStore().backup
	if svc == nil {
		t.Fatal("backup service missing")
	}
	svc.mu.Lock()
	tok, ok := svc.tokens[preview.Token]
	if !ok {
		svc.mu.Unlock()
		t.Fatal("token not found in store")
	}
	tok.ExpiresAt = time.Now().Add(-time.Minute)
	svc.tokens[preview.Token] = tok
	svc.mu.Unlock()
	beforeB := backupV2Snapshot(t, s, userB.ID)
	status, _ = backupV2ApplyZip(t, b, zipBytes, preview.Token)
	if status == http.StatusOK {
		t.Fatal("expired token accepted")
	}
	for k, v := range beforeA {
		if got := backupV2Snapshot(t, s, userA.ID)[k]; got != v {
			t.Fatalf("cross-account apply changed source %s: %d -> %d", k, v, got)
		}
	}
	for k, v := range beforeB {
		if got := backupV2Snapshot(t, s, userB.ID)[k]; got != v {
			t.Fatalf("expired-token apply wrote %s: %d -> %d", k, v, got)
		}
	}
	_ = userB
}

// 学生模式调用 v2 端点（含导出）一律拒绝。
func TestFamilyBackupV2StudentModeRejected(t *testing.T) {
	s, a, b := accountServer(t)
	userA := registerAccount(t, a, "v2_stu_src")
	userB := registerAccount(t, b, "v2_stu_dst")
	backupV2Seed(t, s, userA.ID)
	zipBytes := backupV2ExportZip(t, a)
	if _, err := s.Exec("UPDATE sessions SET mode='student' WHERE user_id=?", userB.ID); err != nil {
		t.Fatal(err)
	}
	before := backupV2Snapshot(t, s, userB.ID)
	for _, tc := range []struct {
		name, path string
		body       []byte
		token      string
	}{
		{"export", "/api/backup/v2", nil, ""},
		{"preview", "/api/restore/v2/preview", zipBytes, ""},
		{"apply", "/api/restore/v2/apply", zipBytes, "whatever"},
	} {
		headers := map[string]string{}
		if tc.token != "" {
			headers["X-Backup-Restore-Token"] = tc.token
		}
		if tc.body != nil {
			headers["Content-Type"] = "application/zip"
		}
		status, _, _ := backupV2RawRequest(t, b, "POST", tc.path, tc.body, headers)
		if status != http.StatusForbidden {
			t.Fatalf("student %s: expected 403, got %d", tc.name, status)
		}
	}
	for k, v := range before {
		if got := backupV2Snapshot(t, s, userB.ID)[k]; got != v {
			t.Fatalf("student call wrote %s: %d -> %d", k, v, got)
		}
	}
}

// 导出并发信号量：同家庭互斥、全局上限 2。
func TestFamilyBackupV2ExportSemaphore(t *testing.T) {
	s, _ := testStore(t)
	svc := newFamilyBackupService(s, nil)
	r1, ok := svc.acquireExport("owner-a")
	if !ok {
		t.Fatal("first acquire failed")
	}
	defer r1()
	if _, ok := svc.acquireExport("owner-a"); ok {
		t.Fatal("same-owner second acquire should fail")
	}
	r2, ok := svc.acquireExport("owner-b")
	if !ok {
		t.Fatal("second owner acquire failed")
	}
	defer r2()
	if _, ok := svc.acquireExport("owner-c"); ok {
		t.Fatal("third global acquire should fail")
	}
}
