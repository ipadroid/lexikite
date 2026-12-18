import type { Card, Collection } from "./types";

const cardCollator = new Intl.Collator("en", { sensitivity: "base", numeric: true });

/** 按排序权重与英文词形比较两张卡片。 */
export function compareCardsByEnglish(a: Card, b: Card) {
  const aOrder = a.sortOrder ?? 0;
  const bOrder = b.sortOrder ?? 0;
  if (aOrder > 0 && bOrder > 0 && aOrder !== bOrder) return aOrder - bOrder;
  if (aOrder > 0 && bOrder <= 0) return -1;
  if (bOrder > 0 && aOrder <= 0) return 1;
  return cardCollator.compare(a.word, b.word) || a.id.localeCompare(b.id, "en");
}

export function sortCardsByEnglish(cards: Card[]) {
  return [...cards].sort(compareCardsByEnglish);
}

export function cardsInCollection(
  cards: Card[],
  collections: Collection[],
  selected: string,
) {
  cards = cards.filter((c) => !c.deleted);
  if (selected === "all") return cards;
  const active = new Set(
    collections.filter((c) => !c.archived && !c.deleted).map((c) => c.id),
  );
  return cards.filter((c) =>
    selected === "unassigned"
      ? !c.collectionId || !active.has(c.collectionId)
      : c.collectionId === selected,
  );
}
