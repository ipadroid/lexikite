import {
  learningMetricsFromAttempts,
  prepareHistory,
} from "./learning-records-model";
import type { Attempt, LearningMetrics } from "./types";

/**
 * 学生「我的」进度聚合（R09）：只接受当前档案的 attempts，统计口径与
 * 家长学习记录共用 learning-records-model（统一 metricVersion=2 口径）。
 * 传入 attempts 即使混入他人记录也会先按 learnerId 严格过滤——
 * 无归属（learnerId 缺失）的旧记录不进入学生视图，避免串到其他档案。
 */
export type StudentProgressSummary = {
  /** 当前档案全部作答数（含日期不可读的记录，与 prepareHistory 口径一致）。 */
  totalAttempts: number;
  /** 本地自然日「今天」完成的题数。 */
  todayCount: number;
  /** 有有效客观作答的卡片数（去重卡片）。 */
  practicedCardCount: number;
  /** 待巩固卡片数：最近一次同卡同题型结果仍为答错/提示后答对/看答案。 */
  needsPracticeCardCount: number;
  /** 最近 7 个自然日（含今天）作答数。 */
  last7DaysAttempts: number;
  /** 最近 7 天内练过的去重卡片数。 */
  last7DaysCardCount: number;
  /** 统一口径指标（different/typing 不入客观正确率分母）。 */
  metrics: LearningMetrics;
  /** 独立正确率百分比（分母为 0 时为 null，视图不得显示为 0%）。 */
  independentAccuracy: number | null;
  /** 是否有任何学习记录。 */
  hasData: boolean;
};

const NEEDS_PRACTICE_RESULTS = new Set(["incorrect", "assisted", "revealed"]);

function localDayKey(date: Date): string {
  return [
    date.getFullYear(),
    String(date.getMonth() + 1).padStart(2, "0"),
    String(date.getDate()).padStart(2, "0"),
  ].join("-");
}

export function summarizeStudentProgress(
  attempts: readonly Attempt[],
  learnerId: string,
  now: Date,
): StudentProgressSummary {
  const mine = learnerId
    ? attempts.filter((attempt) => attempt.learnerId === learnerId)
    : [];
  const history = prepareHistory([...mine]);
  const todayKey = localDayKey(now);
  const weekStart = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 6);
  const weekStartKey = localDayKey(weekStart);

  let todayCount = 0;
  let last7DaysAttempts = 0;
  const last7DaysCards = new Set<string>();
  const practicedCards = new Set<string>();
  for (const row of history) {
    practicedCards.add(row.attempt.cardId);
    if (row.day === todayKey) todayCount++;
    if (row.day >= weekStartKey && row.day <= todayKey) {
      last7DaysAttempts++;
      last7DaysCards.add(row.attempt.cardId);
    }
  }

  // 待巩固：prepareHistory 已按时间倒序，同卡同题型第一条即最近一次。
  const latestByCardMode = new Map<string, Attempt>();
  for (const row of history) {
    const key = `${row.attempt.cardId}::${row.attempt.mode}`;
    if (!latestByCardMode.has(key)) latestByCardMode.set(key, row.attempt);
  }
  const needsPracticeCards = new Set<string>();
  for (const attempt of latestByCardMode.values()) {
    if (NEEDS_PRACTICE_RESULTS.has(attempt.result)) needsPracticeCards.add(attempt.cardId);
  }

  const metrics = learningMetricsFromAttempts(mine);
  return {
    totalAttempts: mine.length,
    todayCount,
    practicedCardCount: practicedCards.size,
    needsPracticeCardCount: needsPracticeCards.size,
    last7DaysAttempts,
    last7DaysCardCount: last7DaysCards.size,
    metrics,
    independentAccuracy: metrics.independentAccuracy,
    hasData: mine.length > 0,
  };
}
