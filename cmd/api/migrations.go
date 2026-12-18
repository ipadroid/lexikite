package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// exprIndexMigrationVersion 为 attempts 表达式索引迁移编号；其执行受存量 JSON 合法性门控（见 runMigrations）。
const exprIndexMigrationVersion = 3

type migration struct {
	Version int
	Name    string
	SQL     string
}

type migrationReport struct {
	Applied             []int
	Skipped             []string
	InvalidAttemptsJSON int
}

// loadMigrations 读取 embed 的固定 SQL 文件并按编号排序；文件名形如 0001_name.sql。
func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		prefix, _, found := strings.Cut(entry.Name(), "_")
		if !found {
			return nil, fmt.Errorf("migration file %q missing version prefix", entry.Name())
		}
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return nil, fmt.Errorf("migration file %q version parse: %w", entry.Name(), err)
		}
		data, err := migrationFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{Version: version, Name: strings.TrimSuffix(entry.Name(), ".sql"), SQL: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

func migrationChecksum(sqlText string) string {
	digest := sha256.Sum256([]byte(sqlText))
	return hex.EncodeToString(digest[:])
}

// applyMigration 在独立事务内执行一条迁移：已应用则校验 checksum（不一致拒绝），
// 未应用则执行 SQL 并同事务登记；任一步失败整条回滚且不登记版本。返回是否本次实际应用。
func applyMigration(ctx context.Context, db *sql.DB, m migration) (bool, error) {
	checksum := migrationChecksum(m.SQL)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT checksum FROM schema_migrations WHERE version=?", m.Version).Scan(&existing)
	if err == nil {
		if existing != checksum {
			return false, fmt.Errorf("migration %d (%s) checksum mismatch: database=%s embedded=%s", m.Version, m.Name, existing, checksum)
		}
		return false, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
		return false, fmt.Errorf("migration %d (%s): %w", m.Version, m.Name, err)
	}
	appliedAt := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,name,checksum,applied_at) VALUES(?,?,?,?)", m.Version, m.Name, checksum, appliedAt); err != nil {
		return false, fmt.Errorf("migration %d (%s) record: %w", m.Version, m.Name, err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("migration %d (%s) commit: %w", m.Version, m.Name, err)
	}
	return true, nil
}

// countInvalidAttemptsJSON 统计 kind='attempts' 且 body 非合法 JSON 的存量行数（仅门控计数，不删除不修改）。
func countInvalidAttemptsJSON(ctx context.Context, db *sql.DB) (int, error) {
	var hasTable int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='user_records'").Scan(&hasTable)
	if err != nil {
		return 0, err
	}
	if hasTable == 0 {
		return 0, nil
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_records WHERE kind='attempts' AND json_valid(body)=0").Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// runMigrations 在基线初始化之后、HTTP 就绪之前执行：建 schema_migrations 框架表，
// 逐条按编号应用迁移。表达式索引迁移在存量 attempts JSON 不全合法时跳过（不登记版本，修复后重启补建）。
func runMigrations(ctx context.Context, db *sql.DB) (migrationReport, error) {
	var report migrationReport
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations(
		version INTEGER PRIMARY KEY,name TEXT NOT NULL,checksum TEXT NOT NULL,applied_at TEXT NOT NULL)`); err != nil {
		return report, fmt.Errorf("schema_migrations bootstrap: %w", err)
	}
	var jsonOK int
	if err := db.QueryRowContext(ctx, "SELECT json_valid('{\"probe\":1}')").Scan(&jsonOK); err != nil {
		return report, fmt.Errorf("sqlite JSON functions unavailable: %w", err)
	}
	if jsonOK != 1 {
		return report, fmt.Errorf("sqlite JSON functions unavailable: json_valid probe returned %d", jsonOK)
	}
	invalid, err := countInvalidAttemptsJSON(ctx, db)
	if err != nil {
		return report, fmt.Errorf("attempts JSON validation: %w", err)
	}
	report.InvalidAttemptsJSON = invalid
	migrations, err := loadMigrations()
	if err != nil {
		return report, err
	}
	for _, m := range migrations {
		if m.Version == exprIndexMigrationVersion && invalid > 0 {
			report.Skipped = append(report.Skipped, fmt.Sprintf("migration %d (%s): skipped, %d attempts row(s) have invalid JSON (data left untouched)", m.Version, m.Name, invalid))
			continue
		}
		applied, err := applyMigration(ctx, db, m)
		if err != nil {
			return report, err
		}
		if applied {
			report.Applied = append(report.Applied, m.Version)
		}
	}
	return report, nil
}
