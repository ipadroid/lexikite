import { expect, it } from "vitest";
import { cardDefinition, dictionaryCardFields, dictionaryIPA, lookupKey, mergeEntries } from "./lookup";
import type { Card } from "./types";
const cards = [
  {
    id: "apple",
    word: "apple",
    meaning: "苹果",
    ipa: "/ˈæp.əl/",
    type: "word",
    example: "I eat an apple every day.",
    translation: "我每天吃一个苹果。",
  },
] as Card[];
it("autofills exact Chinese entries independently of IPA, within the card limit", () => {
  const result = { text: "apple", installed: true, entries: [{ word: "apple", ipa: "", meaning: "n. 苹果\n苹果树", found: true, source: "ECDICT", definition: "an apple" }] };
  expect(dictionaryCardFields("APPLE!", result)).toEqual({ ipa: "", meaning: "n. 苹果\n苹果树", meaningTruncated: false });
  expect(dictionaryCardFields("apple pie", result).meaning).toBe("");
  expect(dictionaryCardFields("apple", { ...result, entries: [{ ...result.entries[0], meaning: "" }] }).meaning).toBe("");
  expect(dictionaryCardFields("apple", undefined).meaning).toBe("");
  const long = dictionaryCardFields("apple", { ...result, entries: [{ ...result.entries[0], meaning: "苹果🍎".repeat(101) }] });
  expect([...long.meaning]).toHaveLength(300);
  expect(long.meaningTruncated).toBe(true);
});
it("uses saved IPA and translations, including exact examples", () => {
  expect(cardDefinition("APPLE!", cards)?.ipa).toBe("/ˈæp.əl/");
  expect(cardDefinition("I eat an apple every day", cards)?.meaning).toBe(
    "我每天吃一个苹果。",
  );
  expect(cardDefinition("I never eat apples.", cards)).toBeUndefined();
  expect(lookupKey(" Don’t  eat! ")).toBe("don't eat");
});
it("autofills only exact dictionary IPA, including phrases, and normalizes its delimiters", () => {
  const result = { text: "apple", installed: true, entries: [{ word: "apple", ipa: " [ˈæp.əl] ", meaning: "苹果", found: true, source: "ECDICT" }] };
  expect(dictionaryIPA("APPLE!", result)).toBe("/ˈæp.əl/");
  expect(dictionaryIPA("apple pie", result)).toBe("");
  expect(dictionaryIPA("apple apple", result)).toBe("");
  expect(dictionaryIPA("apple", { ...result, entries: [{ ...result.entries[0], found: false }] })).toBe("");
  expect(dictionaryIPA("apple", { ...result, entries: [{ ...result.entries[0], ipa: "" }] })).toBe("");
  expect(dictionaryIPA("apple", undefined)).toBe("");
  expect(dictionaryIPA("New York", { ...result, entries: [{ ...result.entries[0], word: "new york", ipa: "/nju: jɔ:k/" }] })).toBe("/nju: jɔ:k/");
});
it("keeps local card meaning and dictionary IPA independent", () => {
  const entries = mergeEntries(
    "apple garden",
    {
      text: "apple garden",
      installed: true,
      entries: [
        {
          word: "apple",
          ipa: "dictionary IPA",
          meaning: "dictionary meaning",
          found: true,
          source: "ECDICT",
        },
        {
          word: "garden",
          ipa: "ɡɑːdn",
          meaning: "花园",
          found: true,
          source: "ECDICT",
        },
      ],
    },
    cards,
  );
  expect(entries[0].ipa).toBe("/ˈæp.əl/");
  expect(entries[0].meaning).toBe("苹果");
  expect(entries[1].meaning).toBe("花园");
  expect(mergeEntries("mystery", undefined, cards)[0].found).toBe(false);
});
