import { describe, expect, it } from "vitest";
import {
  canNavigateStudent,
  isStudentFocusSession,
  resolveStudentNavigation,
  studentInternalPage,
  studentPageForInternalPage,
  type StudentFocusInput,
  type StudentPage,
} from "./studentShellModel";

describe("studentPageForInternalPage 旧页→学生入口映射", () => {
  it.each([
    ["任务", "today"],
    ["学生教材", "catalog"],
    ["练习", "practice"],
    ["进度", "progress"],
  ] as const)(" %s → %s", (internal, expected) => {
    expect(studentPageForInternalPage(internal)).toBe(expected);
  });

  it.each(["学习", "教材目录", "卡片库", "学习记录", "设置", "语音库", "公共资料库", ""])(
    "%j 不对应任何学生 Tab（学习为会话面，家长页不可达）",
    (internal) => {
      expect(studentPageForInternalPage(internal)).toBeUndefined();
    },
  );
});

describe("studentInternalPage 学生入口→旧内部页", () => {
  it.each([
    ["today", "任务"],
    ["catalog", "学生教材"],
    ["practice", "练习"],
    ["progress", "进度"],
  ] as const)("%s → %s", (page, expected) => {
    expect(studentInternalPage(page)).toBe(expected);
  });
});

describe("考试锁导航守卫（编程守卫，不只靠 disabled）", () => {
  const targets: StudentPage[] = ["today", "catalog", "practice", "progress"];

  it("未锁时四入口都可达", () => {
    for (const t of targets) expect(canNavigateStudent(t, false)).toBe(true);
  });

  it("锁定时仅今日可达，其余入口编程拒绝", () => {
    expect(canNavigateStudent("today", true)).toBe(true);
    for (const t of targets.filter((x) => x !== "today")) {
      expect(canNavigateStudent(t, true)).toBe(false);
      expect(resolveStudentNavigation(t, true)).toBeNull();
    }
  });

  it("resolveStudentNavigation 未锁时原样通过", () => {
    for (const t of targets) expect(resolveStudentNavigation(t, false)).toBe(t);
  });
});

describe("isStudentFocusSession 专注会话判定", () => {
  const active = {
    sessionMode: "student" as const,
    internalPage: "学习",
    sessionStatus: "active" as const,
    hasCurrentCard: true,
  };

  it("学生＋学习页＋active 会话＋当前卡 → 专注（仅隐藏导航）", () => {
    expect(isStudentFocusSession(active)).toBe(true);
  });

  it("其余任一条件不满足都不专注", () => {
    const cases: [StudentFocusInput, string][] = [
      [{ ...active, sessionMode: "parent" }, "家长模式不专注"],
      [{ ...active, internalPage: "练习" }, "练习页无进行中会话不专注"],
      [{ ...active, internalPage: "任务" }, "今日页无进行中会话不专注"],
      [{ ...active, sessionStatus: "completed" }, "已完成会话不专注"],
      [{ ...active, sessionStatus: "abandoned" }, "已放弃会话不专注"],
      [{ ...active, sessionStatus: undefined }, "无会话状态不专注"],
      [{ ...active, hasCurrentCard: false }, "尚无当前卡（准备中）不专注"],
    ];
    for (const [input, label] of cases) {
      expect(isStudentFocusSession(input), label).toBe(false);
    }
  });

  it("练习会话进行中：练习页（自主/组卷）与任务页（作业/今日复习）专注", () => {
    const base: StudentFocusInput = {
      sessionMode: "student",
      internalPage: "练习",
      hasCurrentCard: false,
    };
    expect(isStudentFocusSession({ ...base, practiceSessionActive: true })).toBe(true);
    expect(isStudentFocusSession({ ...base, internalPage: "任务", practiceSessionActive: true })).toBe(true);
    // 学习会话的旧字段不干扰练习页判定，会话双路互不替代
    expect(
      isStudentFocusSession({ ...base, sessionStatus: "active", hasCurrentCard: true, practiceSessionActive: true }),
    ).toBe(true);
  });

  it("练习会话结束/小结（回调 false 或未报告）后恢复导航", () => {
    const base: StudentFocusInput = {
      sessionMode: "student",
      internalPage: "练习",
      hasCurrentCard: false,
    };
    expect(isStudentFocusSession({ ...base, practiceSessionActive: false })).toBe(false);
    expect(isStudentFocusSession(base)).toBe(false);
    expect(isStudentFocusSession({ ...base, internalPage: "任务" })).toBe(false);
  });

  it("其余内部页即使报告练习会话也不专注（进度/教材等）", () => {
    for (const internalPage of ["进度", "学生教材", "卡片库", ""]) {
      expect(
        isStudentFocusSession({
          sessionMode: "student",
          internalPage,
          hasCurrentCard: false,
          practiceSessionActive: true,
        }),
        internalPage,
      ).toBe(false);
    }
  });

  it("打字练习进行中（TypingPractice 经同一 practiceSessionActive 提升）与其它练习同口径专注", () => {
    // TypingPractice 仅在「练习」页打字模式挂载；开始跟打后以 practiceSessionActive=true
    // 提升到 App，与自主/组卷练习共用同一字段与同一判定，不新增来源分支。
    const typing: StudentFocusInput = {
      sessionMode: "student",
      internalPage: "练习",
      hasCurrentCard: false,
    };
    expect(isStudentFocusSession({ ...typing, practiceSessionActive: true })).toBe(true);
    // 跟打完成/返回选择/卸载后回调 false（或未提升）即恢复导航
    expect(isStudentFocusSession({ ...typing, practiceSessionActive: false })).toBe(false);
    expect(isStudentFocusSession(typing)).toBe(false);
    // 家长端同页不专注（家长端不改变）
    expect(
      isStudentFocusSession({ ...typing, sessionMode: "parent", practiceSessionActive: true }),
    ).toBe(false);
  });

  it("家长模式下练习会话不触发专注", () => {
    expect(
      isStudentFocusSession({
        sessionMode: "parent",
        internalPage: "练习",
        hasCurrentCard: true,
        practiceSessionActive: true,
      }),
    ).toBe(false);
  });

  it("专注判定不放宽考试守卫：锁定时非今日入口仍编程拒绝", () => {
    // 专注仅隐藏导航渲染；守卫优先级不变 —— 即便处于专注状态，锁定下仍仅今日可达。
    expect(canNavigateStudent("practice", true)).toBe(false);
    expect(resolveStudentNavigation("progress", true)).toBeNull();
    expect(canNavigateStudent("today", true)).toBe(true);
  });
});
