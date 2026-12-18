import { describe, expect, it } from "vitest";
import { filterHistory, groupHistoryByDay, paginateRecords, prepareHistory, summarizeHistory, summarizeWeek } from "./learning-records-model";
import type { Attempt } from "./types";

function attempt(id: string, date: Date | string, fields: Partial<Attempt> = {}): Attempt {
  return {
    id, cardId: "card", mode: "translate", result: "correct", answer: "", hint: false,
    revealed: false, replays: 0, durationMs: 0, ruleVersion: 1,
    createdAt: typeof date === "string" ? date : date.toISOString(),
    ...fields,
  };
}

describe("learning records history", () => {
  it("groups newest first by local calendar day and preserves records with unreadable dates", () => {
    const beforeMidnight = attempt("before", new Date(2026, 10, 30, 23, 59));
    const afterMidnight = attempt("after", new Date(2026, 11, 1, 0, 0));
    const later = attempt("later", new Date(2026, 11, 1, 8, 0), { result: "assisted" });
    const undated = attempt("undated", "bad date");
    const history = prepareHistory([beforeMidnight, undated, afterMidnight, later]);

    expect(Array.from(groupHistoryByDay(history), ([day, rows]) => [day, rows.map(row => row.attempt.id)]))
      .toEqual([["2026-12-01", ["later", "after"]], ["2026-11-30", ["before"]], ["", ["undated"]]]);
    expect(summarizeHistory(history, new Date(2026, 11, 1, 22))).toEqual({ total: 4, correct: 3, today: 2 });
    expect(filterHistory(history, { days: "all", mode: "all", result: "all" }, new Date())).toHaveLength(4);
  });

  it("combines local date, mode and result filters across a month boundary", () => {
    const records = [
      attempt("too-early", new Date(2026, 10, 27, 23, 59), { mode: "dictation" }),
      attempt("first-day", new Date(2026, 10, 28, 0, 0), { mode: "dictation" }),
      attempt("other-mode", new Date(2026, 10, 29, 12)),
      attempt("other-result", new Date(2026, 11, 3, 9), { mode: "dictation", result: "assisted" }),
      attempt("today", new Date(2026, 11, 4, 23, 59), { mode: "dictation" }),
      attempt("tomorrow", new Date(2026, 11, 5, 0, 0), { mode: "dictation" }),
    ];
    const history = prepareHistory(records);
    const now = new Date(2026, 11, 4, 12);

    expect(filterHistory(history, { days: "7", mode: "dictation", result: "correct" }, now).map(row => row.attempt.id))
      .toEqual(["today", "first-day"]);
    expect(filterHistory(history, { days: "30", mode: "dictation", result: "correct" }, now).map(row => row.attempt.id))
      .toEqual(["today", "first-day", "too-early"]);
    expect(summarizeHistory(history, now)).toEqual({ total: 6, correct: 5, today: 1 });
  });

  it("can page through a busy day and reach records past the former 30-row cap", () => {
    const records = Array.from({ length: 33 }, (_, index) =>
      attempt(String(index), new Date(2026, 11, 1, 12, index)));
    const history = prepareHistory(records);
    const firstPage = paginateRecords(history, 1, 12);
    const lastPage = paginateRecords(history, 3, 12);

    expect(firstPage).toMatchObject({ page: 1, pages: 3, first: 1, last: 12, total: 33 });
    expect(lastPage).toMatchObject({ page: 3, pages: 3, first: 25, last: 33, total: 33 });
    expect(groupHistoryByDay(lastPage.items).get("2026-12-01")?.[8].attempt.id).toBe("0");
    expect(paginateRecords(history.slice(0, 1), 3, 12)).toMatchObject({ page: 1, pages: 1, first: 1, last: 1 });
    expect(paginateRecords([], 3, 12)).toMatchObject({ page: 1, pages: 1, first: 0, last: 0, total: 0 });
  });
});

it("counts distinct cards separately and requires dated same-mode evidence for correction", () => {
  const today = new Date(2026, 11, 3, 12);
  const yesterday = new Date(2026, 11, 2, 12);
  const history = prepareHistory([
    attempt("wrong", yesterday, { result: "incorrect" }),
    attempt("correct", today),
    attempt("same-day", new Date(2026, 11, 3, 8), { cardId: "second", result: "incorrect" }),
    attempt("different-mode", today, { cardId: "second", mode: "dictation" }),
    attempt("missing-date", "bad", { cardId: "third", result: "incorrect" }),
    attempt("old", new Date(2026, 10, 24, 12), { cardId: "fourth", result: "incorrect" }),
    attempt("old-error", yesterday, { cardId: "fifth", result: "incorrect" }),
    attempt("unknown-help", today, { cardId: "fifth", hint: undefined }),
  ]);
  const week = summarizeWeek(history, today);
  expect(week).toMatchObject({ attempts: 6, cards: 3, correctedCards: 1 });
  expect(week.difficulties.map(rows => rows[0].attempt.id)).toEqual(["same-day"]);
});
