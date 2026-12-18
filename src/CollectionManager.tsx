import { useMemo, useState, type ReactNode } from "react";
import type { Card, Collection } from "./types";
import { saveCard, saveCollection, saveCollections } from "./repository";
import { TemplateImport } from "./TemplateImport";
import { LibraryCarousel } from "./LibraryCarousel";
import { ModalDialog } from "./ModalDialog";
import { ItemActionMenu } from "./ItemActionMenu";
import { Check, Tags } from "lucide-react";
import { exportCollection } from "./collectionFiles";
import {
  ALL_COLLECTION_LABELS_FILTER,
  collectReusableCollectionLabels,
  filterActiveCollectionsByLabel,
  matchesCollectionLabelFilter,
  mergeCollectionLabels,
  normalizeCollectionLabels,
  parseLabelDraftInput,
  validateCollectionLabels,
  type CollectionLabelFilter,
} from "./collectionLabels";
import { CollectionLabelFilterBar } from "./CollectionLabelFilterBar";
import { CollectionLabelInput } from "./CollectionLabelInput";

export function CollectionManager({
  collections,
  cards,
  onSaved,
  onError,
  onSelect,
  save = saveCollection,
  saveLabelBatch = saveCollections,
  saveMember = saveCard,
  isPublic = false,
  selected = "all",
  headingRight,
  labelFilter = ALL_COLLECTION_LABELS_FILTER,
  onLabelFilterChange,
}: {
  collections: Collection[];
  save?: (collection: Collection) => Promise<void>;
  saveLabelBatch?: (collections: Collection[], additions: string[]) => Promise<void>;
  saveMember?: (card: Card) => Promise<void>;
  isPublic?: boolean;
  selected?: string;
  headingRight?: ReactNode;
  labelFilter?: CollectionLabelFilter;
  onLabelFilterChange?: (next: CollectionLabelFilter) => void;
  cards: Card[];
  onSaved: () => Promise<void>;
  onError: (s: string) => void;
  onSelect: (id: string) => void;
}) {
  const [editing, setEditing] = useState<Collection | null>(null),
    [open, setOpen] = useState(false),
    [busy, setBusy] = useState(false);
  const [statusMessage, setStatusMessage] = useState("");
  const [draftLabels, setDraftLabels] = useState<string[]>([]);
  const [labelDraft, setLabelDraft] = useState("");
  const [labelError, setLabelError] = useState("");
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchLabels, setBatchLabels] = useState<string[]>([]);
  const [batchDraft, setBatchDraft] = useState("");
  const [batchError, setBatchError] = useState("");
  const [batchTargets, setBatchTargets] = useState<string[]>([]);

  const download = async (collection: Collection, format: "xlsx" | "csv") => {
    setBusy(true);
    setStatusMessage(`正在导出“${collection.name}”…`);
    try {
      await exportCollection(collection, isPublic, format);
      setStatusMessage(`已导出“${collection.name}”，可以分享给其他用户，通过模板导入使用。`);
    } catch (error) { setStatusMessage(""); onError(String(error)); }
    finally { setBusy(false); }
  };

  const active = useMemo(
    () => collections.filter(c => !c.archived && !c.deleted),
    [collections],
  );
  const reusableLabels = useMemo(
    () => collectReusableCollectionLabels(collections),
    [collections],
  );
  const { items: visibleCollections, matchedCount, pinnedSelected } = useMemo(
    () => filterActiveCollectionsByLabel(active, labelFilter, selected),
    [active, labelFilter, selected],
  );

  const openEditor = (target: Collection | null) => {
    setEditing(target);
    setDraftLabels(target ? normalizeCollectionLabels(target.labels) : []);
    setLabelDraft("");
    setLabelError("");
    setOpen(true);
  };

  const openBatchModal = () => {
    setBatchLabels([]);
    setBatchDraft("");
    setBatchError("");
    const initialTargets = active.some(c => c.id === selected) ? [selected] : [];
    setBatchTargets(initialTargets);
    setBatchOpen(true);
  };

  const toggleBatchTarget = (id: string) => {
    setBatchTargets(current =>
      current.includes(id) ? current.filter(item => item !== id) : [...current, id],
    );
    if (batchError) setBatchError("");
  };

  const applyBatchLabels = async () => {
    if (busy) return;
    const pendingInput = parseLabelDraftInput(batchDraft);
    const validatedInput = validateCollectionLabels([...batchLabels, ...pendingInput]);
    if (validatedInput.error) {
      setBatchError(validatedInput.error);
      return;
    }
    if (validatedInput.labels.length === 0) {
      setBatchError("请至少输入或选择一个要添加的标签");
      return;
    }
    const targetSet = new Set(batchTargets);
    const targets = active.filter(c => targetSet.has(c.id));
    if (targets.length === 0) {
      setBatchError("请至少选择一个活跃卡片库");
      return;
    }
    const updates: Collection[] = [];
    for (const collection of targets) {
      const merged = mergeCollectionLabels(collection.labels, validatedInput.labels);
      if (merged.error) {
        setBatchError(`“${collection.name}”追加后会超过标签上限（${merged.error}）`);
        return;
      }
      if (merged.labels.length > normalizeCollectionLabels(collection.labels).length) {
        updates.push({ ...collection, labels: merged.labels });
      }
    }
    setBusy(true);
    setBatchError("");
    try {
      if (updates.length) {
        await saveLabelBatch(updates, validatedInput.labels);
        await onSaved();
      }
      setBatchOpen(false);
      setStatusMessage(updates.length
        ? `已为 ${updates.length} 个卡片库添加标签：${validatedInput.labels.join("、")}`
        : "选中的卡片库已经包含这些标签。");
    } catch (error) {
      setBatchError(String(error));
    } finally {
      setBusy(false);
    }
  };

  const retire = async (collection: Collection, remove: boolean) => {
    setBusy(true);
    try {
      for (const card of cards.filter(card => card.collectionId === collection.id))
        await saveMember({ ...card, collectionId: "" });
      await save({ ...collection, ...(remove ? { deleted: true } : { archived: true }) });
      await onSaved();
      onSelect("unassigned");
    } catch (error) { onError(String(error)); }
    finally { setBusy(false); }
  };

  return (
    <section className="panel collection-manager">
      <div className="section-head collection-heading">
        {!isPublic && <h3>我的卡片库</h3>}
        <div className="collection-heading-actions">
        <button
          type="button"
          onClick={() => openEditor(null)}
        >
          ＋ 新建卡片库
        </button>
        {active.length > 0 && (
          <button
            type="button"
            disabled={busy}
            onClick={openBatchModal}
          >
            <Tags size={14} aria-hidden="true" /> 批量打标签
          </button>
        )}
        <TemplateImport isPublic={isPublic} collections={collections} onImported={async (ids) => {
          await onSaved();
          if (ids.length === 1) onSelect(ids[0]);
        }} />
        </div>
        {headingRight && <div className="collection-heading-right">{headingRight}</div>}
      </div>
      <p className="muted">
        按年级、课本或图书整理卡片，选择卡片库后再开始学习与练习。
      </p>
      {statusMessage && <p className="collection-export-status" role="status">{statusMessage}</p>}
      <div className="collection-filters" role="group" aria-label="卡片库范围">
        <button type="button" aria-pressed={selected === "all"} onClick={() => onSelect("all")}>全部卡片库</button>
        <button type="button" aria-pressed={selected === "unassigned"} onClick={() => onSelect("unassigned")}>未分组</button>
      </div>
      {onLabelFilterChange && (
        <CollectionLabelFilterBar
          collections={collections}
          filter={labelFilter}
          onChange={onLabelFilterChange}
        />
      )}
      {pinnedSelected && onLabelFilterChange && (
        <p className="collection-label-notice" role="status">
          <span>当前选中的卡片库不在所选标签中，仍保留显示。</span>
          <button type="button" onClick={() => onLabelFilterChange(ALL_COLLECTION_LABELS_FILTER)}>
            查看全部标签
          </button>
        </p>
      )}
      <LibraryCarousel items={visibleCollections} itemKey={c => c.id} activeKey={selected} label="卡片库" desktopVisible={6} tabletVisible={3} mobileVisible={2} renderItem={c => (
        <article className={`collection-tile${selected === c.id ? " is-selected" : ""}`}>
          <button type="button" className="collection-pick" aria-label={`选择卡片库：${c.name}`} aria-pressed={selected === c.id} onClick={() => onSelect(c.id)}>
            <strong title={c.name}>{c.name}</strong>
            <span className="collection-meta-row">
              <span className="collection-count">
                {typeof c.cardCount === "number" ? c.cardCount : cards.filter(card => card.collectionId === c.id).length} 张卡片
              </span>
              {isPublic && <span className="badge">{c.published ? "已发布" : "草稿"}</span>}
              {!isPublic && c.sourceId && <span className="collection-source">公共库的个人副本</span>}
            </span>
            {selected === c.id && <span className="collection-selected" aria-hidden="true"><Check size={13} /></span>}
          </button>
          <ItemActionMenu label={`管理卡片库：${c.name}`} title="管理卡片库">
            {(close) => (
              <>
                <button type="button" onClick={() => { close(); openEditor(c); }}>编辑卡片库</button>
                <button type="button" disabled={busy} onClick={() => { close(); void download(c, "xlsx"); }}>导出卡片库（Excel）</button>
                <button type="button" disabled={busy} onClick={() => { close(); void download(c, "csv"); }}>导出卡片库（CSV）</button>
                <button type="button" disabled={busy} onClick={() => { close(); void retire(c, false); }}>归档</button>
                <button type="button" disabled={busy} title="删除卡片库，卡片会保留在未分组" onClick={() => { close(); void retire(c, true); }}>删除卡片库</button>
              </>
            )}
          </ItemActionMenu>
        </article>
      )} />
      {active.length > 0 && matchedCount === 0 && !pinnedSelected && onLabelFilterChange && (
        <p className="collection-label-notice" role="status">
          <span>当前标签下暂无卡片库。</span>
          <button type="button" onClick={() => onLabelFilterChange(ALL_COLLECTION_LABELS_FILTER)}>
            查看全部标签
          </button>
        </p>
      )}
      {!active.length && (
        <p className="muted">
          创建第一个卡片库，例如“三年级上册”或“绘本阅读”。现有卡片保留在“未分组”。
        </p>
      )}
      <ModalDialog
        open={open}
        title={editing ? "编辑卡片库" : "新建卡片库"}
        busy={busy}
        onClose={() => setOpen(false)}
      >
        <form
          className="card-form"
          key={editing?.id || "new"}
          onSubmit={async (e) => {
            e.preventDefault();
            if (busy) return;
            const data = new FormData(e.currentTarget);
            const pending = parseLabelDraftInput(labelDraft);
            const validated = validateCollectionLabels([...draftLabels, ...pending]);
            if (validated.error) {
              setLabelError(validated.error);
              return;
            }
            setBusy(true);
            try {
              const id = editing?.id || crypto.randomUUID();
              await save({
                ...editing,
                published: isPublic ? data.get("published") === "on" : false,
                id,
                name: String(data.get("name")).trim(),
                description: String(data.get("description")).trim(),
                archived: false,
                labels: validated.labels,
              });
              await onSaved();
              setOpen(false);
              onSelect(id);
            } catch (err) {
              onError(String(err));
            } finally {
              setBusy(false);
            }
          }}
        >
          <label>
            卡片库名称
            <input
              name="name"
              required
              maxLength={80}
              defaultValue={editing?.name}
              placeholder="例如：三年级上册 · Unit 1"
            />
          </label>
          <label>
            简介
            <input
              name="description"
              maxLength={500}
              defaultValue={editing?.description}
              placeholder="课本、图书或学习目标"
            />
          </label>
          <CollectionLabelInput
            labels={draftLabels}
            onChange={setDraftLabels}
            suggestions={reusableLabels}
            draft={labelDraft}
            onDraftChange={setLabelDraft}
            error={labelError}
            onErrorChange={setLabelError}
            disabled={busy}
          />
          {isPublic && (
            <label>
              <input
                type="checkbox"
                name="published"
                defaultChecked={editing ? editing.published === true : true}
              />
              发布，允许用户查看并复制
            </label>
          )}
          <div className="actions">
            <button className="primary" disabled={busy}>
              保存卡片库
            </button>
            <button type="button" onClick={() => setOpen(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
      <ModalDialog
        open={batchOpen}
        title="批量添加标签"
        busy={busy}
        onClose={() => setBatchOpen(false)}
      >
        <form
          className="card-form"
          onSubmit={async (e) => {
            e.preventDefault();
            await applyBatchLabels();
          }}
        >
          <p className="muted">
            为选中的卡片库追加标签，保留原有标签。
          </p>
          <CollectionLabelInput
            labelText="要追加的标签"
            labels={batchLabels}
            onChange={setBatchLabels}
            suggestions={reusableLabels}
            draft={batchDraft}
            onDraftChange={setBatchDraft}
            error={batchError}
            onErrorChange={setBatchError}
            disabled={busy}
          />
          <div className="collection-batch-targets">
            <div className="collection-batch-targets-head">
              <span>选择卡片库（已选 {batchTargets.length}/{active.length}）</span>
              <div className="collection-batch-shortcuts">
                {labelFilter.kind !== "all" && matchedCount > 0 && (
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => setBatchTargets(active.filter(c => matchesCollectionLabelFilter(c, labelFilter)).map(c => c.id))}
                  >
                    全选当前筛选
                  </button>
                )}
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => setBatchTargets(active.map(c => c.id))}
                >
                  全选全部
                </button>
                <button
                  type="button"
                  disabled={busy}
                  onClick={() => setBatchTargets([])}
                >
                  清空
                </button>
              </div>
            </div>
            <div className="collection-batch-list" role="group" aria-label="选择要添加标签的卡片库">
              {active.map(c => {
                const existing = normalizeCollectionLabels(c.labels);
                return (
                  <label key={c.id} className="collection-batch-item">
                    <input
                      type="checkbox"
                      checked={batchTargets.includes(c.id)}
                      disabled={busy}
                      onChange={() => toggleBatchTarget(c.id)}
                    />
                    <span className="collection-batch-item-info">
                      <strong>{c.name}</strong>
                      <small>{existing.length > 0 ? existing.join(" · ") : "无标签"}</small>
                    </span>
                  </label>
                );
              })}
            </div>
          </div>
          <div className="actions">
            <button className="primary" disabled={busy}>
              应用标签
            </button>
            <button type="button" disabled={busy} onClick={() => setBatchOpen(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
      {collections.some((c) => c.deleted) && (
        <details>
          <summary>已删除卡片库</summary>
          {collections
            .filter((c) => c.deleted)
            .map((c) => (
              <p key={c.id}>
                {c.name}
                <button
                  disabled={busy}
                  onClick={async () => {
                    setBusy(true);
                    try {
                      await save({ ...c, deleted: false, restore: true });
                      await onSaved();
                    } catch (e) {
                      onError(String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  恢复卡片库
                </button>
              </p>
            ))}
        </details>
      )}
      {collections.some((c) => c.archived && !c.deleted) && (
        <details>
          <summary>已归档卡片库</summary>
          {collections
            .filter((c) => c.archived && !c.deleted)
            .map((c) => (
              <p key={c.id}>
                {c.name}{" "}
                <button
                  disabled={busy}
                  onClick={async () => {
                    setBusy(true);
                    try {
                      await save({ ...c, archived: false });
                      await onSaved();
                    } catch (e) {
                      onError(String(e));
                    } finally {
                      setBusy(false);
                    }
                  }}
                >
                  恢复卡片库
                </button>
              </p>
            ))}
        </details>
      )}
    </section>
  );
}
