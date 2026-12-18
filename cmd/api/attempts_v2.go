package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// R13：attempts 双写统一入口与存量回填（第一步）+ 读取切换与复习状态投影维护（第二步，
// 读取口径见 attempts_read.go，投影维护见 review_projection.go maintainReviewProjectionTx）。

var (
	errAttemptConflict         = errors.New("答题记录冲突：同 ID 已存在不同内容")
	errAttemptLearnerNotFound  = errors.New("学习档案不存在或不属于当前家庭")
	errAttemptRecordUnreadable = errors.New("已存答题记录不可读")
)

// attemptV2Values 为 attempts_v2 一行（不含恒 NULL 的 card_revision）的 Go 表示，兼作内容比较基准。
type attemptV2Values struct {
	OwnerID     string
	ID          string
	LearnerID   string
	CardID      string
	Mode        string
	Answer      string
	Hint        int
	Revealed    int
	Replays     int
	DurationMS  int64
	Result      string
	RuleVersion int
	CreatedAt   string
	CreatedMS   int64
}

type backfillReport struct {
	Scanned          int
	Inserted         int
	AlreadyPresent   int
	Conflicts        int
	SkippedNoLearner int
	InvalidJSON      int
	BadTimestamp     int
	Batches          int
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func attemptCreatedMS(attempt Attempt) (int64, error) {
	parsed, err := time.Parse(time.RFC3339Nano, attempt.CreatedAt)
	if err != nil {
		return 0, fmt.Errorf("invalid attempt createdAt %q: %w", attempt.CreatedAt, err)
	}
	return parsed.UnixMilli(), nil
}

// deriveAttemptV2Values 由 Attempt 派生 v2 行（learnerID 为已解析的归属档案）。
func deriveAttemptV2Values(owner string, attempt Attempt, learnerID string) (attemptV2Values, error) {
	createdMS, err := attemptCreatedMS(attempt)
	if err != nil {
		return attemptV2Values{}, err
	}
	return attemptV2Values{
		OwnerID: owner, ID: attempt.ID, LearnerID: learnerID, CardID: attempt.CardID,
		Mode: attempt.Mode, Answer: attempt.Answer, Hint: boolToInt(attempt.Hint), Revealed: boolToInt(attempt.Revealed),
		Replays: attempt.Replays, DurationMS: attempt.DurationMS, Result: attempt.Result,
		RuleVersion: attempt.RuleVersion, CreatedAt: attempt.CreatedAt, CreatedMS: createdMS,
	}, nil
}

// resolveAttemptLearnerTx 解析作答归属档案：显式 learnerId 必须属于 owner 家庭（否则拒绝）；
// 为空时回退该家庭最早创建的档案（与 GET /api/attempts 历史空归属口径一致）；家庭无档案时返回空。
func resolveAttemptLearnerTx(ctx context.Context, tx *sql.Tx, owner string, learnerID string) (string, error) {
	learnerID = strings.TrimSpace(learnerID)
	if learnerID != "" {
		var one int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM learners WHERE user_id=? AND id=?", owner, learnerID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: owner=%s learner=%s", errAttemptLearnerNotFound, owner, learnerID)
		}
		if err != nil {
			return "", err
		}
		return learnerID, nil
	}
	var id string
	err := tx.QueryRowContext(ctx, "SELECT id FROM learners WHERE user_id=? ORDER BY created_at ASC,id ASC LIMIT 1", owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// normalizeLearner 将空 learnerId 视为已解析归属（用于与存量记录做内容比较）。
func normalizeLearner(attempt Attempt, learnerID string) Attempt {
	if attempt.LearnerID == "" {
		attempt.LearnerID = learnerID
	}
	return attempt
}

type rowScanner interface{ Scan(dest ...any) error }

func scanAttemptV2Row(scanner rowScanner) (attemptV2Values, error) {
	var v attemptV2Values
	err := scanner.Scan(&v.OwnerID, &v.ID, &v.LearnerID, &v.CardID, &v.Mode, &v.Answer, &v.Hint, &v.Revealed,
		&v.Replays, &v.DurationMS, &v.Result, &v.RuleVersion, &v.CreatedAt, &v.CreatedMS)
	return v, err
}

func getAttemptV2Tx(ctx context.Context, tx *sql.Tx, owner, id string) (attemptV2Values, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms
		FROM attempts_v2 WHERE owner_id=? AND id=?`, owner, id)
	v, err := scanAttemptV2Row(row)
	if errors.Is(err, sql.ErrNoRows) {
		return v, false, nil
	}
	if err != nil {
		return v, false, err
	}
	return v, true, nil
}

func insertAttemptV2Tx(ctx context.Context, tx *sql.Tx, v attemptV2Values) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO attempts_v2(owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,card_revision,created_at,created_ms)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,NULL,?,?)`,
		v.OwnerID, v.ID, v.LearnerID, v.CardID, v.Mode, v.Answer, v.Hint, v.Revealed, v.Replays, v.DurationMS, v.Result, v.RuleVersion, v.CreatedAt, v.CreatedMS)
	return err
}

// insertAttemptTx 是 attempts 唯一双写入口：在调用方同一事务内写旧表（user_records 或旧全局 attempts）
// 与 attempts_v2。返回（已存记录, 是否本次新增旧表行, 错误）。
//
// 幂等/冲突语义（与 R01 兼容）：
//   - 同 ID 同内容（含空 learnerId 按家庭默认档案归一后比较）→ 返回已存原记录，inserted=false，不重判、不覆盖。保留 R01“重复导入保留原记录”口径。
//   - 同 ID 异内容（旧表或 v2 任一侧与新内容不一致）→ errAttemptConflict，调用方回滚整事务、不得留半写；HTTP 层映射 409。R01 旧版 INSERT OR IGNORE 的“无声忽略异内容重复”不再沿用，改为显式冲突。
//   - 显式 learnerId 不属于 owner → errAttemptLearnerNotFound（在任何写入前校验）。
//   - owner="" 为旧全局（无租户）路径：无 owner/learner 键可归属 v2，仅写旧全局 attempts 表（存量回填也只处理 user_records）。
//   - owner 非空但家庭尚无任何档案且作答 learnerId 为空：无合法 v2 归属 → 仅写旧表（保持既有无档案作用域调用兼容），v2 待回填/切换阶段处理并在报告中声明。
func insertAttemptTx(ctx context.Context, tx *sql.Tx, owner string, attempt Attempt) (Attempt, bool, error) {
	if attempt.ID == "" {
		return attempt, false, errors.New("答题记录无效：缺少 ID")
	}
	if owner == "" {
		var body string
		err := tx.QueryRowContext(ctx, "SELECT body FROM attempts WHERE id=?", attempt.ID).Scan(&body)
		if err == nil {
			var previous Attempt
			if jsonErr := json.Unmarshal([]byte(body), &previous); jsonErr != nil {
				return attempt, false, fmt.Errorf("%w: %v (%w)", errAttemptConflict, errAttemptRecordUnreadable, jsonErr)
			}
			if previous != attempt {
				return previous, false, errAttemptConflict
			}
			return previous, false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return attempt, false, err
		}
		encoded, err := json.Marshal(attempt)
		if err != nil {
			return attempt, false, err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO attempts(id,body) VALUES(?,?)", attempt.ID, string(encoded)); err != nil {
			return attempt, false, err
		}
		return attempt, true, nil
	}

	learnerID, err := resolveAttemptLearnerTx(ctx, tx, owner, attempt.LearnerID)
	if err != nil {
		return attempt, false, err
	}
	incoming := normalizeLearner(attempt, learnerID)

	var legacyBody string
	legacyErr := tx.QueryRowContext(ctx, "SELECT body FROM user_records WHERE owner=? AND kind='attempts' AND id=?", owner, attempt.ID).Scan(&legacyBody)
	legacyExists := legacyErr == nil
	if !legacyExists && !errors.Is(legacyErr, sql.ErrNoRows) {
		return attempt, false, legacyErr
	}
	var legacyAttempt Attempt
	if legacyExists {
		if err := json.Unmarshal([]byte(legacyBody), &legacyAttempt); err != nil {
			return attempt, false, fmt.Errorf("%w: %v (%w)", errAttemptConflict, errAttemptRecordUnreadable, err)
		}
	}
	existingV2, v2Exists, err := getAttemptV2Tx(ctx, tx, owner, attempt.ID)
	if err != nil {
		return attempt, false, err
	}
	// 内容比较：旧表行与新内容（归一空 learner 后）必须一致；v2 行与按新内容派生的行必须一致。
	if legacyExists && normalizeLearner(legacyAttempt, learnerID) != incoming {
		return legacyAttempt, false, errAttemptConflict
	}
	if v2Exists {
		expected, err := deriveAttemptV2Values(owner, incoming, learnerID)
		if err != nil {
			return attempt, false, err
		}
		if expected != existingV2 {
			return legacyAttempt, false, errAttemptConflict
		}
	}
	if legacyExists && v2Exists {
		return legacyAttempt, false, nil
	}
	if legacyExists {
		// 仅旧表存在（回填未覆盖）：同内容时补写 v2（有合法归属才写），不计新增。
		// 投影：该行首次进入 v2 时确保投影行存在（重放该 pair 历史，不重复 apply 已存行）。
		if learnerID != "" {
			expected, err := deriveAttemptV2Values(owner, incoming, learnerID)
			if err != nil {
				return attempt, false, err
			}
			if err := insertAttemptV2Tx(ctx, tx, expected); err != nil {
				return attempt, false, err
			}
			if err := maintainReviewProjectionTx(ctx, tx, owner, learnerID, incoming); err != nil {
				return attempt, false, err
			}
		}
		return legacyAttempt, false, nil
	}
	encoded, err := json.Marshal(attempt)
	if err != nil {
		return attempt, false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO user_records(owner,kind,id,body) VALUES(?,'attempts',?,?)", owner, attempt.ID, string(encoded)); err != nil {
		return attempt, false, err
	}
	if v2Exists {
		// 仅 v2 存在且同内容：旧表补写（自愈），不计新增；投影确保存在（重放，不重复 apply）。
		if learnerID != "" {
			if err := maintainReviewProjectionTx(ctx, tx, owner, learnerID, incoming); err != nil {
				return attempt, false, err
			}
		}
		return attempt, false, nil
	}
	if learnerID != "" {
		expected, err := deriveAttemptV2Values(owner, incoming, learnerID)
		if err != nil {
			return attempt, false, err
		}
		if err := insertAttemptV2Tx(ctx, tx, expected); err != nil {
			return attempt, false, err
		}
		// R13 第二步：新 attempt 与双写同事务维护复习状态投影（双版本分行）；
		// 乱序旧时间戳由 maintain 内部全历史重放该 pair，不直接覆盖状态。
		if err := maintainReviewProjectionTx(ctx, tx, owner, learnerID, incoming); err != nil {
			return attempt, false, err
		}
	}
	// R13 第三步：仅“本次新增”在双写同事务内记一条 sync change（body 为归一化行，
	// learner_id 为解析后归属）；幂等重放与自愈路径（inserted=false）不重复记。
	normalizedBody, err := json.Marshal(incoming)
	if err != nil {
		return attempt, false, err
	}
	if _, _, err := recordSyncChangeTx(ctx, tx, owner, "attempts", attempt.ID, normalizedBody, learnerID); err != nil {
		return attempt, false, err
	}
	return attempt, true, nil
}

// backfillAttemptsV2 按 (owner,id) keyset 分批把存量 user_records attempts 回填到 attempts_v2。
// 每批一个事务；只读旧表、只写 v2：保留 result/rule_version/created_at 原值，不重判、不修改旧行；
// 非法 JSON、未知/无归属、时间不可解析的行计数跳过（不删数据）；与已存 v2 内容不一致计冲突且不覆盖。
func backfillAttemptsV2(ctx context.Context, db *sql.DB, batchSize int) (backfillReport, error) {
	var report backfillReport
	if batchSize <= 0 {
		batchSize = 500
	}
	defaultCache := map[string]string{}
	defaultKnown := map[string]bool{}
	resolveBackfillLearner := func(tx *sql.Tx, owner, learnerID string) (string, bool, error) {
		learnerID = strings.TrimSpace(learnerID)
		if learnerID != "" {
			var one int
			err := tx.QueryRowContext(ctx, "SELECT 1 FROM learners WHERE user_id=? AND id=?", owner, learnerID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return "", false, nil
			}
			if err != nil {
				return "", false, err
			}
			return learnerID, true, nil
		}
		if defaultKnown[owner] {
			id := defaultCache[owner]
			return id, id != "", nil
		}
		var id string
		err := tx.QueryRowContext(ctx, "SELECT id FROM learners WHERE user_id=? ORDER BY created_at ASC,id ASC LIMIT 1", owner).Scan(&id)
		defaultKnown[owner] = true
		if errors.Is(err, sql.ErrNoRows) {
			defaultCache[owner] = ""
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		defaultCache[owner] = id
		return id, true, nil
	}

	type legacyRow struct{ owner, id, body string }
	lastOwner, lastID := "", ""
	for {
		rows, err := db.QueryContext(ctx, `SELECT owner,id,body FROM user_records
			WHERE kind='attempts' AND (owner>? OR (owner=? AND id>?)) ORDER BY owner ASC,id ASC LIMIT ?`,
			lastOwner, lastOwner, lastID, batchSize)
		if err != nil {
			return report, err
		}
		var batch []legacyRow
		for rows.Next() {
			var row legacyRow
			if err := rows.Scan(&row.owner, &row.id, &row.body); err != nil {
				rows.Close()
				return report, err
			}
			batch = append(batch, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return report, err
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}
		report.Batches++
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return report, err
		}
		for _, row := range batch {
			report.Scanned++
			var attempt Attempt
			if err := json.Unmarshal([]byte(row.body), &attempt); err != nil {
				report.InvalidJSON++
				continue
			}
			attempt.ID = row.id
			learnerID, ok, err := resolveBackfillLearner(tx, row.owner, attempt.LearnerID)
			if err != nil {
				tx.Rollback()
				return report, err
			}
			if !ok {
				report.SkippedNoLearner++
				continue
			}
			expected, err := deriveAttemptV2Values(row.owner, attempt, learnerID)
			if err != nil {
				report.BadTimestamp++
				continue
			}
			existing, exists, err := getAttemptV2Tx(ctx, tx, row.owner, row.id)
			if err != nil {
				tx.Rollback()
				return report, err
			}
			if exists {
				if existing == expected {
					report.AlreadyPresent++
				} else {
					report.Conflicts++
				}
				continue
			}
			if err := insertAttemptV2Tx(ctx, tx, expected); err != nil {
				tx.Rollback()
				return report, err
			}
			report.Inserted++
		}
		if err := tx.Commit(); err != nil {
			return report, err
		}
		lastOwner, lastID = batch[len(batch)-1].owner, batch[len(batch)-1].id
		if len(batch) < batchSize {
			break
		}
	}
	return report, nil
}

// applyForeignKeyGate 在迁移与回填后执行 PRAGMA foreign_key_check：干净才在当前（单连接）启用外键强制；
// 不干净则保持关闭并把违规计数与原因记在 store 上，待数据修复后重启再评估（本批不强行启用、不删孤儿行）。
func (s *store) applyForeignKeyGate(ctx context.Context) error {
	rows, err := s.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("foreign_key_check: %w", err)
	}
	violations := 0
	for rows.Next() {
		var table, parent string
		var rowid, fkid int64
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			rows.Close()
			return fmt.Errorf("foreign_key_check scan: %w", err)
		}
		violations++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("foreign_key_check rows: %w", err)
	}
	rows.Close()
	s.foreignKeyViolations = violations
	if violations > 0 {
		s.foreignKeysEnabled = false
		s.foreignKeyNote = fmt.Sprintf("foreign_key_check found %d violation(s); foreign_keys left OFF pending data repair", violations)
		return nil
	}
	if _, err := s.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		return fmt.Errorf("enable foreign_keys: %w", err)
	}
	var enabled int
	if err := s.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&enabled); err != nil {
		return fmt.Errorf("verify foreign_keys: %w", err)
	}
	if enabled != 1 {
		return fmt.Errorf("foreign_keys did not stay enabled (got %d)", enabled)
	}
	s.foreignKeysEnabled = true
	s.foreignKeyNote = "foreign_key_check clean; foreign_keys enabled"
	return nil
}
