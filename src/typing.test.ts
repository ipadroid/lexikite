import { expect, it } from "vitest";
import { compareTyping, typingCards } from "./typing";
import type { Card } from "./types";

it("marks the actual mismatching letter and accepts a correction", () => {
  expect(compareTyping("apple", "apq")).toMatchObject({
    matches: [true, true, false], firstError: 2, complete: false,
  });
  expect(compareTyping("apple", "ap")).toMatchObject({ firstError: -1, complete: false });
  expect(compareTyping("apple", "Apple")).toMatchObject({ firstError: -1, complete: true });
  expect(compareTyping("apple", "applex")).toMatchObject({ firstError: 5, complete: false });
  expect(compareTyping("don't", "don’t").complete).toBe(true);
});

it("uses the selected collection's single-word cards, including short and hyphenated words", () => {
  const card = (word: string, type: Card["type"] = "word"): Card => ({
    id: word, word, type, ipa: "", meaning: "", example: "", translation: "", emoji: "",
  });
  expect(typingCards([card("I"), card("x-ray"), card("don't"), card("ice cream"), card("apple", "sentence")])
    .map(item => item.word)).toEqual(["I", "x-ray", "don't"]);
});
