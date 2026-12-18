import { describe, expect, it } from "vitest";
import {
  buildMailRecordsQuery,
  createDefaultMailRecordFilters,
  defaultMailRecordDateRange,
  formatMailActorSummary,
  formatMailDuration,
  mailStatusHint,
  mailStatusLabel,
  mailTypeLabel,
} from "./mailRecords";

describe("mailRecords helpers", () => {
  it("默认生成最近 7 天自然日范围（含今天）", () => {
    const now = new Date(2026, 11, 4, 15, 30, 0);
    expect(defaultMailRecordDateRange(now)).toEqual({
      fromDate: "2026-11-28",
      toDate: "2026-12-04",
    });
  });

  it("构建查询参数时包含日期边界、类型、状态、搜索词和分页", () => {
    const filters = {
      ...createDefaultMailRecordFilters(new Date(2026, 11, 4, 10, 0, 0)),
      type: "password_reset" as const,
      status: "uncertain" as const,
      q: "  user@example.com  ",
    };
    const params = buildMailRecordsQuery(filters, 2, 20);
    expect(params.get("type")).toBe("password_reset");
    expect(params.get("status")).toBe("uncertain");
    expect(params.get("q")).toBe("user@example.com");
    expect(params.get("page")).toBe("2");
    expect(params.get("pageSize")).toBe("20");
    expect(params.get("from")).toMatch(/Z$/);
    expect(params.get("to")).toMatch(/\.999999999Z$/);
    expect(Date.parse(params.get("from")!)).toBeLessThan(Date.parse(params.get("to")!));
  });

  it("明确区分 SMTP 已接收与收件箱送达语义", () => {
    expect(mailStatusLabel("accepted")).toBe("SMTP 已接收");
    expect(mailStatusLabel("accepted")).not.toContain("送达");
    expect(mailStatusHint("accepted")).toContain("不代表邮件已送达收件箱");
    expect(mailStatusLabel("failed")).toBe("发送失败");
    expect(mailStatusLabel("uncertain")).toBe("结果不确定");
    expect(mailTypeLabel("admin_test")).toBe("测试验证码");
    expect(mailTypeLabel("password_reset")).toBe("密码重置");
  });

  it("格式化耗时与关联账号摘要", () => {
    expect(formatMailDuration(85)).toBe("85 ms");
    expect(formatMailDuration(1450)).toBe("1.45 s");
    expect(
      formatMailActorSummary({
        actorType: "platform_admin",
        actorUsername: "ops",
        actorDisplayName: "运维",
      }),
    ).toBe("平台管理员：运维 (@ops)");
    expect(
      formatMailActorSummary({
        actorType: "family_user",
        actorUsername: "parent_a",
      }),
    ).toBe("家庭账号：@parent_a");
  });
});
