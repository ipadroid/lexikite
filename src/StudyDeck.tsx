import { useVisibleAudio } from "./media";
import { useCallback, useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { ArrowRight, ChevronLeft, ChevronRight, X } from "lucide-react";
import { AudioControl } from "./AudioControl";
import { CardCornerDecor } from "./ThemeDecor";
import { StudyLookup } from "./StudyLookup";
import { lookupKey, selectedEnglish } from "./lookup";
import { player } from "./player";
import { playRecording } from "./playRecording";
import { accountID, learnerID } from "./db";
import { readShowTranslation, writeShowTranslation } from "./features/study/translationPreference";
import { readAutoplay, writeAutoplay } from "./features/study/autoplayPreference";
import { CardFavoriteButton } from "./CardFavoriteButton";
import type { Card, Speed } from "./types";

export function StudyDeck({ card, cards, index, total, speed, root, onNext, onPrev, onPractice, scopePicker, favorited, onToggleFavorite, onlyFavorites, onOnlyFavoritesChange }: {
  card: Card;
  cards: Card[];
  index: number;
  total: number;
  speed: Speed;
  root: RefObject<HTMLElement>;
  onNext: () => void;
  /** 上一张（自由闪卡循环回绕）；未传时不显示左侧按钮且 ← 不切卡。 */
  onPrev?: () => void;
  onPractice: () => void;
  /** 顶栏范围选择节点（App 传入共用 UnitScopePicker）；未传时顶栏显示标题。 */
  scopePicker?: ReactNode;
  /** 当前卡收藏态与切换回调（App 按当前档案持有）；未传时不渲染星形。 */
  favorited?: boolean;
  onToggleFavorite?: (cardId: string) => void;
  /** 「只看收藏」筛选开关（状态由 App 持有并作用于 deck 数据，不持久化）；未传时不渲染开关。 */
  onlyFavorites?: boolean;
  onOnlyFavoritesChange?: (next: boolean) => void;
}) {
  const revealButton = useRef<HTMLButtonElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const returnFocus = useRef(false);
  const faceBody = useRef<HTMLDivElement>(null);
  const wordRow = useRef<HTMLDivElement>(null);
  const definitionBody = useRef<HTMLDivElement>(null);
  const column = useRef<HTMLElement>(null);
  const position = index % total;
  const [compact, setCompact] = useState(true);
  const [panel, setPanel] = useState<"definition" | "lookup" | null>(null);
  // Keep the last content mounted while its panel slides closed.
  const [detailMode, setDetailMode] = useState<"definition" | "lookup">("definition");
  const [lookupText, setLookupText] = useState("");
  const [showTranslation, setShowTranslation] = useState(() => readShowTranslation(accountID(), learnerID()));
  const [autoPlay, setAutoPlay] = useState(() => readAutoplay(accountID(), learnerID()));
  // 本轮「稍后再看」集合：仅组件内导航标记，不持久化、不写入作答记录、不影响复习调度。
  // 组件以 selected 为 key 挂载，切换单元即重置。
  const [laterIds, setLaterIds] = useState<string[]>([]);
  const panelRef = useRef(panel);
  panelRef.current = panel;
  const navRef = useRef({ onNext, onPrev });
  navRef.current = { onNext, onPrev };
  const lookupOrigin = useRef<"definition" | null>(null);
  const definitionScroll = useRef(0);
  const lastSelection = useRef("");
  const revealed = panel !== null;
  const sentence = card.type === "sentence";
  const translation = card.meaning.trim() || (
    sentence && (!card.example?.trim() || lookupKey(card.word) === lookupKey(card.example))
      ? card.translation?.trim()
      : ""
  );
  useVisibleAudio(speed, card.word, revealed && detailMode === "definition" ? card.example : undefined);
  // 自动播放：开关打开后进入每张卡（挂载/切卡/打开开关）即朗读当前卡；切速不触发重播。
  // 延迟到下一宏任务再播：App 层「index 变化停播放」effect 在本组件 effect 之后运行，
  // 同步立即播放会被其 stop 中止（sequence 失效）；延迟一拍让父层停播先行，清理时取消未触发的播放。
  useEffect(() => {
    if (!autoPlay) return;
    const timer = window.setTimeout(() => {
      void playRecording(card.word, speed, "reveal");
    }, 0);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [card.id, index, autoPlay]);
  const openDefinition = useCallback(() => {
    lastSelection.current = "";
    window.getSelection()?.removeAllRanges();
    setDetailMode("definition");
    setPanel("definition");
  }, []);
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => setCompact(entry.contentRect.width < 620));
    if (column.current) observer.observe(column.current);
    return () => observer.disconnect();
  }, []);
  // 左右箭头对齐单词行（英文+音标+播放行）中心：实测其相对 deck 顶部的偏移写入 CSS 变量，
  // 避免卡片高度变化（窄屏高卡/长句卡）时以 50% 为基准漂移；未测量时 CSS 回退 50% 补偿值。
  useEffect(() => {
    const measure = () => {
      const deck = root.current?.closest<HTMLElement>(".study-deck");
      const row = wordRow.current;
      if (!deck || !row) return;
      const deckRect = deck.getBoundingClientRect();
      const rowRect = row.getBoundingClientRect();
      deck.style.setProperty("--study-arrow-y", `${Math.round(rowRect.top + rowRect.height / 2 - deckRect.top)}px`);
    };
    measure();
    const observer = new ResizeObserver(measure);
    if (wordRow.current) observer.observe(wordRow.current);
    if (faceBody.current) observer.observe(faceBody.current);
    window.addEventListener("resize", measure);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [card.id, index, panel, showTranslation, compact]);
  useEffect(() => {
    setPanel(null);
    setDetailMode("definition");
    setLookupText("");
    lastSelection.current = "";
    lookupOrigin.current = null;
    definitionScroll.current = 0;
    returnFocus.current = false;
    const selection = window.getSelection();
    if (selection?.anchorNode && root.current?.contains(selection.anchorNode)) selection.removeAllRanges();
    if (faceBody.current) faceBody.current.scrollTop = 0;
    if (definitionBody.current) definitionBody.current.scrollTop = 0;
    // 切语速不重置面板：speed 不再作为本 effect 依赖（此前切速会收起已展开的释义/查词）。
  }, [card.id, index]);
  useEffect(() => {
    let timer: number;
    let selecting = false;
    const read = () => {
      window.clearTimeout(timer);
      if (selecting) return;
      timer = window.setTimeout(() => {
        const text = selectedEnglish(root.current, window.getSelection());
        if (!text || text === lastSelection.current) return;
        player.stop();
        lastSelection.current = text;
        if (panelRef.current !== "lookup") {
          lookupOrigin.current = panelRef.current;
          if (panelRef.current === "definition") definitionScroll.current = definitionBody.current?.scrollTop || 0;
        }
        setLookupText(text);
        setDetailMode("lookup");
        setPanel("lookup");
      }, 120);
    };
    const down = (event: PointerEvent) => {
      const target = event.target;
      selecting = target instanceof Element && !!target.closest("[data-lookup]") && !!root.current?.contains(target);
      window.clearTimeout(timer);
    };
    const up = () => { selecting = false; read(); };
    document.addEventListener("selectionchange", read);
    document.addEventListener("pointerdown", down);
    document.addEventListener("pointerup", up);
    document.addEventListener("pointercancel", up);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("selectionchange", read);
      document.removeEventListener("pointerdown", down);
      document.removeEventListener("pointerup", up);
      document.removeEventListener("pointercancel", up);
    };
  }, [card.id, index, speed, root]);
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.repeat || event.isComposing ||
          event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
      const target = event.target;
      if ((target instanceof Element && target.closest("input, textarea, select, [contenteditable], [role='textbox'], [role='dialog'], dialog")) ||
          document.querySelector("dialog[open], [role='dialog'][aria-modal='true']")) return;
      if (panelRef.current === "lookup" || window.getSelection()?.toString()) return;
      const key = event.key.toLowerCase();
      if (event.key === "ArrowRight") {
        event.preventDefault();
        returnFocus.current = false;
        navRef.current.onNext();
      } else if (event.key === "ArrowLeft" && navRef.current.onPrev) {
        event.preventDefault();
        returnFocus.current = false;
        navRef.current.onPrev();
      } else if (event.key === " " && !(target instanceof Element && target.closest("button, a"))) {
        // 空格展开/收起释义（焦点在按钮上时让位原生点击，避免双重切换；不停止当前发音）。
        event.preventDefault();
        if (panelRef.current === "definition") {
          returnFocus.current = true;
          setPanel(null);
        } else openDefinition();
      } else if (key === "r") {
        event.preventDefault();
        void playRecording(card.word, speed, "shortcut");
      } else if (key === "e" && card.example?.trim()) {
        event.preventDefault();
        if (panelRef.current !== "definition") openDefinition();
        void playRecording(card.example, speed, "shortcut");
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [card.word, card.example, speed, openDefinition]);
  const closePanel = () => {
    player.stop();
    const next = panel === "lookup" ? lookupOrigin.current : null;
    if (panel === "lookup") {
      lastSelection.current = "";
      window.getSelection()?.removeAllRanges();
    }
    returnFocus.current = true;
    if (next) setDetailMode(next);
    setPanel(next);
  };
  useEffect(() => {
    if (revealed) closeButton.current?.focus({ preventScroll: true });
    else if (returnFocus.current) {
      revealButton.current?.focus({ preventScroll: true });
      returnFocus.current = false;
    }
  }, [panel, lookupText]);
  useEffect(() => {
    if (definitionBody.current) definitionBody.current.scrollTop = detailMode === "lookup" ? 0 : definitionScroll.current;
  }, [detailMode, lookupText]);
  return (
    <section className="study-column" ref={column} aria-label="闪卡学习">
      <div className="study-topbar">
        {scopePicker ?? <h2>我的闪卡</h2>}
        <div className="study-topbar-right">
          <button type="button" className="speed-switch study-translation-switch study-autoplay-switch" role="switch"
            aria-label="自动播放" aria-checked={autoPlay} title="打开后进入每张卡片自动播放声音"
            onClick={() => {
              const next = !autoPlay;
              writeAutoplay(accountID(), learnerID(), next);
              setAutoPlay(next);
            }}>
            <span className="speed-switch-track" aria-hidden="true"><span className="speed-switch-thumb" /></span>
            <span>自动播放</span>
          </button>
          <button type="button" className="speed-switch study-translation-switch" role="switch"
            aria-label="显示中文翻译" aria-checked={showTranslation} title="显示中文翻译"
            onClick={() => {
              const next = !showTranslation;
              writeShowTranslation(accountID(), learnerID(), next);
              setShowTranslation(next);
            }}>
            <span className="speed-switch-track" aria-hidden="true"><span className="speed-switch-thumb" /></span>
            <span>显示中文</span>
          </button>
          {onOnlyFavoritesChange && (
            <button type="button" className="speed-switch study-translation-switch" role="switch"
              aria-label="只看收藏" aria-checked={!!onlyFavorites} title="只看收藏的卡片"
              onClick={() => onOnlyFavoritesChange(!onlyFavorites)}>
              <span className="speed-switch-track" aria-hidden="true"><span className="speed-switch-thumb" /></span>
              <span>只看收藏</span>
            </button>
          )}
          <span className="study-topbar-counter" role="status" aria-label={`第 ${position + 1} 张，共 ${total} 张`}>
            {position + 1} / {total}
          </span>
        </div>
      </div>
      <div className="study-deck">
        {onPrev && (
          <div className="study-next-wrap study-prev-wrap">
            <button type="button" className="study-next study-prev-btn" aria-label="上一张" aria-describedby="study-prev-tip" onClick={() => { returnFocus.current = false; onPrev(); }}>
              <ChevronLeft size={25} strokeWidth={2} aria-hidden="true" />
            </button>
            <span className="study-next-tip study-prev-tip" id="study-prev-tip" role="tooltip">上一张</span>
          </div>
        )}
        <article className={`study-card study-reveal${revealed ? " is-revealed" : ""}`} ref={root} aria-label={`${card.word} 闪卡`}
          onKeyDown={(event) => {
            if (event.key === "Escape" && revealed) {
              event.preventDefault();
              closePanel();
            }
          }}>
          <CardCornerDecor />
          <div className="study-face" aria-hidden={revealed && compact} {...(revealed && compact ? { inert: "" } : {})}>
            <div className="study-face-top">
              <span className="word-tag">{card.type === "word" ? "单词" : "句子"}</span>
              {laterIds.includes(card.id) && <span className="study-later-badge">稍后再看</span>}
              <button className="study-practice-link" type="button" onClick={onPractice}>
                直接随堂小测 <ArrowRight size={14} aria-hidden="true" />
              </button>
              {onToggleFavorite && (
                <CardFavoriteButton cardId={card.id} word={card.word} favorited={!!favorited} onToggle={onToggleFavorite} />
              )}
            </div>
            <div className={`study-face-body${sentence && showTranslation && translation ? " study-face-sentence" : ""}`} ref={faceBody}>
              <div className="big-emoji" aria-hidden="true">{card.emoji}</div>
              <div className="study-word-row" ref={wordRow}>
                <h2 data-lookup>{card.word}</h2>
                {card.ipa && <span className="study-ipa muted">{card.ipa}</span>}
                <AudioControl text={card.word} speed={speed} label={card.type === "sentence" ? "播放句子" : "播放单词"} variant="icon" shortcut="R" />
              </div>
              {showTranslation && translation && <p className="study-meaning">{translation}</p>}
            </div>
            <button ref={revealButton} type="button" className="study-reveal-toggle" aria-expanded={panel === "definition"} aria-controls="study-definition"
              onClick={() => {
                // 展开释义不停止正在朗读的单词音频（此前会 player.stop() 掐断发音）。
                if (panel === "definition") closePanel();
                else openDefinition();
              }}>
              {panel === "definition" ? <ChevronLeft size={16} aria-hidden="true" /> : null}
              {panel === "definition" ? "收起释义" : "查看释义和例句"}
              {panel !== "definition" && <ChevronRight size={16} aria-hidden="true" />}
            </button>
            <div className="study-mastery-row">
              <button
                type="button"
                className="study-later-btn"
                aria-label={`不太熟，稍后再看：${card.word}`}
                onClick={() => {
                  setLaterIds((prev) => (prev.includes(card.id) ? prev : [...prev, card.id]));
                  returnFocus.current = false;
                  onNext();
                }}
              >
                不太熟（稍后再看）
              </button>
              <button
                type="button"
                className="study-known-btn"
                aria-label={`认识了，下一张：${card.word}`}
                onClick={() => {
                  setLaterIds((prev) => prev.filter((id) => id !== card.id));
                  returnFocus.current = false;
                  onNext();
                }}
              >
                ✓ 认识了，下一张
              </button>
            </div>
            <small className="study-selection-hint">选中英文，查看音标和词义</small>
          </div>
          <div className="study-definition" id="study-definition" aria-hidden={!revealed} {...(!revealed ? { inert: "" } : {})}>
            <header className="study-definition-header">
              <span>{detailMode === "lookup" ? "选中查词" : "释义与例句"}</span>
              <button ref={closeButton} type="button" className="study-definition-close" aria-label={detailMode === "lookup" ? "关闭查词" : "收起释义"} title={detailMode === "lookup" ? "关闭查词" : "收起释义"} onClick={closePanel}>
                <X size={18} aria-hidden="true" />
              </button>
            </header>
            <div className="study-definition-body" ref={definitionBody} role="region" aria-label={detailMode === "lookup" ? "选中内容的音标和词义" : "卡片释义和例句"} tabIndex={revealed ? 0 : -1}>
              {detailMode === "lookup" ? <StudyLookup key={lookupText} text={lookupText} active={panel === "lookup"} cards={cards} speed={speed} /> : <>
              <div className="study-definition-title">
                <p className="study-definition-word" data-lookup>{card.word}</p>
                {compact && card.example && <AudioControl text={card.word} speed={speed} label="播放卡片" variant="inline" shortcut="R" />}
              </div>
              <h3>{card.meaning}</h3>
              {card.example ? <div className="study-example">
                <span className="study-example-label">例句</span>
                <p className="study-example-english" data-lookup>{card.example}</p>
                {card.translation && <p className="study-example-translation">{card.translation}</p>}
                <AudioControl text={card.example} speed={speed} label="播放例句" shortcut="E" compact />
              </div> : <AudioControl text={card.word} speed={speed} label={card.type === "sentence" ? "播放句子" : "播放单词"} shortcut="R" compact />}
              </>}
            </div>
          </div>
        </article>
        <div className="study-next-wrap">
          <button type="button" className="study-next" aria-label="下一张" aria-describedby="study-next-tip" onClick={() => { returnFocus.current = false; onNext(); }}>
            <ChevronRight size={25} strokeWidth={2} aria-hidden="true" />
          </button>
          <span className="study-next-tip" id="study-next-tip" role="tooltip">下一张</span>
        </div>
      </div>
      <p className="study-shortcuts-hint">
        快捷键：← / → 切卡 · 空格 展开释义 · R 重听单词{card.example?.trim() && " · E 听例句"}
      </p>
    </section>
  );
}
