import { describe, expect, it } from "vitest";
import {
  assignLearnerToAttempts, classifyPendingAttempts, emptyLearnerAttempts,
  isEmptyLearnerId, legacyPendingSignature, removeAttemptsById, shouldPauseForLegacyPending,
} from "./legacyPending";
import type { Attempt } from "./types";

function attempt(id: string, learnerId?: string): Attempt {
  return {
    id, cardId: "card-1", learnerId, mode: "translate", answer: "a",
    hint: false, revealed: false, replays: 0, durationMs: 1,
    createdAt: "2026-01-01T00:00:00Z", result: "correct", ruleVersion: 1,
  };
}

describe("空归属判定", () => {
  it.each([
    ["缺失", undefined, true],
    ["空串", "", true],
    ["纯空白", "   ", true],
    ["正常归属", "learner-a", false],
  ])("learnerId %s → 空归属 %s", (_label, learnerId, expected) => {
    expect(isEmptyLearnerId(learnerId as string | undefined)).toBe(expected);
  });
});

describe("分类计数", () => {
  const items = [
    attempt("empty-1"),
    attempt("mine", "learner-a"),
    attempt("empty-2", ""),
    attempt("other", "learner-b"),
    attempt("empty-3", "  "),
  ];

  it("分出空归属与已归属且保持顺序", () => {
    const { empty, assigned } = classifyPendingAttempts(items);
    expect(empty.map((i) => i.id)).toEqual(["empty-1", "empty-2", "empty-3"]);
    expect(assigned.map((i) => i.id)).toEqual(["mine", "other"]);
    expect(emptyLearnerAttempts(items).map((i) => i.id)).toEqual(["empty-1", "empty-2", "empty-3"]);
  });

  it("空列表零行为：分类皆空、不暂停、签名稳定", () => {
    expect(classifyPendingAttempts([])).toEqual({ empty: [], assigned: [] });
    expect(emptyLearnerAttempts([])).toEqual([]);
    expect(shouldPauseForLegacyPending("parent", "learner-a", [])).toBe(false);
    expect(legacyPendingSignature("acct", 3, [])).toBe("acct:3:");
  });

  it("全部已归属时不暂停（同步行为与现状一致）", () => {
    const assigned = [attempt("a", "learner-a"), attempt("b", "learner-b")];
    expect(shouldPauseForLegacyPending("parent", "learner-a", assigned)).toBe(false);
  });
});

describe("暂停条件", () => {
  const items = [attempt("empty-1"), attempt("mine", "learner-a")];

  it("家长模式且作用域有档案、存在空归属 → 暂停", () => {
    expect(shouldPauseForLegacyPending("parent", "learner-a", items)).toBe(true);
  });

  it("学生模式永不暂停（维持现行排除行为，不回填不丢弃）", () => {
    expect(shouldPauseForLegacyPending("student", "learner-a", items)).toBe(false);
    expect(shouldPauseForLegacyPending("student", "", items)).toBe(false);
  });

  it("家长模式但作用域无当前档案（scope.learner 为空）不暂停，与 saveAttempt 回填条件同源", () => {
    expect(shouldPauseForLegacyPending("parent", "", items)).toBe(false);
  });
});

describe("指定档案回填（纯逻辑）", () => {
  it("仅空归属条目改写 learnerId，已归属条目原对象不变", () => {
    const items = [attempt("empty-1"), attempt("mine", "learner-a"), attempt("empty-2", "")];
    const assigned = assignLearnerToAttempts(items, "learner-b");
    expect(assigned.map((i) => [i.id, i.learnerId])).toEqual([
      ["empty-1", "learner-b"],
      ["mine", "learner-a"],
      ["empty-2", "learner-b"],
    ]);
    expect(assigned[1]).toBe(items[1]);
    expect(items[0].learnerId).toBeUndefined();
  });

  it("空列表回填零变化；目标档案为空时拒绝", () => {
    expect(assignLearnerToAttempts([], "learner-b")).toEqual([]);
    expect(() => assignLearnerToAttempts([attempt("e")], "")).toThrow("学习档案");
    expect(() => assignLearnerToAttempts([attempt("e")], "  ")).toThrow("学习档案");
  });
});

describe("丢弃（纯逻辑）", () => {
  it("只移除指定 id，其余条目（含已归属）不受影响", () => {
    const items = [attempt("empty-1"), attempt("mine", "learner-a"), attempt("empty-2")];
    expect(removeAttemptsById(items, ["empty-1", "empty-2"]).map((i) => i.id)).toEqual(["mine"]);
    expect(removeAttemptsById(items, [])).toHaveLength(3);
  });
});

describe("节流签名", () => {
  it("同批条目顺序无关、签名一致；id 集合或代际变化即变化", () => {
    expect(legacyPendingSignature("acct", 1, ["b", "a"])).toBe(legacyPendingSignature("acct", 1, ["a", "b"]));
    expect(legacyPendingSignature("acct", 1, ["a"])).not.toBe(legacyPendingSignature("acct", 1, ["a", "b"]));
    expect(legacyPendingSignature("acct", 1, ["a"])).not.toBe(legacyPendingSignature("acct", 2, ["a"]));
    expect(legacyPendingSignature("acct", 1, ["a"])).not.toBe(legacyPendingSignature("other", 1, ["a"]));
  });
});
