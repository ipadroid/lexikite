import { describe, expect, it } from "vitest";
import {
  createStudySession,
  pickNewWordIds,
  practiceCardIdsForSession,
  reconcileStudy,
  stepStudy,
} from "./session";

const NOW = "2026-12-10T08:00:00.000Z";

describe("createStudySession", () => {
  it("冻结卡片 ID 队列并去重，保留原顺序", () => {
    const session = createStudySession("kid-1", "unit-3", ["b", "a", "b", "c", "a"], NOW);
    expect(session.cardIds).toEqual(["b", "a", "c"]);
    expect(session).toMatchObject({
      learnerId: "kid-1",
      collectionId: "unit-3",
      index: 0,
      viewed: [],
      status: "active",
      version: 1,
      droppedIds: [],
    });
    expect(session.id).toBeTruthy();
    expect(session.createdAt).toBe(NOW);
  });

  it("无有效档案时拒绝创建", () => {
    expect(() => createStudySession("", "unit-3", ["a"], NOW)).toThrow();
  });

  it("无卡片时拒绝创建", () => {
    expect(() => createStudySession("kid-1", "unit-3", [], NOW)).toThrow();
    expect(() => createStudySession("kid-1", "unit-3", ["", ""], NOW)).toThrow();
  });
});

describe("stepStudy", () => {
  const start = () => createStudySession("kid-1", "unit-3", ["a", "b", "c"], NOW);

  it("下一张记录已浏览卡片并前进", () => {
    const next = stepStudy(start(), "next", NOW);
    expect(next.index).toBe(1);
    expect(next.viewed).toEqual(["a"]);
    expect(next.status).toBe("active");
  });

  it("上一张不重复纪录浏览且不绕圈", () => {
    const atFirst = stepStudy(start(), "prev", NOW);
    expect(atFirst.index).toBe(0);
    expect(atFirst.viewed).toEqual([]);
    const forward = stepStudy(start(), "next", NOW);
    const back = stepStudy(forward, "prev", NOW);
    expect(back.index).toBe(0);
    expect(back.viewed).toEqual(["a"]);
  });

  it("最后一张下一张完成会话且 viewed 含全部", () => {
    let session = start();
    session = stepStudy(session, "next", NOW);
    session = stepStudy(session, "next", NOW);
    session = stepStudy(session, "next", NOW);
    expect(session.status).toBe("completed");
    expect(session.viewed).toEqual(["a", "b", "c"]);
    expect(session.index).toBe(2);
  });

  it("放弃后状态为 abandoned", () => {
    expect(stepStudy(start(), "abandon", NOW).status).toBe("abandoned");
  });

  it("非 active 会话步进无变化", () => {
    const done = stepStudy({ ...start(), index: 2 }, "next", NOW);
    // start 的 index 被直接设为 2 后 next 完成；再步进应保持原样
    expect(stepStudy(done, "next", NOW)).toEqual(done);
    expect(stepStudy(done, "prev", NOW)).toEqual(done);
    const abandoned = stepStudy(start(), "abandon", NOW);
    expect(stepStudy(abandoned, "next", NOW)).toEqual(abandoned);
  });
});

describe("reconcileStudy 卡片失效协调", () => {
  const start = () => createStudySession("kid-1", "unit-3", ["a", "b", "c", "d"], NOW);

  it("当前卡被删时跳到下一张有效卡", () => {
    const session = { ...start(), index: 1, viewed: ["a"] };
    const result = reconcileStudy(session, new Set(["a", "c", "d"]), NOW);
    expect(result.cardIds).toEqual(["a", "c", "d"]);
    expect(result.index).toBe(1);
    expect(result.cardIds[result.index]).toBe("c");
    expect(result.droppedIds).toEqual(["b"]);
    expect(result.status).toBe("active");
  });

  it("前面卡被删时当前卡索引相应前移且仍为同一张", () => {
    const session = { ...start(), index: 2, viewed: ["a", "b"] };
    const result = reconcileStudy(session, new Set(["b", "c", "d"]), NOW);
    expect(result.cardIds).toEqual(["b", "c", "d"]);
    expect(result.cardIds[result.index]).toBe("c");
    expect(result.droppedIds).toEqual(["a"]);
  });

  it("当前卡被删且其后无有效卡时完成会话", () => {
    const session = { ...start(), index: 3, viewed: ["a", "b", "c"] };
    const result = reconcileStudy(session, new Set(["a", "b", "c"]), NOW);
    expect(result.status).toBe("completed");
    expect(result.cardIds).toEqual(["a", "b", "c"]);
    expect(result.droppedIds).toEqual(["d"]);
  });

  it("全部卡失效时 abandoned 而非伪装完成", () => {
    const result = reconcileStudy(start(), new Set(), NOW);
    expect(result.status).toBe("abandoned");
    expect(result.cardIds).toEqual([]);
    expect(result.droppedIds).toEqual(["a", "b", "c", "d"]);
  });

  it("已结束会话不协调", () => {
    const session = { ...start(), status: "completed" as const };
    expect(reconcileStudy(session, new Set(), NOW)).toEqual(session);
  });
});

describe("会话与练习交接", () => {
  it("practiceCardIdsForSession 只含已浏览且仍有效的卡片并保持队列顺序", () => {
    const session = {
      ...createStudySession("kid-1", "unit-3", ["a", "b", "c", "d"], NOW),
      viewed: ["c", "a"],
    };
    expect(practiceCardIdsForSession(session, new Set(["a", "c", "d"]))).toEqual(["a", "c"]);
  });

  it("pickNewWordIds 跳过已作答与排除卡片并限量", () => {
    const cards = ["a", "b", "c", "d", "e", "f"].map((id) => ({ id }));
    expect(pickNewWordIds(cards, new Set(["a", "c"]), 3)).toEqual(["b", "d", "e"]);
    expect(pickNewWordIds(cards, new Set(), 5, new Set(["a", "b"]))).toEqual(["c", "d", "e", "f"]);
    expect(pickNewWordIds(cards, new Set(), 0)).toEqual([]);
  });
});
