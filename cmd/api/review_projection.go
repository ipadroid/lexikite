package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// R13 第二步：card_review_states 复习状态投影（迁移 0004）。
//
// 投影按 scheduler_version 分行（ladder_v1 / ladder_v2 并存），每行是该 pair
// 全部历史作答经对应版本 transition 重放后的核心状态（stage/due/retry 等），
// 展示字段（到期标签等）在读取时由 finalize 函数按当前 now/时区计算。
// 维护只发生在 insertAttemptTx 同一事务内（新 attempt 才 apply，已存幂等行不重复 apply）；
// 乱序/回填旧时间戳不直接覆盖，而是对该 pair 全历史重放重算行。
// 调度评估经 evaluateViaProjectionTx 读投影：版本与时区匹配且行完整时直接用投影，
// 缺行/时区不符/计数漂移时回退重放并回填（重建该 learner 该版本投影）。

type cardReviewStateRow struct {
	OwnerID          string
	LearnerID        string
	CardID           string
	Mode             string
	SchedulerVersion string
	Stage            int
	AttemptsCount    int
	LastResult       string
	LastAttemptAt    string
	LastAttemptID    string
	QualifiedAt      string
	DueDate          string
	RetryAt          string
	NeedsRetry       bool
	NeedsReview      bool
	Timezone         string
	Reason           string
}

func stateToReviewRow(owner, learner string, pair practicePair, version string, s ReviewCardState, loc *time.Location) cardReviewStateRow {
	row := cardReviewStateRow{
		OwnerID: owner, LearnerID: learner, CardID: pair.cardID, Mode: pair.mode,
		SchedulerVersion: version, Stage: s.Stage, AttemptsCount: s.AttemptsCount,
		LastResult: s.LastResult, LastAttemptAt: s.LastAttemptAt, LastAttemptID: s.LastAttemptID,
		NeedsRetry: s.NeedsRetry, NeedsReview: s.NeedsReview, Timezone: loc.String(), Reason: s.Reason,
	}
	if !s.QualifiedAt.IsZero() {
		row.QualifiedAt = s.QualifiedAt.UTC().Format(time.RFC3339Nano)
	}
	if version == "ladder_v2" {
		row.DueDate = s.DueDate
		if !s.RetryAt.IsZero() {
			row.RetryAt = s.RetryAt.UTC().Format(time.RFC3339Nano)
		}
	} else {
		if !s.DueAt.IsZero() {
			row.DueDate = s.DueAt.In(loc).Format(reviewDateFormat)
		}
	}
	return row
}

func reviewRowToState(r cardReviewStateRow) ReviewCardState {
	s := ReviewCardState{
		Stage: r.Stage, AttemptsCount: r.AttemptsCount, LastResult: r.LastResult,
		LastAttemptAt: r.LastAttemptAt, LastAttemptID: r.LastAttemptID,
		DueDate: r.DueDate, NeedsRetry: r.NeedsRetry, NeedsReview: r.NeedsReview, Reason: r.Reason,
	}
	if r.QualifiedAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, r.QualifiedAt); err == nil {
			s.QualifiedAt = t
		}
	}
	if r.RetryAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, r.RetryAt); err == nil {
			s.RetryAt = t
		}
	}
	if r.SchedulerVersion == "ladder_v2" {
		return s
	}
	// V1 的 DueAt 由核心字段确定性重建（见 attempts 切换设计）：
	// 答错 → last+10m；独立答对 → QualifiedAt + stage 对应间隔。
	if r.AttemptsCount == 0 {
		return s
	}
	if r.LastResult != "correct" {
		if t, err := time.Parse(time.RFC3339Nano, r.LastAttemptAt); err == nil {
			s.DueAt = t.Add(10 * time.Minute)
		}
	} else if r.Stage >= 1 && !s.QualifiedAt.IsZero() {
		s.DueAt = s.QualifiedAt.Add(v1StageIntervalsHours[min(r.Stage, 4)-1])
	}
	return s
}

func upsertReviewStateTx(ctx context.Context, tx *sql.Tx, r cardReviewStateRow) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO card_review_states(
		owner_id,learner_id,card_id,mode,scheduler_version,stage,attempts_count,last_result,
		last_attempt_at,last_attempt_id,qualified_at,due_date,retry_at,needs_retry,needs_review,timezone,reason)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(owner_id,learner_id,card_id,mode,scheduler_version) DO UPDATE SET
		stage=excluded.stage,attempts_count=excluded.attempts_count,last_result=excluded.last_result,
		last_attempt_at=excluded.last_attempt_at,last_attempt_id=excluded.last_attempt_id,
		qualified_at=excluded.qualified_at,due_date=excluded.due_date,retry_at=excluded.retry_at,
		needs_retry=excluded.needs_retry,needs_review=excluded.needs_review,timezone=excluded.timezone,reason=excluded.reason`,
		r.OwnerID, r.LearnerID, r.CardID, r.Mode, r.SchedulerVersion, r.Stage, r.AttemptsCount, r.LastResult,
		r.LastAttemptAt, r.LastAttemptID, r.QualifiedAt, r.DueDate, r.RetryAt,
		boolToInt(r.NeedsRetry), boolToInt(r.NeedsReview), r.Timezone, r.Reason)
	return err
}

func scanReviewStateRow(scanner rowScanner) (cardReviewStateRow, error) {
	var r cardReviewStateRow
	var nr, nrev int
	err := scanner.Scan(&r.OwnerID, &r.LearnerID, &r.CardID, &r.Mode, &r.SchedulerVersion, &r.Stage,
		&r.AttemptsCount, &r.LastResult, &r.LastAttemptAt, &r.LastAttemptID, &r.QualifiedAt, &r.DueDate,
		&r.RetryAt, &nr, &nrev, &r.Timezone, &r.Reason)
	r.NeedsRetry, r.NeedsReview = nr != 0, nrev != 0
	return r, err
}

const reviewStateColumns = `owner_id,learner_id,card_id,mode,scheduler_version,stage,attempts_count,
	last_result,last_attempt_at,last_attempt_id,qualified_at,due_date,retry_at,needs_retry,needs_review,timezone,reason`

func getReviewStateTx(ctx context.Context, tx *sql.Tx, owner, learner string, pair practicePair, version string) (cardReviewStateRow, bool, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+reviewStateColumns+` FROM card_review_states
		WHERE owner_id=? AND learner_id=? AND card_id=? AND mode=? AND scheduler_version=?`,
		owner, learner, pair.cardID, pair.mode, version)
	r, err := scanReviewStateRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

func loadReviewStatesTx(ctx context.Context, tx *sql.Tx, owner, learner, version string) ([]cardReviewStateRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+reviewStateColumns+` FROM card_review_states
		WHERE owner_id=? AND learner_id=? AND scheduler_version=? ORDER BY card_id,mode`, owner, learner, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []cardReviewStateRow
	for rows.Next() {
		r, err := scanReviewStateRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func replayCoreForVersion(version string, attempts []Attempt, loc *time.Location, now time.Time, bounded bool) map[practicePair]ReviewCardState {
	if version == "ladder_v2" {
		return replayLadderV2Core(attempts, loc, now, bounded)
	}
	return replayLadderV1Core(attempts, loc, now, bounded)
}

func finalizeForVersion(version string, states map[practicePair]ReviewCardState, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	if version == "ladder_v2" {
		return finalizeLadderV2(states, loc, now)
	}
	return finalizeLadderV1(states, loc, now)
}

type processedInfo struct {
	count  int
	lastID string
	lastAt string
}

// processedCounts 按版本语义统计每 pair 已参与状态机的作答数与最后一次作答（完整性校验用）。
func processedCounts(attempts []Attempt, version string, now time.Time, bounded bool) map[practicePair]processedInfo {
	out := map[practicePair]processedInfo{}
	for _, item := range orderedReviewAttempts(attempts) {
		if bounded && item.when.After(now) {
			break
		}
		if version == "ladder_v2" {
			if item.Mode == "typing" {
				continue
			}
			switch item.Result {
			case "different", "incorrect", "revealed", "assisted", "correct":
			default:
				continue
			}
		}
		pair := practicePair{item.CardID, item.Mode}
		info := out[pair]
		info.count++
		info.lastID, info.lastAt = item.ID, item.CreatedAt
		out[pair] = info
	}
	return out
}

// loadPairAttemptsTx 加载某 pair 的全历史合并作答（v2 + 仅旧表兼容行，按 ID 去重），供投影重放。
func loadPairAttemptsTx(ctx context.Context, tx *sql.Tx, owner, learner string, pair practicePair) ([]Attempt, error) {
	defaultID, err := resolveDefaultLearnerTx(tx, owner)
	if err != nil {
		return nil, err
	}
	var out []Attempt
	seen := map[string]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms
		FROM attempts_v2 WHERE owner_id=? AND learner_id=? AND card_id=? AND mode=?`,
		owner, learner, pair.cardID, pair.mode)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		v, err := scanAttemptV2Row(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		a := attemptFromV2Values(v)
		out = append(out, a)
		seen[a.ID] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	legacyRows, err := tx.QueryContext(ctx, practiceRecordsQuery+` AND COALESCE(NULLIF(json_extract(body, '$.learnerId'), ''), ?) = ?
		AND json_extract(body, '$.cardId')=? AND json_extract(body, '$.mode')=?`,
		owner, "attempts", defaultID, learner, pair.cardID, pair.mode)
	if err != nil {
		return nil, err
	}
	defer legacyRows.Close()
	for legacyRows.Next() {
		var body []byte
		if err := legacyRows.Scan(&body); err != nil {
			return nil, err
		}
		var a Attempt
		if err := json.Unmarshal(body, &a); err != nil {
			return nil, err
		}
		if seen[a.ID] {
			continue
		}
		if a.LearnerID == "" {
			a.LearnerID = learner
		}
		out = append(out, a)
	}
	return out, legacyRows.Err()
}

// maintainReviewProjectionTx 在 insertAttemptTx 同一事务内维护双版本投影行（新 attempt 才调用）。
// 正常有序新 attempt 对上一行增量 apply 单步 transition（O(1)，大批量恢复不退化为 O(n²)）；
// 缺行、时区变更或乱序（新作答不晚于行内最后作答）时才对该 pair 全历史重放重算，
// 绝不以最后到达的 attempt 直接覆盖状态。绕过统一入口直写旧表造成的漂移由
// evaluateViaProjectionTx 读取完整性校验发现并整 learner 重建（见其注释）。
func maintainReviewProjectionTx(ctx context.Context, tx *sql.Tx, owner, learner string, newAttempt Attempt) error {
	if learner == "" || newAttempt.ID == "" {
		return nil
	}
	loc, err := familyReviewLocation(tx, owner)
	if err != nil {
		return err
	}
	when, err := time.Parse(time.RFC3339Nano, newAttempt.CreatedAt)
	if err != nil {
		return nil // 无可解析时间的作答不进调度状态机（与 orderedReviewAttempts 一致）
	}
	pair := practicePair{newAttempt.CardID, newAttempt.Mode}
	timed := timedReviewAttempt{newAttempt, when}
	var history []Attempt
	historyLoaded := false
	loadHistory := func() error {
		if historyLoaded {
			return nil
		}
		historyLoaded = true
		history, err = loadPairAttemptsTx(ctx, tx, owner, learner, pair)
		return err
	}
	for _, version := range []string{"ladder_v1", "ladder_v2"} {
		existing, exists, err := getReviewStateTx(ctx, tx, owner, learner, pair, version)
		if err != nil {
			return err
		}
		incremental := false
		if exists && existing.Timezone == loc.String() && existing.AttemptsCount > 0 {
			if lastWhen, perr := time.Parse(time.RFC3339Nano, existing.LastAttemptAt); perr == nil &&
				(when.After(lastWhen) || (when.Equal(lastWhen) && newAttempt.ID > existing.LastAttemptID)) {
				incremental = true // 有序新作答：增量 apply
			}
		}
		if incremental {
			state := reviewRowToState(existing)
			var store bool
			if version == "ladder_v2" {
				state, store = applyLadderV2Transition(state, timed, loc)
			} else {
				state, store = applyLadderV1Transition(state, timed, loc), true
			}
			if !store {
				continue // typing/未知 result：投影行保持不变
			}
			if err := upsertReviewStateTx(ctx, tx, stateToReviewRow(owner, learner, pair, version, state, loc)); err != nil {
				return err
			}
			continue
		}
		if err := loadHistory(); err != nil {
			return err
		}
		core := replayCoreForVersion(version, history, loc, time.Time{}, false)
		st, ok := core[pair]
		if !ok {
			if exists {
				if _, err := tx.ExecContext(ctx, `DELETE FROM card_review_states WHERE owner_id=? AND learner_id=? AND card_id=? AND mode=? AND scheduler_version=?`,
					owner, learner, pair.cardID, pair.mode, version); err != nil {
					return err
				}
			}
			continue
		}
		if err := upsertReviewStateTx(ctx, tx, stateToReviewRow(owner, learner, pair, version, st, loc)); err != nil {
			return err
		}
	}
	return nil
}

// rebuildProjectionVersionTx 全量重建某 learner 某版本的投影行（删旧行后按全历史重放插入）。
// attempts 必须为该 learner 的完整历史（合并读取结果）。
func rebuildProjectionVersionTx(ctx context.Context, tx *sql.Tx, owner, learner, version string, attempts []Attempt) error {
	loc, err := familyReviewLocation(tx, owner)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM card_review_states WHERE owner_id=? AND learner_id=? AND scheduler_version=?", owner, learner, version); err != nil {
		return err
	}
	core := replayCoreForVersion(version, attempts, loc, time.Time{}, false)
	for pair, st := range core {
		if err := upsertReviewStateTx(ctx, tx, stateToReviewRow(owner, learner, pair, version, st, loc)); err != nil {
			return err
		}
	}
	return nil
}

// rebuildReviewProjectionTx 按家庭当前时区为该 learner 重建双版本投影（时区变更时调用）。
func rebuildReviewProjectionTx(ctx context.Context, tx *sql.Tx, owner, learner string, attempts []Attempt) error {
	for _, version := range []string{"ladder_v1", "ladder_v2"} {
		if err := rebuildProjectionVersionTx(ctx, tx, owner, learner, version, attempts); err != nil {
			return err
		}
	}
	return nil
}

// evaluateViaProjectionTx 为调度评估的投影读取入口：attempts 须为该 learner 的完整历史。
// 版本与时区匹配且投影行完整（pair 集/计数/最后作答一致、无未来作答）时直接用投影行状态；
// 否则回退到有界重放 Evaluate 并回填该版本投影（本次返回仍是有界重放结果，保证语义不漂移）。
func evaluateViaProjectionTx(ctx context.Context, tx *sql.Tx, owner, learner string, scheduler ReviewScheduler, loc *time.Location, now time.Time, attempts []Attempt) (map[practicePair]ReviewCardState, error) {
	version := scheduler.Version()
	hasFuture := false
	for _, item := range orderedReviewAttempts(attempts) {
		if item.when.After(now) {
			hasFuture = true
			break
		}
	}
	if !hasFuture {
		expected := processedCounts(attempts, version, now, true)
		rows, err := loadReviewStatesTx(ctx, tx, owner, learner, version)
		if err != nil {
			return nil, err
		}
		complete := len(rows) == len(expected)
		if complete {
			for _, r := range rows {
				info, ok := expected[practicePair{r.CardID, r.Mode}]
				if !ok || r.Timezone != loc.String() || r.AttemptsCount != info.count || r.LastAttemptID != info.lastID || r.LastAttemptAt != info.lastAt {
					complete = false
					break
				}
			}
		}
		if complete {
			states := make(map[practicePair]ReviewCardState, len(rows))
			for _, r := range rows {
				states[practicePair{r.CardID, r.Mode}] = reviewRowToState(r)
			}
			return finalizeForVersion(version, states, loc, now), nil
		}
	}
	states := scheduler.Evaluate(attempts, loc, now)
	if err := rebuildProjectionVersionTx(ctx, tx, owner, learner, version, attempts); err != nil {
		return nil, err
	}
	return states, nil
}
