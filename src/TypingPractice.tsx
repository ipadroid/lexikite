import { useVisibleAudio } from "./media";
import { useEffect, useMemo, useRef, useState } from "react";
import { AudioControl } from "./AudioControl";
import { sortCardsByEnglish } from "./collections";
import { mergeAbortSignals } from "./abortSignal";
import { api, get, put } from "./db";
import { playKeySound, prepareKeySound, type KeySound } from "./keySounds";
import { dictionaryIPA, lookupKey, type DictionaryResult } from "./lookup";
import { playRecording } from "./playRecording";
import { player } from "./player";
import { compareTyping, typingCards } from "./typing";
import type { Card, Speed } from "./types";

export function TypingPractice({ cards, speed, sound, onSessionActiveChange, onExit, onSoundChange }: {
  cards: Card[]; speed: Speed; sound: KeySound;
  // 跟打进行中回调（提升到 App 供学生专注隐藏导航，与练习/学习会话同一口径；未传时逐字保持原行为）。
  onSessionActiveChange?: (active: boolean) => void;
  // 答题中退出回调（练习页回落地页）；未传时不显示退出，逐字保持原行为。
  onExit?: () => void;
  // 击键音效切换（练习页开始面板循环按钮）；未传不显示，逐字保持原行为。
  onSoundChange?: (sound: KeySound) => void;
}) {
  const available = useMemo(() => sortCardsByEnglish(typingCards(cards)), [cards]);
  const [queue, setQueue] = useState<Card[] | null>(null);
  const [index, setIndex] = useState(0);
  const card = queue?.[index];
  // 进行中 = 队列已开始且尚有当前待打单词；完成小结（越界无卡）与返回选择后恢复。
  const sessionActive = card !== undefined;
  const onSessionActiveChangeRef = useRef(onSessionActiveChange);
  onSessionActiveChangeRef.current = onSessionActiveChange;
  useEffect(() => {
    onSessionActiveChangeRef.current?.(sessionActive);
  }, [sessionActive]);
  useEffect(
    () => () => {
      onSessionActiveChangeRef.current?.(false);
    },
    [],
  );
  const playWord = (nextCard?: Card) => {
    if (nextCard) void playRecording(nextCard.word, speed, "practice");
    else player.stop();
  };
  if (card && queue) {
    return <TypingWord key={index} card={card} speed={speed} sound={sound} index={index} total={queue.length}
      warmupBadge onExit={onExit ? () => { playWord(); setQueue(null); setIndex(0); onExit(); } : undefined} onNext={() => {
      playWord(queue[index + 1]);
      setIndex(current => current + 1);
    }} />;
  }
  return (
    <div className="panel practice">
      <h2>{queue ? "本轮跟打完成" : "打字拼写"}</h2>
      <p>{queue ? `完成了 ${queue.length} 个单词。` : available.length
        ? `当前卡片库有 ${available.length} 个可跟打的单词。照着屏幕上的单词输入，练习拼写。`
        : "当前卡片库没有可跟打的单词，请切换卡片库或添加单词卡片。"}</p>
      <small className="typing-progress-note">热身模式 · 不计入错题记录；完成情况仅在本轮显示。</small>
      {onSoundChange && (
        <p>
          <button
            type="button"
            className="practice-sound-btn"
            aria-label={`击键音效：${sound === "off" ? "静音" : sound === "blue" ? "青轴" : "茶轴"}，点击切换`}
            onClick={() => onSoundChange(sound === "off" ? "blue" : sound === "blue" ? "brown" : "off")}
          >
            击键音效 · {sound === "off" ? "静音" : sound === "blue" ? "青轴" : "茶轴"}
          </button>
        </p>
      )}
      {queue ? <button type="button" onClick={() => setQueue(null)}>返回选择</button>
        : <button type="button" className="primary" disabled={!available.length} onClick={() => {
          prepareKeySound(sound);
          playWord(available[0]);
          setIndex(0);
          setQueue(available);
        }}>开始跟打</button>}
    </div>
  );
}

export function TypingWord({ card, speed, sound, index, total, onNext, busy = false, submitLabel, warmupBadge = false, onExit }: {
  card: Pick<Card, "word" | "ipa" | "meaning">;
  speed: Speed; sound: KeySound; index: number; total: number;
  onNext: (answer: string) => void; busy?: boolean; submitLabel?: string;
  /** 热身徽标（练习页跟打专用，组卷内跟打不显示）；缺省保持原徽标。 */
  warmupBadge?: boolean;
  /** 答题中退出（练习页专用）；未传不显示退出按钮。 */
  onExit?: () => void;
}) {
  const [answer, setAnswer] = useState("");
  const [composing, setComposing] = useState(false);
  const [lookedUpIPA, setLookedUpIPA] = useState<string | null>(null);
  const savedIPA = card.ipa?.trim();
  useVisibleAudio(speed, card.word);
  useEffect(() => {
    if (savedIPA) return;
    const controller = new AbortController();
    const text = lookupKey(card.word);
    void (async () => {
      try {
        const cached = await get<DictionaryResult>("lookups", text).catch(() => undefined);
        if (controller.signal.aborted) return;
        const cachedIPA = dictionaryIPA(text, cached);
        if (cachedIPA) {
          setLookedUpIPA(cachedIPA);
          return;
        }
        const merged = mergeAbortSignals([controller.signal], 8000);
        let result: DictionaryResult;
        try {
          result = await api<DictionaryResult>("/dictionary?" + new URLSearchParams({ text }), {
            signal: merged.signal,
          });
        } finally {
          merged.cleanup();
        }
        if (controller.signal.aborted) return;
        setLookedUpIPA(dictionaryIPA(text, result));
        if (result.installed) void put("lookups", { ...result, id: text }).catch(() => {});
      } catch {
        if (!controller.signal.aborted) setLookedUpIPA("");
      }
    })();
    return () => controller.abort();
  }, [card.word, savedIPA]);
  const { entered, matches, firstError, complete } = compareTyping(card.word, answer);
  const wrong = !composing && firstError !== -1;
  const done = !composing && complete;
  return (
    <div className="panel practice typing-practice">
      <div className="section-head">
        {onExit && <button type="button" className="typing-exit-btn" onClick={onExit}>← 退出</button>}
        <span className={`badge${warmupBadge ? " typing-warmup-badge" : ""}`}>
          {warmupBadge ? "热身模式 · 不计入错题记录" : "打字拼写"}
        </span>
        <span>第 {index + 1} / {total} 题</span>
      </div>
      <div className="typing-target">
        <h2>{card.word}</h2>
        <span className="typing-ipa">{savedIPA || (lookedUpIPA ?? "查询音标…") || "暂无音标"}</span>
        <AudioControl text={card.word} speed={speed} label="播放单词" variant="icon" />
      </div>
      <p>{card.meaning}</p>
      <form onSubmit={event => {
        event.preventDefault();
        if (done && !busy) onNext(answer);
      }}>
        <label htmlFor="typing-answer">照着单词输入</label>
        <input
          autoFocus id="typing-answer" value={answer} maxLength={60}
          autoComplete="off" spellCheck={false} autoCapitalize="none" inputMode="text"
          disabled={busy}
          aria-invalid={wrong} aria-describedby="typing-feedback"
          onFocus={() => prepareKeySound(sound)}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={() => setComposing(false)}
          onChange={event => {
            setAnswer(event.currentTarget.value);
            if (!composing) playKeySound(sound, event.nativeEvent);
          }}
        />
        <div aria-hidden="true" key={wrong ? firstError : "correct"}
          className={`typing-letters${wrong ? " typing-letters-error" : ""}`}>
          {entered.map((character, position) => (
            <span key={position} className={composing ? undefined : matches[position] ? "typing-match" : "typing-error"}>
              {character === " " ? "␣" : character}
            </span>
          ))}
        </div>
        <p id="typing-feedback" role="status" className={`typing-feedback${wrong ? " is-error" : done ? " is-complete" : ""}`}>
          {wrong ? `第 ${firstError + 1} 个字符有误，可以退格修改。` : done ? "拼对了！" : " "}
        </p>
        <button type="submit" className="primary" disabled={!done || busy}>{submitLabel ?? (index + 1 === total ? "完成跟打" : "下一个单词")}</button>
      </form>
    </div>
  );
}
