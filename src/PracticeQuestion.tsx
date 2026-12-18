import { ChevronRight, X } from "lucide-react";
import { useVisibleAudio } from "./media";
import { useEffect, useRef, useState } from "react";
import { AudioControl } from "./AudioControl";
import { SpellingDiff } from "./spellingDiffView";
import { playKeySound, prepareKeySound, type KeySound } from "./keySounds";
import { player } from "./player";
import { enterKeyDecision } from "./practiceInput";
import { practiceModeNames, resultLabels, type QuestionAnswer, type QuestionFeedback, type QuestionPrompt } from "./practiceQuestionModel";
import { assembleTokens } from "./study";
import { CardFavoriteButton } from "./CardFavoriteButton";
import type { Speed } from "./types";

export function PracticeQuestion({ question, number, total, speed, sound, autoplay, finishLabel, allowReveal = true, allowHint = true, audience = "student", hideHead = false, favorite, onSubmit, onNext, onError }: {
  question: QuestionPrompt;
  number: number;
  total: number;
  speed: Speed;
  sound: KeySound;
  /** 隐藏内置题头（模式徽标+题号），由调用方自带专注头时启用（仅练习页）；缺省保持原题头。 */
  hideHead?: boolean;
  autoplay?: Promise<boolean>;
  finishLabel?: string;
  allowReveal?: boolean;
  allowHint?: boolean;
  /** 音频受众：练习页默认 student（友好状态文案）；管理向调用可显式传 manager。 */
  audience?: "student" | "manager";
  /**
   * 收藏星形（练习/任务题卡）：调用方传入当前档案收藏态与切换回调时，
   * 按 question.cardId 在题头右侧渲染；未传（组卷 PaperPractice 一期不加）或题目无 cardId 时不渲染。
   */
  favorite?: { favorited: boolean; word?: string; onToggle: (cardId: string) => void };
  onSubmit: (answer: QuestionAnswer) => Promise<QuestionFeedback>;
  onNext: () => void;
  onError: (message: string) => void;
}) {
  const [answer, setAnswer] = useState("");
  const [hint, setHint] = useState(false);
  const [feedback, setFeedback] = useState<QuestionFeedback>();
  const [bubbleHidden, setBubbleHidden] = useState(false);
  const [busy, setBusy] = useState(false);
  const [replays, setReplays] = useState(0);
  const [selected, setSelected] = useState<number[]>([]);
  const started = useRef(Date.now());
  // 同步锁：提交入口先查/置 locked.current再 await（见 submit），不只依赖 disabled 的 busy 状态，防双击/连按 Enter 重复计分。
  const locked = useRef(false);
  const composing = useRef(false);
  const advanced = useRef(false);
  const keyboardSubmitted = useRef(false);
  const nextRef = useRef<HTMLButtonElement>(null);
  const inputRef = useRef<HTMLInputElement | HTMLTextAreaElement | null>(null);
  const { mode, tokens, heading, detail, audioText, emoji } = question;
  useVisibleAudio(speed, mode === "en-to-zh" || (mode === "dictation" && allowReveal) ? audioText : undefined, feedback?.english);
  const chinese = mode === "en-to-zh";
  const wordOrder = mode === "word-order";
  const countPlayback = () => setReplays(n => n + 1);

  useEffect(() => {
    let active = true;
    void autoplay?.then(played => { if (active && played) countPlayback(); });
    return () => { active = false; };
  }, [autoplay]);

  // 题目 identity 变化时重置推进锁与键盘提交标记（调用方通常以 key remount，此处为未 remount 复用兜底）。
  useEffect(() => {
    advanced.current = false;
    keyboardSubmitted.current = false;
  }, [question]);

  // 仅键盘 Enter 提交时把焦点移至下一题按钮（preventScroll 避免题干跳走）；触屏/点击提交不移焦、不弹键盘。
  useEffect(() => {
    if (feedback) setBubbleHidden(false);
    if (feedback && keyboardSubmitted.current) {
      keyboardSubmitted.current = false;
      nextRef.current?.focus({ preventScroll: true });
    }
  }, [feedback]);

  const submit = async (revealed = false) => {
    if (locked.current || (!revealed && !answer.trim())) return;
    locked.current = true;
    player.stop();
    setBusy(true);
    try {
      const result = await onSubmit({ answer, hint: allowHint && hint, revealed, replays, durationMs: Date.now() - started.current });
      setFeedback(result);
    } catch (err) {
      locked.current = false;
      onError(err instanceof Error ? err.message : String(err));
      // 保存失败保留 answer（state 未清空），并把焦点恢复到输入框以便重试。
      inputRef.current?.focus({ preventScroll: true });
    } finally {
      setBusy(false);
    }
  };
  const goNext = () => {
    if (busy || !feedback || advanced.current) return;
    advanced.current = true;
    onNext();
  };
  // 句子类多行、单词类单行：answerKind 由生成方按 card.type 赋值，缺失（旧服务端）时按单行处理。
  const isSentenceInput = !tokens && mode !== "cloze" &&
    (mode === "translate" || mode === "en-to-zh" || mode === "dictation") &&
    question.answerKind === "sentence";
  const handleInputKey = (event: React.KeyboardEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    const decision = enterKeyDecision({
      key: event.key,
      composing: composing.current,
      nativeComposing: event.nativeEvent.isComposing,
      keyCode: event.keyCode,
      shiftKey: event.shiftKey,
      sentence: isSentenceInput,
      hasFeedback: !!feedback,
      busy,
      canSubmit: !!answer.trim(),
    });
    if (decision === "ignore") return;
    event.preventDefault();
    if (decision === "next") {
      goNext();
      return;
    }
    keyboardSubmitted.current = true;
    void submit();
  };
  const handleInputChange = (event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    setAnswer(event.currentTarget.value);
    const native = event.nativeEvent as InputEvent;
    if (!composing.current && !native.isComposing) playKeySound(sound, event.nativeEvent);
  };
  const inputProps = {
    ref: (el: HTMLInputElement | HTMLTextAreaElement | null) => { inputRef.current = el; },
    autoFocus: true,
    value: answer,
    disabled: busy || !!feedback,
    "aria-label": chinese ? "中文答案" : "英文答案",
    placeholder: mode === "cloze" ? "填写缺少的单词" : chinese ? "在这里写中文…" : "在这里写英文…",
    onFocus: () => prepareKeySound(sound),
    onChange: handleInputChange,
    onKeyDown: handleInputKey,
    onCompositionStart: () => { composing.current = true; },
    onCompositionEnd: () => { composing.current = false; },
    autoComplete: "off" as const,
    autoCapitalize: "none" as const,
    autoCorrect: "off" as const,
    spellCheck: false,
    enterKeyHint: "done" as const,
  };
  const chooseTokens = (next: number[]) => {
    if (!tokens || (mode !== "order" && mode !== "word-order")) return;
    setSelected(next);
    setAnswer(assembleTokens(tokens, next, mode));
  };
  const lockedInputs = busy || !!feedback;
  const isFinish = number === total && !!finishLabel;
  const nextLabel = isFinish ? finishLabel : "下一题 →";
  // 星形跟随当前题卡（question.cardId）：翻题由调用方以 key 重挂载/传新题面保证不串卡。
  const favoriteButton = favorite && question.cardId ? (
    <CardFavoriteButton
      cardId={question.cardId}
      word={favorite.word}
      favorited={favorite.favorited}
      onToggle={favorite.onToggle}
      className={hideHead ? "is-floating" : undefined}
    />
  ) : null;
  return (
    <div className={`panel practice${feedback ? " has-feedback" : ""}`}>
      {hideHead && favoriteButton}
      {!hideHead && (
        <div className="section-head practice-head">
          <span className="practice-head-left">
            <span className="badge">{practiceModeNames[mode]}</span>
            <span>第 {number} / {total} 题</span>
          </span>
          {favoriteButton}
        </div>
      )}
      {emoji && <div className="big-emoji" aria-hidden="true">{emoji}</div>}
      <h2>{heading}</h2>
      {audioText && <AudioControl text={audioText} speed={speed} label={chinese ? "播放英文" : "播放题目"} onPlayed={countPlayback} compact={chinese} audience={audience} />}
      {detail && <p>{detail}</p>}
      <form onSubmit={event => {
        event.preventDefault();
        // IME 组合中或已有反馈时不经表单提交；仍以 locked 同步锁作最终保护。
        if (!composing.current && !feedback) void submit();
      }}>
        {tokens ? <>
          <div className={wordOrder ? "assembled letter-order" : "assembled"} aria-label={wordOrder ? "已排列的单词" : "已排列的句子"}>
            {selected.map((id, index) => <button key={id} type="button" disabled={lockedInputs}
              onClick={() => chooseTokens(selected.filter((_, i) => i !== index))}>{tokens[id]}</button>)}
          </div>
          <div className="toolbar" aria-label={wordOrder ? "待选字母" : "待选词语"}>
            {tokens.map((token, index) => <button key={index} type="button" disabled={lockedInputs || selected.includes(index)}
              onClick={() => chooseTokens([...selected, index])}>{token}</button>)}
          </div>
        </> : isSentenceInput ? <textarea {...inputProps} rows={2} />
          : <input {...inputProps} type="text" />}
        {!feedback && <div className="actions practice-actions">
          <button className="primary" disabled={busy || !answer.trim()} type="submit">{busy ? "正在保存…" : "提交答案"}</button>
          {allowHint && <button type="button" disabled={busy || hint} onClick={() => setHint(true)}>给我提示</button>}
          {allowReveal && <button type="button" disabled={busy} onClick={() => void submit(true)}>查看答案</button>}
        </div>}
      </form>
      {allowHint && hint && !feedback && <p className="hint">{question.hint}使用提示会安排再次练习。</p>}
      {feedback && !bubbleHidden && (
        <section className={`inline-feedback feedback result-${feedback.result}${feedback.result === "correct" ? " success" : ""}`} aria-label="答题反馈">
          <button type="button" className="practice-feedback-close" aria-label="关闭反馈提示" onClick={() => setBubbleHidden(true)}>
            <X size={16} aria-hidden="true" />
          </button>
          <div role="status" aria-live="polite">
            <h3>{resultLabels[feedback.result]}</h3>
            {answer.trim() && <p>你的答案：<strong>{answer}</strong></p>}
            <p>参考答案：<strong>{feedback.reference}</strong></p>
            {!!feedback.alternatives?.length && <p>其他可接受表达：{feedback.alternatives.join(" / ")}</p>}
            {feedback.result === "different" && <p>{chinese
              ? "中文译法可能不止一种，可对照卡片的参考译文核对；你的表达与参考答案不同，请核对意思和语法，不直接判定你错了。"
              : "你的表达与参考答案不同，请核对意思和语法；不直接判定你错了。"}</p>}
            {feedback.result === "incorrect" && !chinese && /^[a-zA-Z'’‘-]+$/.test(feedback.reference.trim()) && /^[a-zA-Z'’‘-]+$/.test(answer.trim()) &&
              <p className="spelling-diff-line">拼写差异：<SpellingDiff reference={feedback.reference} answer={answer} /></p>}
          </div>
        </section>
      )}
      {feedback && (isFinish ? (
        <button ref={nextRef} type="button" className="primary practice-next-pill" disabled={busy} aria-label={nextLabel} onClick={goNext}>{nextLabel}</button>
      ) : (
        <button ref={nextRef} type="button" className="primary practice-next-arrow" disabled={busy} aria-label={nextLabel} onClick={goNext}>
          <ChevronRight size={26} strokeWidth={2.2} aria-hidden="true" />
        </button>
      ))}
    </div>
  );
}
