import { useCallback, useEffect, useRef, useState } from "react";
import { AudioControl } from "../../AudioControl";
import { StudyLookup } from "../../StudyLookup";
import { accountID, learnerID } from "../../db";
import { lookupKey, selectedEnglish } from "../../lookup";
import { prefetchReadyAudio, useVisibleAudio } from "../../media";
import { player } from "../../player";
import { playRecording } from "../../playRecording";
import {
  readShowTranslation,
  writeShowTranslation,
} from "./translationPreference";
import { readAutoplay, writeAutoplay } from "./autoplayPreference";
import type { Card, Speed } from "../../types";
import "../../study-focus.css";

/**
 * R07 学生有限会话闪卡：普通文档流。真实组件差异说明：
 * 文档参考 props 中的 nextCard 在此作为可选预取提示（仅 prefetchReadyAudio 只读预取，
 * 不触发合成）；StudyLookup 真实 props 为 {text, active, cards, speed, audience?}；
 * root 由本组件内部持有（保留原选中文本查词逻辑），不再由 App 传入。
 * 播放器仅在换卡/切速/退出（卸载）时 stop；展开/收起释义不停止当前发音。
 */
export function StudyFocusDeck({
  card,
  cards,
  index,
  total,
  speed,
  saving = false,
  nextCard,
  onPrev,
  onNext,
  onExit,
}: {
  card: Card;
  cards: Card[];
  index: number;
  total: number;
  speed: Speed;
  saving?: boolean;
  nextCard?: Card;
  onPrev: () => void;
  onNext: () => void;
  onExit: () => void;
}) {
  const root = useRef<HTMLElement>(null);
  const [showDefinition, setShowDefinition] = useState(false);
  const [lookupText, setLookupText] = useState("");
  const [showTranslation, setShowTranslation] = useState(() =>
    readShowTranslation(accountID(), learnerID()),
  );
  const [autoPlay, setAutoPlay] = useState(() => readAutoplay(accountID(), learnerID()));
  const lastSelection = useRef("");
  const sentence = card.type === "sentence";
  const translation = card.meaning.trim() || (
    sentence && (!card.example?.trim() || lookupKey(card.word) === lookupKey(card.example))
      ? card.translation?.trim()
      : ""
  );

  useVisibleAudio(speed, card.word, showDefinition ? card.example : undefined);

  // 下一张音频只读预取（R12）：仅下载已就绪音频，不触发合成。
  const nextWord = nextCard?.word;
  useEffect(() => {
    if (nextWord) void prefetchReadyAudio(nextWord, speed);
  }, [nextWord, speed]);

  // 换卡时重置释义/查词并停止上一张发音
  useEffect(() => {
    player.stop();
    setShowDefinition(false);
    setLookupText("");
    lastSelection.current = "";
    const selection = window.getSelection();
    if (selection?.anchorNode && root.current?.contains(selection.anchorNode)) {
      selection.removeAllRanges();
    }
  }, [card.id]);

  // 自动播放（与自由闪卡同一偏好）：打开后进入每张卡即朗读；声明在换卡停播之后执行。
  useEffect(() => {
    if (!autoPlay) return;
    void playRecording(card.word, speed, "reveal");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [card.id, autoPlay]);

  // 切速时停止当前发音（不重置释义展开状态）
  useEffect(() => {
    player.stop();
  }, [speed]);

  // 退出学习（卸载）时停止发音
  useEffect(() => () => player.stop(), []);

  // 选中英文查词：复用 StudyDeck 的 120ms 防抖与 cleanup；不停止当前发音。
  useEffect(() => {
    let timer: number;
    let selecting = false;
    const read = () => {
      window.clearTimeout(timer);
      if (selecting) return;
      timer = window.setTimeout(() => {
        const text = selectedEnglish(root.current, window.getSelection());
        if (!text || text === lastSelection.current) return;
        lastSelection.current = text;
        setLookupText(text);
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
  }, [card.id]);

  const closeLookup = useCallback(() => {
    setLookupText("");
    lastSelection.current = "";
    window.getSelection()?.removeAllRanges();
  }, []);

  const onKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
    const native = event.nativeEvent;
    if (
      event.defaultPrevented || native.isComposing || native.keyCode === 229 ||
      event.altKey || event.ctrlKey || event.metaKey || event.shiftKey
    ) return;
    const target = event.target;
    if (
      target instanceof Element &&
      target.closest("input, textarea, select, [contenteditable], [role='textbox'], [role='dialog'], dialog")
    ) return;
    if (document.querySelector("dialog[open], [role='dialog'][aria-modal='true']")) return;
    if (lookupText) {
      if (event.key === "Escape") {
        event.preventDefault();
        closeLookup();
      }
      return;
    }
    if (window.getSelection()?.toString()) return;
    const key = event.key.toLowerCase();
    if (event.key === "ArrowRight") {
      event.preventDefault();
      if (!saving) onNext();
    } else if (event.key === "ArrowLeft") {
      if (index <= 0) return;
      event.preventDefault();
      if (!saving) onPrev();
    } else if (key === "r") {
      event.preventDefault();
      void playRecording(card.word, speed, "shortcut");
    } else if (key === "e" && card.example?.trim()) {
      event.preventDefault();
      setShowDefinition(true);
      void playRecording(card.example, speed, "shortcut");
    }
  };

  return (
    <section className="study-focus" aria-label="单词学习" ref={root} onKeyDown={onKeyDown}>
      <header className="focus-header">
        <button
          type="button"
          className="quiet"
          onClick={() => {
            player.stop();
            onExit();
          }}
        >
          ← 保存并退出
        </button>
        <strong aria-label={`第 ${index + 1} 张，共 ${total} 张`}>{index + 1} / {total}</strong>
        <button type="button" className="speed-switch study-translation-switch" role="switch"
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
          <span>翻译</span>
        </button>
      </header>
      <progress max={total} value={index + 1} aria-label="学习卡片位置" />
      <article className="focus-word-card" aria-label={`${card.word} 学习卡`}>
        {card.emoji && <span className="focus-emoji" aria-hidden="true">{card.emoji}</span>}
        <h2 data-lookup>{card.word}</h2>
        {card.ipa && <p className="focus-ipa">{card.ipa}</p>}
        {sentence && showTranslation && translation && (
          <p className="focus-sentence-translation">{translation}</p>
        )}
        <AudioControl text={card.word} speed={speed} label={sentence ? "播放句子" : "播放发音"} variant="inline" audience="student" shortcut="R" />
        <button type="button" aria-expanded={showDefinition} aria-controls="focus-definition"
          onClick={() => setShowDefinition((value) => !value)}>
          {showDefinition ? "收起释义" : "查看释义和例句"}
        </button>
        {showDefinition && (
          <section id="focus-definition" className="focus-definition" aria-label="释义与例句">
            <h3>{card.meaning}</h3>
            {card.example && (
              <>
                <p data-lookup lang="en">{card.example}</p>
                {card.translation && <p>{card.translation}</p>}
                <AudioControl text={card.example} speed={speed} label="听例句" variant="inline" audience="student" shortcut="E" />
              </>
            )}
          </section>
        )}
        {lookupText && (
          <section className="focus-lookup" aria-label="选中内容查询">
            <button type="button" className="focus-lookup-close" onClick={closeLookup}>关闭查词</button>
            <StudyLookup text={lookupText} cards={cards} speed={speed} active audience="student" />
          </section>
        )}
      </article>
      <footer className="focus-actions">
        <button type="button" disabled={index === 0 || saving} onClick={onPrev}>← 上一张</button>
        <button type="button" className="primary" disabled={saving} onClick={onNext}>
          {index + 1 === total ? "完成学习" : "下一张 →"}
        </button>
      </footer>
    </section>
  );
}
