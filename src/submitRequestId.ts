/**
 * 其余提交点（组卷创建、模板导入 commit、练习重试）共用的「同一次创建意图」
 * requestId 复用策略：直接复用 assignmentCreateRequest 的跟踪器实现，
 * 本模块只补充各提交点指纹的构造口径（指纹覆盖影响结果的全部 payload 字段）。
 *
 * 服务端均以 requestId 为幂等键：同键同载荷回放原结果，同键异载荷 409。
 * 跟踪器只记住最近一次意图（与 assignmentCreateRequest 一致）：成功后由调用方
 * reset()；意图字段变更后指纹变化自动换新 ID。
 */
import {
  createAssignmentCreateRequestTracker,
  type AssignmentCreateRequestTracker,
} from "./assignmentCreateRequest";

export type SubmitRequestTracker = AssignmentCreateRequestTracker;

export const createSubmitRequestTracker = createAssignmentCreateRequestTracker;

/** 组卷创建指纹：覆盖 config、题目选择与 previewHash（previewHash 本身已含卡片快照摘要）。 */
export function paperCreateFingerprint(
  config: unknown,
  questions: readonly { cardId: string; mode: string }[],
  previewHash: string,
): string {
  return JSON.stringify({ config, questions, previewHash });
}

/**
 * 模板导入指纹：只覆盖文件内容与导入参数，与后端 import commit 的 digest 口径一致
 * （排除 requestId 与 previewHash）。已提交后重新预览得到的新 previewHash 与原计划不同，
 * 但同文件重提交应复用同一 requestId 命中后端回执回放原结果。
 */
export function importCommitFingerprint(input: {
  format: string;
  data: string;
  target: string;
  collectionId: string;
  duplicatePolicy: string;
}): string {
  return JSON.stringify({
    format: input.format,
    data: input.data,
    target: input.target,
    collectionId: input.collectionId,
    duplicatePolicy: input.duplicatePolicy,
  });
}

/** 练习重试指纹：重试请求只携带 requestId，意图由路径中的原 run 决定。 */
export function practiceRetryFingerprint(runId: string): string {
  return JSON.stringify({ runId });
}
