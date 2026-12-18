import type { Attempt, LearningMetrics, Mode, Result } from "./types";

export type { LearningMetrics };

export type HistoryFilters = {
  days: "all" | "7" | "30";
  mode: Mode | "all";
  result: Result | "all";
};

export type DatedAttempt = {
  attempt: Attempt;
  timestamp: number;
  day: string;
};

function localDayKey(date: Date) {
  return [
    date.getFullYear(),
    String(date.getMonth() + 1).padStart(2, "0"),
    String(date.getDate()).padStart(2, "0"),
  ].join("-");
}

function roundOneDecimal(value: number) {
  return Math.round(value * 10) / 10;
}

/**
 * 统一统计口径（metricVersion=2），与 Go learningMetrics 对齐：
 * assessed = correct+assisted+incorrect+revealed 为客观正确率分母；
 * different（待核对）与 typing(completed) 不入分母；分母为 0 时 independentAccuracy 为 null。
 * legacyCorrect/legacyAccuracy 保留旧口径（completed 计正确、分母为全部已答）并存一版。
 * 入参接受结果字符串（含练习的 "completed"），typing 结果不会出现在 Attempt.result 中。
 */
export function learningMetricsFromResults(results: readonly string[]): LearningMetrics {
  const m: LearningMetrics = {
    answered: 0,
    independentCorrect: 0,
    assisted: 0,
    incorrect: 0,
    revealed: 0,
    different: 0,
    typingCompleted: 0,
    assessed: 0,
    independentAccuracy: null,
    legacyCorrect: 0,
    legacyAccuracy: null,
    metricVersion: 2,
  };
  for (const result of results) {
    m.answered++;
    switch (result) {
      case "correct": m.independentCorrect++; break;
      case "assisted": m.assisted++; break;
      case "incorrect": m.incorrect++; break;
      case "revealed": m.revealed++; break;
      case "different": m.different++; break;
      case "completed": m.typingCompleted++; break;
    }
    m.assessed = m.independentCorrect + m.assisted + m.incorrect + m.revealed;
    m.independentAccuracy = m.assessed > 0 ? roundOneDecimal(100 * m.independentCorrect / m.assessed) : null;
    m.legacyCorrect = m.independentCorrect + m.typingCompleted;
    m.legacyAccuracy = m.answered > 0 ? roundOneDecimal(100 * m.legacyCorrect / m.answered) : null;
  }
  return m;
}

export function learningMetricsFromAttempts(attempts: readonly Attempt[]): LearningMetrics {
  return learningMetricsFromResults(attempts.map(attempt => attempt.result));
}

export function prepareHistory(attempts: Attempt[]): DatedAttempt[] {
  return attempts.map(attempt => {
    const date = new Date(attempt.createdAt);
    const timestamp = date.getTime();
    return Number.isFinite(timestamp)
      ? { attempt, timestamp, day: localDayKey(date) }
      : { attempt, timestamp: -Infinity, day: "" };
  }).sort((a, b) => b.timestamp - a.timestamp || a.attempt.id.localeCompare(b.attempt.id));
}

export function summarizeHistory(history: DatedAttempt[], now: Date) {
  const day = localDayKey(now);
  let correct = 0;
  let today = 0;
  for (const row of history) {
    if (row.attempt.result === "correct") correct++;
    if (row.day === day) today++;
  }
  return { total: history.length, correct, today };
}

export function filterHistory(history: DatedAttempt[], filters: HistoryFilters, now: Date) {
  let start = -Infinity;
  let end = Infinity;
  if (filters.days !== "all") {
    start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - Number(filters.days) + 1).getTime();
    end = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).getTime();
  }
  return history.filter(({ attempt, timestamp }) =>
    timestamp >= start && timestamp < end
    && (filters.mode === "all" || attempt.mode === filters.mode)
    && (filters.result === "all" || attempt.result === filters.result),
  );
}

export function groupHistoryByDay(rows: DatedAttempt[]) {
  const groups = new Map<string, DatedAttempt[]>();
  for (const row of rows) {
    const group = groups.get(row.day);
    if (group) group.push(row);
    else groups.set(row.day, [row]);
  }
  return groups;
}

export function paginateRecords<T>(items: T[], requestedPage: number, pageSize: number) {
  const pages = Math.max(1, Math.ceil(items.length / pageSize));
  const page = Math.min(requestedPage, pages);
  const offset = (page - 1) * pageSize;
  return {
    items: items.slice(offset, offset + pageSize),
    page,
    pages,
    first: items.length ? offset + 1 : 0,
    last: Math.min(offset + pageSize, items.length),
    total: items.length,
  };
}

export function summarizeWeek(history: DatedAttempt[], now: Date) {
  const rows = filterHistory(history, { days: "7", mode: "all", result: "all" }, now);
  const byCard = new Map<string, Map<Mode, DatedAttempt[]>>();
  for (const row of rows) {
    const { cardId, mode } = row.attempt;
    const modes = byCard.get(cardId) ?? new Map<Mode, DatedAttempt[]>();
    const evidence = modes.get(mode) ?? [];
    evidence.push(row);
    modes.set(mode, evidence);
    byCard.set(cardId, modes);
  }
  const difficulties: DatedAttempt[][] = [];
  let correctedCards = 0;
  const needsPractice = ({ attempt }: DatedAttempt) =>
    attempt.result === "incorrect" || attempt.result === "assisted" || attempt.result === "revealed";
  for (const modes of byCard.values()) {
    const evidence = [...modes.values()];
    if (evidence.some(group => {
      let earliestError: DatedAttempt | undefined;
      for (let index = group.length - 1; index >= 0; index--) {
        if (group[index].attempt.result === "incorrect") {
          earliestError = group[index];
          break;
        }
      }
      const errorDay = earliestError?.day;
      return errorDay && group.some(row =>
        errorDay < row.day && row.attempt.result === "correct" &&
        row.attempt.hint === false && row.attempt.revealed === false
      );
    })) correctedCards++;
    const unresolved = evidence.filter(group => needsPractice(group[0]));
    unresolved.sort((a, b) => b.filter(needsPractice).length - a.filter(needsPractice).length ||
      b[0].timestamp - a[0].timestamp);
    if (unresolved[0]) difficulties.push(unresolved[0]);
  }
  difficulties.sort((a, b) => b.filter(needsPractice).length - a.filter(needsPractice).length ||
    b[0].timestamp - a[0].timestamp);
  return { attempts: rows.length, cards: byCard.size, correctedCards, difficulties };
}
