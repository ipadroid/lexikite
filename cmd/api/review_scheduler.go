package main

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"wordcard/internal/learning"
)

// reviewDateFormat/defaultReviewTimezone 为基线常量名，值统一来自
// internal/learning（全仓单一实现），供投影/路由/测试既有引用复用。
const reviewDateFormat = learning.DateFormat
const defaultReviewTimezone = learning.DefaultReviewTimezone

type ReviewScheduler interface {
	Version() string
	Evaluate(attempts []Attempt, loc *time.Location, now time.Time) map[practicePair]ReviewCardState
}

// ReviewCardState 是调度状态类型，内部实现已迁入 internal/learning.CardState；
// 此处以类型别名保留基线名与全部字段可达性（原未导出 qualified 改名为导出
// QualifiedAt，JSON 排除，与旧形态一致）。未用定义类型的原因：ReviewCardState
// 无方法、仅字段访问，定义类型会迫使每处 map 值转换且丢失别名同一性；投影与
// 测试对该字段的引用随之机械改名（见提交说明）。
type ReviewCardState = learning.CardState

// schedulerFor 按版本字符串选择调度器；未知/空版本一律回退 ladder_v1（安全默认）。
func schedulerFor(version string) ReviewScheduler {
	if version == "ladder_v2" {
		return ladderV2{}
	}
	return ladderV1{}
}

// schedulerFromEnv 读取环境开关选择当日新计划的调度器，默认关（ladder_v1）。
// 开启方式：WORDY_REVIEW_SCHEDULER=ladder_v2；影子模式 ladder_v2_shadow 对外仍返回
// ladder_v1（经 shadowReviewScheduler 包装同步双算，见 review_scheduler_shadow.go）。
// 未知/空值一律回退 ladder_v1（schedulerFor 的安全默认不变）。
func schedulerFromEnv() ReviewScheduler {
	if reviewShadowEnabled() {
		return shadowReviewScheduler{base: ladderV1{}}
	}
	return schedulerFor(strings.TrimSpace(os.Getenv("WORDY_REVIEW_SCHEDULER")))
}

type ladderV1 struct{}

func (ladderV1) Version() string { return "ladder_v1" }

// reviewLocation 纯时区逻辑已迁入 internal/learning，本处仅作同名包装。
func reviewLocation(tz string) *time.Location {
	return learning.ReviewLocation(tz)
}

func familyReviewLocation(tx *sql.Tx, owner string) (*time.Location, error) {
	var tz string
	err := tx.QueryRow("SELECT timezone FROM users WHERE id=?", owner).Scan(&tz)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return reviewLocation(tz), err
}

type timedReviewAttempt struct {
	Attempt
	when time.Time
}

// orderedReviewAttempts 保留基线签名：排序逻辑唯一实现在
// learning.OrderedAttempts，本包装据其返回的输入下标重建原 Attempt
// （Attempt 含调度不需要的字段，快照无法无损还原），不复制排序逻辑。
func orderedReviewAttempts(attempts []Attempt) []timedReviewAttempt {
	ordered := learning.OrderedAttempts(reviewAttemptSnapshots(attempts))
	list := make([]timedReviewAttempt, 0, len(ordered))
	for _, item := range ordered {
		list = append(list, timedReviewAttempt{attempts[item.Index], item.When})
	}
	return list
}

// reviewDayDifference 保留基线名，纯函数实现已迁入 internal/learning。
func reviewDayDifference(from, to string) int {
	return learning.ReviewDayDifference(from, to)
}

// applyLadderV1Transition 是从 Evaluate 抽出的单步状态转移，供重放（Evaluate）、
// 投影增量维护与投影全历史重放共用；纯逻辑实现已迁入 internal/learning，本处仅作同名包装。
func applyLadderV1Transition(state ReviewCardState, item timedReviewAttempt, loc *time.Location) ReviewCardState {
	return learning.ApplyLadderV1Transition(state, timedReviewAttemptSnapshot(item), loc)
}

// v1StageIntervalsHours 保留基线名（投影重建引用），值来自 internal/learning 的单一实现。
var v1StageIntervalsHours = learning.V1StageIntervalsHours

// finalizeLadderV1 由核心状态计算到期日与展示字段（原 Evaluate 收尾循环）；
// 投影重建时先由投影行恢复核心状态，再调用本函数得到与重放一致的完整状态。
// 纯逻辑实现已迁入 internal/learning，本处仅转换 map 键（practicePair↔learning.Pair）后委托。
func finalizeLadderV1(states map[practicePair]ReviewCardState, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.FinalizeLadderV1(learningStatesFromPractice(states), loc, now))
}

func (ladderV1) Evaluate(attempts []Attempt, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.EvaluateLadderV1(reviewAttemptSnapshots(attempts), loc, now))
}

// replayLadderV1Core 重放核心状态（不做 finalize）；bounded=true 时与 Evaluate 一样
// 在超过 now 后停止，bounded=false 时重放全部历史（投影全量重建用）。
func replayLadderV1Core(attempts []Attempt, loc *time.Location, now time.Time, bounded bool) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.ReplayLadderV1Core(reviewAttemptSnapshots(attempts), loc, now, bounded))
}

// --- Attempt/pair 快照转换（包装层唯一职责，learning 只见自有类型） ---

func reviewAttemptSnapshot(a Attempt) learning.ReviewAttempt {
	return learning.ReviewAttempt{
		ID: a.ID, CardID: a.CardID, Mode: a.Mode, Result: a.Result,
		CreatedAt: a.CreatedAt, Hint: a.Hint, Revealed: a.Revealed,
	}
}

func reviewAttemptSnapshots(attempts []Attempt) []learning.ReviewAttempt {
	snapshots := make([]learning.ReviewAttempt, len(attempts))
	for i, a := range attempts {
		snapshots[i] = reviewAttemptSnapshot(a)
	}
	return snapshots
}

func timedReviewAttemptSnapshot(item timedReviewAttempt) learning.TimedReviewAttempt {
	return learning.TimedReviewAttempt{Attempt: reviewAttemptSnapshot(item.Attempt), When: item.when}
}

func learningStatesFromPractice(states map[practicePair]ReviewCardState) map[learning.Pair]learning.CardState {
	if states == nil {
		return nil
	}
	out := make(map[learning.Pair]learning.CardState, len(states))
	for pair, state := range states {
		out[learning.Pair{CardID: pair.cardID, Mode: pair.mode}] = state
	}
	return out
}

func practiceStatesFromLearning(states map[learning.Pair]learning.CardState) map[practicePair]ReviewCardState {
	if states == nil {
		return nil
	}
	out := make(map[practicePair]ReviewCardState, len(states))
	for pair, state := range states {
		out[practicePair{pair.CardID, pair.Mode}] = state
	}
	return out
}
