import { useEffect, useRef, useState } from "react";
import { Check } from "lucide-react";
import { mergeAbortSignals } from "./abortSignal";
import { api, post } from "./db";
import { CardLibrary } from "./CardLibrary";
import { CollectionManager } from "./CollectionManager";
import { ALL_COLLECTION_LABELS_FILTER, type CollectionLabelFilter } from "./collectionLabels";
import { LibraryCarousel } from "./LibraryCarousel";
import { MediaBatch } from "./MediaBatch";
import { player } from "./player";
import { publishedCollection, publishedCollections, type PublicGroup } from "./publicCollections";
import { PublicTextbooks } from "./PublicTextbooks";
import type { Card, Collection, Speed } from "./types";

const ADMIN_CARDS_PAGE_SIZE = 10;

type AdminCardsPage = {
  items: Card[];
  deleted: Card[];
  total: number;
  page: number;
  pageSize: number;
  totalPages: number;
  hasCustomSort: boolean;
};

async function loadLibrary(admin: boolean) {
  if (admin) {
    const groups = await api<Collection[]>("/admin/public/collections?withCount=1");
    return { groups };
  }
  return { groups: await publishedCollections() };
}

type PublicLibraryProps = {
  admin: boolean;
  speed: Speed;
  onCopied: (id: string) => Promise<void>;
  onError: (s: string) => void;
  onSectionAdded?: () => Promise<void>;
  onOpenFamilyCatalog?: () => void;
};

export function PublicLibrary(props: PublicLibraryProps) {
  const [view, setView] = useState<"textbooks" | "collections">("textbooks");
  if (props.admin) return <PublicCollections key="admin" {...props} />;
  const selectView = (next: typeof view) => {
    player.stop();
    setView(next);
  };
  return <>
    <div className="public-library-switch" role="group" aria-label="公共资料库分类">
      <button type="button" aria-pressed={view === "textbooks"} onClick={() => selectView("textbooks")}>公共教材</button>
      <button type="button" aria-pressed={view === "collections"} onClick={() => selectView("collections")}>公共卡片库</button>
    </div>
    {view === "textbooks" ? <PublicTextbooks speed={props.speed} onAdded={props.onSectionAdded}
      onOpenFamilyCatalog={props.onOpenFamilyCatalog} onError={props.onError} />
      : <PublicCollections key="family" {...props} />}
  </>;
}

function PublicCollections({ admin, speed, onCopied, onError }: PublicLibraryProps) {
  const [groups, setGroups] = useState<(Collection | PublicGroup)[]>([]);
  const [selected, setSelected] = useState("all");
  const [labelFilter, setLabelFilter] = useState<CollectionLabelFilter>(ALL_COLLECTION_LABELS_FILTER);
  const [adminPage, setAdminPage] = useState(1);
  const [adminPageData, setAdminPageData] = useState<AdminCardsPage>();
  const [adminCardsLoading, setAdminCardsLoading] = useState(false);
  const [adminPageRevision, setAdminPageRevision] = useState(0);
  const [preview, setPreview] = useState<{ collection: Collection; cards: Card[] }>();
  const [loading, setLoading] = useState(true);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [busy, setBusy] = useState(false);
  const [previewRevision, setPreviewRevision] = useState(0);
  const currentMode = useRef(admin);
  currentMode.current = admin;
  const copyRequest = useRef<{ source: string; id: string }>();
  const refresh = async () => {
    const data = await loadLibrary(admin);
    if (currentMode.current !== admin) return;
    setGroups(data.groups);
    if (admin) {
      setAdminPageRevision(value => value + 1);
    } else {
      setSelected(current => data.groups.some(g => g.id === current) ? current : data.groups[0]?.id || "");
      setPreviewRevision(value => value + 1);
    }
  };
  useEffect(() => {
    let current = true;
    setLoading(true);
    setPreview(undefined);
    setAdminPage(1);
    setAdminPageData(undefined);
    setGroups([]);
    void loadLibrary(admin).then(data => {
      if (!current) return;
      setGroups(data.groups);
      setSelected(admin ? "all" : data.groups[0]?.id || "");
    }).catch(error => { if (current) onError(String(error)); })
      .finally(() => { if (current) setLoading(false); });
    return () => { current = false; };
  }, [admin]);
  useEffect(() => {
    if (!admin) return;
    const controller = new AbortController();
    let current = true;
    setAdminCardsLoading(true);
    const params = new URLSearchParams({
      collectionId: selected || "all",
      page: String(adminPage),
      pageSize: String(ADMIN_CARDS_PAGE_SIZE),
    });
    const merged = mergeAbortSignals([controller.signal], 12000);
    void api<AdminCardsPage>(`/admin/public/cards?${params.toString()}`, {
      signal: merged.signal,
    }).then(result => {
      if (!current) return;
      setAdminPageData(result);
      if (result.page !== adminPage) setAdminPage(result.page);
    }).catch(error => {
      if (current && !controller.signal.aborted) onError(String(error));
    }).finally(() => {
      merged.cleanup();
      if (current) setAdminCardsLoading(false);
    });
    return () => { current = false; controller.abort(); merged.cleanup(); };
  }, [admin, selected, adminPage, adminPageRevision]);
  useEffect(() => {
    if (admin || !selected || selected === "all") return;
    const controller = new AbortController();
    let current = true;
    setPreview(undefined);
    setPreviewLoading(true);
    setPreviewError("");
    const merged = mergeAbortSignals([controller.signal], 12000);
    void publishedCollection(selected, merged.signal)
      .then(result => { if (current) setPreview(result); })
      .catch(error => { if (current) setPreviewError(String(error)); })
      .finally(() => { merged.cleanup(); if (current) setPreviewLoading(false); });
    return () => { current = false; controller.abort(); merged.cleanup(); };
  }, [admin, selected, previewRevision]);
  const select = (id: string) => {
    player.stop();
    setSelected(id);
    if (admin) setAdminPage(1);
  };
  const editableGroups = admin ? groups.filter((group): group is Collection => "archived" in group) : [];
  if (loading) return <div className="panel" role="status">正在加载公共卡片库…</div>;
  if (admin) return <>
    <CollectionManager isPublic selected={selected} collections={editableGroups} cards={adminPageData?.items ?? []}
      labelFilter={labelFilter} onLabelFilterChange={setLabelFilter}
      headingRight={
        editableGroups.some(group => group.id === selected && !group.deleted)
          ? <MediaBatch key={selected + ":" + speed} collection={selected} speed={speed} compact />
          : undefined
      }
      save={async c => { await post("/admin/public/collections", c); }}
      saveLabelBatch={async (items, labels) => {
        await post("/admin/public/collections/labels", { collectionIds: items.map(item => item.id), labels });
      }}
      saveMember={async c => { await post("/admin/public/cards", c); }}
      onSaved={refresh} onError={onError} onSelect={select} />
    <CardLibrary admin prepareOnSave={false} selected={selected} cards={adminPageData?.items ?? []} collections={editableGroups}
      deletedCards={adminPageData?.deleted ?? []} speed={speed}
      pagination={{
        page: adminPageData?.page ?? adminPage,
        pageSize: adminPageData?.pageSize ?? ADMIN_CARDS_PAGE_SIZE,
        total: adminPageData?.total ?? 0,
        totalPages: adminPageData?.totalPages ?? 0,
        loading: adminCardsLoading,
        hasCustomSort: adminPageData?.hasCustomSort,
        onPageChange: (nextPage) => setAdminPage(nextPage),
      }}
      save={async c => { await post("/admin/public/cards", c); }} onSaved={refresh} onError={onError} />
  </>;
  return <>
    <section className="panel collection-manager public-collections">
      <div className="section-head collection-heading"><h3>公共卡片库</h3></div>
      <p className="muted">选中卡片库，在下方预览卡片。复制到自己的卡片库后，可以独立编辑、增删和练习。</p>
      <LibraryCarousel items={groups} itemKey={g => g.id} activeKey={selected} label="卡片库" desktopVisible={6} tabletVisible={3} mobileVisible={2} renderItem={g => <article className={`collection-tile${selected === g.id ? " is-selected" : ""}`}>
        <button type="button" className="collection-pick" aria-label={`预览卡片库：${g.name}`} aria-pressed={selected === g.id} onClick={() => select(g.id)}>
          <strong title={g.name}>{g.name}</strong>
          <span className="collection-description">{g.description || "从这里开始新的学习"}</span>
          <span className="collection-count">{"cardCount" in g ? g.cardCount : 0} 张卡片</span>
          {selected === g.id && <span className="collection-selected" aria-hidden="true"><Check size={15} /></span>}
        </button>
      </article>} />
      {!groups.length && <p className="muted">暂时没有已发布的公共卡片库。</p>}
    </section>
    {previewLoading && <div className="panel" role="status">正在加载所选卡片库的卡片…</div>}
    {previewError && <div className="notice" role="alert">{previewError}<button onClick={() => void refresh().catch(error => onError(String(error)))}>刷新公共卡片库</button></div>}
    {!previewLoading && preview && preview.collection.id === selected && <CardLibrary readOnly selected={selected} cards={preview.cards} collections={[preview.collection]} speed={speed}
      onSaved={async () => {}} onError={onError}
      headingAction={<button type="button" className="primary" disabled={busy} onClick={async () => {
        if (busy) return;
        setBusy(true);
        if (copyRequest.current?.source !== selected) copyRequest.current = { source: selected, id: crypto.randomUUID() };
        try {
          const result = await post<{ collection: Collection }>("/public/collections/" + encodeURIComponent(selected) + "/copy", { requestId: copyRequest.current.id });
          await onCopied(result.collection.id);
        } catch (error) { onError(String(error)); }
        finally { setBusy(false); }
      }}>{busy ? "正在复制…" : "复制到我的卡片库"}</button>} />}
  </>;
}
