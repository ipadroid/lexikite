/**
 * 学生今日首页主行动决策（纯函数）。数据缺失/加载失败由视图层以 skeleton/重试呈现，
 * 不得把未知量当作零传入本函数。
 */
export type TodayAction =
  | "resume-exam"
  | "resume-study"
  | "assignment"
  | "review"
  | "new-words"
  | "done"
  | "no-content";

export type TodayInput = {
  examRun: boolean;
  resumeStudy: boolean;
  pendingAssignments: number;
  dueReview: number;
  newWords: number;
  hasContent: boolean;
};

export function todayPrimary(x: TodayInput): TodayAction {
  if (x.examRun) return "resume-exam";
  if (x.resumeStudy) return "resume-study";
  if (x.pendingAssignments > 0) return "assignment";
  if (x.dueReview > 0) return "review";
  if (x.newWords > 0) return "new-words";
  return x.hasContent ? "done" : "no-content";
}

/** 结构接口兼容任务列表项：只统计当前档案未完成且未撤回的目标。 */
export type TodayAssignmentLike = {
  withdrawn?: boolean;
  targets: readonly { learnerId: string; status: string }[];
};

const UNFINISHED = new Set(["pending", "in_progress", "overdue"]);

export function pendingAssignmentCount(
  items: readonly TodayAssignmentLike[],
  learnerId: string,
): number {
  if (!learnerId) return 0;
  return items.filter(
    (item) =>
      !item.withdrawn &&
      item.targets.some(
        (target) => target.learnerId === learnerId && UNFINISHED.has(target.status),
      ),
  ).length;
}
