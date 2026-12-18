import { chineseAnswers, clozePrompt, eligible, modeNames, orderTokens } from "./study";
import type { Card, Mode, Result } from "./types";

export type PracticeMode = Mode | "typing";
export type PracticeScope = "due" | "all" | "mistakes";
export const practiceModeNames: Record<PracticeMode, string> = { ...modeNames, typing: "打字拼写" };
export const practiceModes = Object.keys(practiceModeNames) as PracticeMode[];

/** 智能混练轮换模式：听写 → 中译英 → 英译中（每轮 5 题，仅此三模式轮换）。 */
export const mixedPracticeModes: Mode[] = ["dictation", "translate", "en-to-zh"];
export const mixedPracticeRoundSize = 5;

/**
 * 混练逐题模式：按下标轮换；轮换到的模式对该卡不适用时（如无中文释义做英译中）
 * 回退听写（听写对全部卡片适用），保证每题必有可用模式。
 */
export function mixedModeForIndex(index: number, card: Card): Mode {
  const rotated = mixedPracticeModes[index % mixedPracticeModes.length];
  return eligible(card, rotated) ? rotated : "dictation";
}

export type QuestionPrompt = {
  mode: PracticeMode;
  /** 答案形态：由卡片类型生成（classicPrompt 取 card.type，后端取 question.Card.Type），不得从题干猜；旧服务端缺字段时前端按单行处理。 */
  answerKind?: "word" | "sentence";
  /** 当前题卡 id：classicPrompt 取 card.id，后端 practicePrompt 同步输出；缺失（旧服务端/无卡题目）时不渲染收藏星形。 */
  cardId?: string;
  heading: string;
  emoji?: string;
  detail?: string;
  audioText?: string;
  ipa?: string;
  tokens?: string[];
  hint?: string;
};
export type QuestionAnswer = { answer: string; hint: boolean; revealed: boolean; replays: number; durationMs: number };
export type QuestionFeedback = {
  result: Result;
  reference: string;
  alternatives?: string[];
  english: string;
};
export const resultLabels: Record<Result, string> = {
  correct: "独立答对了！",
  assisted: "在提示下答对，稍后再练习",
  revealed: "已查看答案，稍后再练习",
  incorrect: "再练一次就会更熟悉",
  different: "与参考表达不同，请核对意思和语法",
};

export function classicPrompt(card: Card, mode: Mode): QuestionPrompt {
  const chinese = mode === "en-to-zh";
  const dictation = mode === "dictation";
  const cloze = mode === "cloze";
  const wordOrder = mode === "word-order";
  const hint = chinese
    ? `中文参考答案开头是 “${Array.from(chineseAnswers(card)[0].trim())[0]}”。`
    : `开头是 “${Array.from(card.word)[0]}”，共 ${wordOrder ? `${Array.from(card.word).length} 个字母` : `${card.word.trim().split(/\s+/).length} 个词`}。`;
  return {
    mode,
    answerKind: card.type,
    cardId: card.id,
    heading: dictation ? "听录音，写出英文" : cloze ? clozePrompt(card) : chinese ? card.word : card.meaning,
    emoji: dictation ? "🎧" : chinese ? "✏️" : card.emoji,
    detail: cloze ? card.translation || card.meaning : wordOrder ? "点击字母拼出单词，点击已选字母可放回。" : undefined,
    audioText: chinese || dictation ? card.word : undefined,
    tokens: wordOrder || mode === "order" ? orderTokens(card, mode) : undefined,
    hint,
  };
}

export function classicFeedback(card: Card, mode: Mode, result: Result): QuestionFeedback {
  return { result, reference: mode === "en-to-zh" ? card.meaning : card.word,
    alternatives: mode === "en-to-zh" ? undefined : card.answers ?? undefined, english: card.word };
}
