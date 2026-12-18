import { describe, expect, it } from "vitest";
import {
  DAILY_NEW_WORD_COUNT_RANGE,
  DAILY_REVIEW_LIMIT_RANGE,
  DAILY_SETTINGS_DEFAULTS,
  validateDailyCount,
} from "./DailyPlanSettings";

describe("每日数量设置默认值与范围", () => {
  it("未配置时与改造前现状一致：复习 8 题、新词 5 个", () => {
    expect(DAILY_SETTINGS_DEFAULTS).toEqual({ reviewLimit: 8, newWordCount: 5 });
    expect(DAILY_REVIEW_LIMIT_RANGE).toEqual({ min: 1, max: 50 });
    expect(DAILY_NEW_WORD_COUNT_RANGE).toEqual({ min: 1, max: 30 });
  });
});

describe("validateDailyCount", () => {
  it("复习上限：范围内的整数合法，越界与非整数被拦截", () => {
    expect(validateDailyCount(1, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).toBe("");
    expect(validateDailyCount(12, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).toBe("");
    expect(validateDailyCount(50, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).toBe("");
    expect(validateDailyCount(0, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).not.toBe("");
    expect(validateDailyCount(51, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).not.toBe("");
    expect(validateDailyCount(1.5, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).toContain("整数");
    expect(validateDailyCount(Number.NaN, DAILY_REVIEW_LIMIT_RANGE, "今日复习题数上限")).toContain("整数");
  });

  it("新词个数：范围内的整数合法，越界被拦截", () => {
    expect(validateDailyCount(15, DAILY_NEW_WORD_COUNT_RANGE, "每日新词个数")).toBe("");
    expect(validateDailyCount(30, DAILY_NEW_WORD_COUNT_RANGE, "每日新词个数")).toBe("");
    expect(validateDailyCount(0, DAILY_NEW_WORD_COUNT_RANGE, "每日新词个数")).not.toBe("");
    expect(validateDailyCount(31, DAILY_NEW_WORD_COUNT_RANGE, "每日新词个数")).not.toBe("");
  });
});
