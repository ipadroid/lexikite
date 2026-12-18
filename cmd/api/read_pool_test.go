package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func readPoolPragma(t *testing.T, db *sql.DB, name string) int {
	t.Helper()
	var v int
	if err := db.QueryRowContext(context.Background(), "PRAGMA "+name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func TestReadPoolPragmasAndReadOnly(t *testing.T) {
	t.Setenv("WORDY_SQLITE_READERS", "2")
	s, _ := testStore(t)
	if s.readDB == nil {
		t.Fatal("read pool not opened with WORDY_SQLITE_READERS=2")
	}
	if got := s.readDB.Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("reader MaxOpenConnections=%d, want 2", got)
	}
	if got := s.DB.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("writer MaxOpenConnections=%d, want 1 (invariant)", got)
	}
	if v := readPoolPragma(t, s.readDB, "busy_timeout"); v != 5000 {
		t.Fatalf("busy_timeout=%d, want 5000", v)
	}
	if v := readPoolPragma(t, s.readDB, "cache_size"); v != -4096 {
		t.Fatalf("cache_size=%d, want -4096", v)
	}
	if v := readPoolPragma(t, s.readDB, "query_only"); v != 1 {
		t.Fatalf("query_only=%d, want 1", v)
	}
	if v := readPoolPragma(t, s.readDB, "foreign_keys"); v != 1 {
		t.Fatalf("foreign_keys=%d, want 1 on reader", v)
	}
	// 读者不可写：mode=ro + query_only 双重拒绝。
	if _, err := s.reader().ExecContext(context.Background(),
		"INSERT INTO cards(id,body) VALUES(?,?)", "reader-write-probe", "{}"); err == nil {
		t.Fatal("write on read pool unexpectedly succeeded")
	}
	// scope 继承同一读池。
	scoped := s.scope("pool-owner")
	if scoped.reader() != s.readDB {
		t.Fatal("scoped store does not inherit root read pool")
	}
	if scoped.rootStore() != s {
		t.Fatal("scoped store root mismatch")
	}
}

func TestReadersZeroFallsBackToSingleConnection(t *testing.T) {
	t.Setenv("WORDY_SQLITE_READERS", "0")
	s, _ := testStore(t)
	if s.readDB != nil {
		t.Fatal("WORDY_SQLITE_READERS=0 must disable read pool")
	}
	if s.reader() != s.DB {
		t.Fatal("reader() must fall back to write DB when readers disabled")
	}
	// 回退后 listRead 仍可用（走写池）。
	if err := s.scope("zero-owner").put("cards", "zero-card", Card{ID: "zero-card", Word: "zero", Meaning: "零", Type: "word"}); err != nil {
		t.Fatal(err)
	}
	vals, err := s.scope("zero-owner").listRead(context.Background(), "cards")
	if err != nil || len(vals) != 1 {
		t.Fatalf("listRead fallback: %d rows, %v", len(vals), err)
	}
}

func TestReadersClampAndInvalidDefault(t *testing.T) {
	t.Setenv("WORDY_SQLITE_READERS", "99")
	if got := sqliteReadersFromEnv(); got != 4 {
		t.Fatalf("WORDY_SQLITE_READERS=99 -> %d, want clamp 4", got)
	}
	t.Setenv("WORDY_SQLITE_READERS", "not-a-number")
	if got := sqliteReadersFromEnv(); got != 2 {
		t.Fatalf("invalid WORDY_SQLITE_READERS -> %d, want default 2", got)
	}
	t.Setenv("WORDY_SQLITE_READERS", "-3")
	if got := sqliteReadersFromEnv(); got != 2 {
		t.Fatalf("negative WORDY_SQLITE_READERS -> %d, want default 2", got)
	}
}

func TestReaderReadsCommittedDuringLongWriteTx(t *testing.T) {
	t.Setenv("WORDY_SQLITE_READERS", "2")
	s, _ := testStore(t)
	ctx := context.Background()
	owner := "long-tx-owner"
	if err := s.scope(owner).put("cards", "committed", Card{ID: "committed", Word: "a", Meaning: "甲", Type: "word"}); err != nil {
		t.Fatal(err)
	}
	// 长写事务：同一 goroutine 内开启并保持未提交（确定性编排，不用 sleep）。
	// 写池单连接被该事务占用；若 listRead 误走写池将阻塞/超时，读者应立即读到已提交数据。
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	body, _ := json.Marshal(Card{ID: "uncommitted", Word: "b", Meaning: "乙", Type: "word"})
	if _, err := tx.Exec("INSERT INTO user_records(owner,kind,id,body) VALUES(?,?,?,?)",
		owner, "cards", "uncommitted", string(body)); err != nil {
		t.Fatal(err)
	}
	vals, err := s.scope(owner).listRead(ctx, "cards")
	if err != nil {
		t.Fatalf("reader blocked by long write tx: %v", err)
	}
	if len(vals) != 1 || !strings.Contains(string(vals[0]), "committed") {
		t.Fatalf("reader must see only committed data during write tx, got %s", vals)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	vals, err = s.scope(owner).listRead(ctx, "cards")
	if err != nil || len(vals) != 2 {
		t.Fatalf("reader after commit: %d rows, %v", len(vals), err)
	}
}

func TestReadPoolReopenAfterClose(t *testing.T) {
	t.Setenv("WORDY_SQLITE_READERS", "2")
	path := filepath.Join(t.TempDir(), "reopen.db")
	s, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("first close: %v", err)
	}
	s2, err := openStore(path)
	if err != nil {
		t.Fatalf("reopen after read-pool close: %v", err)
	}
	defer s2.Close()
	if s2.readDB == nil {
		t.Fatal("read pool not reopened")
	}
	vals, err := s2.scope("@public").listRead(context.Background(), "cards")
	if err != nil || len(vals) == 0 {
		t.Fatalf("reopened reader list: %d, %v", len(vals), err)
	}
}
