/**
 * 任务创建的「同一次创建意图」requestId 复用策略（纯逻辑，无 React 状态）。
 *
 * 服务端以 requestId 为幂等键、并对同键不同 payload 摘要返回 409 冲突：
 * - 同一表单指纹失败重试复用同一 ID，命中服务端幂等返回原任务；
 * - 任一字段在失败后被修改（指纹变化）必须重新生成，否则新 payload 会误送旧 ID
 *   并被服务端当作冲突或错配到旧意图；
 * - 成功或表单关闭后由调用方 reset()，下一次创建视为新意图重新生成。
 * 跟踪器仅记住最近一次意图：指纹改来改去后以最后一次提交的指纹为准。
 */
export type AssignmentCreateRequestIntent = {
  requestId: string;
  fingerprint: string;
};

export type AssignmentCreateRequestTracker = {
  /** 返回该指纹应使用的 requestId；指纹与当前意图不一致时生成新 ID。 */
  idFor: (fingerprint: string) => string;
  /** 结束当前意图（创建成功或表单关闭后调用）。 */
  reset: () => void;
  peek: () => AssignmentCreateRequestIntent | null;
};

export function createAssignmentCreateRequestTracker(
  generateId: () => string = () => crypto.randomUUID(),
): AssignmentCreateRequestTracker {
  let current: AssignmentCreateRequestIntent | null = null;
  return {
    idFor(fingerprint) {
      if (!current || current.fingerprint !== fingerprint) {
        current = { requestId: generateId(), fingerprint };
      }
      return current.requestId;
    },
    reset() {
      current = null;
    },
    peek() {
      return current ? { ...current } : null;
    },
  };
}
