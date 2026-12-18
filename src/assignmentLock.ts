// 考试锁判定（纯函数）：仅当某测验任务的主 run 正在进行时锁定导航。
// 普通任务进行中不锁；任务撤回后不锁；主 run 完成后错题重练不自动锁导航。
// 本判定只用于前端导航策略，服务端仍是作答规则的权威校验方。
export type LockTarget = {
  learnerId: string;
  status: string;
  runId?: string;
  completedAt?: string;
};

export type LockAssignment = {
  id: string;
  withdrawn?: boolean;
  examMode?: boolean;
  targets: readonly LockTarget[];
};

export type LockSession = {
  assignment: LockAssignment;
  run: { retryOf?: string; question?: unknown };
} | undefined;

function targetMainRunInProgress(target: LockTarget): boolean {
  if (target.status === "in_progress") return true;
  // 服务端超期优先返回 overdue；若主 run 已开始（有 runId）且未完成，
  // 任务仍可继续作答，不能仅因 overdue 解锁。未开始的 overdue 不锁。
  if (target.status === "overdue" && target.runId && !target.completedAt) return true;
  return false;
}

export function isExamLocked(
  items: readonly LockAssignment[],
  learnerId: string,
): boolean {
  if (!learnerId) return false;
  return items.some(
    (item) =>
      item.examMode === true &&
      !item.withdrawn &&
      item.targets.some(
        (target) =>
          target.learnerId === learnerId && targetMainRunInProgress(target),
      ),
  );
}

// 正在作答的主 run 是否属于测验：仅测验主 run（非错题重练、尚有题目）锁定。
export function isMainExamSessionLocked(session: LockSession): boolean {
  return Boolean(
    session &&
      session.assignment.examMode === true &&
      !session.assignment.withdrawn &&
      !session.run.retryOf &&
      session.run.question,
  );
}
