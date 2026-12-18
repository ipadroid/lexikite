import { describe, expect, it } from "vitest";
import {
  APP_ROUTE_PATHS,
  defaultPageForMode,
  parseAppPath,
  pathForPage,
  type AppRouteMode,
} from "./appRoutes";

/**
 * URL 路由纯模型（R14 第三步）：路径 ↔ App 内部中文页面字符串的双向映射。
 * 路径集须与 cmd/api/frontend.go 的 appRoutePaths 白名单一致（Go 侧注释互指）。
 */

const STUDENT_ROUTES: readonly (readonly [string, string])[] = [
  ["/today", "任务"],
  ["/study", "学习"],
  ["/practice", "练习"],
  ["/catalog", "学生教材"],
  ["/progress", "进度"],
];

const PARENT_ROUTES: readonly (readonly [string, string])[] = [
  ["/tasks", "任务"],
  ["/catalog", "教材目录"],
  ["/study", "学习"],
  ["/practice", "练习"],
  ["/cards", "卡片库"],
  ["/library", "公共资料库"],
  ["/audio", "语音库"],
  ["/records", "学习记录"],
  ["/settings", "设置"],
];

describe("pathForPage 页面→路径（按模式）", () => {
  it.each(STUDENT_ROUTES)("%s 学生：pathForPage(%s) = 路径", (path, page) => {
    expect(pathForPage(page, "student")).toBe(path);
  });
  it.each(PARENT_ROUTES)("%s 家长：pathForPage(%s) = 路径", (path, page) => {
    expect(pathForPage(page, "parent")).toBe(path);
  });

  it("模式不允许的内部页返回 undefined（调用方回落默认页）", () => {
    const cases: (readonly [string, AppRouteMode])[] = [
      ["进度", "parent"],
      ["学生教材", "parent"],
      ["教材目录", "student"],
      ["卡片库", "student"],
      ["公共资料库", "student"],
      ["语音库", "student"],
      ["学习记录", "student"],
      ["设置", "student"],
      ["不存在的页面", "parent"],
      ["不存在的页面", "student"],
      ["", "parent"],
      ["", "student"],
    ];
    for (const [page, mode] of cases) {
      expect(pathForPage(page, mode), `${page}/${mode}`).toBeUndefined();
    }
  });
});

describe("parseAppPath 路径→页面（ canonical 输入不纠正）", () => {
  it.each(STUDENT_ROUTES)("%s 学生 → %s 且 corrected=false", (path, page) => {
    expect(parseAppPath(path, "student")).toEqual({ page, path, corrected: false });
  });
  it.each(PARENT_ROUTES)("%s 家长 → %s 且 corrected=false", (path, page) => {
    expect(parseAppPath(path, "parent")).toEqual({ page, path, corrected: false });
  });
});

describe("parseAppPath 根路径默认与默认页口径", () => {
  it("defaultPageForMode：学生「任务」、家长「学习」（与 App 现有初值一致）", () => {
    expect(defaultPageForMode("student")).toBe("任务");
    expect(defaultPageForMode("parent")).toBe("学习");
  });

  it("/ 学生 → 任务并纠正到 /today；家长 → 学习并纠正到 /study", () => {
    expect(parseAppPath("/", "student")).toEqual({ page: "任务", path: "/today", corrected: true });
    expect(parseAppPath("/", "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
  });

  it("空路径同根路径", () => {
    expect(parseAppPath("", "student")).toEqual({ page: "任务", path: "/today", corrected: true });
    expect(parseAppPath("", "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
  });
});

describe("parseAppPath 未知路径与模式不允许路径回落默认页并纠正", () => {
  it.each(["/unknown", "/today/extra", "/admin", "/settings/extra", "/TODAY"])(
    "未知路径 %s 学生回落任务",
    (path) => {
      expect(parseAppPath(path, "student")).toEqual({ page: "任务", path: "/today", corrected: true });
    },
  );
  it.each(["/unknown", "/today/extra", "/admin"])("未知路径 %s 家长回落学习", (path) => {
    expect(parseAppPath(path, "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
  });

  it("模式不允许：家长访问学生路径 /today、/progress 回落学习", () => {
    expect(parseAppPath("/today", "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
    expect(parseAppPath("/progress", "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
  });

  it("模式不允许：学生访问家长路径回落任务（/catalog 学生教材是合法例外）", () => {
    for (const path of ["/tasks", "/cards", "/library", "/audio", "/records", "/settings"]) {
      expect(parseAppPath(path, "student"), path).toEqual({ page: "任务", path: "/today", corrected: true });
    }
    expect(parseAppPath("/catalog", "student")).toEqual({ page: "学生教材", path: "/catalog", corrected: false });
  });
});

describe("parseAppPath trailing slash 归一（同页，corrected=true 供调用方 replaceState 纠正）", () => {
  it("/study/ 家校同页", () => {
    expect(parseAppPath("/study/", "student")).toEqual({ page: "学习", path: "/study", corrected: true });
    expect(parseAppPath("/study/", "parent")).toEqual({ page: "学习", path: "/study", corrected: true });
  });

  it.each([
    ["/today/", "student", "任务", "/today"],
    ["/practice/", "parent", "练习", "/practice"],
    ["/catalog/", "student", "学生教材", "/catalog"],
    ["/catalog/", "parent", "教材目录", "/catalog"],
    ["/settings/", "parent", "设置", "/settings"],
  ] as const)(" %s (%s) → %s 并纠正到 %s", (path, mode, page, canonical) => {
    expect(parseAppPath(path, mode)).toEqual({ page, path: canonical, corrected: true });
  });
});

describe("parseAppPath 考试锁（仅学生、仅 /today 可达）", () => {
  it("锁定时学生非今日页一律回任务并纠正", () => {
    for (const path of ["/study", "/practice", "/catalog", "/progress"]) {
      expect(parseAppPath(path, "student", true), path).toEqual({
        page: "任务",
        path: "/today",
        corrected: true,
      });
    }
  });

  it("锁定时 /today 本身合法不纠正；根路径纠正到 /today", () => {
    expect(parseAppPath("/today", "student", true)).toEqual({ page: "任务", path: "/today", corrected: false });
    expect(parseAppPath("/", "student", true)).toEqual({ page: "任务", path: "/today", corrected: true });
  });

  it("未锁（默认）时学生各页正常可达", () => {
    expect(parseAppPath("/practice", "student")).toEqual({ page: "练习", path: "/practice", corrected: false });
    expect(parseAppPath("/practice", "student", false)).toEqual({
      page: "练习",
      path: "/practice",
      corrected: false,
    });
  });

  it("家长模式忽略锁标志", () => {
    expect(parseAppPath("/cards", "parent", true)).toEqual({ page: "卡片库", path: "/cards", corrected: false });
    expect(parseAppPath("/study", "parent", true)).toEqual({ page: "学习", path: "/study", corrected: false });
  });
});

describe("APP_ROUTE_PATHS 路径集（须与 Go 白名单一致）", () => {
  it("等于全部应用路由（不含根 / 与 /admin）", () => {
    expect([...APP_ROUTE_PATHS].sort()).toEqual(
      [
        "/today",
        "/tasks",
        "/study",
        "/practice",
        "/catalog",
        "/progress",
        "/cards",
        "/library",
        "/audio",
        "/records",
        "/settings",
      ].sort(),
    );
  });
});
