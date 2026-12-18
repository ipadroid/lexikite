/**
 * 自主练习（ReviewPractice）单轮小结纯函数与队列上限。
 * 口径与 R10 learningMetrics 一致（metricVersion=2）：
 * different（待核对）与 typing/completed（跟打）不入客观正确率分母；
 * 已判定 = correct + assisted + incorrect + revealed。
 */
export type PracticeOutcome = { id: string; cardId: string; mode: string; result: string };

export type PracticeSummary = {
  total: number;
  correct: number;
  assisted: number;
  incorrect: number;
  revealed: number;
  different: number;
  typing: number;
  assessed: number;
  independentAccuracy: number | null;
  retry: PracticeOutcome[];
};

export function summarizeSession(results: readonly PracticeOutcome[]): PracticeSummary {
  const unique = [...new Map(results.map((r) => [r.id, r])).values()];
  const count = (result: string) => unique.filter((r) => r.result === result).length;
  const correct = count("correct");
  const assisted = count("assisted");
  const incorrect = count("incorrect");
  const revealed = count("revealed");
  const different = count("different");
  const typing = count("completed");
  const assessed = correct + assisted + incorrect + revealed;
  return {
    total: unique.length,
    correct,
    assisted,
    incorrect,
    revealed,
    different,
    typing,
    assessed,
    independentAccuracy: assessed ? correct / assessed : null,
    retry: unique.filter((r) => ["assisted", "incorrect", "revealed", "different"].includes(r.result)),
  };
}

/** 自主练习默认单轮题数上限；界面可选 5/10/20。 */
export const defaultPracticeQueueLimit = 10;

/** 截断自主练习队列，保留靠前（到期优先排序后）的题目；limit 小于 1 时返回空队列。 */
export function limitPracticeQueue<T>(queue: readonly T[], limit = defaultPracticeQueueLimit): T[] {
  const cap = Math.floor(limit);
  if (!Number.isFinite(cap) || cap < 1) return [];
  return queue.slice(0, cap);
}
