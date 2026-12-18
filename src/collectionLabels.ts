import type { Collection } from "./types";

export const MAX_COLLECTION_LABELS = 8;
export const MAX_COLLECTION_LABEL_LENGTH = 24;
export const COLLECTION_LABEL_ERROR = `卡片库标签最多 ${MAX_COLLECTION_LABELS} 个，每个不超过 ${MAX_COLLECTION_LABEL_LENGTH} 字`;

export type CollectionLabelFilter =
  | { kind: "all" }
  | { kind: "unlabeled" }
  | { kind: "label"; label: string };

export const ALL_COLLECTION_LABELS_FILTER: CollectionLabelFilter = { kind: "all" };

export type CollectionLabelStat = {
  label: string;
  count: number;
};

const labelCollator = new Intl.Collator("zh-Hans", { sensitivity: "base", numeric: true });

/** 规范化单个标签：去除首尾空白并折叠内部连续空白为单个空格。 */
export function normalizeCollectionLabel(raw: string): string {
  return raw.trim().replace(/\s+/g, " ");
}

/** 归一化并按大小写不敏感去重，保留首次出现的原始大小写与顺序。 */
export function normalizeCollectionLabels(labels: readonly string[] | null | undefined): string[] {
  if (!labels?.length) return [];
  const seen = new Set<string>();
  const normalized: string[] = [];
  for (const raw of labels) {
    if (typeof raw !== "string") continue;
    const item = normalizeCollectionLabel(raw);
    if (!item) continue;
    const key = item.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    normalized.push(item);
  }
  return normalized;
}

/** 归一化、去重并校验单标签长度与总数上限。 */
export function validateCollectionLabels(
  labels: readonly string[] | null | undefined,
): { labels: string[]; error?: string } {
  const normalized = normalizeCollectionLabels(labels);
  for (const item of normalized) {
    if (Array.from(item).length > MAX_COLLECTION_LABEL_LENGTH) {
      return { labels: normalized, error: COLLECTION_LABEL_ERROR };
    }
  }
  if (normalized.length > MAX_COLLECTION_LABELS) {
    return { labels: normalized, error: COLLECTION_LABEL_ERROR };
  }
  return { labels: normalized };
}

/** 批量追加标签时保留原有其他标签，并执行归一化、去重与上限校验。 */
export function mergeCollectionLabels(
  existing: readonly string[] | null | undefined,
  additions: readonly string[],
): { labels: string[]; error?: string } {
  return validateCollectionLabels([...(existing ?? []), ...additions]);
}

/** 解析用户输入字符串（支持逗号/顿号分隔）为待添加标签列表。 */
export function parseLabelDraftInput(raw: string): string[] {
  return raw
    .split(/[,，、]/)
    .map(normalizeCollectionLabel)
    .filter(Boolean);
}

/** 统计活跃个人卡片库上的标签及对应数量（按使用频次降序，其次自然排序）。 */
export function collectActiveCollectionLabelStats(collections: readonly Collection[]): {
  labels: CollectionLabelStat[];
  unlabeledCount: number;
} {
  const counts = new Map<string, { label: string; count: number }>();
  let unlabeledCount = 0;
  for (const collection of collections) {
    if (collection.archived || collection.deleted) continue;
    const labels = normalizeCollectionLabels(collection.labels);
    if (labels.length === 0) {
      unlabeledCount++;
      continue;
    }
    for (const label of labels) {
      const key = label.toLowerCase();
      const current = counts.get(key);
      if (current) current.count++;
      else counts.set(key, { label, count: 1 });
    }
  }
  const labels = Array.from(counts.values()).sort(
    (a, b) => b.count - a.count || labelCollator.compare(a.label, b.label),
  );
  return { labels, unlabeledCount };
}

/** 收集用于创建/编辑/批量打标复用的已有标签建议（优先活跃卡片库）。 */
export function collectReusableCollectionLabels(collections: readonly Collection[]): string[] {
  const { labels } = collectActiveCollectionLabelStats(collections);
  const seen = new Set(labels.map(item => item.label.toLowerCase()));
  const result = labels.map(item => item.label);
  for (const collection of collections) {
    if (collection.deleted || !collection.archived) continue;
    for (const label of normalizeCollectionLabels(collection.labels)) {
      const key = label.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      result.push(label);
    }
  }
  return result;
}

/** 判断单个卡片库是否匹配当前单选标签筛选条件。 */
export function matchesCollectionLabelFilter(
  collection: Collection,
  filter: CollectionLabelFilter,
): boolean {
  if (filter.kind === "all") return true;
  const labels = normalizeCollectionLabels(collection.labels);
  if (filter.kind === "unlabeled") return labels.length === 0;
  const target = normalizeCollectionLabel(filter.label).toLowerCase();
  if (!target) return true;
  return labels.some(label => label.toLowerCase() === target);
}

/**
 * 按标签筛选活跃个人卡片库：
 * - 严格保持原有排序；
 * - 若当前选中的卡片库被筛选条件过滤掉，仍保留该卡片库显示，不触发切换或重置练习。
 */
export function filterActiveCollectionsByLabel(
  activeCollections: readonly Collection[],
  filter: CollectionLabelFilter,
  selectedId: string,
): {
  items: Collection[];
  matchedCount: number;
  pinnedSelected: boolean;
} {
  if (filter.kind === "all") {
    return {
      items: [...activeCollections],
      matchedCount: activeCollections.length,
      pinnedSelected: false,
    };
  }
  const items: Collection[] = [];
  let matchedCount = 0;
  let pinnedSelected = false;
  for (const collection of activeCollections) {
    if (matchesCollectionLabelFilter(collection, filter)) {
      items.push(collection);
      matchedCount++;
    } else if (collection.id === selectedId) {
      items.push(collection);
      pinnedSelected = true;
    }
  }
  return { items, matchedCount, pinnedSelected };
}

export function isSameCollectionLabelFilter(
  a: CollectionLabelFilter,
  b: CollectionLabelFilter,
): boolean {
  if (a.kind !== b.kind) return false;
  if (a.kind === "label" && b.kind === "label") {
    return normalizeCollectionLabel(a.label).toLowerCase() === normalizeCollectionLabel(b.label).toLowerCase();
  }
  return true;
}

export function collectionLabelFilterStorageKey(accountId: string): string {
  return "wordy-collection-label-filter-" + (accountId || "legacy");
}

export function serializeCollectionLabelFilter(filter: CollectionLabelFilter): string {
  if (filter.kind === "all") return "all";
  if (filter.kind === "unlabeled") return "unlabeled";
  const label = normalizeCollectionLabel(filter.label);
  return label ? "label:" + label : "all";
}

export function parseCollectionLabelFilter(raw: string | null | undefined): CollectionLabelFilter {
  if (!raw || raw === "all") return ALL_COLLECTION_LABELS_FILTER;
  if (raw === "unlabeled") return { kind: "unlabeled" };
  if (raw.startsWith("label:")) {
    const label = normalizeCollectionLabel(raw.slice("label:".length));
    if (label && Array.from(label).length <= MAX_COLLECTION_LABEL_LENGTH) {
      return { kind: "label", label };
    }
  }
  return ALL_COLLECTION_LABELS_FILTER;
}

export function readCollectionLabelFilter(accountId: string): CollectionLabelFilter {
  try {
    return parseCollectionLabelFilter(localStorage.getItem(collectionLabelFilterStorageKey(accountId)));
  } catch {
    return ALL_COLLECTION_LABELS_FILTER;
  }
}

export function writeCollectionLabelFilter(accountId: string, filter: CollectionLabelFilter): void {
  try {
    const key = collectionLabelFilterStorageKey(accountId);
    const serialized = serializeCollectionLabelFilter(filter);
    if (serialized === "all") localStorage.removeItem(key);
    else localStorage.setItem(key, serialized);
  } catch {
    // 忽略隐私模式或配额导致的本地存储异常
  }
}
