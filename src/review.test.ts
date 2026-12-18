import { describe, it, expect, vi, afterEach } from "vitest";
import { fetchDailyReviewToday, fetchReviewProgress } from "./reviewApi";
import {
  buildCardProgressEntries,
  eligibleModesForCard,
  hasPendingShortRetry,
  indexProgress,
  indexReviewProgress,
  studyQueue,
  studyQueueWithProgress,
} from "./study";
import type {
  Attempt,
  Card,
  Mode,
  ReviewModeProgress,
  ReviewProgressResponse,
} from "./types";

function makeCard(overrides: Partial<Card> & { id: string; word: string }): Card {
  return {
    meaning: "意思",
    ipa: "",
    example: "",
    translation: "",
    type: "word",
    emoji: "",
    answers: [],
    ...overrides,
  };
}

function makeModeProgress(
  mode: Mode,
  overrides: Partial<ReviewModeProgress> = {},
): ReviewModeProgress {
  return {
    mode,
    stage: 0,
    masteryLabel: "未学习",
    dueDate: "",
    dueAt: "",
    isDueToday: false,
    inTodayPlan: false,
    overdueDays: 0,
    lastResult: "",
    lastAttemptAt: "",
    nextReviewLabel: "未学习",
    detailNote: "",
    ...overrides,
  };
}

describe("reviewApi query serialization", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("constructs URLSearchParams cleanly for today and progress endpoints", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({}),
    });
    vi.stubGlobal("fetch", fetchMock);

    await fetchDailyReviewToday("learner-1");
    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "/api/review/today?learnerId=learner-1",
      expect.objectContaining({ credentials: "same-origin", cache: "no-store" }),
    );

    await fetchReviewProgress("learner-1", "col-abc");
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/review/progress?learnerId=learner-1&collectionId=col-abc",
      expect.objectContaining({ credentials: "same-origin", cache: "no-store" }),
    );
  });
});

describe("studyQueueWithProgress", () => {
  const newAlpha = makeCard({ id: "new-a", word: "alpha", meaning: "阿尔法" });
  const newBeta = makeCard({ id: "new-b", word: "beta", meaning: "贝塔" });
  const dueRecent = makeCard({ id: "due-0", word: "zebra", meaning: "斑马" });
  const dueOlder = makeCard({ id: "due-5", word: "apple", meaning: "苹果" });
  const dueOlderTie = makeCard({ id: "due-5b", word: "apricot", meaning: "杏子" });
  const notDue = makeCard({ id: "future", word: "banana", meaning: "香蕉" });

  const allCards = [newBeta, dueRecent, notDue, newAlpha, dueOlderTie, dueOlder];

  const progress: ReviewProgressResponse = {
    planDate: "2026-12-04",
    timezone: "Asia/Shanghai",
    schedulerVersion: "ladder_v1",
    counts: {
      totalCards: 6,
      duePairs: 3,
      dueCards: 3,
      todayPlanCount: 3,
      masteredPairs: 1,
      learningPairs: 3,
      unlearnedPairs: 2,
    },
    items: [
      { cardId: "new-a", collectionId: "", modes: [makeModeProgress("translate")] },
      { cardId: "new-b", collectionId: "", modes: [makeModeProgress("translate")] },
      {
        cardId: "due-0",
        collectionId: "",
        modes: [
          makeModeProgress("translate", {
            stage: 1,
            masteryLabel: "待巩固",
            isDueToday: true,
            overdueDays: 0,
            lastResult: "correct",
            lastAttemptAt: "2026-12-03T08:00:00Z",
            nextReviewLabel: "今天复习",
          }),
        ],
      },
      {
        cardId: "due-5",
        collectionId: "",
        modes: [
          makeModeProgress("translate", {
            stage: 3,
            masteryLabel: "已巩固",
            isDueToday: true,
            overdueDays: 5,
            lastResult: "correct",
            lastAttemptAt: "2026-11-22T08:00:00Z",
            nextReviewLabel: "今天复习",
          }),
        ],
      },
      {
        cardId: "due-5b",
        collectionId: "",
        modes: [
          makeModeProgress("translate", {
            stage: 2,
            masteryLabel: "待巩固",
            isDueToday: true,
            overdueDays: 5,
            lastResult: "assisted",
            lastAttemptAt: "2026-11-28T08:00:00Z",
            nextReviewLabel: "今天复习",
          }),
        ],
      },
      {
        cardId: "future",
        collectionId: "",
        modes: [
          makeModeProgress("translate", {
            stage: 2,
            masteryLabel: "待巩固",
            isDueToday: false,
            overdueDays: 0,
            lastResult: "correct",
            lastAttemptAt: "2026-12-03T10:00:00Z",
            nextReviewLabel: "3 天后",
          }),
        ],
      },
    ],
  };

  // 按条目构造远程进度响应（mode=translate），供下方表驱动队列排序用例复用
  const progressWith = (
    entries: {
      card: Card;
      overdueDays?: number;
      lastAttemptAt?: string;
      lastResult?: string;
      isDueToday?: boolean;
    }[],
  ): ReviewProgressResponse => ({
    ...progress,
    items: entries.map(({ card, overdueDays = 0, lastAttemptAt = "", lastResult = "", isDueToday = false }) => ({
      cardId: card.id,
      collectionId: "",
      modes: [
        makeModeProgress("translate", {
          stage: lastResult ? 1 : 0,
          masteryLabel: lastResult ? "待巩固" : "未学习",
          isDueToday,
          overdueDays,
          lastResult,
          lastAttemptAt,
        }),
      ],
    })),
  });

  it.each([
    {
      name: "overdueDays 主序优先于 lastAttemptAt 与词序：高逾期近期卡排在低逾期久远卡前",
      entries: [
        { card: makeCard({ id: "d-apple", word: "apple" }), overdueDays: 1, lastAttemptAt: "2026-11-01T08:00:00Z", lastResult: "correct", isDueToday: true },
        { card: makeCard({ id: "d-zebra", word: "zebra" }), overdueDays: 10, lastAttemptAt: "2026-12-03T08:00:00Z", lastResult: "correct", isDueToday: true },
      ],
      expected: ["d-zebra", "d-apple"],
    },
    {
      name: "同一 overdueDays 时 lastAttemptAt 最久者优先（覆盖词序）",
      entries: [
        { card: makeCard({ id: "t-apple", word: "apple" }), overdueDays: 5, lastAttemptAt: "2026-11-20T08:00:00Z", lastResult: "correct", isDueToday: true },
        { card: makeCard({ id: "t-zebra", word: "zebra" }), overdueDays: 5, lastAttemptAt: "2026-11-01T08:00:00Z", lastResult: "correct", isDueToday: true },
      ],
      expected: ["t-zebra", "t-apple"],
    },
    {
      name: "已学卡 lastAttemptAt 缺失视为最久：同逾期时排在有时记录的卡前，仍在未学新卡之前",
      entries: [
        { card: makeCard({ id: "n-alpha", word: "alpha" }) },
        { card: makeCard({ id: "x-apple", word: "apple" }), overdueDays: 5, lastAttemptAt: "2026-11-01T08:00:00Z", lastResult: "correct", isDueToday: true },
        { card: makeCard({ id: "x-zebra", word: "zebra" }), overdueDays: 5, lastAttemptAt: "", lastResult: "correct", isDueToday: true },
      ],
      expected: ["x-zebra", "x-apple", "n-alpha"],
    },
    {
      name: "未学新卡按教材序（sortOrder 升序）跟在到期旧卡后，不按词序",
      entries: [
        { card: makeCard({ id: "y-apple", word: "apple", sortOrder: 2 }) },
        { card: makeCard({ id: "y-zebra", word: "zebra", sortOrder: 1 }) },
        { card: makeCard({ id: "y-old", word: "zebra", sortOrder: 9 }), overdueDays: 0, lastAttemptAt: "2026-12-03T08:00:00Z", lastResult: "correct", isDueToday: true },
      ],
      expected: ["y-old", "y-zebra", "y-apple"],
    },
  ])("due 队列：$name", ({ entries, expected }) => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const cards = entries.map((entry) => entry.card);
    // 逆序输入，排序结果不得依赖输入次序
    const queue = studyQueueWithProgress([...cards].reverse(), [], "translate", "due", progressWith(entries), now, "seed-a");
    expect(queue.map((c) => c.id)).toEqual(expected);
  });

  it("mistakes 按 lastAttemptAt 最久优先远程口径（答对者即使更久远也不入队）", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const zebra = makeCard({ id: "mk-zebra", word: "zebra" });
    const mango = makeCard({ id: "mk-mango", word: "mango" });
    const apple = makeCard({ id: "mk-apple", word: "apple" });
    const banana = makeCard({ id: "mk-banana", word: "banana" });
    const remote = progressWith([
      { card: apple, lastAttemptAt: "2026-11-10T08:00:00Z", lastResult: "incorrect" },
      { card: banana, lastAttemptAt: "2026-10-01T08:00:00Z", lastResult: "correct" },
      { card: zebra, lastAttemptAt: "2026-11-01T08:00:00Z", lastResult: "incorrect" },
      { card: mango, lastAttemptAt: "2026-11-05T08:00:00Z", lastResult: "assisted" },
    ]);
    const queue = studyQueueWithProgress([apple, banana, mango, zebra], [], "translate", "mistakes", remote, now, "seed-a");
    expect(queue.map((c) => c.id)).toEqual(["mk-zebra", "mk-mango", "mk-apple"]);
  });

  it("远程 all 同级种子破平与本地同语义：同种子可复现、不同种子不同、非词序", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const cards = [
      makeCard({ id: "a", word: "apple" }),
      makeCard({ id: "b", word: "boy" }),
      makeCard({ id: "z", word: "zebra" }),
    ];
    const empty = progressWith([]);
    const first = studyQueueWithProgress(cards, [], "translate", "all", empty, now, "seed-a").map((c) => c.id);
    expect(first).toEqual(["b", "a", "z"]);
    expect(studyQueueWithProgress(cards, [], "translate", "all", empty, now, "seed-a").map((c) => c.id)).toEqual(first);
    expect(studyQueueWithProgress(cards, [], "translate", "all", empty, now, "seed-b").map((c) => c.id)).toEqual(["z", "a", "b"]);
  });

  it("places due old cards before new cards, sorts old cards by overdueDays desc then lastAttemptAt oldest first, and excludes non-due cards", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const queue = studyQueueWithProgress(allCards, [], "translate", "due", progress, now, "queue-seed");
    expect(queue.map((c) => c.word)).toEqual([
      "apple",   // overdue 5 days，lastAttemptAt 2026-11-22（更久远）
      "apricot", // overdue 5 days，lastAttemptAt 2026-11-28
      "zebra",   // overdue 0 days (due today)
      "beta",    // unlearned new card：sortOrder 均未指定，种子 "queue-seed" 破平后排在 alpha 前
      "alpha",   // unlearned new card
    ]);
    expect(queue.some((c) => c.id === "future")).toBe(false);
  });

  it("supports mistakes and all scopes from backend progress", () => {
    const mistakes = studyQueueWithProgress(allCards, [], "translate", "mistakes", progress);
    expect(mistakes.map((c) => c.word)).toEqual(["apricot"]);

    // all：六卡 sortOrder 均未指定，按显式种子的教材序破平（不再按英文词序）
    const now = Date.parse("2026-12-04T08:00:00Z");
    const all = studyQueueWithProgress(allCards, [], "translate", "all", progress, now, "queue-seed");
    expect(all.map((c) => c.id)).toEqual(["due-0", "new-b", "due-5b", "future", "due-5", "new-a"]);
    expect(all.map((c) => c.word)).toEqual([
      "zebra",
      "beta",
      "apricot",
      "banana",
      "apple",
      "alpha",
    ]);
  });

  it("due 队列排除 retryAt 在未来的短时重试条目，到点/已清除/无字段时保留", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const retryCard = makeCard({ id: "retry-future", word: "retry", meaning: "重试" });
    const readyCard = makeCard({ id: "retry-ready", word: "ready", meaning: "就绪" });
    const clearedCard = makeCard({ id: "retry-cleared", word: "cleared", meaning: "已清除" });
    const legacyCard = makeCard({ id: "legacy", word: "legacy", meaning: "旧字段" });
    const withRetry = (cardId: string, extra: Partial<ReviewModeProgress>): ReviewProgressResponse["items"][number] => ({
      cardId,
      collectionId: "",
      modes: [
        makeModeProgress("translate", {
          stage: 0,
          masteryLabel: "学习中",
          isDueToday: true,
          lastResult: "incorrect",
          lastAttemptAt: "2026-12-04T07:50:00Z",
          ...extra,
        }),
      ],
    });
    const retryProgress: ReviewProgressResponse = {
      ...progress,
      items: [
        withRetry("retry-future", { needsRetry: true, retryAt: "2026-12-04T08:05:00Z" }),
        withRetry("retry-ready", { needsRetry: true, retryAt: "2026-12-04T08:00:00Z" }),
        withRetry("retry-cleared", { needsRetry: false, retryAt: "2026-12-04T09:00:00Z" }),
        withRetry("legacy", {}),
      ],
    };
    const queue = studyQueueWithProgress(
      [retryCard, readyCard, clearedCard, legacyCard],
      [],
      "translate",
      "due",
      retryProgress,
      now,
      "queue-seed",
    );
    // 同逾期天数（0）、同 lastAttemptAt 时以种子 "queue-seed" 稳定破平（不再按英文排序），成员与排除口径不变
    expect(queue.map((c) => c.id)).toEqual(["retry-ready", "legacy", "retry-cleared"]);
    // 其它范围不受短时重试过滤影响
    expect(
      studyQueueWithProgress([retryCard], [], "translate", "all", retryProgress, now).map((c) => c.id),
    ).toEqual(["retry-future"]);
    expect(
      studyQueueWithProgress([retryCard], [], "translate", "mistakes", retryProgress, now).map((c) => c.id),
    ).toEqual(["retry-future"]);
  });

  it("hasPendingShortRetry 边界：恰好到点不算未到、非法时间不算、needsRetry 缺省按 retryAt 判定", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    expect(hasPendingShortRetry({ needsRetry: true, retryAt: "2026-12-04T08:00:01Z" }, now)).toBe(true);
    expect(hasPendingShortRetry({ needsRetry: true, retryAt: "2026-12-04T08:00:00Z" }, now)).toBe(false);
    expect(hasPendingShortRetry({ needsRetry: true, retryAt: "not-a-date" }, now)).toBe(false);
    expect(hasPendingShortRetry({ needsRetry: true }, now)).toBe(false);
    expect(hasPendingShortRetry({ retryAt: "2026-12-04T09:00:00Z" }, now)).toBe(true);
    expect(hasPendingShortRetry({}, now)).toBe(false);
  });

  it("falls back identically to local studyQueue when backend progress is unavailable", () => {
    const now = Date.parse("2026-12-04T08:00:00Z");
    const attempts: Attempt[] = [
      {
        id: "att-1",
        cardId: "future",
        mode: "translate",
        answer: "banana",
        hint: false,
        revealed: false,
        replays: 0,
        durationMs: 1000,
        createdAt: "2026-12-04T06:00:00Z",
        result: "correct",
        ruleVersion: 1,
      },
      {
        id: "att-2",
        cardId: "due-0",
        mode: "translate",
        answer: "zeb",
        hint: false,
        revealed: false,
        replays: 0,
        durationMs: 1000,
        createdAt: "2026-12-04T07:00:00Z",
        result: "incorrect",
        ruleVersion: 1,
      },
    ];

    expect(
      studyQueueWithProgress(allCards, attempts, "translate", "due", undefined, now).map(
        (c) => c.id,
      ),
    ).toEqual(studyQueue(allCards, attempts, "translate", "due", now).map((c) => c.id));
    expect(
      studyQueueWithProgress(allCards, attempts, "translate", "mistakes", null, now).map(
        (c) => c.id,
      ),
    ).toEqual(studyQueue(allCards, attempts, "translate", "mistakes", now).map((c) => c.id));
  });
});

describe("eligibleModesForCard and buildCardProgressEntries", () => {
  it("filters out inapplicable modes for words, phrases, and sentences", () => {
    const plainWord = makeCard({ id: "w1", word: "apple", meaning: "苹果", type: "word" });
    expect(eligibleModesForCard(plainWord)).toEqual([
      "translate",
      "en-to-zh",
      "dictation",
      "word-order",
    ]);

    const phraseCard = makeCard({
      id: "w2",
      word: "ice cream",
      meaning: "冰淇淋",
      type: "word",
      example: "I like ice cream.",
    });
    expect(eligibleModesForCard(phraseCard)).toEqual([
      "translate",
      "en-to-zh",
      "dictation",
      "cloze",
    ]);

    const sentenceCard = makeCard({
      id: "s1",
      word: "I like apples.",
      meaning: "我喜欢苹果。",
      type: "sentence",
    });
    expect(eligibleModesForCard(sentenceCard)).toEqual([
      "translate",
      "en-to-zh",
      "dictation",
      "order",
    ]);
  });

  it("keeps orthogonal masteryLabel, nextReviewLabel, and detailNote from backend progress", () => {
    const card = makeCard({
      id: "w1",
      word: "apple",
      meaning: "苹果",
      example: "An apple a day.",
    });
    const remoteProgress: ReviewProgressResponse = {
      planDate: "2026-12-04",
      timezone: "Asia/Shanghai",
      schedulerVersion: "ladder_v1",
      counts: {
        totalCards: 1,
        duePairs: 1,
        dueCards: 1,
        todayPlanCount: 1,
        masteredPairs: 1,
        learningPairs: 0,
        unlearnedPairs: 3,
      },
      items: [
        {
          cardId: "w1",
          collectionId: "",
          modes: [
            makeModeProgress("dictation", {
              stage: 3,
              masteryLabel: "已巩固",
              isDueToday: true,
              inTodayPlan: true,
              overdueDays: 1,
              lastResult: "correct",
              lastAttemptAt: "2026-11-26T08:00:00Z",
              nextReviewLabel: "今天复习",
              detailNote: "上次隔了 7 天独立答对，已逾期 1 天",
            }),
          ],
        },
      ],
    };

    const entries = buildCardProgressEntries(
      card,
      indexReviewProgress(remoteProgress),
      indexProgress([]),
      Date.parse("2026-12-04T08:00:00Z"),
    );

    const dictation = entries.find((e) => e.mode === "dictation");
    expect(dictation).toMatchObject({
      masteryLabel: "已巩固",
      nextReviewLabel: "今天复习",
      inTodayPlan: true,
      detailNote: "上次隔了 7 天独立答对，已逾期 1 天",
    });
    expect(entries.some((e) => e.mode === "order")).toBe(false);
  });

  it("computes local fallback entries cleanly and still filters inapplicable modes", () => {
    const card = makeCard({ id: "w1", word: "apple", meaning: "苹果", type: "word" });
    const now = new Date(2026, 11, 4, 10, 0, 0).getTime();
    const yesterday = new Date(2026, 11, 2, 10, 0, 0).toISOString();
    const attempts: Attempt[] = [
      {
        id: "a1",
        cardId: "w1",
        mode: "translate",
        answer: "apple",
        hint: false,
        revealed: false,
        replays: 0,
        durationMs: 500,
        createdAt: yesterday,
        result: "correct",
        ruleVersion: 1,
      },
    ];

    const entries = buildCardProgressEntries(
      card,
      undefined,
      indexProgress(attempts),
      now,
    );

    expect(entries.map((e) => e.mode)).toEqual([
      "translate",
      "en-to-zh",
      "dictation",
      "word-order",
    ]);
    const translate = entries.find((e) => e.mode === "translate");
    expect(translate).toMatchObject({
      masteryLabel: "待巩固",
      isDueToday: true,
      nextReviewLabel: "今天复习",
      inTodayPlan: false,
    });
  });
});
