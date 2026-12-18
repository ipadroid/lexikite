import { describe, it, expect } from "vitest";
import clozeCases from "../testdata/cloze_contract.json";
import {
  clozePrompt,
  grade,
  progressFor,
  stableQueueKey,
  studyQueue,
  eligible,
  orderTokens,
  assembleTokens,
} from "./study";
import type { Attempt, Card } from "./types";
const card: Card = {
  id: "a",
  word: "apple",
  meaning: "苹果",
  type: "word",
  example: "I eat an apple every day.",
  translation: "我每天吃一个苹果",
  ipa: "",
  emoji: "",
  answers: [],
};
describe("cloze prompts", () => {
  it.each(clozeCases)("$name", ({ card: input, expected }) => {
    expect(clozePrompt({ ...card, ...input, type: input.type as Card["type"] })).toBe(expected);
  });
});
it("sorts repeated letters independently and joins without spaces", () => {
  const tokens = orderTokens(card, "word-order");
  expect([...tokens].sort()).toEqual([...card.word].sort());
  expect(tokens.join("")).not.toBe("apple");
  const available = tokens.map((_, i) => i),
    selected: number[] = [];
  for (const letter of card.word) {
    const position = available.findIndex((i) => tokens[i] === letter);
    selected.push(available.splice(position, 1)[0]);
  }
  expect(assembleTokens(tokens, selected, "word-order")).toBe("apple");
  expect(new Set(selected).size).toBe(5);
  expect(
    grade(card, assembleTokens(tokens, selected, "word-order"), false, false),
  ).toBe("correct");
  expect(assembleTokens(tokens, selected.slice(0, -1), "word-order")).toBe(
    "appl",
  );
  expect(eligible({ ...card, type: "sentence" }, "word-order")).toBe(false);
  expect(eligible({ ...card, word: "ice cream" }, "word-order")).toBe(false);
  expect(eligible({ ...card, word: "a" }, "word-order")).toBe(false);
  expect(eligible(card, "word-order")).toBe(true);
});
const attempt = (
  id: string,
  date: string,
  result: Attempt["result"] = "correct",
): Attempt => ({
  id,
  createdAt: date,
  cardId: "a",
  mode: "translate",
  answer: "apple",
  hint: false,
  revealed: false,
  replays: 0,
  durationMs: 100,
  result,
  ruleVersion: 1,
});
describe("answer and review rules", () => {
  it("normalizes punctuation without accepting wrong words", () => {
    expect(grade(card, " APPLE! ", false, false)).toBe("correct");
    expect(grade(card, "appl", false, false)).toBe("incorrect");
    expect(grade(card, "apple", true, false)).toBe("assisted");
    expect(grade(card, "apple", false, true)).toBe("revealed");
  });
  it("grades English-to-Chinese against the details saved on the card", () => {
    const word = { ...card, meaning: "n. 苹果，苹果树；水果", answers: ["fruit"] };
    expect(grade(word, " 苹果树！", false, false, "en-to-zh")).toBe("correct");
    expect(grade(word, "苹　果？", true, false, "en-to-zh")).toBe("assisted");
    expect(grade(word, "fruit", false, false, "en-to-zh")).toBe("incorrect");
    const sentence = { ...word, type: "sentence" as const, meaning: "今天有苹果，明天也有。" };
    expect(grade(sentence, "今天有苹果, 明天也有!", false, false, "en-to-zh")).toBe("correct");
    expect(grade(sentence, "今天有苹果", false, false, "en-to-zh")).toBe("different");
  });
  it("orders each exercise scope by priority keys while keeping its eligibility", () => {
    const cards = [ { ...card, id: "z", word: "zebra" }, card, { ...card, id: "b", word: "boy" } ];
    const attempts = [{ ...attempt("z1", "2026-11-16T01:00:00Z", "incorrect"), cardId: "z" },
      attempt("a1", "2026-11-16T02:00:00Z", "incorrect")];
    const now = Date.parse("2026-11-16T02:01:00Z");
    // all：三卡 sortOrder 均未指定，以显式种子稳定破平（成员不变；不再按英文词序）
    expect(studyQueue(cards, attempts, "translate", "all", now, "seed-a").map(item => item.id)).toEqual(["b", "a", "z"]);
    // due：apple 的 10 分钟短时到期时刻（02:10）尚未到仍被排除；已到期旧卡 zebra 排在未学 boy 之前
    expect(studyQueue(cards, attempts, "translate", "due", now).map(item => item.word)).toEqual(["zebra", "boy"]);
    // mistakes：按 lastAttemptAt 最久优先（zebra 01:00 早于 apple 02:00），成员不变
    expect(studyQueue(cards, attempts, "translate", "mistakes", now).map(item => item.word)).toEqual(["zebra", "apple"]);
  });
  it("preserves negation and accepts configured sentence variants", () => {
    const sentence = {
      ...card,
      type: "sentence" as const,
      word: "I eat an apple.",
      answers: ["An apple is what I eat."],
    };
    expect(grade(sentence, "I don't eat an apple.", false, false)).toBe(
      "different",
    );
    expect(grade(sentence, "An apple is what I eat!", false, false)).toBe(
      "correct",
    );
  });
  it("does not advance on same-day repeats or duplicate sync", () => {
    const a = attempt("1", "2026-11-16T01:00:00Z");
    expect(
      progressFor("a", "translate", [
        a,
        a,
        attempt("2", "2026-11-16T02:00:00Z"),
      ]).stage,
    ).toBe(1);
    expect(progressFor("a", "dictation", [a]).stage).toBe(0);
  });
  it("resets on assisted answers and has an uncapped queue", () => {
    expect(
      progressFor("a", "translate", [
        attempt("1", "2026-11-16T01:00:00Z"),
        attempt("2", "2026-11-17T01:00:00Z", "assisted"),
      ]).stage,
    ).toBe(0);
    expect(
      studyQueue(
        Array.from({ length: 15 }, (_, i) => ({ ...card, id: String(i) })),
        [],
        "translate",
        "due",
      ).length,
    ).toBe(15);
  });
});

describe("自主练习队列排序语义（R08 §8.3，本地路径）", () => {
  const mkCard = (id: string, word: string, sortOrder?: number): Card => ({
    ...card,
    id,
    word,
    ...(sortOrder === undefined ? {} : { sortOrder }),
  });
  const att = (id: string, cardId: string, date: string, result: Attempt["result"] = "incorrect"): Attempt => ({
    ...attempt(id, date, result),
    cardId,
  });
  const ids = (queue: Card[]) => queue.map((item) => item.id);

  it("due 已到期旧卡：overdueDays 降序为主序、lastAttemptAt 最久为次序，未学新卡按教材序跟在旧卡后", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    const cards = [
      mkCard("old-recent", "mango"), // incorrect 11-19，overdue 0
      mkCard("new-aardvark", "aardvark", 2), // 未学新卡，sortOrder 2
      mkCard("old-mid", "apple"), // incorrect 11-10，overdue 9
      mkCard("new-zebra", "zebra", 1), // 未学新卡，sortOrder 1
      mkCard("old-high", "zebra"), // incorrect 11-05，overdue 14
    ];
    const attempts = [
      att("a1", "old-recent", "2026-11-19T12:00:00Z"),
      att("a2", "old-mid", "2026-11-10T00:00:00Z"),
      att("a3", "old-high", "2026-11-05T00:00:00Z"),
    ];
    // 旧卡按逾期主序（词序恰好相反，证明不再按字母序）；新卡按 sortOrder 1→2（而非 aardvark<zebra 的字母序）
    expect(ids(studyQueue(cards, attempts, "translate", "due", now, "seed-a"))).toEqual([
      "old-high", "old-mid", "old-recent", "new-zebra", "new-aardvark",
    ]);
  });

  it("due 同一 overdueDays 时 lastAttemptAt 最久者优先（覆盖字母序与种子）", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    const cards = [mkCard("same-newer", "apple"), mkCard("same-older", "zebra")];
    const attempts = [
      att("b1", "same-newer", "2026-11-19T20:00:00Z"),
      att("b2", "same-older", "2026-11-19T01:00:00Z"),
    ];
    // 两卡 overdue 均为 0，zebra 练得更久远故排在 apple 前，与种子/ad 字母序无关
    expect(ids(studyQueue(cards, attempts, "translate", "due", now, "seed-a"))).toEqual(["same-older", "same-newer"]);
    expect(ids(studyQueue(cards, attempts, "translate", "due", now, "seed-b"))).toEqual(["same-older", "same-newer"]);
  });

  it("due 项目：overdueDays 主序优先于 lastAttemptAt——间隔长的旧卡可排在一次更久远的短时错误卡之后", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    // stage-4 卡：四次间隔答对后 due=最后答对后 14 天（11-03），逾期 17 天，lastAttemptAt=10-20（更久远）
    const stage4Attempts = [
      att("s1", "stage4", "2026-09-20T00:00:00Z", "correct"),
      att("s2", "stage4", "2026-09-22T00:00:00Z", "correct"),
      att("s3", "stage4", "2026-09-25T00:00:00Z", "correct"),
      att("s4", "stage4", "2026-10-20T00:00:00Z", "correct"),
    ];
    // 短时错误卡：11-01 答错，due=11-01T00:10，逾期 18 天，lastAttemptAt 更新
    const cards = [mkCard("stage4", "apple"), mkCard("recent-wrong", "zebra")];
    const attempts = [...stage4Attempts, att("w1", "recent-wrong", "2026-11-01T00:00:00Z")];
    expect(ids(studyQueue(cards, attempts, "translate", "due", now, "seed-a"))).toEqual(["recent-wrong", "stage4"]);
  });

  it("mistakes 按 lastAttemptAt 最久优先；时间不可解析的已学错题视为最久排最前", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    const cards = [
      mkCard("m-newer", "apple"),
      mkCard("m-ok", "cherry"),
      mkCard("m-older", "zebra"),
      mkCard("m-badtime", "mango"),
    ];
    const attempts = [
      att("m1", "m-newer", "2026-11-10T00:00:00Z"),
      att("m2", "m-ok", "2026-11-01T00:00:00Z", "correct"),
      att("m3", "m-older", "2026-11-01T00:00:00Z"),
      att("m4", "m-badtime", "not-a-date"),
    ];
    expect(ids(studyQueue(cards, attempts, "translate", "mistakes", now, "seed-a"))).toEqual([
      "m-badtime", "m-older", "m-newer",
    ]);
  });

  it("all 按教材序：正数 sortOrder 升序主序、未指定者其后；sortOrder 全等（含全未指定）以种子破平不退化字母序", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    // 正数互异：sortOrder 升序，与词序相反
    const distinct = [
      mkCard("o30", "apple", 30),
      mkCard("o10", "zebra", 10),
      mkCard("o20", "mango", 20),
    ];
    expect(ids(studyQueue(distinct, [], "translate", "all", now, "seed-a"))).toEqual(["o10", "o20", "o30"]);
    // 正数在前、未指定在后（与卡片库既有教材序口径一致），未指定组内种子破平且集合不变
    const mixed = [mkCard("u-apple", "apple"), mkCard("p-zebra", "zebra", 1), mkCard("u-banana", "banana")];
    const mixedQueue = ids(studyQueue(mixed, [], "translate", "all", now, "seed-a"));
    expect(mixedQueue[0]).toBe("p-zebra");
    expect([...mixedQueue.slice(1)].sort()).toEqual(["u-apple", "u-banana"]);
    // 全等 sortOrder：种子序（c2/c1/c3）而非字母序（apple/mango/zebra）
    const equal = [mkCard("c1", "zebra", 7), mkCard("c2", "mango", 7), mkCard("c3", "apple", 7)];
    expect(ids(studyQueue(equal, [], "translate", "all", now, "seed-a"))).toEqual(["c2", "c1", "c3"]);
    expect(ids(studyQueue(equal, [], "translate", "all", now, "seed-b"))).toEqual(["c2", "c3", "c1"]);
    // 全部未指定：同上以种子破平
    const unset = [mkCard("a", "apple"), mkCard("b", "boy"), mkCard("z", "zebra")];
    expect(ids(studyQueue(unset, [], "translate", "all", now, "seed-a"))).toEqual(["b", "a", "z"]);
  });

  it("种子破平：同种子可复现且与输入顺序无关，不同种子顺序不同、非字母序", () => {
    const now = Date.parse("2026-11-20T00:00:00Z");
    const cards = [mkCard("a", "apple"), mkCard("b", "boy"), mkCard("z", "zebra")];
    const first = ids(studyQueue(cards, [], "translate", "all", now, "seed-a"));
    expect(ids(studyQueue(cards, [], "translate", "all", now, "seed-a"))).toEqual(first);
    expect(ids(studyQueue([...cards].reverse(), [], "translate", "all", now, "seed-a"))).toEqual(first);
    const other = ids(studyQueue(cards, [], "translate", "all", now, "seed-b"));
    expect(other).toEqual(["z", "a", "b"]);
    expect(other).not.toEqual(first);
    expect(first).not.toEqual(["a", "b", "z"]); // 非字母序
  });

  it("稳定种子键为纯函数：同输入同输出、换种子变化、输出为无符号 32 位整数", () => {
    expect(stableQueueKey("seed-a", "a")).toBe(stableQueueKey("seed-a", "a"));
    expect(stableQueueKey("seed-a", "a")).not.toBe(stableQueueKey("seed-b", "a"));
    expect(stableQueueKey("seed-a", "a")).not.toBe(stableQueueKey("seed-a", "b"));
    const key = stableQueueKey("seed-a", "a");
    expect(Number.isInteger(key)).toBe(true);
    expect(key).toBeGreaterThanOrEqual(0);
    expect(key).toBeLessThan(2 ** 32);
  });

  it("默认种子由 now 的本地日期组成：同一天稳定、跨天变化", () => {
    const cards = Array.from({ length: 8 }, (_, i) => mkCard(`card-${i}`, `w${i}`));
    // 用本地时区构造时刻，默认种子取本地年月日，与运行机时区无关
    const day1Morning = new Date(2026, 0, 1, 9).getTime();
    const day1Evening = new Date(2026, 0, 1, 21).getTime();
    const day2Morning = new Date(2026, 0, 2, 9).getTime();
    const day1 = ids(studyQueue(cards, [], "translate", "all", day1Morning));
    expect(ids(studyQueue(cards, [], "translate", "all", day1Evening))).toEqual(day1);
    expect(day1).toEqual(["card-2", "card-0", "card-7", "card-1", "card-5", "card-4", "card-6", "card-3"]);
    const day2 = ids(studyQueue(cards, [], "translate", "all", day2Morning));
    expect(day2).toEqual(["card-4", "card-7", "card-5", "card-6", "card-2", "card-3", "card-0", "card-1"]);
    expect(day2).not.toEqual(day1);
  });
});
