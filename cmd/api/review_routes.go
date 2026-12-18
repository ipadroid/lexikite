package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 参与记忆曲线调度与巩固统计的 6 种经典题型（按相近操作聚拢顺序排列，不含打字练习）。
var reviewModes = []string{"dictation", "translate", "en-to-zh", "cloze", "order", "word-order"}

func isReviewMode(mode string) bool {
	for _, item := range reviewModes {
		if item == mode {
			return true
		}
	}
	return false
}

func (s *store) initReview() error {
	if err := s.ensureUserColumn("timezone", "TEXT NOT NULL DEFAULT 'Asia/Shanghai'"); err != nil {
		return err
	}
	_, err := s.Exec(`CREATE TABLE IF NOT EXISTS daily_review_plans (
 id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, learner_id TEXT NOT NULL,
 plan_date TEXT NOT NULL, scheduler_version TEXT NOT NULL, items_json TEXT NOT NULL,
 created_at TEXT NOT NULL, UNIQUE(owner_id, learner_id, plan_date)
 )`)
	return err
}

type reviewPlanItem struct {
	practicePick
	CollectionID  string `json:"collectionId"`
	PrevResult    string `json:"prevResult"`
	PrevStage     int    `json:"prevStage"`
	PrevAttemptAt string `json:"prevAttemptAt"`
	DueDate       string `json:"dueDate"`
	OverdueDays   int    `json:"overdueDays"`
	Reason        string `json:"reason"`
}

type reviewMetadata struct {
	PlanDate         string `json:"planDate"`
	Timezone         string `json:"timezone"`
	SchedulerVersion string `json:"schedulerVersion"`
}

type reviewDay struct {
	reviewMetadata
	now, start, end time.Time
	loc             *time.Location
	attempts        []Attempt
	cards           map[string]Card
	collections     map[string]string
	allCollections  map[string]string
	plan            []reviewPlanItem
	states          map[practicePair]ReviewCardState
	// reviewLimit 为该档案的今日复习题数上限（家长可调，未配置默认 8）；仅影响之后新生成/刷新的计划。
	reviewLimit int
}

func (s *store) reviewIdentity(r *http.Request) (string, string, error) {
	u := currentUser(r)
	if u == nil {
		return "", "", practiceIssue{401, "请先登录"}
	}
	requested := r.URL.Query().Get("learnerId")
	if u.SessionMode == sessionModeStudent {
		if u.ActiveLearnerID == "" || (requested != "" && requested != u.ActiveLearnerID) {
			return "", "", practiceIssue{403, "只能查看当前学习档案"}
		}
		requested = u.ActiveLearnerID
	}
	if requested == "" {
		return s.resolvePracticeIdentity(r)
	}
	learner, found, err := s.getLearner(u.ID, requested)
	if err != nil {
		return "", "", err
	}
	if !found || learner.Archived {
		return "", "", practiceIssue{403, "学习档案不可用"}
	}
	return u.ID, learner.ID, nil
}

func (s *store) reviewRoutes(mux *http.ServeMux, clock func() time.Time) {
	for _, endpoint := range []string{"today", "progress"} {
		mux.HandleFunc("GET /api/review/"+endpoint, func(w http.ResponseWriter, r *http.Request) {
			owner, learner, err := s.reviewIdentity(r)
			if err != nil {
				writePracticeError(w, err)
				return
			}
			tx, err := s.BeginTx(r.Context(), nil)
			if err != nil {
				writePracticeError(w, err)
				return
			}
			defer tx.Rollback()
			day, err := loadReviewDay(r.Context(), tx, owner, learner, clock(), schedulerFromEnv())
			if err != nil {
				writePracticeError(w, err)
				return
			}
			var body any
			if endpoint == "today" {
				body, err = day.today(tx, owner, learner)
			} else {
				body = day.progress(r.URL.Query().Get("collectionId"))
			}
			if err == nil {
				err = tx.Commit()
			}
			if err != nil {
				writePracticeError(w, err)
				return
			}
			writeJSON(w, 200, body)
		})
	}
}

func loadReviewDay(ctx context.Context, tx *sql.Tx, owner, learner string, now time.Time, scheduler ReviewScheduler) (reviewDay, error) {
	day := reviewDay{now: now}
	loc, err := familyReviewLocation(tx, owner)
	if err != nil {
		return day, err
	}
	day.loc = loc
	y, m, d := now.In(loc).Date()
	day.start = time.Date(y, m, d, 0, 0, 0, 0, loc)
	day.end = day.start.AddDate(0, 0, 1)
	day.reviewMetadata = reviewMetadata{day.start.Format(reviewDateFormat), loc.String(), scheduler.Version()}
	// 当日计划已生成时以其持久化版本为准：中午切换环境开关不改写当天版本与实时状态口径。
	var persistedVersion string
	versionErr := tx.QueryRow(`SELECT scheduler_version FROM daily_review_plans
   WHERE owner_id=? AND learner_id=? AND plan_date=?`, owner, learner, day.PlanDate).Scan(&persistedVersion)
	if versionErr == nil && persistedVersion != "" {
		scheduler = schedulerFor(persistedVersion)
		day.SchedulerVersion = scheduler.Version()
	} else if versionErr != nil && !errors.Is(versionErr, sql.ErrNoRows) {
		return day, versionErr
	}
	// 影子模式内部解包：投影读取与计划生成统一用 effective 本体调度器，避免同请求内
	// 多次 Evaluate（投影回退重放/计划生成）重复打影子日志；影子聚合在下方 states 评估后统一发出。
	scheduler = unwrapShadowReviewScheduler(scheduler)
	day.attempts, err = loadLearnerAttempts(tx, owner, learner, nil)
	if err != nil {
		return day, err
	}
	cards, err := loadPracticeRecords[Card](tx, practiceRecordsQuery, owner, "cards")
	if err != nil {
		return day, err
	}
	groups, err := loadPracticeRecords[Collection](tx, practiceRecordsQuery, owner, "collections")
	if err != nil {
		return day, err
	}
	day.cards = make(map[string]Card, len(cards))
	for _, card := range cards {
		if !card.Deleted {
			day.cards[card.ID] = card
		}
	}
	day.collections = map[string]string{"": "未分组"}
	day.allCollections = map[string]string{"": "未分组"}
	for _, group := range groups {
		day.allCollections[group.ID] = group.Name
		if !group.Deleted && !group.Archived {
			day.collections[group.ID] = group.Name
		}
	}
	// R13 第二步：实时状态经投影读取（版本由当日计划冻结逻辑确定，见上）；缺行/时区不符时
	// evaluateViaProjectionTx 回退有界重放并回填投影。计划生成仍用 day.start 截断历史重放（语义不变）。
	day.states, err = evaluateViaProjectionTx(ctx, tx, owner, learner, scheduler, loc, now, day.attempts)
	if err != nil {
		return day, err
	}
	// 双算影子（R11）：基于同一次有界评估的 day.attempts 同步计算 ladder_v2 并记聚合日志；
	// 不走投影全历史重放（bounded=false 回填路径），投影命中与回退重放两条路径在此统一覆盖、
	// 口径一致。仅 effective 版本为 ladder_v1 时生效：当日计划已冻结为 ladder_v2 时该日
	// 本就按 v2 执行，双算无意义。影子纯计算不写计划版本、不写 v2 投影行，失败不回错。
	// loadPlan 以 day.start 截断历史的计划生成评估不单独打影子日志（同 attempts 的不同
	// as-of 时刻，首请求双打会扭曲聚合率，且计划生成后即冻结读回不再评估）。
	if reviewShadowEnabled() && scheduler.Version() == "ladder_v1" {
		emitReviewShadowDiff(day.states, day.attempts, loc, now)
	}
	// 今日计划生成读取该档案的复习题数上限；已生成的当日计划在 loadPlan 中直接读回，不回溯改写。
	settings, err := loadDailySettings(tx, owner, learner)
	if err != nil {
		return day, err
	}
	day.reviewLimit = settings.ReviewLimit
	err = day.loadPlan(tx, owner, learner, scheduler)
	return day, err
}

func (day *reviewDay) loadPlan(tx *sql.Tx, owner, learner string, scheduler ReviewScheduler) error {
	read := func() error {
		var body string
		err := tx.QueryRow(`SELECT scheduler_version,items_json FROM daily_review_plans
   WHERE owner_id=? AND learner_id=? AND plan_date=?`, owner, learner, day.PlanDate).Scan(&day.SchedulerVersion, &body)
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), &day.plan)
	}
	if err := read(); !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// 以学习日开始前的作答生成快照，确保当天何时首次查看都得到相同题目。
	var history []Attempt
	for _, attempt := range orderedReviewAttempts(day.attempts) {
		if !attempt.when.Before(day.start) {
			break
		}
		history = append(history, attempt.Attempt)
	}
	plan := day.selectPlan(scheduler.Evaluate(history, day.loc, day.start))
	body, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO daily_review_plans
  (id,owner_id,learner_id,plan_date,scheduler_version,items_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		randomID(), owner, learner, day.PlanDate, scheduler.Version(), string(body), day.now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	return read()
}

func (day reviewDay) selectPlan(states map[practicePair]ReviewCardState) []reviewPlanItem {
	rank := make(map[string]int, len(reviewModes))
	for i, mode := range reviewModes {
		rank[mode] = i
	}
	var candidates []reviewPlanItem
	for pair, state := range states {
		card, exists := day.cards[pair.cardID]
		_, active := day.collections[card.CollectionID]
		// ladder_v2 的短时重试（NeedsRetry）不进普通今日计划，只在 shortTermRetries 单独呈现；
		// ladder_v1 从不设置 NeedsRetry，普通候选行为不变。
		if _, known := rank[pair.mode]; !known || !exists || !active || !state.IsDueToday || state.NeedsRetry || !eligiblePracticeCard(card, pair.mode) {
			continue
		}
		candidates = append(candidates, reviewPlanItem{
			practicePick: practicePick{pair.cardID, pair.mode}, CollectionID: card.CollectionID,
			PrevResult: state.LastResult, PrevStage: state.Stage, PrevAttemptAt: state.LastAttemptAt,
			DueDate: state.DueDate, OverdueDays: state.OverdueDays, Reason: state.DetailNote,
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if (a.PrevResult == "correct") != (b.PrevResult == "correct") {
			return a.PrevResult != "correct"
		}
		if a.OverdueDays != b.OverdueDays {
			return a.OverdueDays > b.OverdueDays
		}
		if a.Mode != b.Mode {
			return rank[a.Mode] < rank[b.Mode]
		}
		return a.CardID < b.CardID
	})
	seen := map[string]bool{}
	var recent, old []reviewPlanItem
	for _, item := range candidates {
		if seen[item.CardID] {
			continue
		}
		seen[item.CardID] = true
		if item.OverdueDays > 2 && item.PrevResult == "correct" {
			old = append(old, item)
		} else {
			recent = append(recent, item)
		}
	}
	// 上限取该档案设置（未配置默认 8）；旧题保留名额不超过上限，避免上限为 1 时切片越界。
	maxQuestions := day.reviewLimit
	if maxQuestions < minDailyReviewLimit {
		maxQuestions = defaultDailyReviewLimit
	}
	// 优先保留两个旧逾期名额，近期题不足时继续用旧题补齐。
	limit := min(maxQuestions-min(2, len(old), maxQuestions), len(recent))
	plan := make([]reviewPlanItem, 0, maxQuestions)
	plan = append(plan, recent[:limit]...)
	plan = append(plan, old[:min(len(old), maxQuestions-len(plan))]...)
	sort.SliceStable(plan, func(i, j int) bool { return rank[plan[i].Mode] < rank[plan[j].Mode] })
	return plan
}

type reviewTodayItem struct {
	reviewPlanItem
	Card            *Card  `json:"card"`
	CollectionName  string `json:"collectionName"`
	Unavailable     bool   `json:"unavailable"`
	Completed       bool   `json:"completed"`
	FirstResult     string `json:"firstResult"`
	FirstAttemptAt  string `json:"firstAttemptAt"`
	Source          string `json:"source"`
	Outcome         string `json:"outcome"`
	RetriedCorrect  bool   `json:"retriedCorrect"`
	Stage           int    `json:"stage"`
	StageAdvanced   bool   `json:"stageAdvanced"`
	NextDueDate     string `json:"nextDueDate"`
	NextReviewLabel string `json:"nextReviewLabel"`
}

type reviewSummary struct {
	Total                      int    `json:"total"`
	Completed                  int    `json:"completed"`
	Remaining                  int    `json:"remaining"`
	CompletedViaAssignment     int    `json:"completedViaAssignment"`
	Retained                   int    `json:"retained"`
	Improved                   int    `json:"improved"`
	NeedsSupport               int    `json:"needsSupport"`
	NeedsSupportRetriedCorrect int    `json:"needsSupportRetriedCorrect"`
	AllCompleted               bool   `json:"allCompleted"`
	Headline                   string `json:"headline"`
}

type reviewRetry struct {
	Card           Card      `json:"card"`
	Mode           string    `json:"mode"`
	CollectionName string    `json:"collectionName"`
	LastResult     string    `json:"lastResult"`
	ReadyAt        time.Time `json:"readyAt"`
	IsReady        bool      `json:"isReady"`
}

type reviewTodayResponse struct {
	reviewMetadata
	Items            []reviewTodayItem `json:"items"`
	Summary          reviewSummary     `json:"summary"`
	ShortTermRetries []reviewRetry     `json:"shortTermRetries"`
}

func assignmentReviewAttempts(tx *sql.Tx, owner, learner string) (map[string]bool, error) {
	rows, err := tx.Query(`WITH RECURSIVE assignment_runs(id) AS (
  SELECT run_id FROM assignment_targets WHERE owner_id=? AND learner_id=? AND run_id<>''
  UNION
  SELECT p.id FROM practice_runs p JOIN assignment_runs a ON p.retry_of=a.id WHERE p.learner_id=?
 )
 SELECT json_extract(r.body,'$.attemptId') FROM practice_responses r
 JOIN assignment_runs a ON a.id=r.run_id WHERE json_extract(r.body,'$.attemptId') IS NOT NULL`, owner, learner, learner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

func (day reviewDay) today(tx *sql.Tx, owner, learner string) (reviewTodayResponse, error) {
	response := reviewTodayResponse{reviewMetadata: day.reviewMetadata, Items: make([]reviewTodayItem, 0, len(day.plan)), ShortTermRetries: []reviewRetry{}}
	assignmentIDs, err := assignmentReviewAttempts(tx, owner, learner)
	if err != nil {
		return response, err
	}
	pairs := map[practicePair][]timedReviewAttempt{}
	for _, attempt := range orderedReviewAttempts(day.attempts) {
		if attempt.when.Before(day.start) || !attempt.when.Before(day.end) || attempt.when.After(day.now) {
			continue
		}
		pair := practicePair{attempt.CardID, attempt.Mode}
		pairs[pair] = append(pairs[pair], attempt)
	}
	summary := &response.Summary
	for _, snapshot := range day.plan {
		pair := practicePair{snapshot.CardID, snapshot.Mode}
		state := day.states[pair]
		item := reviewTodayItem{reviewPlanItem: snapshot, Outcome: "pending", Stage: state.Stage,
			StageAdvanced: state.Stage > snapshot.PrevStage, NextDueDate: state.DueDate, NextReviewLabel: state.NextReviewLabel}
		if item.NextReviewLabel == "" {
			item.NextReviewLabel = "未学习"
		}
		card, exists := day.cards[pair.cardID]
		item.Unavailable = !exists
		if exists {
			item.Card = &card
			item.CollectionName = day.allCollections[card.CollectionID]
			if item.CollectionName == "" {
				item.CollectionName = "未分组"
			}
		} else if name := day.allCollections[snapshot.CollectionID]; name != "" {
			item.CollectionName = name
		}
		attempts := pairs[pair]
		if len(attempts) == 0 {
			if !item.Unavailable {
				summary.Total++
				summary.Remaining++
			}
		} else {
			// 首次作答决定得分归类，后续纠错只更新重试状态。
			first := attempts[0]
			item.Completed, item.FirstResult, item.FirstAttemptAt = true, first.Result, first.CreatedAt
			item.Source = "practice"
			summary.Total++
			summary.Completed++
			if assignmentIDs[first.ID] {
				item.Source = "assignment"
				summary.CompletedViaAssignment++
			}
			switch {
			case first.Result != "correct":
				item.Outcome = "needs_support"
				summary.NeedsSupport++
				for _, attempt := range attempts[1:] {
					if attempt.Result == "correct" {
						item.RetriedCorrect = true
						summary.NeedsSupportRetriedCorrect++
						break
					}
				}
			case snapshot.PrevResult == "correct":
				item.Outcome = "retained"
				summary.Retained++
			default:
				item.Outcome = "improved"
				summary.Improved++
			}
		}
		response.Items = append(response.Items, item)
	}
	if day.SchedulerVersion == "ladder_v2" {
		// V2 以显式 NeedsRetry 状态为准（不限于今日作答），短时重试单独呈现。
		for pair, state := range day.states {
			if !state.NeedsRetry || !isReviewMode(pair.mode) {
				continue
			}
			card, exists := day.cards[pair.cardID]
			if !exists || !eligiblePracticeCard(card, pair.mode) {
				continue
			}
			collectionName := day.allCollections[card.CollectionID]
			if collectionName == "" {
				collectionName = "未分组"
			}
			response.ShortTermRetries = append(response.ShortTermRetries, reviewRetry{
				card, pair.mode, collectionName, state.LastResult, state.RetryAt, state.IsShortTermRetryDue,
			})
		}
	} else {
		for pair, attempts := range pairs {
			last := attempts[len(attempts)-1]
			card, exists := day.cards[pair.cardID]
			if !exists || !isReviewMode(pair.mode) || last.Result == "correct" || !eligiblePracticeCard(card, pair.mode) {
				continue
			}
			state := day.states[pair]
			collectionName := day.allCollections[card.CollectionID]
			if collectionName == "" {
				collectionName = "未分组"
			}
			response.ShortTermRetries = append(response.ShortTermRetries, reviewRetry{
				card, pair.mode, collectionName, last.Result, state.DueAt, state.IsShortTermRetryDue,
			})
		}
	}
	sort.Slice(response.ShortTermRetries, func(i, j int) bool {
		a, b := response.ShortTermRetries[i], response.ShortTermRetries[j]
		if !a.ReadyAt.Equal(b.ReadyAt) {
			return a.ReadyAt.Before(b.ReadyAt)
		}
		if a.Card.ID != b.Card.ID {
			return a.Card.ID < b.Card.ID
		}
		return a.Mode < b.Mode
	})
	summary.AllCompleted = summary.Remaining == 0
	summary.Headline = summary.headline()
	return response, nil
}

func (summary reviewSummary) headline() string {
	if summary.Total == 0 {
		return "今天没有安排复习题。"
	}
	parts := []string{fmt.Sprintf("今天已完成 %d 题", summary.Completed)}
	if summary.Remaining > 0 {
		parts = append(parts, fmt.Sprintf("还有 %d 题待复习", summary.Remaining))
	}
	if summary.Retained > 0 {
		parts = append(parts, fmt.Sprintf("%d 题保持独立答对", summary.Retained))
	}
	if summary.Improved > 0 {
		parts = append(parts, fmt.Sprintf("%d 道上次未独立答对的题，这次自己做出来了", summary.Improved))
	}
	if summary.NeedsSupport > 0 {
		parts = append(parts, fmt.Sprintf("%d 题首次作答仍需巩固", summary.NeedsSupport))
	}
	if summary.NeedsSupportRetriedCorrect > 0 {
		parts = append(parts, fmt.Sprintf("其中 %d 题重试后已独立答对", summary.NeedsSupportRetriedCorrect))
	}
	return strings.Join(parts, "；") + "。"
}

type reviewModeProgress struct {
	Mode            string `json:"mode"`
	Stage           int    `json:"stage"`
	MasteryLabel    string `json:"masteryLabel"`
	DueDate         string `json:"dueDate"`
	DueAt           string `json:"dueAt"`
	IsDueToday      bool   `json:"isDueToday"`
	InTodayPlan     bool   `json:"inTodayPlan"`
	OverdueDays     int    `json:"overdueDays"`
	LastResult      string `json:"lastResult"`
	LastAttemptAt   string `json:"lastAttemptAt"`
	NextReviewLabel string `json:"nextReviewLabel"`
	DetailNote      string `json:"detailNote"`
	// 以下为 ladder_v2 附加字段（旧客户端忽略）：短时重试与待核对显式呈现。
	NeedsRetry  bool   `json:"needsRetry"`
	RetryAt     string `json:"retryAt"`
	NeedsReview bool   `json:"needsReview"`
}

type reviewCardProgress struct {
	CardID       string               `json:"cardId"`
	CollectionID string               `json:"collectionId"`
	Modes        []reviewModeProgress `json:"modes"`
}

type reviewCounts struct {
	TotalCards     int `json:"totalCards"`
	DuePairs       int `json:"duePairs"`
	DueCards       int `json:"dueCards"`
	TodayPlanCount int `json:"todayPlanCount"`
	MasteredPairs  int `json:"masteredPairs"`
	LearningPairs  int `json:"learningPairs"`
	UnlearnedPairs int `json:"unlearnedPairs"`
}

type reviewProgressResponse struct {
	reviewMetadata
	Counts reviewCounts         `json:"counts"`
	Items  []reviewCardProgress `json:"items"`
}

func (day reviewDay) progress(collection string) reviewProgressResponse {
	response := reviewProgressResponse{reviewMetadata: day.reviewMetadata, Items: []reviewCardProgress{}}
	inPlan := map[practicePair]bool{}
	for _, item := range day.plan {
		inPlan[practicePair{item.CardID, item.Mode}] = true
	}
	for _, card := range day.cards {
		_, active := day.collections[card.CollectionID]
		if collection != "" && collection != "all" && collection != card.CollectionID &&
			!(collection == "unassigned" && (card.CollectionID == "" || !active)) {
			continue
		}
		item := reviewCardProgress{CardID: card.ID, CollectionID: card.CollectionID, Modes: []reviewModeProgress{}}
		due := false
		for _, mode := range reviewModes {
			if !eligiblePracticeCard(card, mode) {
				continue
			}
			pair := practicePair{card.ID, mode}
			state := day.states[pair]
			retryAt := ""
			if !state.RetryAt.IsZero() {
				retryAt = state.RetryAt.UTC().Format(time.RFC3339Nano)
			}
			entry := reviewModeProgress{mode, state.Stage, state.MasteryLabel, state.DueDate, "",
				state.IsDueToday, inPlan[pair], state.OverdueDays, state.LastResult, state.LastAttemptAt, state.NextReviewLabel, state.DetailNote,
				state.NeedsRetry, retryAt, state.NeedsReview}
			if state.AttemptsCount == 0 {
				entry.MasteryLabel, entry.NextReviewLabel = "未学习", "未学习"
				response.Counts.UnlearnedPairs++
			} else {
				entry.DueAt = state.DueAt.UTC().Format(time.RFC3339Nano)
				if state.Stage >= 3 {
					response.Counts.MasteredPairs++
				} else {
					response.Counts.LearningPairs++
				}
			}
			if entry.IsDueToday {
				due = true
				response.Counts.DuePairs++
			}
			if entry.InTodayPlan {
				response.Counts.TodayPlanCount++
			}
			item.Modes = append(item.Modes, entry)
		}
		if due {
			response.Counts.DueCards++
		}
		response.Items = append(response.Items, item)
	}
	sort.Slice(response.Items, func(i, j int) bool { return response.Items[i].CardID < response.Items[j].CardID })
	response.Counts.TotalCards = len(response.Items)
	return response
}
