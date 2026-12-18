import { beforeEach, expect, it } from "vitest";
import {
  ALL_COLLECTION_LABELS_FILTER,
  MAX_COLLECTION_LABEL_LENGTH,
  MAX_COLLECTION_LABELS,
  collectActiveCollectionLabelStats,
  collectReusableCollectionLabels,
  filterActiveCollectionsByLabel,
  mergeCollectionLabels,
  normalizeCollectionLabels,
  parseCollectionLabelFilter,
  parseLabelDraftInput,
  readCollectionLabelFilter,
  serializeCollectionLabelFilter,
  validateCollectionLabels,
  writeCollectionLabelFilter,
} from "./collectionLabels";
import type { Collection } from "./types";

function makeCollection(overrides: Partial<Collection> & { id: string; name: string }): Collection {
  return {
    description: "",
    archived: false,
    ...overrides,
  };
}

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

beforeEach(() => {
  Object.defineProperty(globalThis, "localStorage", {
    value: createMemoryStorage(),
    configurable: true,
  });
});

it("normalizes, deduplicates case-insensitively, and enforces bounds", () => {
  expect(normalizeCollectionLabels(["  三年级 ", "Unit   1", "unit 1", "   ", "高频词", "三年级"])).toEqual([
    "三年级",
    "Unit 1",
    "高频词",
  ]);
  expect(parseLabelDraftInput("三年级, 绘本，Unit   2、 考前")).toEqual([
    "三年级",
    "绘本",
    "Unit 2",
    "考前",
  ]);

  const overLength = validateCollectionLabels(["a".repeat(MAX_COLLECTION_LABEL_LENGTH + 1)]);
  expect(overLength.error).toBeTruthy();

  const overCount = validateCollectionLabels(
    Array.from({ length: MAX_COLLECTION_LABELS + 1 }, (_, idx) => `标签${idx + 1}`),
  );
  expect(overCount.error).toBeTruthy();

  const atLimit = validateCollectionLabels(
    Array.from({ length: MAX_COLLECTION_LABELS }, (_, idx) => `标签${idx + 1}`),
  );
  expect(atLimit.error).toBeUndefined();
  expect(atLimit.labels).toHaveLength(MAX_COLLECTION_LABELS);
});

it("merges batch label additions while preserving existing tags", () => {
  const merged = mergeCollectionLabels(["三年级", "Unit 1"], ["unit 1", "考前冲刺"]);
  expect(merged.error).toBeUndefined();
  expect(merged.labels).toEqual(["三年级", "Unit 1", "考前冲刺"]);

  const existingFull = Array.from({ length: MAX_COLLECTION_LABELS }, (_, idx) => `T${idx + 1}`);
  const overflow = mergeCollectionLabels(existingFull, ["新增标签"]);
  expect(overflow.error).toBeTruthy();
});

it("collects active label stats and preserves ordering while keeping filtered-out active selection visible", () => {
  const active = [
    makeCollection({ id: "c1", name: "Unit 1", labels: ["三年级", "课内"] }),
    makeCollection({ id: "c2", name: "绘本 A", labels: ["绘本"] }),
    makeCollection({ id: "c3", name: "Unit 2", labels: ["三年级"] }),
    makeCollection({ id: "c4", name: "随手记" }),
  ];
  const allCollections = [
    ...active,
    makeCollection({ id: "arch", name: "旧学期", archived: true, labels: ["二年级"] }),
    makeCollection({ id: "del", name: "已删", deleted: true, labels: ["废弃"] }),
  ];

  const stats = collectActiveCollectionLabelStats(allCollections);
  expect(stats.unlabeledCount).toBe(1);
  expect(stats.labels).toEqual([
    { label: "三年级", count: 2 },
    { label: "绘本", count: 1 },
    { label: "课内", count: 1 },
  ]);
  expect(collectReusableCollectionLabels(allCollections)).toEqual(["三年级", "绘本", "课内", "二年级"]);

  // 正常筛选保持原顺序
  const grade3 = filterActiveCollectionsByLabel(active, { kind: "label", label: "三年级" }, "all");
  expect(grade3.items.map(c => c.id)).toEqual(["c1", "c3"]);
  expect(grade3.matchedCount).toBe(2);
  expect(grade3.pinnedSelected).toBe(false);

  // 无标签筛选
  const unlabeled = filterActiveCollectionsByLabel(active, { kind: "unlabeled" }, "unassigned");
  expect(unlabeled.items.map(c => c.id)).toEqual(["c4"]);
  expect(unlabeled.matchedCount).toBe(1);
  expect(unlabeled.pinnedSelected).toBe(false);

  // 当前选中的卡片库被过滤掉时，仍按原顺序保留显示并标记 pinnedSelected
  const filteredWithActiveSelection = filterActiveCollectionsByLabel(
    active,
    { kind: "label", label: "三年级" },
    "c2",
  );
  expect(filteredWithActiveSelection.items.map(c => c.id)).toEqual(["c1", "c2", "c3"]);
  expect(filteredWithActiveSelection.matchedCount).toBe(2);
  expect(filteredWithActiveSelection.pinnedSelected).toBe(true);
});

it("persists shared single-select filter state per account independently", () => {
  expect(readCollectionLabelFilter("acct-a")).toEqual(ALL_COLLECTION_LABELS_FILTER);

  writeCollectionLabelFilter("acct-a", { kind: "label", label: "三年级" });
  writeCollectionLabelFilter("acct-b", { kind: "unlabeled" });

  expect(readCollectionLabelFilter("acct-a")).toEqual({ kind: "label", label: "三年级" });
  expect(readCollectionLabelFilter("acct-b")).toEqual({ kind: "unlabeled" });
  expect(readCollectionLabelFilter("acct-c")).toEqual(ALL_COLLECTION_LABELS_FILTER);

  writeCollectionLabelFilter("acct-a", ALL_COLLECTION_LABELS_FILTER);
  expect(readCollectionLabelFilter("acct-a")).toEqual(ALL_COLLECTION_LABELS_FILTER);

  expect(serializeCollectionLabelFilter({ kind: "label", label: "  绘本  " })).toBe("label:绘本");
  expect(parseCollectionLabelFilter("invalid-value")).toEqual(ALL_COLLECTION_LABELS_FILTER);
  expect(parseCollectionLabelFilter("label:" + "超".repeat(MAX_COLLECTION_LABEL_LENGTH + 1))).toEqual(
    ALL_COLLECTION_LABELS_FILTER,
  );
});
