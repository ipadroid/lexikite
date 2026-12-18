import { describe, expect, it } from "vitest";
import { buildLegacyRestorePayload } from "./legacyRestorePayload";

const backup = {
  version: 1,
  cards: [{ id: "c1" }],
  attempts: [{ id: "a1", learnerId: "" }],
  collections: [{ id: "col1" }],
};

describe("buildLegacyRestorePayload v1 旧备份恢复载荷", () => {
  it("缺省时不传 legacyLearnerId/contentOnly，旧行为逐字不变", () => {
    const payload = buildLegacyRestorePayload(backup, {});
    expect(payload).toEqual(backup);
    expect(payload).not.toHaveProperty("legacyLearnerId");
    expect(payload).not.toHaveProperty("contentOnly");
    // 不传 options 亦然
    expect(buildLegacyRestorePayload(backup)).toEqual(backup);
  });

  it("指定目标档案时同级提交 legacyLearnerId（去空格）", () => {
    const payload = buildLegacyRestorePayload(backup, { legacyLearnerId: " learner-1 " });
    expect(payload).toMatchObject({ ...backup, legacyLearnerId: "learner-1" });
  });

  it("只导入内容时同级提交 contentOnly=true", () => {
    const payload = buildLegacyRestorePayload(backup, { contentOnly: true });
    expect(payload).toMatchObject({ ...backup, contentOnly: true });
  });

  it("空白目标档案与 contentOnly=false 不传字段", () => {
    const payload = buildLegacyRestorePayload(backup, { legacyLearnerId: "  ", contentOnly: false });
    expect(payload).toEqual(backup);
  });

  it("两项可同时提交，且不修改原备份对象", () => {
    const payload = buildLegacyRestorePayload(backup, { legacyLearnerId: "learner-1", contentOnly: true });
    expect(payload).toMatchObject({ legacyLearnerId: "learner-1", contentOnly: true });
    expect(backup).not.toHaveProperty("legacyLearnerId");
    expect(backup).not.toHaveProperty("contentOnly");
  });

  it("备份本身已带同名字段时，显式选项覆盖、缺省时保留原值", () => {
    const withFields = { ...backup, legacyLearnerId: "old", contentOnly: false };
    expect(buildLegacyRestorePayload(withFields, {})).toMatchObject({ legacyLearnerId: "old" });
    expect(buildLegacyRestorePayload(withFields, { legacyLearnerId: "new" })).toMatchObject({ legacyLearnerId: "new" });
  });

  it("非对象备份原样返回（不在上面拼字段）", () => {
    expect(buildLegacyRestorePayload(null, { legacyLearnerId: "x", contentOnly: true })).toBeNull();
    expect(buildLegacyRestorePayload("raw" as never, { contentOnly: true })).toBe("raw");
    const arr = [1, 2];
    expect(buildLegacyRestorePayload(arr as never, { contentOnly: true })).toBe(arr);
  });
});
