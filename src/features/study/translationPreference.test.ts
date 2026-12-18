import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  readShowTranslation,
  translationPreferenceKey,
  writeShowTranslation,
} from "./translationPreference";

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

describe("翻译偏好按 scope 保存", () => {
  it("键包含账号与档案，同档案切换互不影响", () => {
    expect(translationPreferenceKey("acc-1", "kid-1")).not.toBe(
      translationPreferenceKey("acc-1", "kid-2"),
    );
    expect(translationPreferenceKey("acc-1", "kid-1")).not.toBe(
      translationPreferenceKey("acc-2", "kid-1"),
    );
    writeShowTranslation("acc-1", "kid-1", true);
    expect(readShowTranslation("acc-1", "kid-1")).toBe(true);
    expect(readShowTranslation("acc-1", "kid-2")).toBe(false);
    expect(readShowTranslation("acc-2", "kid-1")).toBe(false);
  });

  it("无 scope 值时回退旧全局键（迁移）", () => {
    store.set("wordy-study-show-translation", "true");
    expect(readShowTranslation("acc-1", "kid-1")).toBe(true);
    // scope 值优先于旧全局键
    writeShowTranslation("acc-1", "kid-1", false);
    expect(readShowTranslation("acc-1", "kid-1")).toBe(false);
  });
});
