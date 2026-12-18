import { describe, expect, it } from "vitest";
import {
  createSubmitRequestTracker,
  importCommitFingerprint,
  paperCreateFingerprint,
  practiceRetryFingerprint,
} from "./submitRequestId";

function counterIds() {
  let n = 0;
  return () => `req-${++n}`;
}

const paperConfig = {
  title: "组卷练习", collectionId: "col-1", scope: "all", selection: "manual",
  cardIds: ["card-1"], counts: { translate: 1 },
};
const paperQuestions = [{ cardId: "card-1", mode: "translate" }];

describe("submitRequestId 指纹构造", () => {
  it("组卷创建指纹覆盖 config、题目与 previewHash 任一变化", () => {
    const base = paperCreateFingerprint(paperConfig, paperQuestions, "hash-A");
    expect(paperCreateFingerprint({ ...paperConfig }, [...paperQuestions], "hash-A")).toBe(base);
    expect(paperCreateFingerprint({ ...paperConfig, title: "改名" }, paperQuestions, "hash-A")).not.toBe(base);
    expect(paperCreateFingerprint(paperConfig, [{ cardId: "card-2", mode: "translate" }], "hash-A")).not.toBe(base);
    expect(paperCreateFingerprint(paperConfig, [{ cardId: "card-1", mode: "dictation" }], "hash-A")).not.toBe(base);
    expect(paperCreateFingerprint(paperConfig, paperQuestions, "hash-B")).not.toBe(base);
  });

  it("模板导入指纹只覆盖文件与导入参数，与后端 digest 口径一致（排除 previewHash/requestId）", () => {
    const input = { format: "csv", data: "base64data", target: "personal", collectionId: "", duplicatePolicy: "keep" };
    const base = importCommitFingerprint(input);
    expect(importCommitFingerprint({ ...input })).toBe(base);
    expect(importCommitFingerprint({ ...input, data: "other" })).not.toBe(base);
    expect(importCommitFingerprint({ ...input, collectionId: "col-1" })).not.toBe(base);
    expect(importCommitFingerprint({ ...input, duplicatePolicy: "overwrite" })).not.toBe(base);
    expect(importCommitFingerprint({ ...input, target: "public" })).not.toBe(base);
    expect(importCommitFingerprint({ ...input, format: "xlsx" })).not.toBe(base);
  });

  it("练习重试指纹绑定原 run id", () => {
    expect(practiceRetryFingerprint("run-A")).toBe(practiceRetryFingerprint("run-A"));
    expect(practiceRetryFingerprint("run-B")).not.toBe(practiceRetryFingerprint("run-A"));
  });
});

describe("submitRequestTracker 同一次意图复用语义（组卷/导入/重练共用）", () => {
  it.each([
    ["组卷创建", () => paperCreateFingerprint(paperConfig, paperQuestions, "hash-A"),
      () => paperCreateFingerprint(paperConfig, paperQuestions, "hash-B")],
    ["模板导入", () => importCommitFingerprint({ format: "csv", data: "d", target: "personal", collectionId: "", duplicatePolicy: "keep" }),
      () => importCommitFingerprint({ format: "csv", data: "d2", target: "personal", collectionId: "", duplicatePolicy: "keep" })],
    ["练习重试", () => practiceRetryFingerprint("run-A"), () => practiceRetryFingerprint("run-B")],
  ])("%s：同指纹复用、指纹变更换新、成功 reset 后换新", (_name, sameFp, diffFp) => {
    const tracker = createSubmitRequestTracker(counterIds());
    const fingerprint = sameFp();
    const first = tracker.idFor(fingerprint);
    // 失败重试（同指纹）复用同一 ID
    expect(tracker.idFor(fingerprint)).toBe(first);
    // 意图变更（指纹变化）重新生成
    const second = tracker.idFor(diffFp());
    expect(second).not.toBe(first);
    // 成功后重置：即便指纹回到原值也视为新意图
    tracker.reset();
    expect(tracker.idFor(fingerprint)).not.toBe(first);
    expect(tracker.peek()?.requestId).toBe(tracker.idFor(fingerprint));
  });
});
