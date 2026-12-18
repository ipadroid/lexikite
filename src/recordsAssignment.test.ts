import { describe, expect, it } from "vitest";
import type { Card, Mode } from "./types";
import {
  RECORDS_ASSIGNMENT_CHUNK_SIZE,
  buildRecordsAssignment,
  type RecordsAssignmentPair,
} from "./recordsAssignment";

function makeCard(id: string, overrides: Partial<Card> = {}): Card {
  return {
    id,
    word: `word-${id}`,
    ipa: "",
    meaning: "释义",
    example: `example ${id}`,
    translation: "",
    type: "word",
    emoji: "",
    collectionId: "col-1",
    ...overrides,
  };
}

const activeCollections = new Set(["col-1", "col-2"]);

function build(
  pairs: RecordsAssignmentPair[],
  cards: Card[],
  learnerId = "learner-1",
  activeCollectionIds: ReadonlySet<string> = activeCollections,
) {
  return buildRecordsAssignment({
    source: "support",
    learnerId,
    pairs,
    cardById: new Map(cards.map((card) => [card.id, card])),
    activeCollectionIds,
  });
}

describe("buildRecordsAssignment 一键下发 payload 组装", () => {
  it("按 pairs 的卡片与题型组装 manual payload，归属当前学习档案", () => {
    const cards = [makeCard("a"), makeCard("b", { collectionId: "col-2" })];
    const built = build(
      [
        { cardId: "a", mode: "translate" },
        { cardId: "b", mode: "dictation" },
      ],
      cards,
    );
    expect(built).not.toBeNull();
    expect(built?.totalQuestions).toBe(2);
    expect(built?.payloads).toHaveLength(1);
    expect(built?.payloads[0]).toEqual({
      title: "陪练：仍需练习的词",
      collectionIds: ["col-1", "col-2"],
      learnerIds: ["learner-1"],
      examMode: false,
      scope: "all",
      selection: "manual",
      cardIds: ["a", "b"],
      counts: { translate: 1, dictation: 1 },
    });
  });

  it("同一卡片多题型只保留首个 pair（后端每张卡最多一题），counts 按保留后的 pair 计", () => {
    const built = build(
      [
        { cardId: "a", mode: "translate" },
        { cardId: "a", mode: "dictation" },
        { cardId: "a", mode: "translate" },
        { cardId: "b", mode: "dictation" },
      ],
      [makeCard("a"), makeCard("b")],
    );
    expect(built?.totalQuestions).toBe(2);
    expect(built?.payloads[0].cardIds).toEqual(["a", "b"]);
    expect(built?.payloads[0].counts).toEqual({ translate: 1, dictation: 1 });
  });

  it("过滤卡片不存在、已删除、无卡片库或卡片库不可用的 pair，不下发这些卡", () => {
    const cards = [
      makeCard("ok"),
      makeCard("deleted", { deleted: true }),
      makeCard("unassigned", { collectionId: undefined }),
      makeCard("archived-col", { collectionId: "col-old" }),
    ];
    const built = build(
      [
        { cardId: "ok", mode: "translate" },
        { cardId: "missing", mode: "translate" },
        { cardId: "deleted", mode: "translate" },
        { cardId: "unassigned", mode: "translate" },
        { cardId: "archived-col", mode: "translate" },
      ],
      cards,
    );
    expect(built?.totalQuestions).toBe(1);
    expect(built?.payloads[0].cardIds).toEqual(["ok"]);
    expect(built?.payloads[0].collectionIds).toEqual(["col-1"]);
  });

  it("集合为空或全部 pair 不可用时返回 null（入口应隐藏/禁用，不下发空任务）", () => {
    expect(build([], [makeCard("a")])).toBeNull();
    expect(build([{ cardId: "gone", mode: "translate" }], [makeCard("a")])).toBeNull();
    expect(
      build([{ cardId: "a", mode: "translate" }], [makeCard("a")], ""),
    ).toBeNull();
  });

  it("四个来源使用各自带来源语义的标题", () => {
    const cards = [makeCard("a")];
    const pairs: RecordsAssignmentPair[] = [{ cardId: "a", mode: "translate" }];
    const titles = (["support", "suggested", "today", "due"] as const).map(
      (source) =>
        buildRecordsAssignment({
          source,
          learnerId: "learner-1",
          pairs,
          cardById: new Map(cards.map((card) => [card.id, card])),
          activeCollectionIds: activeCollections,
        })?.title,
    );
    expect(titles).toEqual([
      "陪练：仍需练习的词",
      "陪练：建议陪练的词",
      "陪练：今日复习安排",
      "陪练：全部已到期",
    ]);
  });

  it("超过单批题量上限时按卡顺序拆批，标题标注第几批，collectionIds/counts 按批内卡片计", () => {
    const total = RECORDS_ASSIGNMENT_CHUNK_SIZE + 5;
    const cards = Array.from({ length: total }, (_, i) =>
      makeCard(`c${i}`, { collectionId: i < 3 ? "col-2" : "col-1" }),
    );
    const modes: Mode[] = ["translate", "dictation"];
    const pairs = cards.map((card, i) => ({ cardId: card.id, mode: modes[i % 2] }));
    const built = build(pairs, cards);
    expect(built?.payloads).toHaveLength(2);
    expect(built?.payloads[0].cardIds).toHaveLength(RECORDS_ASSIGNMENT_CHUNK_SIZE);
    expect(built?.payloads[0].title).toContain("第 1/2 批");
    expect(built?.payloads[1].title).toContain("第 2/2 批");
    expect(built?.payloads[1].cardIds).toHaveLength(5);
    expect(built?.totalQuestions).toBe(total);
    // 首批前 3 张属 col-2，其余属 col-1：collectionIds 按批内首次出现顺序去重
    expect(built?.payloads[0].collectionIds).toEqual(["col-2", "col-1"]);
    expect(built?.payloads[1].collectionIds).toEqual(["col-1"]);
    const firstCounts = built?.payloads[0].counts ?? {};
    expect(Object.values(firstCounts).reduce((sum, n) => sum + (n ?? 0), 0)).toBe(
      RECORDS_ASSIGNMENT_CHUNK_SIZE,
    );
  });

  it("恰好等于单批上限时不加批次后缀", () => {
    const cards = Array.from({ length: RECORDS_ASSIGNMENT_CHUNK_SIZE }, (_, i) =>
      makeCard(`c${i}`),
    );
    const built = build(
      cards.map((card) => ({ cardId: card.id, mode: "translate" as Mode })),
      cards,
    );
    expect(built?.payloads).toHaveLength(1);
    expect(built?.payloads[0].title).toBe("陪练：仍需练习的词");
    expect(built?.payloads[0].counts).toEqual({ translate: RECORDS_ASSIGNMENT_CHUNK_SIZE });
  });
});
