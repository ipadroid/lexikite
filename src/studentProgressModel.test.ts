import { describe, expect, it } from "vitest";
import { summarizeStudentProgress } from "./studentProgressModel";
import type { Attempt, Result } from "./types";

function attempt(
  id: string,
  date: Date | string,
  fields: Partial<Attempt> = {},
): Attempt {
  return {
    id,
    cardId: "card-1",
    learnerId: "kid-1",
    mode: "translate",
    result: "correct",
    answer: "",
    hint: false,
    revealed: false,
    replays: 0,
    durationMs: 0,
    ruleVersion: 1,
    createdAt: typeof date === "string" ? date : date.toISOString(),
    ...fields,
  };
}

const NOW = new Date(2026, 11, 4, 12); // 2026-12-04 本地中午

describe("summarizeStudentProgress 当前档案聚合", () => {
  it("只计当前档案：他人与无归属记录不进入学生「我的」", () => {
    const rows = [
      attempt("mine", NOW),
      attempt("other", NOW, { learnerId: "kid-2", cardId: "card-2" }),
      attempt("orphan", NOW, { learnerId: undefined, cardId: "card-3" }),
    ];
    const s = summarizeStudentProgress(rows, "kid-1", NOW);
    expect(s.totalAttempts).toBe(1);
    expect(s.practicedCardCount).toBe(1);
    expect(s.metrics.answered).toBe(1);
  });

  it("正确率口径复用统一模型：different 不入分母、无已判定则为 null", () => {
    const rows = [
      attempt("c", NOW),
      attempt("a", NOW, { cardId: "card-2", result: "assisted" as Result, hint: true }),
      attempt("d", NOW, { cardId: "card-3", result: "different" as Result }),
      attempt("w", NOW, { cardId: "card-4", result: "incorrect" as Result }),
    ];
    const s = summarizeStudentProgress(rows, "kid-1", NOW);
    expect(s.metrics).toMatchObject({
      answered: 4,
      independentCorrect: 1,
      assisted: 1,
      incorrect: 1,
      different: 1,
      assessed: 3,
      independentAccuracy: 33.3,
    });
    expect(s.independentAccuracy).toBe(33.3);

    const onlyDifferent = summarizeStudentProgress(
      [attempt("d", NOW, { result: "different" as Result })],
      "kid-1",
      NOW,
    );
    expect(onlyDifferent.independentAccuracy).toBeNull();
    expect(onlyDifferent.hasData).toBe(true);
  });

  it("今日题数按本地自然日统计，跨午夜不混算", () => {
    const rows = [
      attempt("today-1", new Date(2026, 11, 4, 0, 1)),
      attempt("today-2", new Date(2026, 11, 4, 23, 59)),
      attempt("yesterday", new Date(2026, 11, 3, 23, 59)),
    ];
    const s = summarizeStudentProgress(rows, "kid-1", NOW);
    expect(s.todayCount).toBe(2);
    expect(s.last7DaysAttempts).toBe(3);
  });

  it("待巩固：同一卡同一题型以最近一次为准，答对后不再计入", () => {
    const yesterday = new Date(2026, 11, 3, 12);
    const rows = [
      attempt("w-old", yesterday, { result: "incorrect" as Result }),
      attempt("w-new", NOW, { result: "correct" }),
      attempt("still-wrong", NOW, { cardId: "card-2", result: "revealed" as Result, revealed: true }),
      attempt("assisted-card", NOW, { cardId: "card-3", result: "assisted" as Result, hint: true }),
      // 不同题型独立判定：card-2 中译英答对不抵消 translate 的待巩固
      attempt("other-mode-ok", NOW, { cardId: "card-2", mode: "en-to-zh", result: "correct" }),
    ];
    const s = summarizeStudentProgress(rows, "kid-1", NOW);
    expect(s.needsPracticeCardCount).toBe(2);
    expect(s.practicedCardCount).toBe(3);
  });

  it("近 7 天按自然日窗口（含今天、含第 7 天当天，不含更早）", () => {
    const rows = [
      attempt("today", new Date(2026, 11, 4, 8)),
      attempt("day-7", new Date(2026, 10, 28, 8), { cardId: "card-2" }),
      attempt("day-8", new Date(2026, 10, 27, 8), { cardId: "card-3" }),
    ];
    const s = summarizeStudentProgress(rows, "kid-1", NOW);
    expect(s.last7DaysAttempts).toBe(2);
    expect(s.last7DaysCardCount).toBe(2);
  });

  it("空档案 / 无记录：hasData=false，正确率 null（不显示 0% 误导）", () => {
    const s = summarizeStudentProgress([], "kid-1", NOW);
    expect(s).toMatchObject({
      totalAttempts: 0,
      todayCount: 0,
      practicedCardCount: 0,
      needsPracticeCardCount: 0,
      independentAccuracy: null,
      hasData: false,
    });
    expect(summarizeStudentProgress([], "", NOW).totalAttempts).toBe(0);
  });

  it("坏日期记录保留在总数但不计入今日/近7天", () => {
    const s = summarizeStudentProgress([attempt("bad", "not-a-date")], "kid-1", NOW);
    expect(s.totalAttempts).toBe(1);
    expect(s.todayCount).toBe(0);
    expect(s.last7DaysAttempts).toBe(0);
  });
});
