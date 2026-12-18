import { describe, expect, it } from "vitest";
import {
  countAttemptsToday,
  dateKeyInTimeZone,
  localDateBoundToISO,
} from "./localDate";

describe("localDateBoundToISO 本地日期边界", () => {
  it("起始边界为本地当日 00:00:00.000", () => {
    const iso = localDateBoundToISO("2026-12-04", false);
    const d = new Date(iso);
    expect([d.getFullYear(), d.getMonth(), d.getDate()]).toEqual([2026, 11, 4]);
    expect([d.getHours(), d.getMinutes(), d.getSeconds(), d.getMilliseconds()]).toEqual([0, 0, 0, 0]);
  });

  it("结束边界为本地当日 23:59:59 且保留 9 位小数秒", () => {
    const iso = localDateBoundToISO("2026-12-04", true);
    expect(iso.endsWith("999999999Z")).toBe(true);
    const d = new Date(iso.slice(0, -6) + "999Z");
    expect([d.getFullYear(), d.getMonth(), d.getDate()]).toEqual([2026, 11, 4]);
    expect([d.getHours(), d.getMinutes(), d.getSeconds(), d.getMilliseconds()]).toEqual([23, 59, 59, 999]);
  });

  it.each(["", "2026/12/04", "2026-12", "abcd-ef-gh", "  "])("非法日期文本 %j 返回空串", (bad) => {
    expect(localDateBoundToISO(bad, false)).toBe("");
    expect(localDateBoundToISO(bad, true)).toBe("");
  });
});

describe("dateKeyInTimeZone 时区日期键", () => {
  it.each([
    // 上海比 UTC 快 8 小时：UTC 16:30 已是次日凌晨（上海）
    ["2026-12-04T16:30:00Z", "Asia/Shanghai", "2026-12-05"],
    ["2026-12-04T15:59:59Z", "Asia/Shanghai", "2026-12-04"],
    ["2026-12-04T16:00:00Z", "Asia/Shanghai", "2026-12-05"],
    // 纽约比 UTC 慢 5 小时（EST）：UTC 凌晨仍是前一天
    ["2026-01-01T04:00:00Z", "America/New_York", "2025-12-31"],
    ["2026-01-01T05:00:00Z", "America/New_York", "2026-01-01"],
    // DST 春季拨快（2026-03-08 美东 02:00→03:00，07:00Z 起为 EDT UTC-4）：拨点前后同为 03-08
    ["2026-03-08T06:30:00Z", "America/New_York", "2026-03-08"], // EST 01:30
    ["2026-03-08T07:30:00Z", "America/New_York", "2026-03-08"], // EDT 03:30
    ["2026-03-08T04:30:00Z", "America/New_York", "2026-03-07"], // EST 前一天 23:30
    // DST 秋季拨慢（2026-11-01 美东 02:00→01:00，06:00Z 起为 EST UTC-5）：重复小时同日
    ["2026-11-01T05:30:00Z", "America/New_York", "2026-11-01"], // EDT 01:30（第一次）
    ["2026-11-01T06:30:00Z", "America/New_York", "2026-11-01"], // EST 01:30（第二次）
    ["2026-11-01T04:30:00Z", "America/New_York", "2026-11-01"], // EDT 00:30
    ["2026-11-01T03:30:00Z", "America/New_York", "2026-10-31"], // EDT 前一天 23:30
  ] as const)(" %s @ %s → %s", (input, tz, expected) => {
    expect(dateKeyInTimeZone(input, tz)).toBe(expected);
  });

  it("接受时间戳与 Date 入参", () => {
    const ts = Date.parse("2026-12-04T16:30:00Z");
    expect(dateKeyInTimeZone(ts, "Asia/Shanghai")).toBe("2026-12-05");
    expect(dateKeyInTimeZone(new Date(ts), "Asia/Shanghai")).toBe("2026-12-05");
  });

  it("非法时间戳返回空串，非法时区回退浏览器本地时区不抛错", () => {
    expect(dateKeyInTimeZone("not-a-date", "Asia/Shanghai")).toBe("");
    expect(dateKeyInTimeZone(Number.NaN, "Asia/Shanghai")).toBe("");
    const local = dateKeyInTimeZone("2026-12-04T16:30:00Z", undefined);
    // 本地日期键至少为合法 YYYY-MM-DD 形态
    expect(local).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(() => dateKeyInTimeZone("2026-12-04T16:30:00Z", "Not/AZone")).not.toThrow();
    expect(dateKeyInTimeZone("2026-12-04T16:30:00Z", "Not/AZone")).toBe(local);
  });
});

describe("countAttemptsToday 按服务端时区算今日完成", () => {
  const attempts = [
    { createdAt: "2026-12-04T16:30:00Z" }, // 上海 12-05 00:30
    { createdAt: "2026-12-05T02:00:00Z" }, // 上海 12-05 10:00
    { createdAt: "2026-12-04T15:00:00Z" }, // 上海 12-04 23:00
    { createdAt: "bogus" },
  ];

  it("now 在上海为 12-05 时只计上海当日两条", () => {
    const now = Date.parse("2026-12-04T17:00:00Z"); // 上海 12-05 01:00
    expect(countAttemptsToday(attempts, now, "Asia/Shanghai")).toBe(2);
  });

  it("now 在纽约仍为 12-04 时按纽约当日计数", () => {
    const now = Date.parse("2026-12-05T04:00:00Z"); // NY 12-04 23:00 EST
    expect(countAttemptsToday(attempts, now, "America/New_York")).toBe(3);
  });

  it("空列表与全非法时间戳为 0", () => {
    expect(countAttemptsToday([], Date.now(), "Asia/Shanghai")).toBe(0);
    expect(countAttemptsToday([{ createdAt: "x" }], Date.now(), "Asia/Shanghai")).toBe(0);
  });
});
