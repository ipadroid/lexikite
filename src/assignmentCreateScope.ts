// 家庭任务创建的出题范围约束（纯函数）：due/mistakes 须按单个学习档案的进度组卷，
// 服务端对多档案提交该范围返回 400；前端在提交前拦截并提示，口径与服务端文案一致。
export type AssignmentCreateScope = "all" | "due" | "mistakes";

export const MULTI_LEARNER_SCOPED_MESSAGE = "到期词和错题练习需分别为每个孩子布置";

// 返回冲突文案（需拦截提交）或 null（可提交）。未选任何档案由其它校验负责，不在此拦截。
export function assignmentScopeConflict(
  scope: AssignmentCreateScope,
  learnerIds: readonly string[],
): string | null {
  if ((scope === "due" || scope === "mistakes") && learnerIds.length > 1) {
    return MULTI_LEARNER_SCOPED_MESSAGE;
  }
  return null;
}
