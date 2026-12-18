/**
 * 学生双 Shell 的纯导航模型（R09）。
 * 学生入口与 App 内部旧页面字符串的映射集中在此，避免 Shell 组件与 App
 * 各写一份映射表。考试锁守卫在此编程判定：锁定（含状态未知，由 App 侧
 * effectiveExamLocked 并入）时仅今日可达，Shell 的 disabled 只是第二重保险。
 */
export type StudentPage = "today" | "catalog" | "practice" | "progress";

export const STUDENT_PAGES: readonly StudentPage[] = [
  "today",
  "catalog",
  "practice",
  "progress",
];

const INTERNAL_BY_STUDENT_PAGE: Record<StudentPage, string> = {
  today: "任务",
  catalog: "学生教材",
  practice: "练习",
  progress: "进度",
};

const STUDENT_PAGE_BY_INTERNAL: Record<string, StudentPage> = {
  任务: "today",
  学生教材: "catalog",
  练习: "practice",
  进度: "progress",
};

/** App 内部旧页面 → 学生入口；学习（会话面）与家长页不对应任何学生 Tab。 */
export function studentPageForInternalPage(internalPage: string): StudentPage | undefined {
  return STUDENT_PAGE_BY_INTERNAL[internalPage];
}

/** 学生入口 → App 内部旧页面字符串。 */
export function studentInternalPage(page: StudentPage): string {
  return INTERNAL_BY_STUDENT_PAGE[page];
}

/** 编程导航守卫：考试锁定时仅今日可达。 */
export function canNavigateStudent(target: StudentPage, locked: boolean): boolean {
  return !locked || target === "today";
}

/** 通过守卫返回目标本身，被拦截返回 null（调用方据此停留在今日页）。 */
export function resolveStudentNavigation(
  target: StudentPage,
  locked: boolean,
): StudentPage | null {
  return canNavigateStudent(target, locked) ? target : null;
}

export type StudentFocusInput = {
  sessionMode: string;
  internalPage: string;
  sessionStatus?: string;
  hasCurrentCard: boolean;
  /**
   * 练习会话进行中（子组件经回调提升到 App 的可观测状态）：
   * 自主练习（ReviewPractice）/ 组卷（PaperPractice）/ 打字跟打（TypingPractice，
   * 开始跟打且尚有当前单词时提升，完成/返回/卸载时回调 false）在「练习」页，
   * 作业作答与今日复习会话在「任务」页（AssignmentsPage 内部）。
   * 会话结束或进入小结后子组件回调 false，导航随即恢复。
   */
  practiceSessionActive?: boolean;
};

/**
 * 专注模式判定（仅 App 层可观测来源）：
 * - 「学习」页：学生、有限学习会话 active 且已有当前卡（既有口径不变）；
 * - 「练习」/「任务」页：学生且练习会话进行中（有当前待答题目；小结不算进行中）。
 * 专注仅隐藏导航，不卸载业务组件、不丢弃进行中会话；它不改变考试锁定守卫：
 * navigateStudent 的编程守卫在任何模式下仍先行判定（锁定优先级高于专注隐藏的导航语义）。
 */
export function isStudentFocusSession(input: StudentFocusInput): boolean {
  if (input.sessionMode !== "student") return false;
  if (input.internalPage === "学习") {
    return input.sessionStatus === "active" && input.hasCurrentCard;
  }
  if (input.internalPage === "练习" || input.internalPage === "任务") {
    return input.practiceSessionActive === true;
  }
  return false;
}
