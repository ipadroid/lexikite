import { describe, expect, it } from "vitest";
import { classicPrompt, mixedModeForIndex } from "./practiceQuestionModel";
import type { Card } from "./types";

const card = (overrides: Partial<Card>): Card => ({
  id: "c1",
  word: "apple",
  ipa: "",
  meaning: "苹果",
  example: "",
  translation: "",
  type: "word",
  emoji: "",
  ...overrides,
});

describe("classicPrompt answerKind", () => {
  it("marks word cards as word answers", () => {
    expect(classicPrompt(card({}), "translate").answerKind).toBe("word");
    expect(classicPrompt(card({}), "en-to-zh").answerKind).toBe("word");
  });

  it("marks sentence cards as sentence answers", () => {
    const sentence = card({ word: "I like apples every day.", meaning: "我每天都喜欢苹果。", type: "sentence" });
    expect(classicPrompt(sentence, "translate").answerKind).toBe("sentence");
    expect(classicPrompt(sentence, "en-to-zh").answerKind).toBe("sentence");
  });

  it("智能混练按下标轮换听写→中译英→英译中，不适用时回退听写", () => {
    expect([0, 1, 2, 3, 4].map((i) => mixedModeForIndex(i, card({}))))
      .toEqual(["dictation", "translate", "en-to-zh", "dictation", "translate"]);
    // 无中文释义的卡片轮到英译中时回退听写
    expect(mixedModeForIndex(2, card({ meaning: "" }))).toBe("dictation");
    expect(mixedModeForIndex(5, card({ meaning: "  " }))).toBe("dictation");
  });

  it("classicPrompt fills cardId from the card so the favorite star follows the current question", () => {
    expect(classicPrompt(card({ id: "card-42" }), "translate").cardId).toBe("card-42");
    expect(classicPrompt(card({ id: "card-42" }), "dictation").cardId).toBe("card-42");
  });

  it("does not leak the dictation answer through answerKind or the heading", () => {
    const sentence = card({ word: "Secret sentence here.", meaning: "秘密句子。", type: "sentence" });
    const prompt = classicPrompt(sentence, "dictation");
    expect(prompt.answerKind).toBe("sentence");
    expect(prompt.heading).not.toContain(sentence.word);
  });
});
