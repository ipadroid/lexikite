/**
 * 练习输入框 Enter 键的纯决策逻辑：组件把 composing ref、原生
 * `event.nativeEvent.isComposing` 与 keyCode 229（IME 组合中）一并传入，
 * 组合期间的 Enter 只确认候选词，绝不提交或推进。
 */
export type EnterKeyInput = {
  key: string;
  /** 组件的 compositionstart/end ref 状态。 */
  composing: boolean;
  /** 原生事件的 isComposing（部分浏览器在组合确认时先于 compositionend 到达）。 */
  nativeComposing: boolean;
  keyCode?: number;
  shiftKey: boolean;
  /** 句子类多行输入（textarea）：Shift+Enter 换行。 */
  sentence: boolean;
  hasFeedback: boolean;
  busy: boolean;
  canSubmit: boolean;
};

export type EnterDecision = "submit" | "next" | "ignore";

export function enterKeyDecision(input: EnterKeyInput): EnterDecision {
  if (input.key !== "Enter") return "ignore";
  if (input.composing || input.nativeComposing || input.keyCode === 229) return "ignore";
  if (input.sentence && input.shiftKey) return "ignore";
  if (input.busy) return "ignore";
  if (input.hasFeedback) return "next";
  return input.canSubmit ? "submit" : "ignore";
}
