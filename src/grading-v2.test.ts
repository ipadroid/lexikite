import { describe, expect, it } from "vitest";
import gradingCases from "../testdata/grading-v2.json";
import { gradeVersion } from "./study";
import { learningMetricsFromResults } from "./learning-records-model";
import type { Card, Mode } from "./types";

type GradingCase = {
  name: string;
  ruleVersion: number;
  card: { type: string; word: string; meaning: string; answers?: string[] };
  mode: Mode;
  answer: string;
  hint: boolean;
  revealed: boolean;
  expected: string;
};

describe("gradeVersion shared fixtures (testdata/grading-v2.json)", () => {
  it.each(gradingCases as GradingCase[])("$name", (fx) => {
    const card = {
      id: "fx",
      ipa: "",
      example: "",
      translation: "",
      emoji: "",
      type: fx.card.type,
      word: fx.card.word,
      meaning: fx.card.meaning,
      answers: fx.card.answers ?? [],
    } as Card;
    expect(gradeVersion(card, fx.answer, fx.hint, fx.revealed, fx.mode, fx.ruleVersion)).toBe(fx.expected);
  });

  it("rejects unknown rule versions", () => {
    const card = gradingCases[0].card as unknown as Card;
    expect(() => gradeVersion(card, "apple", false, false, "translate", 99)).toThrow();
  });
});

describe("learning metrics typing/different excluded from denominator", () => {
  it("5 typing + 5 incorrect -> answered 10, assessed 5, accuracy 0", () => {
    const m = learningMetricsFromResults([
      "completed", "completed", "completed", "completed", "completed",
      "incorrect", "incorrect", "incorrect", "incorrect", "incorrect",
    ]);
    expect(m.answered).toBe(10);
    expect(m.typingCompleted).toBe(5);
    expect(m.assessed).toBe(5);
    expect(m.independentAccuracy).toBe(0);
    // 旧口径并存：completed 计正确 -> 5/10 = 50
    expect(m.legacyCorrect).toBe(5);
    expect(m.legacyAccuracy).toBe(50);
  });

  it("only typing -> independentAccuracy null", () => {
    const m = learningMetricsFromResults(["completed", "completed"]);
    expect(m.assessed).toBe(0);
    expect(m.independentAccuracy).toBeNull();
  });

  it("different counted separately, 3 correct + 1 assisted + 1 different -> 75%", () => {
    const m = learningMetricsFromResults(["correct", "correct", "correct", "assisted", "different"]);
    expect(m.different).toBe(1);
    expect(m.assessed).toBe(4);
    expect(m.independentAccuracy).toBe(75);
    expect(m.metricVersion).toBe(2);
  });
});
