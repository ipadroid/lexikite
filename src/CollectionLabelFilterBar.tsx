import { useEffect, useMemo, useState } from "react";
import {
  ALL_COLLECTION_LABELS_FILTER,
  collectActiveCollectionLabelStats,
  isSameCollectionLabelFilter,
  normalizeCollectionLabel,
  type CollectionLabelFilter,
  type CollectionLabelStat,
} from "./collectionLabels";
import type { Collection } from "./types";

const MOBILE_MEDIA_QUERY = "(max-width: 600px)";
const MOBILE_VISIBLE_CHIPS = 3;
const DESKTOP_VISIBLE_CHIPS = 8;

function useIsMobileViewport() {
  const [isMobile, setIsMobile] = useState(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return false;
    return window.matchMedia(MOBILE_MEDIA_QUERY).matches;
  });

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const media = window.matchMedia(MOBILE_MEDIA_QUERY);
    const update = () => setIsMobile(media.matches);
    update();
    if (typeof media.addEventListener === "function") {
      media.addEventListener("change", update);
      return () => media.removeEventListener("change", update);
    }
    media.addListener(update);
    return () => media.removeListener(update);
  }, []);

  return isMobile;
}

/**
 * 个人卡片库标签单选筛选条：
 * - 支持“全部标签”“无标签”和各个已有标签；
 * - 移动端自动将溢出标签折叠进“更多”按钮，且始终保证已选标签可见；
 * - 仅更新标签筛选条件，绝不更改当前卡片库选择。
 */
export function CollectionLabelFilterBar({
  collections,
  filter,
  onChange,
  compact = false,
}: {
  collections: Collection[];
  filter: CollectionLabelFilter;
  onChange: (next: CollectionLabelFilter) => void;
  compact?: boolean;
}) {
  const isMobile = useIsMobileViewport();
  const [expanded, setExpanded] = useState(false);

  const { labels, unlabeledCount } = useMemo(
    () => collectActiveCollectionLabelStats(collections),
    [collections],
  );

  // 若当前已选的标签暂不在任何活跃卡片库中，仍将其显示以便用户识别或切回全部标签。
  const displayLabels = useMemo<CollectionLabelStat[]>(() => {
    if (filter.kind !== "label") return labels;
    const target = normalizeCollectionLabel(filter.label);
    if (!target) return labels;
    const targetKey = target.toLowerCase();
    if (labels.some(item => item.label.toLowerCase() === targetKey)) return labels;
    return [{ label: target, count: 0 }, ...labels];
  }, [labels, filter]);

  const showBar = displayLabels.length > 0 || filter.kind !== "all";
  if (!showBar) return null;

  const limit = isMobile ? MOBILE_VISIBLE_CHIPS : DESKTOP_VISIBLE_CHIPS;
  const hasOverflow = displayLabels.length > limit;

  let visibleLabels = displayLabels;
  let hiddenCount = 0;
  if (hasOverflow && !expanded) {
    visibleLabels = displayLabels.slice(0, limit);
    if (filter.kind === "label") {
      const targetKey = normalizeCollectionLabel(filter.label).toLowerCase();
      const activeInAll = displayLabels.find(item => item.label.toLowerCase() === targetKey);
      if (activeInAll && !visibleLabels.some(item => item.label.toLowerCase() === targetKey)) {
        visibleLabels = [...visibleLabels.slice(0, Math.max(0, limit - 1)), activeInAll];
      }
    }
    hiddenCount = Math.max(0, displayLabels.length - visibleLabels.length);
  }

  const showUnlabeled = unlabeledCount > 0 || filter.kind === "unlabeled";

  return (
    <div
      className={`collection-label-filters${compact ? " is-compact" : ""}`}
      role="group"
      aria-label="按标签筛选卡片库"
    >
      <button
        type="button"
        className="collection-label-chip"
        aria-pressed={filter.kind === "all"}
        onClick={() => onChange(ALL_COLLECTION_LABELS_FILTER)}
      >
        全部标签
      </button>
      {showUnlabeled && (
        <button
          type="button"
          className="collection-label-chip"
          aria-pressed={filter.kind === "unlabeled"}
          onClick={() => onChange({ kind: "unlabeled" })}
        >
          无标签
          <span className="collection-label-chip-count">{unlabeledCount}</span>
        </button>
      )}
      {visibleLabels.map(item => {
        const option: CollectionLabelFilter = { kind: "label", label: item.label };
        const active = isSameCollectionLabelFilter(filter, option);
        return (
          <button
            key={item.label.toLowerCase()}
            type="button"
            className="collection-label-chip"
            aria-pressed={active}
            onClick={() => onChange(option)}
          >
            <span>{item.label}</span>
            <span className="collection-label-chip-count">{item.count}</span>
          </button>
        );
      })}
      {hasOverflow && (
        <button
          type="button"
          className="collection-label-chip collection-label-more"
          aria-expanded={expanded}
          onClick={() => setExpanded(value => !value)}
        >
          {expanded ? "收起" : `更多 +${hiddenCount}`}
        </button>
      )}
    </div>
  );
}
