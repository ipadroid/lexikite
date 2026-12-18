package main

import (
	"time"

	"wordcard/internal/learning"
)

// ladderV2 为双时间轴调度器（默认关闭，经 WORDY_REVIEW_SCHEDULER=ladder_v2 显式开启）：
// 长期到期 DueDate 是家庭时区自然日（AddDate），短时重试 RetryAt 是绝对时间；
// 只有达到真实长期到期日、当天未推进过的独立答对才升阶（间隔 1/3/7/14/30/60 天）。
// 与 R10 learningMetrics 口径一致：typing 不参与、different 不降阶只标记待核对。
// 纯逻辑实现已迁入 internal/learning，本文件仅保留空结构体包装与同名签名委托。
type ladderV2 struct{}

func (ladderV2) Version() string { return "ladder_v2" }

// applyLadderV2Transition 是从 Evaluate 抽出的单步状态转移，供重放、投影增量维护与
// 投影全历史重放共用。返回 (新状态, 是否应存入状态表)：typing 与未知 result 与原
// Evaluate 一样不产生/不更新状态（原状态原样保留）。
func applyLadderV2Transition(existing ReviewCardState, a timedReviewAttempt, loc *time.Location) (ReviewCardState, bool) {
	return learning.ApplyLadderV2Transition(existing, timedReviewAttemptSnapshot(a), loc)
}

func (ladderV2) Evaluate(attempts []Attempt, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.EvaluateLadderV2(reviewAttemptSnapshots(attempts), loc, now))
}

// replayLadderV2Core 重放核心状态（不做 finalize）；bounded=true 时与 Evaluate 一样在
// 超过 now 后停止，bounded=false 时重放全部历史（投影全量重建用）。
func replayLadderV2Core(attempts []Attempt, loc *time.Location, now time.Time, bounded bool) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.ReplayLadderV2Core(reviewAttemptSnapshots(attempts), loc, now, bounded))
}

// finalizeLadderV2 由核心状态计算展示字段（原 Evaluate 收尾循环）。
func finalizeLadderV2(states map[practicePair]ReviewCardState, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	return practiceStatesFromLearning(learning.FinalizeLadderV2(learningStatesFromPractice(states), loc, now))
}
