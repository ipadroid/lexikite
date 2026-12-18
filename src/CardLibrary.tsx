import { useMemo, useState, type ReactNode } from "react";
import type { Card, Collection, Speed } from "./types";
import { saveCard } from "./repository";
import { prepareAudio } from "./media";
import { AudioControl } from "./AudioControl";
import { CardCornerDecor } from "./ThemeDecor";
import { LibraryCarousel } from "./LibraryCarousel";
import { ItemActionMenu } from "./ItemActionMenu";
import { player } from "./player";
import { CardWordFields } from "./CardWordFields";
import { ModalDialog } from "./ModalDialog";
import { sortCardsByEnglish } from "./collections";
import { CardFavoriteButton } from "./CardFavoriteButton";
import { filterFavoritedCards } from "./features/favorites/cardFavoritesModel";
export function CardLibrary({
  collections,
  selected,
  cards,
  speed,
  onSaved,
  onError,
  save = saveCard,
  deletedCards = [],
  readOnly = false,
  admin = false,
  prepareOnSave = true,
  headingAction,
  pagination,
  favoriteIds,
  onToggleFavorite,
}: {
  collections: Collection[];
  selected: string;
  cards: Card[];
  save?: (card: Card) => Promise<void>;
  deletedCards?: Card[];
  speed: Speed;
  onSaved: () => Promise<void>;
  onError: (s: string) => void;
  readOnly?: boolean;
  admin?: boolean;
  prepareOnSave?: boolean;
  headingAction?: ReactNode;
  pagination?: {
    page: number;
    pageSize: number;
    total: number;
    totalPages: number;
    loading?: boolean;
    hasCustomSort?: boolean;
    onPageChange: (page: number) => void;
  };
  /** 当前档案收藏集合与切换回调（App 传入）；未传时不渲染星形与收藏筛选（如公共库只读预览）。 */
  favoriteIds?: ReadonlySet<string>;
  onToggleFavorite?: (cardId: string) => void;
}) {
  const [editing, setEditing] = useState<Card | null>(null);
  const [open, setOpen] = useState(false),
    [type, setType] = useState<"word" | "sentence">("word"),
    [busy, setBusy] = useState(false);
  const [focusCardID, setFocusCardID] = useState<string>();
  const sortedCards = useMemo(() => (pagination ? cards : sortCardsByEnglish(cards)), [cards, pagination]);
  // 「只看收藏」筛选（仅本页状态，不持久化）：与选卡片库/排序等既有筛选叠加。
  const [onlyFavorites, setOnlyFavorites] = useState(false);
  const displayCards = useMemo(
    () => (onlyFavorites && favoriteIds ? filterFavoritedCards(sortedCards, favoriteIds) : sortedCards),
    [onlyFavorites, favoriteIds, sortedCards],
  );
  const totalCount = pagination ? pagination.total : cards.length;
  const hasCustomSort = useMemo(
    () => (pagination?.hasCustomSort ?? cards.some((c) => (c.sortOrder ?? 0) > 0)),
    [cards, pagination?.hasCustomSort],
  );
  const groupName = selected === "all" ? "全部卡片" : selected === "unassigned" ? "未分组的卡片" : collections.find(c => c.id === selected)?.name || "卡片库卡片";
  const activeGroups = new Set(collections.filter(c => !c.deleted && !c.archived).map(c => c.id));
  const visibleDeleted = deletedCards.filter(c => selected === "all" || (selected === "unassigned" ? !c.collectionId || !activeGroups.has(c.collectionId) : c.collectionId === selected));
  const renderCard = (c: Card) => (
    <article className="library-flashcard" key={c.id} aria-label={`${c.word} 卡片`}>
      <CardCornerDecor />
      <div className="library-card-top"><span className="word-tag">{c.type === "word" ? "单词" : "句子"}</span>
        {(onToggleFavorite || !readOnly) && (
          <span className="library-card-top-actions">
            {onToggleFavorite && (
              <CardFavoriteButton cardId={c.id} word={c.word} favorited={!!favoriteIds?.has(c.id)} onToggle={onToggleFavorite} />
            )}
        {!readOnly && (
          <ItemActionMenu label={`管理卡片：${c.word}`} title="管理卡片">
            {(close) => (
              <>
                <button type="button" onClick={() => { close(); setEditing(c); setType(c.type); setOpen(true); }}>编辑卡片</button>
                <button type="button" disabled={busy} onClick={async () => {
                  close();
                  setBusy(true);
                  try { await save({ ...c, deleted: true }); await onSaved(); }
                  catch (err) { onError(String(err)); }
                  finally { setBusy(false); }
                }}>删除卡片</button>
              </>
            )}
          </ItemActionMenu>
        )}
          </span>
        )}
      </div>
      <div className="library-card-body">
        <span className="library-card-emoji" aria-hidden="true">{c.emoji}</span>
        <div className="library-card-title">
          <h4>{c.word}</h4>
          {c.type === "word" && c.ipa && <p className="library-card-ipa">{c.ipa}</p>}
        </div>
        {c.type !== "word" && c.ipa && <p className="library-card-ipa">{c.ipa}</p>}
        <p className="library-card-meaning">{c.meaning}</p>
      </div>
      <AudioControl text={c.word} speed={speed} compact admin={admin} />
      {!readOnly && <label className="library-move-label"><span>所属卡片库</span>
      <select
        aria-label={"移动卡片：" + c.word}
        value={
          collections.some(
            (g) => g.id === c.collectionId && !g.archived && !g.deleted,
          )
            ? c.collectionId
            : ""
        }
        onChange={async (e) => {
          try {
            await save({ ...c, collectionId: e.target.value });
            await onSaved();
          } catch (err) {
            onError(String(err));
          }
        }}
      >
        <option value="">未分组</option>
        {collections
          .filter((g) => !g.archived && !g.deleted)
          .map((g) => (
            <option key={g.id} value={g.id}>
              {g.name}
            </option>
          ))}
      </select>
      </label>}
    </article>
  );
  return (
    <>
      <div className="library-content-heading">
      <div><h3>{groupName}</h3><p className="muted">{onlyFavorites && favoriteIds ? `共 ${displayCards.length} 张收藏卡片` : <>共 {totalCount} 张卡片{totalCount > 1 && (hasCustomSort ? " · 按排序" : " · 按英文 A–Z")}</>}</p></div>
      {onToggleFavorite && (
        <button
          type="button"
          className="library-favorites-filter"
          aria-pressed={onlyFavorites}
          aria-label="只看收藏"
          title="只显示收藏的卡片"
          onClick={() => setOnlyFavorites((value) => !value)}
        >
          只看收藏
        </button>
      )}
      {headingAction}
      {!readOnly && <button
        className="primary"
        onClick={() => {
          setEditing(null);
          setOpen(!open);
        }}
      >
        ＋ 添加单词或句子
      </button>}
      </div>
      <ModalDialog
        open={open && !readOnly}
        title={editing ? "编辑卡片" : "添加单词或句子"}
        busy={busy}
        onClose={() => setOpen(false)}
      >
        <form
          className="card-form"
          key={editing?.id || "new:" + selected}
          onSubmit={async (e) => {
            e.preventDefault();
            if (busy) return;
            setBusy(true);
            const form = e.currentTarget;
            const data = new FormData(form);
            const rawSortOrder = Number(data.get("sortOrder"));
            const card: Card = {
              ...editing,
              collectionId: String(data.get("collectionId") || ""),
              id: editing?.id || crypto.randomUUID(),
              type,
              word: String(data.get("word")).trim(),
              meaning: String(data.get("meaning")).trim(),
              ipa: String(data.get("ipa") || "").trim(),
              example: String(data.get("example") || "").trim(),
              translation: String(data.get("translation") || "").trim(),
              emoji: editing?.emoji || (type === "word" ? "✨" : "💬"),
              sortOrder: Number.isFinite(rawSortOrder) && rawSortOrder > 0 ? Math.floor(rawSortOrder) : 0,
              answers: String(data.get("answers") || "")
                .split("\n")
                .map((s) => s.trim())
                .filter(Boolean),
            };
            try {
              await save(card);
              await onSaved();
              setFocusCardID(card.id);
              setOpen(false);
              if (prepareOnSave) {
                void prepareAudio(card.word, speed, true).catch(() => {});
                if (card.example) void prepareAudio(card.example, speed, true).catch(() => {});
              }
            } catch (err) {
              onError(String(err));
            } finally {
              setBusy(false);
            }
          }}
        >
          <div className="card-form-top-row">
            <label className="card-form-collection">
              <span>所属卡片库</span>
              <select
                name="collectionId"
                defaultValue={
                  editing?.collectionId ??
                  (selected === "all" || selected === "unassigned"
                    ? ""
                    : selected)
                }
              >
                <option value="">未分组</option>
                {collections
                  .filter((c) => !c.archived && !c.deleted)
                  .map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
              </select>
            </label>
            <div className="card-type-radios" role="radiogroup" aria-label="卡片类型">
              <label className="card-type-radio">
                <input
                  type="radio"
                  name="cardTypeRadio"
                  value="word"
                  checked={type === "word"}
                  onChange={() => setType("word")}
                />
                <span>单词</span>
              </label>
              <label className="card-type-radio">
                <input
                  type="radio"
                  name="cardTypeRadio"
                  value="sentence"
                  checked={type === "sentence"}
                  onChange={() => setType("sentence")}
                />
                <span>句子</span>
              </label>
            </div>
          </div>
          <CardWordFields card={editing} type={type} admin={admin} />
          {type === "word" && (
            <>
              <label>
                英文例句（选填）
                <input
                  name="example"
                  maxLength={300}
                  defaultValue={editing?.example}
                />
              </label>
              <label>
                例句中文（选填）
                <input
                  name="translation"
                  maxLength={300}
                  defaultValue={editing?.translation}
                />
              </label>
            </>
          )}
          <label>
            排序（选填，数字越小越靠前）
            <input
              type="number"
              name="sortOrder"
              min={0}
              placeholder="留空则按英文 A–Z 排序"
              defaultValue={editing?.sortOrder && editing.sortOrder > 0 ? editing.sortOrder : ""}
            />
          </label>
          <label>
            其他可接受的英文答案（每行一个，选填）
            <textarea
              name="answers"
              defaultValue={editing?.answers?.join("\n")}
            />
          </label>
          <div className="actions">
            <button className="primary" disabled={busy}>
              保存卡片
            </button>
            <button type="button" disabled={busy} onClick={() => setOpen(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
      <div className="panel cards-content-panel" aria-busy={pagination?.loading || undefined}>
        {pagination?.loading && displayCards.length === 0 && (
          <p className="muted" role="status">正在加载第 {pagination.page} 页卡片…</p>
        )}
        {!pagination?.loading && displayCards.length === 0 && (onlyFavorites && favoriteIds ? (
          <div className="library-empty"><span aria-hidden="true">⭐</span><h3>还没有收藏的卡片</h3><p>点击卡片右上角的星形即可收藏，收藏会长期保留；关闭「只看收藏」可查看全部卡片。</p></div>
        ) : (
          <div className="library-empty"><span aria-hidden="true">🌱</span><h3>这个范围还没有卡片</h3><p>{readOnly ? "这个公共卡片库暂时没有卡片，可以选择其他卡片库。" : "可以添加单词或句子，也可以通过模板批量导入。"}</p></div>
        ))}
        {pagination ? (
          displayCards.length > 0 && (
            <>
              <div className={`cards-paged-grid${pagination.loading ? " is-loading" : ""}`}>
                {displayCards.map(renderCard)}
              </div>
              <div className="cards-pagination" role="navigation" aria-label="卡片分页">
                <button
                  type="button"
                  disabled={pagination.loading || pagination.page <= 1}
                  onClick={() => {
                    player.stop();
                    pagination.onPageChange(pagination.page - 1);
                  }}
                >
                  上一页
                </button>
                <span className="cards-pagination-info" role="status">
                  {(pagination.page - 1) * pagination.pageSize + 1}–{Math.min(pagination.total, pagination.page * pagination.pageSize)} / {pagination.total} 张卡片（第 {pagination.page} / {Math.max(1, pagination.totalPages)} 页）
                </span>
                <button
                  type="button"
                  disabled={pagination.loading || pagination.page >= pagination.totalPages}
                  onClick={() => {
                    player.stop();
                    pagination.onPageChange(pagination.page + 1);
                  }}
                >
                  下一页
                </button>
              </div>
            </>
          )
        ) : (
          <LibraryCarousel key={selected} items={displayCards} itemKey={c => c.id} activeKey={focusCardID} label="卡片" onNavigate={player.stop} renderItem={renderCard} />
        )}
      </div>
      {!readOnly && visibleDeleted.length > 0 && (
        <details className="panel">
          <summary>已删除卡片（{visibleDeleted.length}）</summary>
          {visibleDeleted.map((c) => (
            <div className="record" key={c.id}>
              {c.word}{" "}
              <button
                onClick={async () => {
                  try {
                    await save({
                      ...c,
                      deleted: false,
                      restore: true,
                      collectionId: collections.some(
                        (g) => g.id === c.collectionId && !g.deleted,
                      )
                        ? c.collectionId
                        : "",
                    });
                    await onSaved();
                  } catch (err) {
                    onError(String(err));
                  }
                }}
              >
                恢复卡片
              </button>
            </div>
          ))}
        </details>
      )}
    </>
  );
}
