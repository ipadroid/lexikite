import { describe, expect, it } from "vitest";
import { limitPracticeQueue, summarizeSession, type PracticeOutcome } from "./summary";

const outcome = (id: string, result: string, cardId = id, mode = "translate"): PracticeOutcome => ({
  id,
  cardId,
  mode,
  result,
});

describe("summarizeSession", () => {
  it("deduplicates results by id", () => {
    const summary = summarizeSession([
      outcome("q1", "correct"),
      outcome("q1", "correct"),
      outcome("q2", "incorrect"),
    ]);
    expect(summary.total).toBe(2);
    expect(summary.correct).toBe(1);
    expect(summary.incorrect).toBe(1);
  });

  it("reports no assessed result when only typing was completed", () => {
    const summary = summarizeSession([outcome("q1", "completed"), outcome("q2", "completed")]);
    expect(summary).toMatchObject({ total: 2, typing: 2, assessed: 0, independentAccuracy: null });
    expect(summary.retry).toEqual([]);
  });

  it("keeps different out of the assessed denominator", () => {
    const summary = summarizeSession([
      outcome("q1", "correct"),
      outcome("q2", "correct"),
      outcome("q3", "correct"),
      outcome("q4", "assisted"),
      outcome("q5", "different", "card-5"),
      outcome("q6", "completed", "card-6"),
    ]);
    expect(summary).toMatchObject({
      total: 6,
      correct: 3,
      assisted: 1,
      different: 1,
      typing: 1,
      assessed: 4,
      independentAccuracy: 0.75,
    });
    expect(summary.retry.map((r) => r.id)).toEqual(["q4", "q5"]);
  });

  it("collects incorrect and revealed outcomes for retry", () => {
    const summary = summarizeSession([
      outcome("q1", "incorrect"),
      outcome("q2", "revealed"),
      outcome("q3", "correct"),
    ]);
    expect(summary.assessed).toBe(3);
    expect(summary.independentAccuracy).toBeCloseTo(1 / 3);
    expect(summary.retry.map((r) => r.id)).toEqual(["q1", "q2"]);
  });
});

describe("limitPracticeQueue", () => {
  const queue = Array.from({ length: 15 }, (_, i) => `card-${i}`);

  it("caps the queue at 10 by default, keeping the earliest items", () => {
    expect(limitPracticeQueue(queue)).toEqual(queue.slice(0, 10));
  });

  it("honours explicit limits of 5 and 20", () => {
    expect(limitPracticeQueue(queue, 5)).toEqual(queue.slice(0, 5));
    expect(limitPracticeQueue(queue, 20)).toEqual(queue);
  });

  it("returns an empty queue for a non-positive limit", () => {
    expect(limitPracticeQueue(queue, 0)).toEqual([]);
  });
});
