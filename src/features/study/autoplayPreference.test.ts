import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  autoplayPreferenceKey,
  readAutoplay,
  writeAutoplay,
} from "./autoplayPreference";

const store = new Map<string, string>();

beforeEach(() => {
  store.clear();
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: {
      getItem: (key: string) => store.get(key) ?? null,
      setItem: (key: string, value: string) => { store.set(key, value); },
      removeItem: (key: string) => { store.delete(key); },
    },
  });
});

afterEach(() => {
  // @ts-expect-error 测试清理：还原全局 localStorage 定义
  delete globalThis.localStorage;
});

describe("自动播放偏好按 scope 保存", () => {
  it("默认关闭，键包含账号与档案且互不影响", () => {
    expect(readAutoplay("acc-1", "kid-1")).toBe(false);
    expect(autoplayPreferenceKey("acc-1", "kid-1")).not.toBe(
      autoplayPreferenceKey("acc-1", "kid-2"),
    );
    writeAutoplay("acc-1", "kid-1", true);
    expect(readAutoplay("acc-1", "kid-1")).toBe(true);
    expect(readAutoplay("acc-1", "kid-2")).toBe(false);
    expect(readAutoplay("acc-2", "kid-1")).toBe(false);
    writeAutoplay("acc-1", "kid-1", false);
    expect(readAutoplay("acc-1", "kid-1")).toBe(false);
  });

  it("无 scope 值时用 legacy/none 段，不抛错", () => {
    writeAutoplay("", "", true);
    expect(readAutoplay("", "")).toBe(true);
    expect(autoplayPreferenceKey("", "")).toContain("legacy-none");
  });
});
