import type { Card, Mode } from "./types";

/**
 * 学习记录页一键下发任务的 payload 组装（纯逻辑，无 React 状态）。
 *
 * 口径说明：
 * - 复用既有 assignments 接口的手动选题（selection="manual" + cardIds），
 *   按集合内每张卡首个 pair 的题型计 counts；scope 固定 "all"，不再按进度二次过滤，
 *   保证下发卡片集合与点击时页面展示的集合一致（归属当前学习档案，标题带来源语义）。
 * - 后端组卷要求每张卡至多出现一次且单套题最多 50 题：同一卡片在多个题型重复出现时
 *   只保留首个 pair；总数超过 50 时按顺序拆批（每批一个任务，标题标注第几批）。
 * - 卡片不存在、已删除、无卡片库或卡片库已归档/删除时该 pair 不下发
 *   （assignments 接口要求卡片须属于所选可用卡片库，未分组卡片无法经此接口下发）；
 *   过滤后为空返回 null，调用方据此隐藏/禁用入口，不下发空任务。
 */
export type RecordsAssignmentSource = "support" | "suggested" | "today" | "due";

export type RecordsAssignmentPair = {
  cardId: string;
  mode: Mode;
};

export type RecordsAssignmentPayload = {
  title: string;
  collectionIds: string[];
  learnerIds: string[];
  examMode: false;
  scope: "all";
  selection: "manual";
  cardIds: string[];
  counts: Partial<Record<Mode, number>>;
};

export type BuiltRecordsAssignment = {
  /** 按来源语义生成的任务标题（多批时 payload 标题另带批次后缀）。 */
  title: string;
  payloads: RecordsAssignmentPayload[];
  /** 实际将下发的题目总数（去重并过滤不可用卡片之后）。 */
  totalQuestions: number;
};

export const RECORDS_ASSIGNMENT_CHUNK_SIZE = 50;

export const RECORDS_ASSIGNMENT_TITLES: Record<RecordsAssignmentSource, string> = {
  support: "陪练：仍需练习的词",
  suggested: "陪练：建议陪练的词",
  today: "陪练：今日复习安排",
  due: "陪练：全部已到期",
};

export function buildRecordsAssignment(input: {
  source: RecordsAssignmentSource;
  learnerId: string;
  pairs: readonly RecordsAssignmentPair[];
  cardById: ReadonlyMap<string, Card>;
  activeCollectionIds: ReadonlySet<string>;
}): BuiltRecordsAssignment | null {
  const { source, learnerId, pairs, cardById, activeCollectionIds } = input;
  if (!learnerId) return null;

  // 按 pair 顺序保留可用卡片；同卡重复 pair 只保留首个（后端每卡至多一题）。
  const kept: { card: Card; mode: Mode }[] = [];
  const seenCards = new Set<string>();
  for (const pair of pairs) {
    if (seenCards.has(pair.cardId)) continue;
    const card = cardById.get(pair.cardId);
    if (!card || card.deleted || !card.collectionId || !activeCollectionIds.has(card.collectionId)) {
      continue;
    }
    seenCards.add(pair.cardId);
    kept.push({ card, mode: pair.mode });
  }
  if (kept.length === 0) return null;

  const baseTitle = RECORDS_ASSIGNMENT_TITLES[source];
  const chunks: { card: Card; mode: Mode }[][] = [];
  for (let index = 0; index < kept.length; index += RECORDS_ASSIGNMENT_CHUNK_SIZE) {
    chunks.push(kept.slice(index, index + RECORDS_ASSIGNMENT_CHUNK_SIZE));
  }

  const payloads = chunks.map((chunk, index) => {
    const collectionIds: string[] = [];
    const seenCollections = new Set<string>();
    const counts: Partial<Record<Mode, number>> = {};
    for (const { card, mode } of chunk) {
      const collectionId = card.collectionId as string;
      if (!seenCollections.has(collectionId)) {
        seenCollections.add(collectionId);
        collectionIds.push(collectionId);
      }
      counts[mode] = (counts[mode] ?? 0) + 1;
    }
    return {
      title: chunks.length > 1 ? `${baseTitle}（第 ${index + 1}/${chunks.length} 批）` : baseTitle,
      collectionIds,
      learnerIds: [learnerId],
      examMode: false as const,
      scope: "all" as const,
      selection: "manual" as const,
      cardIds: chunk.map(({ card }) => card.id),
      counts,
    };
  });

  return { title: baseTitle, payloads, totalQuestions: kept.length };
}
