package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// R13 第二步：attempts 读取切换到 attempts_v2。
//
// 读取口径（统一由 loadLearnerAttempts 实现，GET /api/attempts、调度评估输入、
// 组卷候选进度与覆盖率报表共用）：
//   - v2 为主：按 (owner, learner) 读 attempts_v2；
//   - 仅旧表兼容行并入：旧 user_records 中未进 v2、且归属可解析到该 learner 的行
//     （含空 learnerId 按家庭默认档案归属、无档案家庭的空归属行），按 ID 去重并入，不重复计数；
//   - 分叉回退：同一 ID 同时存在于两表但内容不一致（分叉）时，整请求回退以旧表为权威，
//     不在同一请求内静默混读两表；对账函数 reconcileAttemptsTx 报告此类分叉供运维修复。
//
// 旧表仅保留为双写核对来源，不再是正常读取权威；双写仍与旧表同事务进行（见 attempts_v2.go）。

func resolveDefaultLearnerTx(tx *sql.Tx, owner string) (string, error) {
	var id string
	err := tx.QueryRow("SELECT id FROM learners WHERE user_id=? ORDER BY created_at ASC, id ASC LIMIT 1", owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func attemptFromV2Values(v attemptV2Values) Attempt {
	return Attempt{
		ID: v.ID, CardID: v.CardID, LearnerID: v.LearnerID, Mode: v.Mode, Answer: v.Answer,
		Hint: v.Hint != 0, Revealed: v.Revealed != 0, Replays: v.Replays, DurationMS: v.DurationMS,
		CreatedAt: v.CreatedAt, Result: v.Result, RuleVersion: v.RuleVersion,
	}
}

func canonicalAttemptLine(a Attempt) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%t|%t|%d|%d|%s|%d|%s",
		a.ID, a.LearnerID, a.CardID, a.Mode, a.Answer, a.Hint, a.Revealed, a.Replays,
		a.DurationMS, a.Result, a.RuleVersion, a.CreatedAt)
}

func hashAttemptLines(attempts []Attempt) string {
	sorted := append([]Attempt(nil), attempts...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	h := sha256.New()
	for _, a := range sorted {
		fmt.Fprintln(h, canonicalAttemptLine(a))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// loadLearnerAttempts 按 (owner, learner) 读取作答（v2 为主 + 仅旧表兼容行去重并入）。
// learner 为空时解析为家庭默认档案；家庭无档案时以空归属并入旧表空 learnerId 行。
// cardIDs 非空时仅返回这些卡片的作答（组卷 manual 候选口径，在 SQL 层过滤以保持
// “未选中卡片的坏行不解码”与旧实现的错误语义一致）。
// 严格模式（默认）：旧表行不可解码时返回错误（调度/覆盖率口径，与旧 loadPracticeRecords 一致）。
func loadLearnerAttempts(tx *sql.Tx, owner, learner string, cardIDs []string) ([]Attempt, error) {
	return loadLearnerAttemptsMode(tx, owner, learner, cardIDs, true)
}

// loadLearnerAttemptsLenient 为 GET /api/attempts 口径：旧表行不可解码时跳过该行
// （与切换前 GET 的过滤行为一致，避免单行坏数据使整个列表不可读）；v2 行恒可读。
func loadLearnerAttemptsLenient(tx *sql.Tx, owner, learner string, cardIDs []string) ([]Attempt, error) {
	return loadLearnerAttemptsMode(tx, owner, learner, cardIDs, false)
}

func loadLearnerAttemptsMode(tx *sql.Tx, owner, learner string, cardIDs []string, strictDecode bool) ([]Attempt, error) {
	defaultID, err := resolveDefaultLearnerTx(tx, owner)
	if err != nil {
		return nil, err
	}
	resolved := learner
	if resolved == "" {
		resolved = defaultID
	}

	// v2 主读
	v2Query := `SELECT owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms
		FROM attempts_v2 WHERE owner_id=? AND learner_id=?`
	v2Args := []any{owner, resolved}
	if len(cardIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(cardIDs)), ",")
		v2Query += " AND card_id IN (" + placeholders + ")"
		for _, id := range cardIDs {
			v2Args = append(v2Args, id)
		}
	}
	v2Rows, err := tx.Query(v2Query, v2Args...)
	if err != nil {
		return nil, err
	}
	var v2Attempts []Attempt
	v2ByID := map[string]Attempt{}
	for v2Rows.Next() {
		v, err := scanAttemptV2Row(v2Rows)
		if err != nil {
			v2Rows.Close()
			return nil, err
		}
		a := attemptFromV2Values(v)
		v2Attempts = append(v2Attempts, a)
		v2ByID[a.ID] = a
	}
	if err := v2Rows.Err(); err != nil {
		v2Rows.Close()
		return nil, err
	}
	v2Rows.Close()

	// 旧表兼容行（仅旧表存在者；与 v2 同 ID 者仅参与分叉检测）
	legacyQuery := practiceRecordsQuery + " AND COALESCE(NULLIF(json_extract(body, '$.learnerId'), ''), ?) = ?"
	legacyArgs := []any{owner, "attempts", defaultID, resolved}
	if len(cardIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(cardIDs)), ",")
		legacyQuery += " AND json_extract(body, '$.cardId') IN (" + placeholders + ")"
		for _, id := range cardIDs {
			legacyArgs = append(legacyArgs, id)
		}
	}
	legacyRows, err := tx.Query(legacyQuery, legacyArgs...)
	if err != nil {
		return nil, err
	}
	var legacyAttempts []Attempt
	for legacyRows.Next() {
		var body []byte
		if err := legacyRows.Scan(&body); err != nil {
			legacyRows.Close()
			return nil, err
		}
		var a Attempt
		if err := json.Unmarshal(body, &a); err != nil {
			if strictDecode {
				legacyRows.Close()
				return nil, err
			}
			continue
		}
		if a.LearnerID == "" && resolved != "" {
			a.LearnerID = resolved
		}
		legacyAttempts = append(legacyAttempts, a)
	}
	if err := legacyRows.Err(); err != nil {
		legacyRows.Close()
		return nil, err
	}
	legacyRows.Close()

	// 分叉检测：同 ID 两表内容不一致 → 整请求回退旧表权威（不混读）。
	for _, legacy := range legacyAttempts {
		if v2a, ok := v2ByID[legacy.ID]; ok && canonicalAttemptLine(legacy) != canonicalAttemptLine(v2a) {
			return legacyAttempts, nil
		}
	}

	merged := make([]Attempt, 0, len(v2Attempts)+len(legacyAttempts))
	merged = append(merged, v2Attempts...)
	for _, legacy := range legacyAttempts {
		if _, dup := v2ByID[legacy.ID]; !dup {
			merged = append(merged, legacy)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool {
		ti, errI := time.Parse(time.RFC3339Nano, merged[i].CreatedAt)
		tj, errJ := time.Parse(time.RFC3339Nano, merged[j].CreatedAt)
		if errI == nil && errJ == nil && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if (errI == nil) != (errJ == nil) {
			return errI == nil
		}
		if merged[i].CreatedAt != merged[j].CreatedAt {
			return merged[i].CreatedAt < merged[j].CreatedAt
		}
		return merged[i].ID < merged[j].ID
	})
	if merged == nil {
		merged = []Attempt{}
	}
	return merged, nil
}

// attemptReconcileReport 为切换对账结果（同 owner 两表可读行数与内容一致性）。
// Match 为严格可切换口径：无同 ID 内容分叉、无仅 v2 行、无可归属的仅旧表行（后者待回填或属兼容行）。
type attemptReconcileReport struct {
	Owner              string
	LegacyRows         int
	LegacyReadable     int
	LegacyInvalidJSON  int
	V2Rows             int
	Common             int
	LegacyOnly         int
	LegacyOnlyEligible int
	V2Only             int
	ContentMismatches  int
	LegacyHash         string
	V2Hash             string
	Match              bool
}

// reconcileAttemptsTx 对账同 owner 的旧表与 attempts_v2：计数交集/差集与内容摘要哈希。
// 仅旧表但归属不可解析（未知 learner 或无档案空行）的行计入 LegacyOnly 但不计 Eligible，
// 不阻挡 Match；读取回退口径见 loadLearnerAttempts 头注释（分叉时整请求以旧表为准）。
func reconcileAttemptsTx(ctx context.Context, tx *sql.Tx, owner string) (attemptReconcileReport, error) {
	rep := attemptReconcileReport{Owner: owner}
	defaultID, err := resolveDefaultLearnerTx(tx, owner)
	if err != nil {
		return rep, err
	}
	owned := map[string]bool{}
	learnerRows, err := tx.QueryContext(ctx, "SELECT id FROM learners WHERE user_id=?", owner)
	if err != nil {
		return rep, err
	}
	for learnerRows.Next() {
		var id string
		if err := learnerRows.Scan(&id); err != nil {
			learnerRows.Close()
			return rep, err
		}
		owned[id] = true
	}
	if err := learnerRows.Err(); err != nil {
		learnerRows.Close()
		return rep, err
	}
	learnerRows.Close()

	legacyByID := map[string]Attempt{}
	rows, err := tx.QueryContext(ctx, "SELECT id,body FROM user_records WHERE owner=? AND kind='attempts' ORDER BY id", owner)
	if err != nil {
		return rep, err
	}
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			rows.Close()
			return rep, err
		}
		rep.LegacyRows++
		var a Attempt
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			rep.LegacyInvalidJSON++
			continue
		}
		a.ID = id
		rep.LegacyReadable++
		legacyByID[id] = a
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return rep, err
	}
	rows.Close()

	v2ByID := map[string]Attempt{}
	v2Rows, err := tx.QueryContext(ctx, `SELECT owner_id,id,learner_id,card_id,mode,answer,hint,revealed,replays,duration_ms,result,rule_version,created_at,created_ms
		FROM attempts_v2 WHERE owner_id=? ORDER BY id`, owner)
	if err != nil {
		return rep, err
	}
	for v2Rows.Next() {
		v, err := scanAttemptV2Row(v2Rows)
		if err != nil {
			v2Rows.Close()
			return rep, err
		}
		a := attemptFromV2Values(v)
		v2ByID[a.ID] = a
		rep.V2Rows++
	}
	if err := v2Rows.Err(); err != nil {
		v2Rows.Close()
		return rep, err
	}
	v2Rows.Close()

	normalize := func(a Attempt) Attempt {
		if a.LearnerID == "" {
			a.LearnerID = defaultID
		}
		return a
	}
	var legacyList, v2List []Attempt
	for id, a := range legacyByID {
		na := normalize(a)
		legacyList = append(legacyList, na)
		if v2a, ok := v2ByID[id]; ok {
			rep.Common++
			if canonicalAttemptLine(na) != canonicalAttemptLine(v2a) {
				rep.ContentMismatches++
			}
		} else {
			rep.LegacyOnly++
			_, timeErr := time.Parse(time.RFC3339Nano, a.CreatedAt)
			eligible := timeErr == nil && ((a.LearnerID != "" && owned[a.LearnerID]) || (a.LearnerID == "" && defaultID != ""))
			if eligible {
				rep.LegacyOnlyEligible++
			}
		}
	}
	for id, a := range v2ByID {
		v2List = append(v2List, a)
		if _, ok := legacyByID[id]; !ok {
			rep.V2Only++
		}
	}
	rep.LegacyHash = hashAttemptLines(legacyList)
	rep.V2Hash = hashAttemptLines(v2List)
	rep.Match = rep.ContentMismatches == 0 && rep.V2Only == 0 && rep.LegacyOnlyEligible == 0
	return rep, nil
}
