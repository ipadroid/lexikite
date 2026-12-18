package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// r13OpenPath 直接以文件路径打开 store（可控重启），失败即测试失败。
func r13OpenPath(t *testing.T, path string) *store {
	t.Helper()
	s, err := openStore(path)
	if err != nil {
		t.Fatalf("openStore(%s): %v", path, err)
	}
	return s
}

func r13IndexExists(t *testing.T, db *sql.DB, name string) (bool, string) {
	t.Helper()
	var sqlText sql.NullString
	err := db.QueryRow("SELECT sql FROM sqlite_master WHERE type='index' AND name=?", name).Scan(&sqlText)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ""
	}
	if err != nil {
		t.Fatalf("index lookup %s: %v", name, err)
	}
	return true, sqlText.String
}

func r13MigrationRows(t *testing.T, db *sql.DB) map[int][3]string {
	t.Helper()
	rows, err := db.Query("SELECT version,name,checksum,applied_at FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("schema_migrations query: %v", err)
	}
	defer rows.Close()
	out := map[int][3]string{}
	for rows.Next() {
		var v int
		var name, checksum, applied string
		if err := rows.Scan(&v, &name, &checksum, &applied); err != nil {
			t.Fatalf("scan schema_migrations: %v", err)
		}
		out[v] = [3]string{name, checksum, applied}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("schema_migrations rows: %v", err)
	}
	return out
}

func r13Count(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", query, err)
	}
	return n
}

// r13SeedLegacyDB 构造“存量库”：仅有旧基线表（无 schema_migrations / 新索引），
// 并按 setup 钩子写入旧数据；随后由被测 openStore 完成基线初始化与迁移。
func r13SeedLegacyDB(t *testing.T, setup func(db *sql.DB)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE users(id TEXT PRIMARY KEY,username TEXT NOT NULL UNIQUE,display_name TEXT NOT NULL,password_hash BLOB NOT NULL,role TEXT NOT NULL,created_at TEXT NOT NULL)`,
		`CREATE TABLE sessions(hash TEXT PRIMARY KEY,user_id TEXT NOT NULL,expires INTEGER NOT NULL)`,
		`CREATE TABLE admin_sessions(hash TEXT PRIMARY KEY,admin_id TEXT NOT NULL,expires INTEGER NOT NULL)`,
		`CREATE TABLE disabled_family_users(user_id TEXT PRIMARY KEY REFERENCES users(id))`,
		`CREATE TABLE user_records(owner TEXT NOT NULL,kind TEXT NOT NULL,id TEXT NOT NULL,body TEXT NOT NULL,PRIMARY KEY(owner,kind,id))`,
		`CREATE TABLE practice_papers(id TEXT PRIMARY KEY,author_id TEXT NOT NULL,body TEXT NOT NULL)`,
		`CREATE TABLE practice_runs(id TEXT PRIMARY KEY,paper_id TEXT NOT NULL,learner_id TEXT NOT NULL,positions TEXT NOT NULL,retry_of TEXT NOT NULL DEFAULT '',updated_at TEXT NOT NULL)`,
		`CREATE TABLE learners(id TEXT PRIMARY KEY,user_id TEXT NOT NULL,name TEXT NOT NULL,avatar_or_color TEXT NOT NULL DEFAULT '',role_type TEXT NOT NULL DEFAULT 'child',archived INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL,updated_at TEXT NOT NULL)`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("legacy seed %q: %v", stmt, err)
		}
	}
	if setup != nil {
		setup(db)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func r13SeedLearner(t *testing.T, db *sql.DB, id, owner, createdAt string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO learners(id,user_id,name,avatar_or_color,role_type,archived,created_at,updated_at) VALUES(?,?,?,?,?,0,?,?)`,
		id, owner, "孩子-"+id, "#000000", "child", createdAt, createdAt); err != nil {
		t.Fatalf("seed learner %s: %v", id, err)
	}
}

func r13AttemptBody(t *testing.T, attempt Attempt) string {
	t.Helper()
	body, err := json.Marshal(attempt)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func r13V2Row(t *testing.T, db *sql.DB, owner, id string) attemptV2Values {
	t.Helper()
	var v attemptV2Values
	var hint, revealed int
	err := db.QueryRow(`SELECT owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms
		FROM attempts_v2 WHERE owner_id=? AND id=?`, owner, id).
		Scan(&v.OwnerID, &v.ID, &v.LearnerID, &v.CardID, &v.Mode, &v.Answer, &hint, &revealed, &v.Replays, &v.DurationMS, &v.Result, &v.RuleVersion, &v.CreatedAt, &v.CreatedMS)
	if err != nil {
		t.Fatalf("attempts_v2 row %s/%s: %v", owner, id, err)
	}
	v.Hint, v.Revealed = hint, revealed
	return v
}

func TestR13MigrationsEmptyDBIdempotentOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	s1 := r13OpenPath(t, path)
	rows1 := r13MigrationRows(t, s1.DB)
	allMigrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows1) != len(allMigrations) {
		t.Fatalf("expected %d migrations applied, got %v", len(allMigrations), rows1)
	}
	for _, idx := range []string{"idx_sessions_expires", "idx_admin_sessions_expires", "idx_practice_runs_retry_learner", "idx_practice_papers_author", "idx_learners_owner_id", "idx_attempts_v2_learner_time", "idx_attempts_v2_pair", "idx_attempts_owner_learner_time"} {
		if ok, sqlText := r13IndexExists(t, s1.DB, idx); !ok {
			t.Fatalf("index %s missing", idx)
		} else if idx == "idx_learners_owner_id" && !strings.Contains(strings.ToUpper(sqlText), "UNIQUE") {
			t.Fatalf("idx_learners_owner_id should be UNIQUE, got %q", sqlText)
		}
	}
	if got := r13Count(t, s1.DB, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='attempts_v2'"); got != 1 {
		t.Fatalf("attempts_v2 table missing")
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}

	s2 := r13OpenPath(t, path)
	defer s2.Close()
	rows2 := r13MigrationRows(t, s2.DB)
	if len(rows2) != len(rows1) {
		t.Fatalf("restart changed migration count: %v -> %v", rows1, rows2)
	}
	for v, want := range rows1 {
		if rows2[v] != want {
			t.Fatalf("restart re-applied migration %d: before %v after %v", v, want, rows2[v])
		}
	}
	if len(s2.migrations.Applied) != 0 {
		t.Fatalf("restart should apply nothing, applied=%v skipped=%v", s2.migrations.Applied, s2.migrations.Skipped)
	}
}

func TestR13MigrationChecksumTamperRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tamper.db")
	s := r13OpenPath(t, path)
	if _, err := s.Exec("UPDATE schema_migrations SET checksum='tampered' WHERE version=2"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := openStore(path)
	if err == nil {
		t.Fatal("tampered checksum migration unexpectedly accepted")
	}
	if !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("error should mention checksum mismatch, got: %v", err)
	}
}

func TestR13MigrationFailureRollsBack(t *testing.T) {
	s, _ := testStore(t)
	ctx := context.Background()
	_, err := applyMigration(ctx, s.DB, migration{Version: 900, Name: "bad_probe",
		SQL: "CREATE TABLE rollback_probe(id TEXT); INSERT INTO no_such_table VALUES(1);"})
	if err == nil {
		t.Fatal("bad migration unexpectedly succeeded")
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='rollback_probe'"); got != 0 {
		t.Fatalf("failed migration left partial table rollback_probe")
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM schema_migrations WHERE version=900"); got != 0 {
		t.Fatalf("failed migration recorded version 900")
	}
	// 同版本不同 SQL（校验和变化）必须被拒绝。
	if _, err := applyMigration(ctx, s.DB, migration{Version: 901, Name: "probe", SQL: "CREATE TABLE checksum_probe(id TEXT)"}); err != nil {
		t.Fatalf("apply probe migration: %v", err)
	}
	if _, err := applyMigration(ctx, s.DB, migration{Version: 901, Name: "probe", SQL: "CREATE TABLE checksum_probe(id TEXT, extra TEXT)"}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("changed migration SQL should mismatch, got err=%v", err)
	}
}

func TestR13LegacyDBMigrationAndBackfill(t *testing.T) {
	created1 := "2026-01-01T00:00:00Z"
	created2 := "2026-01-02T00:00:00Z"
	attempt1 := Attempt{ID: "legacy-att-1", CardID: "apple", LearnerID: "learner-early", Mode: "translate", Answer: "apple",
		Replays: 1, DurationMS: 1200, CreatedAt: "2026-02-01T10:00:00Z", Result: "correct", RuleVersion: 1}
	attempt2 := Attempt{ID: "legacy-att-2", CardID: "sunny", LearnerID: "", Mode: "dictation", Answer: "sunny", Hint: true,
		CreatedAt: "2026-02-02T10:00:00Z", Result: "assisted", RuleVersion: 2}
	attempt3 := Attempt{ID: "legacy-att-3", CardID: "happy", LearnerID: "ghost-learner", Mode: "translate", Answer: "happy",
		CreatedAt: "2026-02-03T10:00:00Z", Result: "incorrect", RuleVersion: 1}
	path := r13SeedLegacyDB(t, func(db *sql.DB) {
		r13SeedLearner(t, db, "learner-early", "legacy-owner", created1)
		r13SeedLearner(t, db, "learner-late", "legacy-owner", created2)
		for _, a := range []Attempt{attempt1, attempt2, attempt3} {
			if _, err := db.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES('legacy-owner','attempts',?,?)", a.ID, r13AttemptBody(t, a)); err != nil {
				t.Fatalf("seed legacy attempt: %v", err)
			}
		}
	})
	s := r13OpenPath(t, path)
	defer s.Close()

	if ok, _ := r13IndexExists(t, s.DB, "idx_attempts_owner_learner_time"); !ok {
		t.Fatal("expression index missing on legacy DB with valid JSON")
	}
	v1 := r13V2Row(t, s.DB, "legacy-owner", "legacy-att-1")
	if v1.LearnerID != "learner-early" || v1.Result != "correct" || v1.RuleVersion != 1 || v1.Answer != "apple" || v1.Replays != 1 || v1.DurationMS != 1200 {
		t.Fatalf("backfilled att-1 mismatch: %+v", v1)
	}
	if wantMS := mustParseAttemptTime(t, attempt1.CreatedAt).UnixMilli(); v1.CreatedMS != wantMS || v1.CreatedAt != attempt1.CreatedAt {
		t.Fatalf("att-1 created mapping: got %d/%q want %d", v1.CreatedMS, v1.CreatedAt, wantMS)
	}
	// 空 learnerId 历史记录按原默认归属（最早创建档案）回填，旧表 body 不变。
	v2 := r13V2Row(t, s.DB, "legacy-owner", "legacy-att-2")
	if v2.LearnerID != "learner-early" || v2.Hint != 1 || v2.Result != "assisted" || v2.RuleVersion != 2 {
		t.Fatalf("backfilled att-2 mismatch: %+v", v2)
	}
	var body2 string
	if err := s.QueryRow("SELECT body FROM user_records WHERE owner='legacy-owner' AND kind='attempts' AND id='legacy-att-2'").Scan(&body2); err != nil {
		t.Fatal(err)
	}
	var stored2 Attempt
	if err := json.Unmarshal([]byte(body2), &stored2); err != nil || stored2.LearnerID != "" {
		t.Fatalf("legacy att-2 body must stay untouched, got %+v err=%v", stored2, err)
	}
	// 未知归属：不进 v2、不删旧记录，计数落在 SkippedNoLearner。
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id='legacy-owner' AND id='legacy-att-3'"); got != 0 {
		t.Fatalf("unknown-learner attempt entered attempts_v2")
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner='legacy-owner' AND kind='attempts'"); got != 3 {
		t.Fatalf("legacy attempts count=%d want 3", got)
	}
	if s.backfill.Scanned != 3 || s.backfill.Inserted != 2 || s.backfill.SkippedNoLearner != 1 || s.backfill.Conflicts != 0 || s.backfill.InvalidJSON != 0 {
		t.Fatalf("backfill report mismatch: %+v", s.backfill)
	}
}

func mustParseAttemptTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("parse time %q: %v", value, err)
	}
	return parsed
}

func TestR13InvalidAttemptsJSONSkipsExpressionIndexOnly(t *testing.T) {
	valid := Attempt{ID: "json-valid-att", CardID: "apple", LearnerID: "learner-1", Mode: "translate", Answer: "apple",
		CreatedAt: "2026-02-01T10:00:00Z", Result: "correct", RuleVersion: 1}
	path := r13SeedLegacyDB(t, func(db *sql.DB) {
		r13SeedLearner(t, db, "learner-1", "json-owner", "2026-01-01T00:00:00Z")
		if _, err := db.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES('json-owner','attempts',?,?)", valid.ID, r13AttemptBody(t, valid)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES('json-owner','attempts','json-bad-att','{not json')"); err != nil {
			t.Fatal(err)
		}
	})
	s := r13OpenPath(t, path)
	defer s.Close()

	// 非法 JSON：服务仍可启动（迁移 1/2 已应用），仅表达式索引因门控跳过；数据不删不改。
	if ok, _ := r13IndexExists(t, s.DB, "idx_attempts_owner_learner_time"); ok {
		t.Fatal("expression index built despite invalid attempts JSON")
	}
	rows := r13MigrationRows(t, s.DB)
	if _, has3 := rows[3]; has3 {
		t.Fatalf("migration 3 recorded despite skip: %v", rows)
	}
	if s.migrations.InvalidAttemptsJSON != 1 {
		t.Fatalf("migration report invalid count=%d want 1 skipped=%v", s.migrations.InvalidAttemptsJSON, s.migrations.Skipped)
	}
	var badBody string
	if err := s.QueryRow("SELECT body FROM user_records WHERE owner='json-owner' AND kind='attempts' AND id='json-bad-att'").Scan(&badBody); err != nil {
		t.Fatalf("invalid legacy row missing (must not be deleted): %v", err)
	}
	if badBody != "{not json" {
		t.Fatalf("invalid legacy row altered: %q", badBody)
	}
	if s.backfill.InvalidJSON != 1 || s.backfill.Inserted != 1 {
		t.Fatalf("backfill report mismatch: %+v", s.backfill)
	}
	// 数据修复后再次运行迁移应补建索引。
	if _, err := s.Exec("UPDATE user_records SET body=? WHERE owner='json-owner' AND kind='attempts' AND id='json-bad-att'",
		r13AttemptBody(t, Attempt{ID: "json-bad-att", CardID: "apple", LearnerID: "learner-1", Mode: "translate", Answer: "apple", CreatedAt: "2026-02-01T11:00:00Z", Result: "correct", RuleVersion: 1})); err != nil {
		t.Fatal(err)
	}
	report, err := runMigrations(context.Background(), s.DB)
	if err != nil {
		t.Fatalf("runMigrations after JSON fix: %v", err)
	}
	if len(report.Applied) != 1 || report.Applied[0] != 3 {
		t.Fatalf("expected migration 3 applied after fix, got %+v", report)
	}
	if ok, _ := r13IndexExists(t, s.DB, "idx_attempts_owner_learner_time"); !ok {
		t.Fatal("expression index still missing after JSON fix")
	}
}

func TestR13BackfillBatchesCountsAndConflicts(t *testing.T) {
	s, _ := testStore(t)
	owner := "backfill-owner"
	r13SeedLearner(t, s.DB, "bf-learner", owner, "2026-01-01T00:00:00Z")
	base := Attempt{CardID: "apple", Mode: "translate", Answer: "apple", CreatedAt: "2026-03-01T09:00:00Z", Result: "correct", RuleVersion: 1}
	seedLegacy := func(id, learnerID string) {
		t.Helper()
		a := base
		a.ID, a.LearnerID = id, learnerID
		if _, err := s.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,'attempts',?,?)", owner, id, r13AttemptBody(t, a)); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	seedLegacy("bf-1", "bf-learner")
	seedLegacy("bf-2", "") // 空归属 -> 默认档案
	seedLegacy("bf-3", "bf-learner")
	seedLegacy("bf-4", "ghost") // 未知归属 -> 跳过
	// bf-5 已通过统一入口双写，回填应计 AlreadyPresent。
	a5 := base
	a5.ID, a5.LearnerID = "bf-5", "bf-learner"
	tx, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, inserted, err := insertAttemptTx(context.Background(), tx, owner, a5); err != nil || !inserted {
		tx.Rollback()
		t.Fatalf("pre-dual-write bf-5: inserted=%v err=%v", inserted, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	report, err := backfillAttemptsV2(context.Background(), s.DB, 2)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if report.Scanned != 5 || report.Inserted != 3 || report.AlreadyPresent != 1 || report.SkippedNoLearner != 1 || report.Conflicts != 0 || report.Batches < 3 {
		t.Fatalf("batch backfill counts mismatch: %+v", report)
	}
	// 重跑幂等：不再新增。
	report, err = backfillAttemptsV2(context.Background(), s.DB, 2)
	if err != nil {
		t.Fatal(err)
	}
	if report.Inserted != 0 || report.AlreadyPresent != 4 || report.SkippedNoLearner != 1 {
		t.Fatalf("backfill rerun counts mismatch: %+v", report)
	}
	// v2 与旧表人为分叉：回填计冲突且不覆盖任何一侧。
	if _, err := s.Exec("UPDATE attempts_v2 SET answer='tampered' WHERE owner_id=? AND id='bf-1'", owner); err != nil {
		t.Fatal(err)
	}
	report, err = backfillAttemptsV2(context.Background(), s.DB, 2)
	if err != nil {
		t.Fatal(err)
	}
	if report.Conflicts != 1 || report.Inserted != 0 {
		t.Fatalf("conflict backfill counts mismatch: %+v", report)
	}
	if got := r13V2Row(t, s.DB, owner, "bf-1").Answer; got != "tampered" {
		t.Fatalf("backfill overwrote diverged v2 row: answer=%q", got)
	}
}

func TestR13InsertAttemptTxIdempotentConflictAndLearnerGuard(t *testing.T) {
	s, _ := testStore(t)
	owner := "dual-owner"
	r13SeedLearner(t, s.DB, "dual-learner", owner, "2026-01-01T00:00:00Z")
	r13SeedLearner(t, s.DB, "dual-learner-2", owner, "2026-01-04T00:00:00Z")
	attempt := Attempt{ID: "dual-att-1", CardID: "apple", LearnerID: "dual-learner", Mode: "translate", Answer: "apple",
		Hint: true, Replays: 2, DurationMS: 900, CreatedAt: "2026-03-02T08:30:00Z", Result: "assisted", RuleVersion: 1}

	runTx := func(a Attempt, txOwner string) (Attempt, bool, error) {
		tx, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		stored, inserted, err := insertAttemptTx(context.Background(), tx, txOwner, a)
		if err != nil {
			tx.Rollback()
			return stored, inserted, err
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit insertAttemptTx: %v", err)
		}
		return stored, inserted, nil
	}

	stored, inserted, err := runTx(attempt, owner)
	if err != nil || !inserted || stored != attempt {
		t.Fatalf("first insert: stored=%+v inserted=%v err=%v", stored, inserted, err)
	}
	v2 := r13V2Row(t, s.DB, owner, attempt.ID)
	if v2.LearnerID != "dual-learner" || v2.Answer != "apple" || v2.Hint != 1 || v2.Replays != 2 || v2.DurationMS != 900 || v2.Result != "assisted" || v2.RuleVersion != 1 {
		t.Fatalf("v2 row mismatch: %+v", v2)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts'", owner); got != 1 {
		t.Fatalf("legacy count=%d want 1", got)
	}

	// 同 ID 同内容：幂等返回原记录，不新增。
	stored, inserted, err = runTx(attempt, owner)
	if err != nil || inserted || stored != attempt {
		t.Fatalf("idempotent reinsert: stored=%+v inserted=%v err=%v", stored, inserted, err)
	}
	// 同 ID 异内容：冲突，且两表原样。
	changed := attempt
	changed.Answer = "banana"
	if _, _, err := runTx(changed, owner); !errors.Is(err, errAttemptConflict) {
		t.Fatalf("differing duplicate: want errAttemptConflict, got %v", err)
	}
	if got := r13V2Row(t, s.DB, owner, attempt.ID).Answer; got != "apple" {
		t.Fatalf("conflict overwrote v2 answer=%q", got)
	}
	// 显式 learner 不属于 owner：拒绝且不写。
	badLearner := attempt
	badLearner.ID = "dual-att-bad-learner"
	badLearner.LearnerID = "no-such-learner"
	if _, _, err := runTx(badLearner, owner); !errors.Is(err, errAttemptLearnerNotFound) {
		t.Fatalf("foreign learner: want errAttemptLearnerNotFound, got %v", err)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts' AND id='dual-att-bad-learner'", owner); got != 0 {
		t.Fatalf("foreign-learner attempt written to legacy table")
	}
	// 空 learnerId + owner 有默认档案：v2 落默认档案，旧 body 仍为空（与 GET attempts 历史过滤口径一致）。
	emptyLearner := attempt
	emptyLearner.ID = "dual-att-empty"
	emptyLearner.LearnerID = ""
	if _, inserted, err := runTx(emptyLearner, owner); err != nil || !inserted {
		t.Fatalf("empty learner insert: inserted=%v err=%v", inserted, err)
	}
	if got := r13V2Row(t, s.DB, owner, "dual-att-empty").LearnerID; got != "dual-learner" {
		t.Fatalf("empty learner v2 learner=%q want default dual-learner", got)
	}
	// owner="" 旧全局路径：只写全局 attempts 表，不进 attempts_v2（无租户键无法归属）。
	rootAttempt := attempt
	rootAttempt.ID = "dual-att-root"
	rootAttempt.LearnerID = ""
	if _, inserted, err := runTx(rootAttempt, ""); err != nil || !inserted {
		t.Fatalf("root insert: inserted=%v err=%v", inserted, err)
	}
	var rootStored Attempt
	if err := s.get("attempts", "dual-att-root", &rootStored); err != nil {
		t.Fatalf("root legacy attempt missing: %v", err)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=''"); got != 0 {
		t.Fatalf("root attempt leaked into attempts_v2: %d", got)
	}
}

func TestR13SaveAttemptDualWritesAndV2Conflict(t *testing.T) {
	s, _ := testStore(t)
	owner := "save-dual-owner"
	r13SeedLearner(t, s.DB, "save-learner", owner, "2026-01-01T00:00:00Z")
	scoped := s.scope(owner)
	card := seedCards[0]
	if err := scoped.put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	attempt := Attempt{ID: "save-att-1", CardID: card.ID, LearnerID: "save-learner", Mode: "translate", Answer: "apple",
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	saved, err := scoped.saveAttempt(attempt)
	if err != nil {
		t.Fatalf("saveAttempt: %v", err)
	}
	if saved.Result != "correct" || saved.RuleVersion != gradingRuleVersionV2 {
		t.Fatalf("graded attempt mismatch: %+v", saved)
	}
	v2 := r13V2Row(t, s.DB, owner, attempt.ID)
	if v2.Result != "correct" || v2.RuleVersion != gradingRuleVersionV2 || v2.LearnerID != "save-learner" || v2.CardID != card.ID || v2.Mode != "translate" || v2.Answer != "apple" {
		t.Fatalf("saveAttempt v2 mismatch: %+v", v2)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts'", owner); got != 1 {
		t.Fatalf("legacy attempts=%d want 1", got)
	}
	// 兼容口径（R01 离线重试语义）：同 ID 重试在判分前命中已存记录，返回原记录、不重判、不新增。
	retry := attempt
	retry.Answer = "wrong"
	again, err := scoped.saveAttempt(retry)
	if err != nil || again.Result != "correct" {
		t.Fatalf("legacy retry semantics changed: %+v err=%v", again, err)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=?", owner); got != 1 {
		t.Fatalf("retry duplicated v2 rows: %d", got)
	}
	// v2-only 分叉（旧表无记录、v2 有异内容记录）：统一入口冲突拒绝，旧表不留半写。
	if _, err := s.Exec(`INSERT INTO attempts_v2(owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, owner, "save-att-diverged", "save-learner", card.ID, "translate", "other", 0, 0, 0, 0, "incorrect", 2, attempt.CreatedAt, 0); err != nil {
		t.Fatalf("seed diverged v2: %v", err)
	}
	diverged := attempt
	diverged.ID = "save-att-diverged"
	diverged.CreatedAt = attempt.CreatedAt
	if _, err := scoped.saveAttempt(diverged); !errors.Is(err, errAttemptConflict) {
		t.Fatalf("v2 diverged saveAttempt: want conflict, got %v", err)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts' AND id='save-att-diverged'", owner); got != 0 {
		t.Fatalf("conflicting saveAttempt left legacy half-write")
	}
}

func TestR13AnswerPracticeDualWrites(t *testing.T) {
	s, author, _ := accountServer(t)
	user := registerAccount(t, author, "r13_practice_author")
	card := seedCards[0]
	if err := s.scope(user.ID).put("cards", card.ID, card); err != nil {
		t.Fatal(err)
	}
	config := practiceConfig{Title: "R13双写练习", CollectionID: "all", Scope: "all", Selection: "manual",
		CardIDs: []string{card.ID}, Counts: map[string]int{"translate": 1}}
	preview := expectPractice[testPracticePreview](t, author, "POST", "/api/practice-papers/preview", config, 200)
	input := practiceCreateInput{Config: config, Questions: preview.Questions, PreviewHash: preview.PreviewHash, RequestID: randomID()}
	run := expectPractice[practiceRunView](t, author, "POST", "/api/practice-papers", input, 201)
	if run.Question == nil || run.Question.Mode != "translate" {
		t.Fatalf("unexpected first question: %+v", run.Question)
	}
	position := 0
	answerInput := practiceAnswerInput{Position: &position, Answer: card.Word, DurationMS: 100, Replays: 1}
	reply := expectPractice[testPracticeAnswerResult](t, author, "POST", "/api/practice-runs/"+run.ID+"/answers", answerInput, 200)
	if reply.Feedback.Result != "correct" {
		t.Fatalf("unexpected feedback: %+v", reply.Feedback)
	}
	learnerID := restoreSafetyLearnerID(t, s, user.ID)
	legacyCount := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts'", user.ID)
	v2Count := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=?", user.ID)
	if legacyCount != 1 || v2Count != 1 {
		t.Fatalf("practice dual-write counts legacy=%d v2=%d want 1/1", legacyCount, v2Count)
	}
	var legacy Attempt
	if err := s.scope(user.ID).get("attempts", func() string {
		var id string
		if err := s.QueryRow("SELECT id FROM attempts_v2 WHERE owner_id=?", user.ID).Scan(&id); err != nil {
			t.Fatalf("v2 id lookup: %v", err)
		}
		return id
	}(), &legacy); err != nil {
		t.Fatalf("read legacy practice attempt: %v", err)
	}
	v2 := r13V2Row(t, s.DB, user.ID, legacy.ID)
	if v2.LearnerID != learnerID || legacy.LearnerID != learnerID || v2.CardID != legacy.CardID || v2.Mode != legacy.Mode ||
		v2.Answer != legacy.Answer || v2.Result != legacy.Result || v2.RuleVersion != legacy.RuleVersion ||
		v2.DurationMS != legacy.DurationMS || v2.Replays != legacy.Replays || v2.CreatedAt != legacy.CreatedAt {
		t.Fatalf("practice legacy/v2 mismatch legacy=%+v v2=%+v learner=%s", legacy, v2, learnerID)
	}
	if v2.Result != "correct" {
		t.Fatalf("practice v2 result=%q want correct", v2.Result)
	}
	// 重复提交同一位置：不新增任何一侧。
	expectPractice[testPracticeAnswerResult](t, author, "POST", "/api/practice-runs/"+run.ID+"/answers", answerInput, 200)
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=?", user.ID); got != 1 {
		t.Fatalf("practice replay duplicated v2: %d", got)
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts'", user.ID); got != 1 {
		t.Fatalf("practice replay duplicated legacy: %d", got)
	}
}

func TestR13RestoreDualWritesIdempotentAndConflict409(t *testing.T) {
	s, _ := testStore(t)
	owner := "restore-dual-owner"
	r13SeedLearner(t, s.DB, "restore-learner", owner, "2026-01-01T00:00:00Z")
	scoped := s.scope(owner)
	mux := http.NewServeMux()
	scoped.routes(mux)
	post := func(payload map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/restore", bytes.NewReader(raw)))
		return rec
	}
	payload := func(cardID, answer string) map[string]any {
		return map[string]any{
			"version": 1,
			"cards":   []Card{{ID: cardID, Word: "cat", Meaning: "猫", Type: "word"}},
			"attempts": []Attempt{{ID: "restore-att-1", CardID: "r13-restore-card", LearnerID: "restore-learner", Mode: "translate",
				Answer: answer, Result: "correct", RuleVersion: 1, CreatedAt: "2026-03-03T10:00:00Z"}},
		}
	}
	rec := post(payload("r13-restore-card", "cat"))
	if rec.Code != http.StatusOK {
		t.Fatalf("restore dual-write: %d %s", rec.Code, rec.Body.String())
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='attempts'", owner); got != 1 {
		t.Fatalf("restore legacy attempts=%d want 1", got)
	}
	v2 := r13V2Row(t, s.DB, owner, "restore-att-1")
	if v2.Answer != "cat" || v2.Result != "correct" || v2.RuleVersion != 1 || v2.LearnerID != "restore-learner" {
		t.Fatalf("restore v2 mismatch: %+v", v2)
	}
	// 同内容重复导入：200 幂等（R01 保留语义），计数不变。
	rec = post(payload("r13-restore-card", "cat"))
	if rec.Code != http.StatusOK {
		t.Fatalf("restore idempotent repeat: %d %s", rec.Code, rec.Body.String())
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM attempts_v2 WHERE owner_id=?", owner); got != 1 {
		t.Fatalf("restore repeat duplicated v2: %d", got)
	}
	// 同 ID 异内容：409 且整批回滚（新卡片也不落库、原记录不变）。
	conflictPayload := payload("r13-restore-card-2", "dog")
	conflictPayload["cards"] = []Card{{ID: "r13-restore-card", Word: "cat", Meaning: "猫", Type: "word"}, {ID: "r13-restore-card-2", Word: "dog", Meaning: "狗", Type: "word"}}
	rec = post(conflictPayload)
	if rec.Code != http.StatusConflict {
		t.Fatalf("restore differing duplicate: want 409 got %d %s", rec.Code, rec.Body.String())
	}
	if got := r13Count(t, s.DB, "SELECT COUNT(*) FROM user_records WHERE owner=? AND kind='cards' AND id='r13-restore-card-2'", owner); got != 0 {
		t.Fatalf("conflicting restore left partial card write")
	}
	if got := r13V2Row(t, s.DB, owner, "restore-att-1").Answer; got != "cat" {
		t.Fatalf("conflicting restore overwrote attempt answer=%q", got)
	}
}

func TestR13ForeignKeysEnabledOnlyWhenCheckClean(t *testing.T) {
	// 干净库：启用 FK 且孤儿行被拒。
	s, _ := testStore(t)
	if !s.foreignKeysEnabled {
		t.Fatalf("clean DB should enable foreign keys, note=%q violations=%d", s.foreignKeyNote, s.foreignKeyViolations)
	}
	var fk int
	if err := s.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("PRAGMA foreign_keys=%d err=%v want 1", fk, err)
	}
	if _, err := s.Exec(`INSERT INTO attempts_v2(owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms)
		VALUES('ghost-owner','fk-orphan','ghost-learner','apple','translate','apple',0,0,0,0,'correct',2,'2026-03-01T00:00:00Z',0)`); err == nil {
		t.Fatal("orphan attempts_v2 row accepted with FK enabled")
	}
	s.Close()

	// 存量孤儿（disabled_family_users 指向不存在用户）：不强行启用，原因可查。
	path := r13SeedLegacyDB(t, func(db *sql.DB) {
		if _, err := db.Exec("INSERT INTO disabled_family_users(user_id) VALUES('ghost-user')"); err != nil {
			t.Fatal(err)
		}
	})
	dirty := r13OpenPath(t, path)
	defer dirty.Close()
	if dirty.foreignKeysEnabled {
		t.Fatal("foreign keys enabled despite dirty foreign_key_check")
	}
	if dirty.foreignKeyViolations < 1 {
		t.Fatalf("expected recorded FK violations, got %d note=%q", dirty.foreignKeyViolations, dirty.foreignKeyNote)
	}
	if err := dirty.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 0 {
		t.Fatalf("dirty DB PRAGMA foreign_keys=%d err=%v want 0", fk, err)
	}
	// DDL 结构仍声明复合外键（后续数据修复后可在重启时启用）。
	if ok, sqlText := r13IndexExists(t, dirty.DB, "idx_attempts_v2_learner_time"); !ok {
		t.Fatalf("attempts_v2 index missing on dirty DB: %q", sqlText)
	}
	var tableSQL string
	if err := dirty.QueryRow("SELECT sql FROM sqlite_master WHERE type='table' AND name='attempts_v2'").Scan(&tableSQL); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tableSQL, "FOREIGN KEY(owner_id,learner_id) REFERENCES learners(user_id,id)") {
		t.Fatalf("attempts_v2 DDL missing composite FK: %s", tableSQL)
	}
}
