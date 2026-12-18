import { describe, expect, it } from "vitest";
import { createAssignmentCreateRequestTracker } from "./assignmentCreateRequest";

function counterIds() {
  let n = 0;
  return () => `req-${++n}`;
}

describe("assignmentCreateRequestTracker 创建意图 requestId 复用", () => {
  it("同一次意图失败重试复用同一 ID（同指纹）", () => {
    const tracker = createAssignmentCreateRequestTracker(counterIds());
    const fp = "payload-A";
    const first = tracker.idFor(fp);
    expect(tracker.idFor(fp)).toBe(first);
    expect(tracker.idFor(fp)).toBe(first);
  });

  it("字段修改后指纹变化则重新生成，不把新 payload 误送旧 ID", () => {
    const tracker = createAssignmentCreateRequestTracker(counterIds());
    const first = tracker.idFor("payload-A");
    const second = tracker.idFor("payload-B");
    expect(second).not.toBe(first);
    // 改回原指纹也按新意图处理（仅记住最近一次意图）
    expect(tracker.idFor("payload-A")).not.toBe(first);
    expect(tracker.idFor("payload-A")).not.toBe(second);
  });

  it("reset 后同指纹也重新生成（成功或表单关闭后重置）", () => {
    const tracker = createAssignmentCreateRequestTracker(counterIds());
    const first = tracker.idFor("payload-A");
    tracker.reset();
    expect(tracker.idFor("payload-A")).not.toBe(first);
  });

  it("peek 反映当前意图，reset 后为空", () => {
    const tracker = createAssignmentCreateRequestTracker(counterIds());
    expect(tracker.peek()).toBeNull();
    const id = tracker.idFor("payload-A");
    expect(tracker.peek()).toEqual({ requestId: id, fingerprint: "payload-A" });
    tracker.reset();
    expect(tracker.peek()).toBeNull();
  });
});
