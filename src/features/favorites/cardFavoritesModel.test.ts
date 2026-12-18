import { describe, expect, it } from "vitest";
import {
  filterFavoritedCards,
  withFavoriteState,
  favoriteIdsFromList,
  toggleFavoriteId,
} from "./cardFavoritesModel";

describe("卡片收藏纯逻辑", () => {
  it("toggleFavoriteId 双向翻转且不修改入参集合", () => {
    const ids = new Set(["card-1"]);
    expect(toggleFavoriteId(ids, "card-1")).toEqual(new Set());
    expect(toggleFavoriteId(ids, "card-2")).toEqual(new Set(["card-1", "card-2"]));
    expect(ids).toEqual(new Set(["card-1"]));
  });

  it("withFavoriteState 按权威状态设置（幂等）", () => {
    expect(withFavoriteState(new Set(["a"]), "a", true)).toEqual(new Set(["a"]));
    expect(withFavoriteState(new Set(["a"]), "a", false)).toEqual(new Set());
    expect(withFavoriteState(new Set<string>(), "b", true)).toEqual(new Set(["b"]));
    expect(withFavoriteState(new Set<string>(), "b", false)).toEqual(new Set());
  });

  it("favoriteIdsFromList 去重并忽略空 cardId", () => {
    const ids = favoriteIdsFromList([
      { cardId: "a", createdAt: "2026-01-01T00:00:00Z" },
      { cardId: "a" },
      { cardId: "" },
      { cardId: "b" },
    ]);
    expect(ids).toEqual(new Set(["a", "b"]));
  });

  it("filterFavoritedCards 只保留已收藏卡且跳过已删/不存在的收藏 id", () => {
    const cards = [
      { id: "a", word: "apple" },
      { id: "b", word: "bee" },
      { id: "c", word: "cat" },
    ];
    expect(filterFavoritedCards(cards, new Set(["a", "c", "gone"]))).toEqual([
      { id: "a", word: "apple" },
      { id: "c", word: "cat" },
    ]);
    expect(filterFavoritedCards(cards, new Set())).toEqual([]);
  });
});
