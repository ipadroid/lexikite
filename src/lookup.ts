import type { Card } from "./types";
export type DictionaryEntry = {
  word: string;
  ipa: string;
  meaning: string;
  definition?: string;
  found: boolean;
  source: string;
};
export type DictionaryResult = {
  text: string;
  entries: DictionaryEntry[];
  installed: boolean;
};
export function lookupKey(text: string) {
  return text
    .trim()
    .toLowerCase()
    .replace(/[’‘]/g, "'")
    .replace(/[.!?。！？]+$/, "")
    .trim()
    .replace(/\s+/g, " ");
}
// Only an exact dictionary entry supplies IPA; never join separate words' IPA.
export function dictionaryIPA(text: string, result: DictionaryResult | undefined) {
  const entry = result?.entries.find(entry => entry.found && lookupKey(entry.word) === lookupKey(text));
  const ipa = entry?.ipa.trim().replace(/^[/\[]+|[/\]]+$/g, "").trim();
  return ipa ? `/${ipa}/` : "";
}
export function dictionaryCardFields(text: string, result: DictionaryResult | undefined) {
  const entry = result?.entries.find(entry => entry.found && lookupKey(entry.word) === lookupKey(text));
  const meaning = [...(entry?.meaning.trim() || "")];
  return { ipa: dictionaryIPA(text, result), meaning: meaning.slice(0, 300).join(""), meaningTruncated: meaning.length > 300 };
}
export function cardDefinition(text: string, cards: Card[]) {
  const key = lookupKey(text);
  for (const card of cards) {
    if (lookupKey(card.word) === key)
      return { meaning: card.meaning, ipa: card.ipa, type: card.type };
    if (card.example && lookupKey(card.example) === key && card.translation)
      return { meaning: card.translation, ipa: "", type: "sentence" as const };
  }
}
export function mergeEntries(
  text: string,
  result: DictionaryResult | undefined,
  cards: Card[],
): DictionaryEntry[] {
  const words = text.match(/[A-Za-z]+(?:['’-][A-Za-z]+)*/g) || [];
  const entries =
    result?.entries ??
    [...new Set(words.map((w) => w.toLowerCase()))].map((word) => ({
      word,
      ipa: "",
      meaning: "",
      found: false,
      source: "",
    }));
  return entries.map((entry) => {
    const local = cardDefinition(entry.word, cards);
    return local?.type === "word"
      ? {
          ...entry,
          ipa: local.ipa || entry.ipa,
          meaning: local.meaning || entry.meaning,
          found: true,
          source: "卡片保存" + (!local.ipa && entry.ipa ? " + ECDICT" : ""),
        }
      : entry;
  });
}
export function selectedEnglish(
  root: HTMLElement | null,
  selection: Selection | null,
) {
  if (!root || !selection || selection.isCollapsed || !selection.rangeCount)
    return "";
  const range = selection.getRangeAt(0);
  if (
    !root.contains(range.startContainer) ||
    !root.contains(range.endContainer)
  )
    return "";
  const element = (node: Node) =>
    node.nodeType === Node.ELEMENT_NODE
      ? (node as Element)
      : node.parentElement;
  const start = element(range.startContainer)?.closest("[data-lookup]"),
    end = element(range.endContainer)?.closest("[data-lookup]");
  if (!start || start !== end) return "";
  const text = selection.toString().trim().replace(/\s+/g, " ");
  return text.length <= 300 && /[a-z]/i.test(text) ? text : "";
}
