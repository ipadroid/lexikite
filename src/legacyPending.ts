import type { Attempt } from "./types";
import type { SessionMode } from "./db";

/** learnerId 为空（含缺失、空串、纯空白）即视为无归属的历史 pending。 */
export function isEmptyLearnerId(learnerId: string | undefined): boolean {
  return !learnerId || learnerId.trim() === "";
}

/** 从 pending attempts 中分类出空归属条目（保持原顺序，返回原对象引用）。 */
export function emptyLearnerAttempts<T extends { learnerId?: string }>(items: readonly T[]): T[] {
  return items.filter((item) => isEmptyLearnerId(item.learnerId));
}

/** 分类：空归属与已归属两组；已归属条目不被改写、不被移除。 */
export function classifyPendingAttempts<T extends { learnerId?: string }>(
  items: readonly T[],
): { empty: T[]; assigned: T[] } {
  const empty: T[] = [];
  const assigned: T[] = [];
  for (const item of items) {
    if (isEmptyLearnerId(item.learnerId)) empty.push(item);
    else assigned.push(item);
  }
  return { empty, assigned };
}

/**
 * 是否应在同步前暂停：仅家长模式、且当前作用域有具体档案（scope.learner 非空，
 * 与 saveAttempt 新保存时的回填条件同源）时，存在空归属 pending 才暂停整轮同步。
 * 学生模式维持现行排除行为（过滤、不回填、不丢弃），故永不暂停。
 */
export function shouldPauseForLegacyPending(
  mode: SessionMode,
  scopeLearner: string,
  items: readonly { learnerId?: string }[],
): boolean {
  if (mode !== "parent") return false;
  if (!scopeLearner || scopeLearner.trim() === "") return false;
  return emptyLearnerAttempts(items).length > 0;
}

/**
 * 指定档案回填：仅空归属条目改写 learnerId（返回新对象），已归属条目原样保留引用。
 * 纯函数不写存储；落盘由 repository/db 在同一事务内同步改写 pending 与本地副本，
 * 之后走正常 acknowledge 推送流程，不绕过 CAS/ack。
 */
export function assignLearnerToAttempts<T extends Attempt>(
  items: readonly T[],
  targetLearnerId: string,
): T[] {
  if (!targetLearnerId || targetLearnerId.trim() === "") {
    throw new Error("请指定要归属的学习档案");
  }
  return items.map((item) =>
    isEmptyLearnerId(item.learnerId) ? { ...item, learnerId: targetLearnerId } : item,
  );
}

/** 丢弃：从待推送集合中移除指定 id（本地 attempts 副本的保留/删除由存储层决定）。 */
export function removeAttemptsById<T extends { id: string }>(items: readonly T[], ids: readonly string[]): T[] {
  const discarded = new Set(ids);
  return items.filter((item) => !discarded.has(item.id));
}

/** 节流签名：同一会话内对同一批空归属条目只提示一次（id 集合变化即新签名）。 */
export function legacyPendingSignature(account: string, epoch: number, ids: readonly string[]): string {
  return `${account}:${epoch}:${[...ids].sort().join(",")}`;
}
