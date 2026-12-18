package main

import (
	"log/slog"
	"os"
	"strings"
	"time"

	"wordcard/internal/learning"
)

// R11 双算影子模式（WORDY_REVIEW_SCHEDULER=ladder_v2_shadow）：对外行为与 ladder_v1
// 逐项一致（Version、今日计划、组卷 due、进度结果、daily_review_plans.scheduler_version
// 均不变），但每次调度评估同步计算 ladder_v2 并以 slog 输出聚合差异计数。
//
// 日志通道：现有代码无全局 logger 注入点——main.go 的 requestLogger 只传给
// requestLogMiddleware（request_log.go 在 logger 为 nil 时回退 slog.Default()）。影子日志
// 与之一致使用 slog.Default()（默认 Info 级、输出 stderr），聚合记录用 Info、影子自身
// 失败用 Warn；仅含计数与版本号字段，绝不记录卡片 ID、答案、孩子姓名等内容。
//
// 频率：每次主评估一条聚合日志。today/progress 在请求路径每次请求记一条（与 R14 请求日志
// 同量级，每条仅十余个计数字段、无 DB 写入），组卷每次候选计算记一条；默认关闭（env 未设/
// 未知值不启用），启用评估期可按端点/时间窗聚合 stage/due/needsRetry 差异率观察。
const reviewSchedulerShadowValue = "ladder_v2_shadow"

// reviewShadowEnabled 报告是否启用影子双算（与 schedulerFromEnv 一样先 TrimSpace，
// 大小写敏感，未知值视为关闭并回退 ladder_v1）。
func reviewShadowEnabled() bool {
	return strings.TrimSpace(os.Getenv("WORDY_REVIEW_SCHEDULER")) == reviewSchedulerShadowValue
}

// reviewShadowDiff 是两组状态的聚合差异计数（纯函数产物）；纯差异逻辑已迁入
// internal/learning.ShadowDiff，此处以类型别名保留基线名。
type reviewShadowDiff = learning.ShadowDiff

// diffReviewStates 计算 base 与 shadow 两组状态的聚合差异（纯函数，不修改入参）。
// 口径：TotalPairs 为并集；Stage/DueDate/NeedsRetry/RetryAt 仅对两边都存在的 pair 比较；
// RetryAt 用 Equal 比较时刻（同一时刻不同时区表示视为相等，零值与零值相等）。
// 实现已迁入 internal/learning，本包装仅转换 map 键（practicePair↔learning.Pair）后委托。
func diffReviewStates(base, shadow map[practicePair]ReviewCardState) reviewShadowDiff {
	return learning.DiffReviewStates(learningStatesFromPractice(base), learningStatesFromPractice(shadow))
}

type reviewShadowEvaluator func(attempts []Attempt, loc *time.Location, now time.Time) map[practicePair]ReviewCardState

// emitReviewShadowDiff 以真实 ladder_v2 评估器发出一条聚合影子日志。
func emitReviewShadowDiff(baseStates map[practicePair]ReviewCardState, attempts []Attempt, loc *time.Location, now time.Time) {
	emitReviewShadowDiffWithEvaluator(baseStates, attempts, loc, now, ladderV2{}.Evaluate)
}

// emitReviewShadowDiffWithEvaluator 同步计算影子状态并记录聚合差异。
// 防御式：影子计算 panic 时只记录失败日志（不回错、不向上抛），绝不影响主结果返回。
// 影子评估基于同一次有界评估的 attempts 输入（Evaluate 内部按 now 截断），不走投影全历史
// 重放（bounded=false 的回填路径），避免未来作答与截断口径漂移；纯计算不写计划/投影/任何表。
func emitReviewShadowDiffWithEvaluator(baseStates map[practicePair]ReviewCardState, attempts []Attempt, loc *time.Location, now time.Time, evaluate reviewShadowEvaluator) (diff reviewShadowDiff, ok bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Default().Warn("review_scheduler_shadow_failed",
				slog.String("stage", "evaluate"),
				slog.Any("error", recovered))
		}
	}()
	shadowStates := evaluate(attempts, loc, now)
	diff = diffReviewStates(baseStates, shadowStates)
	slog.Default().Info("review_scheduler_shadow_diff",
		slog.String("base_scheduler", "ladder_v1"),
		slog.String("shadow_scheduler", "ladder_v2"),
		slog.Int("pair_total", diff.TotalPairs),
		slog.Int("stage_diff_pairs", diff.StageDiffPairs),
		slog.Int("due_date_diff_pairs", diff.DueDateDiffPairs),
		slog.Int("needs_retry_diff_pairs", diff.NeedsRetryDiffPairs),
		slog.Int("retry_at_diff_pairs", diff.RetryAtDiffPairs),
		slog.Int("pair_set_diff_pairs", diff.PairSetDiffPairs),
		slog.Int("stage_up_pairs", diff.StageUpPairs),
		slog.Int("stage_down_pairs", diff.StageDownPairs),
		slog.Int("due_earlier_pairs", diff.DueEarlierPairs),
		slog.Int("due_later_pairs", diff.DueLaterPairs),
		slog.Int("due_date_unparseable_pairs", diff.DueDateUnparseablePairs),
		slog.Int("due_max_abs_days_diff", diff.DueMaxAbsDaysDiff),
		slog.Int("needs_retry_only_shadow_pairs", diff.NeedsRetryOnlyShadowPairs),
		slog.Int("needs_retry_only_base_pairs", diff.NeedsRetryOnlyBasePairs),
		slog.Int("pair_set_only_base_pairs", diff.PairSetOnlyBasePairs),
		slog.Int("pair_set_only_shadow_pairs", diff.PairSetOnlyShadowPairs),
		slog.Int("pair_set_only_base_typing_pairs", diff.PairSetOnlyBaseTypingPairs),
	)
	return diff, true
}

// shadowReviewScheduler 是 shadow 模式下 schedulerFromEnv 返回的包装调度器：
// Version 与 Evaluate 结果与 ladder_v1 逐项一致，仅在每次 Evaluate 时同步影子双算记日志。
// 组卷候选（practice_papers.go 经 schedulerFromEnv().Evaluate）据此自动覆盖，无需改动调用点。
type shadowReviewScheduler struct {
	base ReviewScheduler
}

func (s shadowReviewScheduler) Version() string { return s.base.Version() }

func (s shadowReviewScheduler) Evaluate(attempts []Attempt, loc *time.Location, now time.Time) map[practicePair]ReviewCardState {
	states := s.base.Evaluate(attempts, loc, now)
	emitReviewShadowDiff(states, attempts, loc, now)
	return states
}

// unwrapShadowReviewScheduler 解包影子包装，返回本体调度器（供 loadReviewDay 内部统一使用，
// 避免同请求内投影回退 Evaluate 与计划生成 Evaluate 重复打影子日志）。
func unwrapShadowReviewScheduler(scheduler ReviewScheduler) ReviewScheduler {
	if wrapped, ok := scheduler.(shadowReviewScheduler); ok {
		return wrapped.base
	}
	return scheduler
}
