package learning

import (
	"fmt"
	"sort"
	"time"
)

// Review scheduling pure logic (ladder_v1/v2 state transitions, finalize,
// replay core and due-date calculation), migrated verbatim in behaviour
// from cmd/api/review_scheduler.go and review_scheduler_v2.go. This package
// only depends on the standard library; cmd/api keeps wrapper types with
// identical names/signatures and converts Attempt/practicePair at the edge.

// DateFormat is the natural-day date layout used for due dates.
const DateFormat = "2006-01-02"

// DefaultReviewTimezone is the fallback family timezone.
const DefaultReviewTimezone = "Asia/Shanghai"

// ReviewLocation resolves a timezone name to a *time.Location, falling back
// to DefaultReviewTimezone (fixed +08:00 if tzdata is unavailable).
func ReviewLocation(tz string) *time.Location {
	if tz != "" && tz != "Local" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation(DefaultReviewTimezone); err == nil {
		return loc
	}
	return time.FixedZone(DefaultReviewTimezone, 8*3600)
}

// Pair identifies one (card, mode) ability state.
type Pair struct {
	CardID string
	Mode   string
}

// CardState is the review state of one Pair. Field layout and order match
// the former cmd/api ReviewCardState; the formerly unexported "qualified"
// timestamp is exported here as QualifiedAt and excluded from JSON so the
// marshaled form is unchanged.
type CardState struct {
	Stage         int
	AttemptsCount int
	DueAt         time.Time
	DueDate       string
	// NeedsRetry/RetryAt/NeedsReview 为 ladder_v2 显式状态字段（不用 LastResult 推断短时重试）；
	// ladder_v1 不设置这三项。新增字段仅经 progress DTO 附加输出，旧客户端忽略即可。
	NeedsRetry          bool
	RetryAt             time.Time
	NeedsReview         bool
	IsDueToday          bool
	OverdueDays         int
	IsShortTermRetryDue bool
	MasteryLabel        string
	NextReviewLabel     string
	LastResult          string
	LastAttemptAt       string
	LastAttemptID       string
	DetailNote          string
	Reason              string
	QualifiedAt         time.Time `json:"-"`
}

// ReviewAttempt is the scheduling snapshot of one attempt. It is separate
// from AttemptSnapshot (the grading snapshot with only Answer/Hint/Revealed/
// Mode): scheduling needs ID/CardID/Mode/Result/CreatedAt, which the grading
// snapshot does not carry, and extending it would couple due-date logic into
// the grading API.
type ReviewAttempt struct {
	ID        string
	CardID    string
	Mode      string
	Result    string
	CreatedAt string
	Hint      bool
	Revealed  bool
}

// TimedReviewAttempt is a ReviewAttempt with its parsed creation time.
// Index is the attempt's index in the input slice passed to
// OrderedAttempts, so callers holding richer attempt records can recover
// the original record losslessly.
type TimedReviewAttempt struct {
	Attempt ReviewAttempt
	When    time.Time
	Index   int
}

// OrderedAttempts filters out attempts whose CreatedAt cannot be parsed as
// RFC3339Nano and sorts the rest by (When, ID). This is the single sorting
// implementation for review attempts in the whole repository.
func OrderedAttempts(attempts []ReviewAttempt) []TimedReviewAttempt {
	list := make([]TimedReviewAttempt, 0, len(attempts))
	for i, attempt := range attempts {
		if when, err := time.Parse(time.RFC3339Nano, attempt.CreatedAt); err == nil {
			list = append(list, TimedReviewAttempt{Attempt: attempt, When: when, Index: i})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].When.Equal(list[j].When) {
			return list[i].Attempt.ID < list[j].Attempt.ID
		}
		return list[i].When.Before(list[j].When)
	})
	return list
}

// ReviewDayDifference returns whole days from date `from` to date `to`
// (both formatted with DateFormat); unparseable dates parse as zero time.
func ReviewDayDifference(from, to string) int {
	a, _ := time.Parse(DateFormat, from)
	b, _ := time.Parse(DateFormat, to)
	return int(b.Sub(a) / (24 * time.Hour))
}

// ApplyLadderV1Transition 是从 Evaluate 抽出的单步状态转移，供重放（Evaluate）、
// 投影增量维护与投影全历史重放共用；语义与原 Evaluate 循环体逐行一致。
func ApplyLadderV1Transition(state CardState, item TimedReviewAttempt, loc *time.Location) CardState {
	state.AttemptsCount++
	state.LastResult, state.LastAttemptAt, state.LastAttemptID = item.Attempt.Result, item.Attempt.CreatedAt, item.Attempt.ID
	state.Reason = "上次独立答对，按间隔复测"
	if item.Attempt.Result != "correct" {
		state.Stage, state.QualifiedAt = 0, time.Time{}
		state.DueAt = item.When.Add(10 * time.Minute)
		state.Reason = "上次答错了，再试一次巩固记忆"
		if item.Attempt.Hint || item.Attempt.Revealed || item.Attempt.Result == "assisted" || item.Attempt.Result == "revealed" {
			state.Reason = "上次用了提示，再试一次"
		}
	} else if state.QualifiedAt.IsZero() || item.When.Sub(state.QualifiedAt) >= 20*time.Hour {
		if !state.QualifiedAt.IsZero() {
			days := ReviewDayDifference(state.QualifiedAt.In(loc).Format(DateFormat), item.When.In(loc).Format(DateFormat))
			if days > 0 {
				state.Reason = fmt.Sprintf("上次隔了 %d 天独立答对", days)
			}
		}
		state.Stage = min(state.Stage+1, 4)
		state.QualifiedAt = item.When
		state.DueAt = item.When.Add([4]time.Duration{24, 72, 168, 336}[state.Stage-1] * time.Hour)
	}
	return state
}

// V1StageIntervalsHours is the ladder_v1 stage interval table (hours as
// durations), shared with the projection rebuild path in cmd/api.
var V1StageIntervalsHours = [4]time.Duration{24 * time.Hour, 72 * time.Hour, 168 * time.Hour, 336 * time.Hour}

// FinalizeLadderV1 由核心状态计算到期日与展示字段（原 Evaluate 收尾循环）；
// 投影重建时先由投影行恢复核心状态，再调用本函数得到与重放一致的完整状态。
func FinalizeLadderV1(states map[Pair]CardState, loc *time.Location, now time.Time) map[Pair]CardState {
	today := now.In(loc).Format(DateFormat)
	for pair, state := range states {
		state.DueDate = state.DueAt.In(loc).Format(DateFormat)
		days := ReviewDayDifference(today, state.DueDate)
		state.IsDueToday = days <= 0
		state.OverdueDays = max(0, -days)
		state.IsShortTermRetryDue = state.LastResult != "correct" && !now.Before(state.DueAt)
		state.MasteryLabel = "待巩固"
		switch {
		case state.Stage >= 3:
			state.MasteryLabel = "已巩固"
		case state.Stage == 0:
			state.MasteryLabel = "学习中"
		}
		switch {
		case days <= 0:
			state.NextReviewLabel = "今天复习"
		case days == 1:
			state.NextReviewLabel = "明天复习"
		default:
			state.NextReviewLabel = fmt.Sprintf("%d 天后", days)
		}
		state.DetailNote = state.Reason
		if state.OverdueDays > 0 {
			state.DetailNote += fmt.Sprintf("，已逾期 %d 天", state.OverdueDays)
		}
		states[pair] = state
	}
	return states
}

// EvaluateLadderV1 评估 ladder_v1 状态（有界重放 + finalize）。
func EvaluateLadderV1(attempts []ReviewAttempt, loc *time.Location, now time.Time) map[Pair]CardState {
	return FinalizeLadderV1(ReplayLadderV1Core(attempts, loc, now, true), loc, now)
}

// ReplayLadderV1Core 重放核心状态（不做 finalize）；bounded=true 时与 Evaluate 一样
// 在超过 now 后停止，bounded=false 时重放全部历史（投影全量重建用）。
func ReplayLadderV1Core(attempts []ReviewAttempt, loc *time.Location, now time.Time, bounded bool) map[Pair]CardState {
	states := map[Pair]CardState{}
	for _, item := range OrderedAttempts(attempts) {
		if bounded && item.When.After(now) {
			break
		}
		pair := Pair{item.Attempt.CardID, item.Attempt.Mode}
		states[pair] = ApplyLadderV1Transition(states[pair], item, loc)
	}
	return states
}
