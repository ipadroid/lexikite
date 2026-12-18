// 卡片收藏纯逻辑：收藏集合的翻转/权威设置与「只看收藏」筛选谓词（无 DOM、无请求，便于单测）。
export type CardFavoriteItem = { cardId: string; createdAt?: string };

/** 把服务端收藏列表整理成集合：去重并忽略空 cardId。 */
export function favoriteIdsFromList(items: readonly CardFavoriteItem[]): Set<string> {
  const ids = new Set<string>();
  for (const item of items) {
    const cardId = item.cardId?.trim();
    if (cardId) ids.add(cardId);
  }
  return ids;
}

/** 翻转某卡收藏态（乐观切换用），不修改入参集合。 */
export function toggleFavoriteId(ids: ReadonlySet<string>, cardId: string): Set<string> {
  const next = new Set(ids);
  if (next.has(cardId)) next.delete(cardId);
  else next.add(cardId);
  return next;
}

/** 按服务端权威状态设置某卡收藏态（toggle 成功回执用），幂等。 */
export function withFavoriteState(ids: ReadonlySet<string>, cardId: string, favorited: boolean): Set<string> {
  const next = new Set(ids);
  if (favorited) next.add(cardId);
  else next.delete(cardId);
  return next;
}

/** 「只看收藏」谓词：只留当前档案已收藏的卡；收藏指向已删/不存在卡时自然跳过。 */
export function filterFavoritedCards<T extends { id: string }>(
  cards: readonly T[],
  favoriteIds: ReadonlySet<string>,
): T[] {
  return cards.filter((card) => favoriteIds.has(card.id));
}
