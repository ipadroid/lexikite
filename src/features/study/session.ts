/**
 * 有限学习会话纯模型：冻结卡片 ID 队列（不冻结 card 对象，教材编辑后以现行卡片为准），
 * 浏览不写入 attempts。持久化见 repository.ts 的 saveStudySession。
 */
export type StudySession = {
  id: string;
  learnerId: string;
  collectionId: string;
  cardIds: string[];
  index: number;
  viewed: string[];
  /** reconcile 时因删除/归档被移除的卡片 ID（完成页提示卸载数，不删历史浏览事件）。 */
  droppedIds: string[];
  status: "active" | "completed" | "abandoned";
  createdAt: string;
  updatedAt: string;
  version: 1;
};

export type StudySessionEventAction = "created" | "next" | "prev" | "completed" | "abandoned" | "reconciled";

export type StudySessionEvent = {
  id: string;
  sessionId: string;
  learnerId: string;
  action: StudySessionEventAction;
  /** 步进后当前卡片 ID（若有）。 */
  cardId?: string;
  index: number;
  at: string;
};

export function createStudySession(
  learnerId: string,
  collectionId: string,
  ids: readonly string[],
  now = new Date().toISOString(),
): StudySession {
  const cardIds = [...new Set(ids.filter(Boolean))];
  if (!learnerId || cardIds.length === 0) throw new Error("请选择有效的学习档案和学习内容");
  return {
    id: crypto.randomUUID(),
    learnerId,
    collectionId,
    cardIds,
    index: 0,
    viewed: [],
    droppedIds: [],
    status: "active",
    createdAt: now,
    updatedAt: now,
    version: 1,
  };
}

export function stepStudy(
  s: StudySession,
  action: "next" | "prev" | "abandon",
  now = new Date().toISOString(),
): StudySession {
  if (s.status !== "active") return s;
  if (action === "abandon") return { ...s, status: "abandoned", updatedAt: now };
  if (action === "prev") return { ...s, index: Math.max(0, s.index - 1), updatedAt: now };
  const viewed = [...new Set([...s.viewed, s.cardIds[s.index]].filter(Boolean))];
  return s.index + 1 >= s.cardIds.length
    ? { ...s, viewed, status: "completed", updatedAt: now }
    : { ...s, viewed, index: s.index + 1, updatedAt: now };
}

/**
 * 按当前可用卡片 ID 集合协调会话：当前卡删除后跳到其后第一张有效卡；
 * 其后无有效卡则完成；全部失效则 abandoned（不伪装完成）。
 */
export function reconcileStudy(
  s: StudySession,
  available: ReadonlySet<string>,
  now = new Date().toISOString(),
): StudySession {
  if (s.status !== "active") return s;
  const current = s.cardIds[s.index];
  const remaining = s.cardIds.filter((id) => available.has(id));
  const dropped = [
    ...new Set([...(s.droppedIds ?? []), ...s.cardIds.filter((id) => !available.has(id))]),
  ];
  if (!remaining.length) {
    return { ...s, cardIds: [], index: 0, droppedIds: dropped, status: "abandoned", updatedAt: now };
  }
  const same = remaining.indexOf(current);
  const next = s.cardIds.slice(s.index + 1).find((id) => available.has(id));
  if (same < 0 && !next) {
    return { ...s, cardIds: remaining, droppedIds: dropped, index: remaining.length - 1, status: "completed", updatedAt: now };
  }
  return {
    ...s,
    cardIds: remaining,
    droppedIds: dropped,
    index: same >= 0 ? same : remaining.indexOf(next!),
    updatedAt: s.updatedAt,
  };
}

/** 已浏览且仍有效的卡片 ID，按会话队列原顺序，供完成页交给自主练习。 */
export function practiceCardIdsForSession(
  s: StudySession,
  available: ReadonlySet<string>,
): string[] {
  const viewed = new Set(s.viewed);
  return s.cardIds.filter((id) => viewed.has(id) && available.has(id));
}

/** 从教材顺序的卡片中挑新词：跳过已排除（已作答/会话已覆盖）ID，限量返回 ID。 */
export function pickNewWordIds(
  cards: readonly { id: string }[],
  excludedIds: ReadonlySet<string>,
  limit: number,
  alsoExclude: ReadonlySet<string> = new Set(),
): string[] {
  const cap = Math.floor(limit);
  if (!Number.isFinite(cap) || cap < 1) return [];
  const picked: string[] = [];
  for (const card of cards) {
    if (picked.length >= cap) break;
    if (!card.id || excludedIds.has(card.id) || alsoExclude.has(card.id)) continue;
    picked.push(card.id);
  }
  return picked;
}

export function createStudySessionEvent(
  s: StudySession,
  action: StudySessionEventAction,
  now = new Date().toISOString(),
): StudySessionEvent {
  return {
    id: crypto.randomUUID(),
    sessionId: s.id,
    learnerId: s.learnerId,
    action,
    cardId: s.status === "active" ? s.cardIds[s.index] : undefined,
    index: s.index,
    at: now,
  };
}
