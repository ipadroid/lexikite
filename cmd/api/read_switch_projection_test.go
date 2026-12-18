package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// R13 第二步对照测试：attempts 读取切换到 attempts_v2、card_review_states 投影、
// 时区重建与对账。先红后绿：本文件先于实现写入，首次运行应失败（迁移 0004 未建、
// 新读取/投影逻辑未实现），实现后转绿作为切换前后一致性证据。

func r13sInsertTx(t *testing.T, s *store, owner string, a Attempt) (Attempt, bool) {
	t.Helper()
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stored, inserted, err := insertAttemptTx(context.Background(), tx, owner, a)
	if err != nil {
		tx.Rollback()
		t.Fatalf("insertAttemptTx %s: %v", a.ID, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit %s: %v", a.ID, err)
	}
	return stored, inserted
}

func r13sSeedUser(t *testing.T, s *store, owner, timezone string) {
	t.Helper()
	if _, err := s.Exec(`INSERT INTO users(id,username,display_name,password_hash,role,created_at,timezone)
		VALUES(?,?,?,?,?,'',?)`, owner, owner, "家长-"+owner, []byte{0}, "user", timezone); err != nil {
		t.Fatalf("seed user %s: %v", owner, err)
	}
}

func r13sProjectionRows(t *testing.T, db *sql.DB, owner, learner string) []cardReviewStateRow {
	t.Helper()
	rows, err := db.Query(`SELECT owner_id,learner_id,card_id,mode,scheduler_version,stage,attempts_count,
		last_result,last_attempt_at,last_attempt_id,qualified_at,due_date,retry_at,
		needs_retry,needs_review,timezone,reason FROM card_review_states
		WHERE owner_id=? AND learner_id=? ORDER BY card_id,mode,scheduler_version`, owner, learner)
	if err != nil {
		t.Fatalf("projection rows: %v", err)
	}
	defer rows.Close()
	var out []cardReviewStateRow
	for rows.Next() {
		var r cardReviewStateRow
		var nr, nrev int
		if err := rows.Scan(&r.OwnerID, &r.LearnerID, &r.CardID, &r.Mode, &r.SchedulerVersion, &r.Stage,
			&r.AttemptsCount, &r.LastResult, &r.LastAttemptAt, &r.LastAttemptID, &r.QualifiedAt, &r.DueDate,
			&r.RetryAt, &nr, &nrev, &r.Timezone, &r.Reason); err != nil {
			t.Fatalf("scan projection: %v", err)
		}
		r.NeedsRetry, r.NeedsReview = nr != 0, nrev != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func r13sCoreCompare(t *testing.T, label string, got, want map[practicePair]ReviewCardState) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: pairs got %d want %d\ngot=%+v\nwant=%+v", label, len(got), len(want), got, want)
	}
	for pair, w := range want {
		g, ok := got[pair]
		if !ok {
			t.Fatalf("%s: missing pair %+v (got %+v)", label, pair, got)
		}
		if g.Stage != w.Stage || g.AttemptsCount != w.AttemptsCount || g.DueDate != w.DueDate ||
			g.LastResult != w.LastResult || g.LastAttemptAt != w.LastAttemptAt || g.LastAttemptID != w.LastAttemptID ||
			g.NeedsRetry != w.NeedsRetry || g.NeedsReview != w.NeedsReview ||
			!g.RetryAt.Equal(w.RetryAt) || !g.QualifiedAt.Equal(w.QualifiedAt) {
			t.Fatalf("%s pair %+v mismatch:\n got stage=%d count=%d due=%q last=%s/%s lastID=%s retry=%v needsRetry=%v needsReview=%v QualifiedAt=%s reason=%q\nwant stage=%d count=%d due=%q last=%s/%s lastID=%s retry=%v needsRetry=%v needsReview=%v QualifiedAt=%s reason=%q",
				label, pair, g.Stage, g.AttemptsCount, g.DueDate, g.LastResult, g.LastAttemptAt, g.LastAttemptID, g.RetryAt, g.NeedsRetry, g.NeedsReview, g.QualifiedAt, g.Reason,
				w.Stage, w.AttemptsCount, w.DueDate, w.LastResult, w.LastAttemptAt, w.LastAttemptID, w.RetryAt, w.NeedsRetry, w.NeedsReview, w.QualifiedAt, w.Reason)
		}
	}
}

func r13sLoad(t *testing.T, s *store, owner, learner string, cardIDs []string) []Attempt {
	t.Helper()
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	got, err := loadLearnerAttempts(tx, owner, learner, cardIDs)
	if err != nil {
		t.Fatalf("loadLearnerAttempts(%s,%s): %v", owner, learner, err)
	}
	return got
}

func r13sIDs(attempts []Attempt) map[string]int {
	out := map[string]int{}
	for _, a := range attempts {
		out[a.ID]++
	}
	return out
}

// 切换对照：双写后 GET 与旧表一致；删旧表行后仍从 v2 读到；两表分叉时整请求回退旧表权威（不静默混读）。
func TestR13ReadSwitchGETAttemptsFallbackAndV2Primary(t *testing.T) {
	s, client, _ := accountServer(t)
	user := registerAccount(t, client, "r13_switch_get")
	learnerID := restoreSafetyLearnerID(t, s, user.ID)
	if err := s.scope(user.ID).put("cards", "apple", seedCards[0]); err != nil {
		t.Fatal(err)
	}
	if err := s.scope(user.ID).put("cards", "sunny", seedCards[1]); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, a := range []Attempt{
		{ID: "sw-1", CardID: "apple", LearnerID: learnerID, Mode: "translate", Answer: "apple", CreatedAt: now},
		{ID: "sw-2", CardID: "sunny", LearnerID: learnerID, Mode: "dictation", Answer: "sunny", CreatedAt: now},
	} {
		if status, body, _ := client.request("POST", "/api/attempts", a); status != 200 {
			t.Fatalf("POST attempts %s: %d %s", a.ID, status, body)
		}
	}
	get := func() []Attempt {
		t.Helper()
		status, body, _ := client.request("GET", "/api/attempts", nil)
		if status != 200 {
			t.Fatalf("GET attempts: %d %s", status, body)
		}
		var out []Attempt
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode GET attempts: %v %s", err, body)
		}
		return out
	}
	got := get()
	if ids := r13sIDs(got); len(got) != 2 || ids["sw-1"] != 1 || ids["sw-2"] != 1 {
		t.Fatalf("GET after dual-write: %+v", got)
	}

	// 分叉回退：篡改 v2 一行后，整请求以旧表为准（返回旧表原答案，不混读 v2 篡改值），且不重复。
	var legacyBody string
	if err := s.QueryRow("SELECT body FROM user_records WHERE owner=? AND kind='attempts' AND id='sw-1'", user.ID).Scan(&legacyBody); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Exec("UPDATE attempts_v2 SET answer='tampered-v2' WHERE owner_id=? AND id='sw-1'", user.ID); err != nil {
		t.Fatal(err)
	}
	got = get()
	byID := map[string]Attempt{}
	for _, a := range got {
		byID[a.ID] = a
	}
	if len(got) != 2 || byID["sw-1"].Answer != "apple" {
		t.Fatalf("diverged read must fall back to legacy authority without mixing, got %+v", got)
	}
	if _, err := s.Exec("UPDATE attempts_v2 SET answer='apple' WHERE owner_id=? AND id='sw-1'", user.ID); err != nil {
		t.Fatal(err)
	}

	// v2 为主：旧表行缺失（仅 v2 存在）时切换后仍可读到双写行。
	if _, err := s.Exec("DELETE FROM user_records WHERE owner=? AND kind='attempts' AND id='sw-2'", user.ID); err != nil {
		t.Fatal(err)
	}
	got = get()
	if ids := r13sIDs(got); len(got) != 2 || ids["sw-2"] != 1 {
		t.Fatalf("v2-only row lost after legacy deletion: %+v", got)
	}
	_ = legacyBody
}

// loadLearnerAttempts 合并口径：v2 为主、仅旧表兼容行（空 learnerId→默认档案、显式归属）并入去重。
func TestR13LoadLearnerAttemptsMergesLegacyOnly(t *testing.T) {
	s, _ := testStore(t)
	owner := "merge-owner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, "merge-l1", owner, "2026-01-01T00:00:00Z")
	r13SeedLearner(t, s.DB, "merge-l2", owner, "2026-01-02T00:00:00Z")
	base := Attempt{CardID: "apple", Mode: "translate", Answer: "apple", Result: "correct", RuleVersion: 1, CreatedAt: "2026-03-01T09:00:00Z"}
	dual := base
	dual.ID, dual.LearnerID = "mg-dual", "merge-l1"
	r13sInsertTx(t, s, owner, dual)
	emptyDual := base
	emptyDual.ID, emptyDual.LearnerID = "mg-empty-dual", ""
	r13sInsertTx(t, s, owner, emptyDual)

	putLegacy := func(id, learner, card string) {
		t.Helper()
		a := base
		a.ID, a.LearnerID, a.CardID = id, learner, card
		if err := s.scope(owner).put("attempts", id, a); err != nil {
			t.Fatal(err)
		}
	}
	putLegacy("mg-legacy-empty", "", "apple")
	putLegacy("mg-legacy-l1", "merge-l1", "sunny")
	putLegacy("mg-legacy-l2", "merge-l2", "apple")
	putLegacy("mg-legacy-ghost", "ghost", "apple")

	got := r13sLoad(t, s, owner, "merge-l1", nil)
	ids := r13sIDs(got)
	want := []string{"mg-dual", "mg-empty-dual", "mg-legacy-empty", "mg-legacy-l1"}
	if len(got) != len(want) {
		t.Fatalf("merged l1 count=%d want %d got %+v", len(got), len(want), got)
	}
	for _, id := range want {
		if ids[id] != 1 {
			t.Fatalf("merged l1 id %s count=%d got %+v", id, ids[id], got)
		}
	}
	if gotL2 := r13sIDs(r13sLoad(t, s, owner, "merge-l2", nil)); len(gotL2) != 1 || gotL2["mg-legacy-l2"] != 1 {
		t.Fatalf("merged l2: %+v", gotL2)
	}
	if gotDefault := r13sIDs(r13sLoad(t, s, owner, "", nil)); len(gotDefault) != len(want) {
		t.Fatalf("empty learner must resolve to default l1: %+v", gotDefault)
	}
	// 按卡片过滤（组卷 manual 口径）
	filtered := r13sLoad(t, s, owner, "merge-l1", []string{"sunny"})
	if len(filtered) != 1 || filtered[0].ID != "mg-legacy-l1" {
		t.Fatalf("card filter: %+v", filtered)
	}
	// 无档案家庭：空 learnerId 兼容行（仅旧表）以空归属并入，不丢失。
	owner2 := "merge-no-learner"
	a := base
	a.ID, a.LearnerID = "mg-no-learner", ""
	if err := s.scope(owner2).put("attempts", a.ID, a); err != nil {
		t.Fatal(err)
	}
	if got := r13sLoad(t, s, owner2, "", nil); len(got) != 1 || got[0].ID != "mg-no-learner" {
		t.Fatalf("no-learner empty row lost: %+v", got)
	}
	// 严格度分工：不可解码旧行使严格读取报错（调度口径），GET 宽容口径跳过该行不整体失败。
	if err := s.scope(owner).put("attempts", "mg-bad-row", json.RawMessage(`{"id":"mg-bad-row","learnerId":"merge-l1","cardId":"apple","mode":"translate","answer":[],"createdAt":"2026-03-01T09:00:00Z"}`)); err != nil {
		t.Fatal(err)
	}
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	_, strictErr := loadLearnerAttempts(tx, owner, "merge-l1", nil)
	tx.Rollback()
	if strictErr == nil {
		t.Fatal("strict loader should error on undecodable legacy row")
	}
	tx, err = s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	lenient, err := loadLearnerAttemptsLenient(tx, owner, "merge-l1", nil)
	if err != nil {
		t.Fatalf("lenient loader: %v", err)
	}
	if r13sIDs(lenient)["mg-bad-row"] != 0 || len(lenient) != len(want) {
		t.Fatalf("lenient loader should skip bad row only: %+v", lenient)
	}
}

// 投影逐 pair 与重放一致（含 V2 needsRetry/retryAt/needsReview）；幂等重插不重复 apply。
func TestR13ProjectionMatchesReplayV1V2(t *testing.T) {
	s, _ := testStore(t)
	owner, learner := "proj-owner", "proj-learner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, learner, owner, "2026-01-01T00:00:00Z")
	loc := reviewLocation("Asia/Shanghai")
	mk := func(id, card, mode, result, created string, hint bool) Attempt {
		return Attempt{ID: id, CardID: card, LearnerID: learner, Mode: mode, Answer: "x", Result: result, Hint: hint, RuleVersion: 2, CreatedAt: created}
	}
	seq := []Attempt{
		mk("p1", "apple", "translate", "correct", "2026-03-01T09:00:00+08:00", false),
		mk("p2", "apple", "translate", "correct", "2026-03-02T09:00:00+08:00", false),
		mk("p3", "apple", "translate", "incorrect", "2026-03-05T09:00:00+08:00", false),
		mk("p4", "apple", "translate", "correct", "2026-03-05T09:05:00+08:00", false),
		mk("p5", "apple", "translate", "correct", "2026-03-05T09:20:00+08:00", false),
		mk("p6", "apple", "translate", "different", "2026-03-06T09:00:00+08:00", false),
		mk("p7", "sunny", "typing", "incorrect", "2026-03-01T09:00:00+08:00", false),
		mk("p8", "happy", "dictation", "correct", "2026-03-01T09:00:00+08:00", true),
	}
	for _, a := range seq {
		if _, inserted := r13sInsertTx(t, s, owner, a); !inserted {
			t.Fatalf("first insert %s not inserted", a.ID)
		}
	}
	// 幂等重插：不重复 apply。
	if _, inserted := r13sInsertTx(t, s, owner, seq[2]); inserted {
		t.Fatal("idempotent reinsert reported inserted")
	}
	now, _ := time.Parse(time.RFC3339Nano, "2026-03-10T09:00:00+08:00")
	for _, version := range []string{"ladder_v1", "ladder_v2"} {
		scheduler := schedulerFor(version)
		want := scheduler.Evaluate(seq, loc, now)
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		got, err := evaluateViaProjectionTx(context.Background(), tx, owner, learner, scheduler, loc, now, seq)
		if err != nil {
			tx.Rollback()
			t.Fatalf("evaluateViaProjection %s: %v", version, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		r13sCoreCompare(t, "projection-eval-"+version, got, want)
	}
	rows := r13sProjectionRows(t, s.DB, owner, learner)
	// V1 每 pair 一行（3 pairs）；V2 typing 无行（2 pairs）。
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.SchedulerVersion]++
		if r.Timezone != "Asia/Shanghai" {
			t.Fatalf("projection timezone=%q want Asia/Shanghai row=%+v", r.Timezone, r)
		}
	}
	if counts["ladder_v1"] != 3 || counts["ladder_v2"] != 2 {
		t.Fatalf("projection row counts=%+v rows=%+v", counts, rows)
	}
}

// 乱序旧时间戳 attempt：不得以最后到达者覆盖投影，须全历史重放。
func TestR13ProjectionOutOfOrderReplay(t *testing.T) {
	s, _ := testStore(t)
	owner, learner := "ooo-owner", "ooo-learner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, learner, owner, "2026-01-01T00:00:00Z")
	loc := reviewLocation("Asia/Shanghai")
	later := Attempt{ID: "oo-later", CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "x", Result: "correct", RuleVersion: 2, CreatedAt: "2026-03-03T09:00:00+08:00"}
	earlier := Attempt{ID: "oo-earlier", CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "x", Result: "incorrect", RuleVersion: 2, CreatedAt: "2026-03-01T09:00:00+08:00"}
	r13sInsertTx(t, s, owner, later)
	r13sInsertTx(t, s, owner, earlier)
	all := []Attempt{later, earlier}
	now, _ := time.Parse(time.RFC3339Nano, "2026-03-10T09:00:00+08:00")
	for _, version := range []string{"ladder_v1", "ladder_v2"} {
		scheduler := schedulerFor(version)
		want := scheduler.Evaluate(all, loc, now)
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		got, err := evaluateViaProjectionTx(context.Background(), tx, owner, learner, scheduler, loc, now, all)
		tx.Rollback()
		if err != nil {
			t.Fatalf("ooo evaluate %s: %v", version, err)
		}
		r13sCoreCompare(t, "ooo-"+version, got, want)
	}
}

// 时区变更：投影时区不匹配时自动重建， rebuilt 结果与新时区重放一致。
func TestR13ProjectionTimezoneRebuild(t *testing.T) {
	s, _ := testStore(t)
	owner, learner := "tz-owner", "tz-learner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, learner, owner, "2026-01-01T00:00:00Z")
	seq := []Attempt{
		{ID: "tz-1", CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "x", Result: "correct", RuleVersion: 2, CreatedAt: "2026-03-08T04:30:00Z"},
		{ID: "tz-2", CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "x", Result: "correct", RuleVersion: 2, CreatedAt: "2026-03-08T20:00:00Z"},
		{ID: "tz-3", CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "x", Result: "incorrect", RuleVersion: 2, CreatedAt: "2026-03-09T15:00:00Z"},
	}
	for _, a := range seq {
		r13sInsertTx(t, s, owner, a)
	}
	if _, err := s.Exec("UPDATE users SET timezone='America/New_York' WHERE id=?", owner); err != nil {
		t.Fatal(err)
	}
	locNY := reviewLocation("America/New_York")
	now, _ := time.Parse(time.RFC3339Nano, "2026-03-12T00:00:00Z")
	for _, version := range []string{"ladder_v1", "ladder_v2"} {
		scheduler := schedulerFor(version)
		want := scheduler.Evaluate(seq, locNY, now)
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		got, err := evaluateViaProjectionTx(context.Background(), tx, owner, learner, scheduler, locNY, now, seq)
		if err != nil {
			tx.Rollback()
			t.Fatalf("tz evaluate %s: %v", version, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		r13sCoreCompare(t, "tz-"+version, got, want)
	}
	for _, r := range r13sProjectionRows(t, s.DB, owner, learner) {
		if r.Timezone != "America/New_York" {
			t.Fatalf("tz rebuild left stale timezone row=%+v", r)
		}
	}
}

// 对账：计数 + 内容摘要；干净双写 Match，分叉/仅 v2 不 Match，ghost 仅旧表不计入可切换就绪的阻挡但须报告。
func TestR13ReconcileCountsHashMismatch(t *testing.T) {
	s, _ := testStore(t)
	owner, learner := "rec-owner", "rec-learner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, learner, owner, "2026-01-01T00:00:00Z")
	base := Attempt{CardID: "apple", LearnerID: learner, Mode: "translate", Answer: "apple", Result: "correct", RuleVersion: 1, CreatedAt: "2026-03-01T09:00:00Z"}
	for _, id := range []string{"rec-1", "rec-2"} {
		a := base
		a.ID = id
		r13sInsertTx(t, s, owner, a)
	}
	reconcile := func() attemptReconcileReport {
		t.Helper()
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rep, err := reconcileAttemptsTx(context.Background(), tx, owner)
		if err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		return rep
	}
	rep := reconcile()
	if !rep.Match || rep.LegacyReadable != 2 || rep.V2Rows != 2 || rep.Common != 2 || rep.V2Only != 0 || rep.ContentMismatches != 0 || rep.LegacyHash == "" || rep.LegacyHash != rep.V2Hash {
		t.Fatalf("clean reconcile mismatch: %+v", rep)
	}
	// 仅旧表可归属行：报告 LegacyOnlyEligible，严格 Match 为假；合并读取仍不丢失（见合并测试）。
	legacyOnly := base
	legacyOnly.ID = "rec-legacy-only"
	if err := s.scope(owner).put("attempts", legacyOnly.ID, legacyOnly); err != nil {
		t.Fatal(err)
	}
	rep = reconcile()
	if rep.Match || rep.LegacyOnly != 1 || rep.LegacyOnlyEligible != 1 {
		t.Fatalf("legacy-only reconcile: %+v", rep)
	}
	// ghost 归属行：LegacyOnly 增加但不计 Eligible。
	ghost := base
	ghost.ID, ghost.LearnerID = "rec-ghost", "ghost-learner"
	if err := s.scope(owner).put("attempts", ghost.ID, ghost); err != nil {
		t.Fatal(err)
	}
	rep = reconcile()
	if rep.LegacyOnly != 2 || rep.LegacyOnlyEligible != 1 {
		t.Fatalf("ghost reconcile: %+v", rep)
	}
	if err := s.scope(owner).put("attempts", legacyOnly.ID, legacyOnly); err != nil {
		t.Fatal(err)
	}
	// v2 分叉：Mismatch 计数、哈希不一致。
	if _, err := s.Exec("UPDATE attempts_v2 SET answer='tampered' WHERE owner_id=? AND id='rec-1'", owner); err != nil {
		t.Fatal(err)
	}
	rep = reconcile()
	if rep.ContentMismatches != 1 || rep.Match || rep.LegacyHash == rep.V2Hash {
		t.Fatalf("diverged reconcile: %+v", rep)
	}
}

// 报表/覆盖率来源切换：删旧表行后仍由 v2 计入 practiced/mastered。
func TestR13CoverageReadsSwitchedAttempts(t *testing.T) {
	s, _ := testStore(t)
	owner, learner := "cov-owner", "cov-learner"
	r13sSeedUser(t, s, owner, "Asia/Shanghai")
	r13SeedLearner(t, s.DB, learner, owner, "2026-01-01T00:00:00Z")
	card := Card{ID: "cov-card", CollectionID: "cov-col", Word: "apple", Meaning: "苹果", Type: "word"}
	if err := s.scope(owner).put("collections", "cov-col", Collection{ID: "cov-col", Name: "覆盖集"}); err != nil {
		t.Fatal(err)
	}
	if err := s.scope(owner).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	r13sInsertTx(t, s, owner, Attempt{ID: "cov-att", CardID: card.ID, LearnerID: learner, Mode: "translate", Answer: "apple", Result: "correct", RuleVersion: 2, CreatedAt: "2026-03-01T09:00:00Z"})
	if _, err := s.Exec("DELETE FROM user_records WHERE owner=? AND kind='attempts' AND id='cov-att'", owner); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.reportRoutes(mux)
	user := &User{ID: owner, ActiveLearnerID: learner}
	req := httptest.NewRequest("GET", "/api/reports/course-coverage?learnerId="+learner, nil)
	req = req.WithContext(context.WithValue(req.Context(), userContextKey{}, user))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("coverage: %d %s", rec.Code, rec.Body.String())
	}
	var resp CourseCoverageReportResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, node := range resp.Unassigned {
		if node.TotalCards == 1 {
			found = true
			if node.PracticedCards != 1 || node.MasteredCards != 1 {
				t.Fatalf("v2-only attempt not counted in coverage: %+v", node.CoverageMetrics)
			}
		}
	}
	if !found {
		t.Fatalf("coverage missing unassigned card: %+v", resp)
	}
}

// 账号设置时区变更：同事务更新 users.timezone 并重建各档案投影为新时区。
func TestR13AccountProfileTimezoneRebuildsProjection(t *testing.T) {
	s, client, _ := accountServer(t)
	user := registerAccount(t, client, "r13_tz_profile")
	learnerID := restoreSafetyLearnerID(t, s, user.ID)
	if err := s.scope(user.ID).put("cards", "apple", seedCards[0]); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if status, body, _ := client.request("POST", "/api/attempts", Attempt{
		ID: "tzp-1", CardID: "apple", LearnerID: learnerID, Mode: "translate", Answer: "apple", CreatedAt: now,
	}); status != 200 {
		t.Fatalf("POST attempt: %d %s", status, body)
	}
	if rows := r13sProjectionRows(t, s.DB, user.ID, learnerID); len(rows) == 0 {
		t.Fatal("projection missing after dual-write")
	}
	status, body, _ := client.request("POST", "/api/account/profile", map[string]string{
		"email": "tz-profile@example.com", "phone": "", "timezone": "America/New_York",
	})
	if status != 200 {
		t.Fatalf("update profile timezone: %d %s", status, body)
	}
	var tz string
	if err := s.QueryRow("SELECT timezone FROM users WHERE id=?", user.ID).Scan(&tz); err != nil {
		t.Fatal(err)
	}
	if tz != "America/New_York" {
		t.Fatalf("users.timezone=%q want America/New_York", tz)
	}
	for _, r := range r13sProjectionRows(t, s.DB, user.ID, learnerID) {
		if r.Timezone != "America/New_York" {
			t.Fatalf("projection not rebuilt to new timezone: %+v", r)
		}
	}
	// 非法时区拒绝且不改库。
	status, _, _ = client.request("POST", "/api/account/profile", map[string]string{
		"email": "tz-profile@example.com", "phone": "", "timezone": "Invalid/Zone",
	})
	if status != 400 {
		t.Fatalf("invalid timezone status=%d want 400", status)
	}
}

// 迁移 0004：存量库应用、重启幂等不重复建。
func TestR13Migration0004IdempotentRestart(t *testing.T) {
	path := r13SeedLegacyDB(t, func(db *sql.DB) {
		r13SeedLearner(t, db, "mig4-learner", "mig4-owner", "2026-01-01T00:00:00Z")
		a := Attempt{ID: "mig4-att", CardID: "apple", LearnerID: "mig4-learner", Mode: "translate", Answer: "apple", CreatedAt: "2026-02-01T10:00:00Z", Result: "correct", RuleVersion: 1}
		if _, err := db.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES('mig4-owner','attempts',?,?)", a.ID, r13AttemptBody(t, a)); err != nil {
			t.Fatal(err)
		}
	})
	s1 := r13OpenPath(t, path)
	rows1 := r13MigrationRows(t, s1.DB)
	allMigrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows1) != len(allMigrations) {
		t.Fatalf("expected %d migrations, got %v", len(allMigrations), rows1)
	}
	if got := r13Count(t, s1.DB, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='card_review_states'"); got != 1 {
		t.Fatalf("card_review_states missing")
	}
	if ok, _ := r13IndexExists(t, s1.DB, "idx_review_due"); !ok {
		t.Fatal("idx_review_due missing")
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := r13OpenPath(t, path)
	defer s2.Close()
	rows2 := r13MigrationRows(t, s2.DB)
	if len(rows2) != len(rows1) {
		t.Fatalf("restart changed migrations: %v -> %v", rows1, rows2)
	}
	for v, want := range rows1 {
		if rows2[v] != want {
			t.Fatalf("restart re-applied migration %d", v)
		}
	}
	if len(s2.migrations.Applied) != 0 {
		t.Fatalf("restart applied %v want none", s2.migrations.Applied)
	}
}
