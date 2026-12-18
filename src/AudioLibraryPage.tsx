import { useEffect, useMemo, useState, type ComponentProps } from "react";
import { AudioLibrary } from "./AudioLibrary";
import { cardsInCollection } from "./collections";
import { mergeAbortSignals } from "./abortSignal";
import { player } from "./player";
import { publishedCollection, publishedCollections, type PublicGroup } from "./publicCollections";
import { UnitScopePicker } from "./UnitScopePicker";
import type { Card, Collection } from "./types";

type LibraryProps = Omit<ComponentProps<typeof AudioLibrary>, "cards" | "allowUpload">;

export function AudioLibraryPage({ cards, collections, scope, onScopeChange, ...library }: LibraryProps & {
  cards: Card[];
  collections: Collection[];
  scope: string;
  onScopeChange: (scope: string) => void;
}) {
  const [published, setPublished] = useState<PublicGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [revision, setRevision] = useState(0);
  const personal = collections.filter(group => !group.archived && !group.deleted);
  const isPublic = scope.startsWith("public:");
  const selected = scope.slice(scope.indexOf(":") + 1);
  const personalId = selected === "unassigned" || personal.some(group => group.id === selected) ? selected : "all";
  const personalCards = useMemo(() => cardsInCollection(cards, collections, personalId), [cards, collections, personalId]);
  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError(false);
    const merged = mergeAbortSignals([controller.signal], 12000);
    void publishedCollections(merged.signal)
      .then(groups => { if (!controller.signal.aborted) setPublished(groups); })
      .catch(() => { if (!controller.signal.aborted) setError(true); })
      .finally(() => { merged.cleanup(); if (!controller.signal.aborted) setLoading(false); });
    return () => { controller.abort(); merged.cleanup(); };
  }, [revision]);

  const selectedGroup = isPublic ? published.find(group => group.id === selected) : undefined;
  return <>
    <div className="scope-bar">
      {/* 与学习/练习页共用选择组件：个人部分按教材→册→单元分组，公共部分为弹框底部附加分组；
          scope 编码（personal:* / public:*）不变，仅选择入口统一。 */}
      <UnitScopePicker
        collections={collections}
        cards={cards}
        selected={isPublic ? "__public__" : personalId}
        currentLabel={isPublic ? (selectedGroup?.name || (loading ? "正在加载已选公共卡片库…" : "已选公共卡片库")) : undefined}
        onSelect={(id) => { player.stop(); onScopeChange("personal:" + id); }}
        title="选择语音范围"
        prefixLabel="当前范围"
        publicOptions={published.map(group => ({ id: group.id, name: group.name, cardCount: group.cardCount }))}
        publicSelectedId={isPublic ? selected : undefined}
        onSelectPublic={(id) => { player.stop(); onScopeChange("public:" + id); }}
      />
      {isPublic ? selectedGroup && <span>{selectedGroup.cardCount} 张卡片</span> : <span>{personalCards.length} 张卡片</span>}
      {loading && <span role="status">正在加载公共卡片库…</span>}
      {error && <span role="status">公共卡片库列表暂不可用。 <button type="button" onClick={() => setRevision(value => value + 1)}>重试</button></span>}
    </div>
    {isPublic
      ? <PublicAudioLibrary key={scope} id={selected} {...library} />
      : <AudioLibrary key={personalId + ":" + library.speed} cards={personalCards} {...library} />}
  </>;
}

function PublicAudioLibrary({ id, ...library }: LibraryProps & { id: string }) {
  const [cards, setCards] = useState<Card[]>();
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 12000);
    void publishedCollection(id, merged.signal)
      .then(result => { if (!controller.signal.aborted) setCards(result.cards); })
      .catch(err => { if (!controller.signal.aborted) setError(err instanceof Error ? err.message : String(err)); })
      .finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [id, revision]);
  if (error) return <div className="panel" role="alert">
    <p>无法读取公共卡片库：{error}</p>
    <button type="button" onClick={() => { setError(""); setRevision(value => value + 1); }}>重试读取卡片</button>
  </div>;
  if (!cards) return <div className="panel" role="status">正在加载公共卡片库的卡片…</div>;
  return <AudioLibrary key={library.speed} cards={cards} allowUpload={false} {...library} />;
}
