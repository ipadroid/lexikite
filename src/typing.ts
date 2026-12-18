import type { Card } from "./types";

export function typingCards(cards: Card[]) {
  return cards.filter(card => card.type === "word" && /^[a-z]+(?:['’-][a-z]+)*$/i.test(card.word) && card.word.length <= 60);
}

export function compareTyping(target: string, answer: string) {
  const letters = Array.from(target.toLowerCase().replace(/’/g, "'"));
  const entered = Array.from(answer);
  const matches = entered.map((character, index) => character.toLowerCase().replace(/’/g, "'") === letters[index]);
  const firstError = matches.indexOf(false);
  return { entered, matches, firstError, complete: firstError === -1 && entered.length === letters.length };
}
