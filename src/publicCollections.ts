import { api } from "./db";
import type { Card, Collection } from "./types";

export type PublicGroup = Pick<Collection, "id" | "name" | "description"> & { cardCount: number };

export function publishedCollections(signal?: AbortSignal) {
  return api<PublicGroup[]>("/public/collections", { signal });
}

export function publishedCollection(id: string, signal?: AbortSignal) {
  return api<{ collection: Collection; cards: Card[] }>("/public/collections/" + encodeURIComponent(id), { signal });
}
