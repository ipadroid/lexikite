import { useEffect, useMemo, useRef, useState } from "react";
import { Check } from "lucide-react";
import { LibraryCarousel } from "./LibraryCarousel";
import {
  ALL_COLLECTION_LABELS_FILTER,
  filterActiveCollectionsByLabel,
  type CollectionLabelFilter,
} from "./collectionLabels";
import { CollectionLabelFilterBar } from "./CollectionLabelFilterBar";
import type { Card, Collection } from "./types";

function ScrollingTitle({ text }: { text: string }) {
  const viewportRef = useRef<HTMLSpanElement>(null);
  const textRef = useRef<HTMLElement>(null);
  const [overflowPx, setOverflowPx] = useState(0);

  useEffect(() => {
    const viewport = viewportRef.current;
    const label = textRef.current;
    if (!viewport || !label) return;
    const measure = () => {
      const diff = Math.ceil(label.scrollWidth - viewport.clientWidth);
      setOverflowPx(diff > 4 ? diff : 0);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [text]);

  return (
    <span ref={viewportRef} className="study-title-viewport" title={text}>
      <strong
        ref={textRef}
        className={`study-title-text${overflowPx > 0 ? " is-scrolling" : ""}`}
        style={
          overflowPx > 0
            ? ({ "--scroll-distance": `-${overflowPx}px` } as React.CSSProperties)
            : undefined
        }
      >
        {text}
      </strong>
    </span>
  );
}

export function CollectionScopePicker({
  collections,
  cards,
  selected,
  onSelect,
  labelFilter = ALL_COLLECTION_LABELS_FILTER,
  onLabelFilterChange,
}: {
  collections: Collection[];
  cards: Card[];
  selected: string;
  onSelect: (id: string) => void;
  labelFilter?: CollectionLabelFilter;
  onLabelFilterChange?: (next: CollectionLabelFilter) => void;
}) {
  const active = useMemo(
    () => collections.filter(c => !c.archived && !c.deleted),
    [collections],
  );
  const { items: visibleCollections, matchedCount, pinnedSelected } = useMemo(
    () => filterActiveCollectionsByLabel(active, labelFilter, selected),
    [active, labelFilter, selected],
  );

  const activeIDs = new Set(active.map(c => c.id));
  const counts = new Map<string, number>();
  let total = 0, unassigned = 0;
  for (const card of cards) {
    if (card.deleted) continue;
    total++;
    if (!card.collectionId || !activeIDs.has(card.collectionId)) unassigned++;
    else counts.set(card.collectionId, (counts.get(card.collectionId) || 0) + 1);
  }
  const count = selected === "all" ? total : selected === "unassigned" ? unassigned : counts.get(selected) || 0;

  return <section className="panel collection-manager study-collections" aria-label="选择卡片库">
    <div className="study-collections-heading">
      <h3>选择卡片库 <small>{count} 张卡片</small></h3>
      {onLabelFilterChange && (
        <CollectionLabelFilterBar
          compact
          collections={collections}
          filter={labelFilter}
          onChange={onLabelFilterChange}
        />
      )}
      <div className="collection-filters" role="group" aria-label="学习范围">
        <button type="button" aria-pressed={selected === "all"} aria-label="选择全部卡片库" onClick={() => onSelect("all")}>全部</button>
        <button type="button" aria-pressed={selected === "unassigned"} aria-label="选择未分组" onClick={() => onSelect("unassigned")}>未分组</button>
      </div>
    </div>
    {pinnedSelected && onLabelFilterChange && (
      <p className="collection-label-notice is-compact" role="status">
        <span>当前卡片库不在所选标签中，仍保留显示。</span>
        <button type="button" onClick={() => onLabelFilterChange(ALL_COLLECTION_LABELS_FILTER)}>
          查看全部标签
        </button>
      </p>
    )}
    <LibraryCarousel items={visibleCollections} itemKey={c => c.id} activeKey={selected} label="卡片库" desktopVisible={6} tabletVisible={3} mobileVisible={2} renderItem={c => (
      <article className={`collection-tile${selected === c.id ? " is-selected" : ""}`}>
        <button type="button" className="collection-pick" aria-label={`选择卡片库：${c.name}`} aria-pressed={selected === c.id} onClick={() => onSelect(c.id)}>
          <ScrollingTitle text={c.name} />
          <span className="collection-count">{counts.get(c.id) || 0} 张卡片</span>
          {selected === c.id && <span className="collection-selected" aria-hidden="true"><Check size={13} /></span>}
        </button>
      </article>
    )} />
    {active.length > 0 && matchedCount === 0 && !pinnedSelected && onLabelFilterChange && (
      <p className="collection-label-notice is-compact" role="status">
        <span>当前标签下暂无卡片库。</span>
        <button type="button" onClick={() => onLabelFilterChange(ALL_COLLECTION_LABELS_FILTER)}>
          查看全部标签
        </button>
      </p>
    )}
    {!active.length && <p className="muted">还没有卡片库，可到卡片库创建，或到公共资料库添加。</p>}
  </section>;
}
