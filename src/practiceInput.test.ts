import { describe, expect, it } from "vitest";
import { enterKeyDecision, type EnterKeyInput } from "./practiceInput";

const base: EnterKeyInput = {
  key: "Enter",
  composing: false,
  nativeComposing: false,
  keyCode: 13,
  shiftKey: false,
  sentence: false,
  hasFeedback: false,
  busy: false,
  canSubmit: true,
};

describe("enterKeyDecision", () => {
  it("submits on a plain Enter and advances after feedback", () => {
    expect(enterKeyDecision(base)).toBe("submit");
    expect(enterKeyDecision({ ...base, hasFeedback: true })).toBe("next");
  });

  it("never submits or advances during IME composition", () => {
    expect(enterKeyDecision({ ...base, composing: true })).toBe("ignore");
    expect(enterKeyDecision({ ...base, nativeComposing: true })).toBe("ignore");
    expect(enterKeyDecision({ ...base, keyCode: 229 })).toBe("ignore");
    expect(enterKeyDecision({ ...base, composing: true, hasFeedback: true })).toBe("ignore");
  });

  it("lets Shift+Enter insert a newline in sentence inputs only", () => {
    expect(enterKeyDecision({ ...base, sentence: true, shiftKey: true })).toBe("ignore");
    expect(enterKeyDecision({ ...base, sentence: true })).toBe("submit");
    expect(enterKeyDecision({ ...base, shiftKey: true })).toBe("submit");
  });

  it("ignores non-Enter keys, busy state and an empty answer", () => {
    expect(enterKeyDecision({ ...base, key: "a" })).toBe("ignore");
    expect(enterKeyDecision({ ...base, busy: true })).toBe("ignore");
    expect(enterKeyDecision({ ...base, canSubmit: false })).toBe("ignore");
    expect(enterKeyDecision({ ...base, hasFeedback: true, busy: true })).toBe("ignore");
  });
});
