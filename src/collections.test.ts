import { expect, it } from "vitest";
import { cardsInCollection, sortCardsByEnglish } from "./collections";
import { studyQueue } from "./study";
import type { Card, Collection } from "./types";
const cards = [
  { id: "a", collectionId: "grade3" },
  { id: "b", collectionId: "book" },
  { id: "c" },
  { id: "d", collectionId: "archived" },
] as Card[];
const collections = [
  { id: "grade3" },
  { id: "book" },
  { id: "archived", archived: true },
] as Collection[];
it("isolates study and practice while keeping ungrouped legacy cards", () => {
  expect(cardsInCollection(cards, collections, "all")).toHaveLength(4);
  expect(
    cardsInCollection(cards, collections, "grade3").map((c) => c.id),
  ).toEqual(["a"]);
  expect(
    cardsInCollection(cards, collections, "unassigned").map((c) => c.id),
  ).toEqual(["c", "d"]);
  expect(
    studyQueue(
      cardsInCollection(cards, collections, "book"),
      [],
      "translate",
      "all",
    ).map((c) => c.id),
  ).toEqual(["b"]);
});

it("sorts displayed cards by English text and numeric order without reordering the source queue", () => {
  const cards = [
    { id: "1", word: "Unit 10" },
    { id: "3", word: "Zebra" },
    { id: "2", word: "Unit 2" },
    { id: "5", word: "APPLE" },
    { id: "4", word: "apple" },
    { id: "6", word: "Banana is yellow." },
  ] as Card[];
  expect(sortCardsByEnglish(cards).map(card => card.id)).toEqual(["4", "5", "6", "2", "1", "3"]);
  expect(cards.map(card => card.id)).toEqual(["1", "3", "2", "5", "4", "6"]);
});

it("prioritizes positive sortOrder before falling back to English order", () => {
  const ordered = [
    { id: "a", word: "apple" },
    { id: "z", word: "zebra", sortOrder: 1 },
    { id: "m", word: "mango", sortOrder: 2 },
    { id: "b", word: "banana" },
  ] as Card[];
  expect(sortCardsByEnglish(ordered).map(card => card.id)).toEqual(["z", "m", "a", "b"]);
});
