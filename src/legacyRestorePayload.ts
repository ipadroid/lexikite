/**
 * v1 旧备份恢复载荷组装（纯函数）。
 *
 * legacyLearnerId / contentOnly 与备份 JSON 同级提交（见服务端 restoreUser）：
 * - legacyLearnerId 仅对旧备份中 learnerId 为空的作答归属生效；
 * - contentOnly=true 时服务端完全跳过 attempts。
 * 缺省（未选档案、未勾选）时不传该字段，与旧行为逐字一致
 * （服务端缺省即空串 / false）。非对象备份原样返回，不在其上拼字段。
 */
export type LegacyRestoreOptions = {
  legacyLearnerId?: string;
  contentOnly?: boolean;
};

export function buildLegacyRestorePayload<T>(data: T, options: LegacyRestoreOptions = {}): T {
  if (!data || typeof data !== "object" || Array.isArray(data)) return data;
  const payload: Record<string, unknown> = { ...(data as Record<string, unknown>) };
  const learnerId = options.legacyLearnerId?.trim();
  if (learnerId) payload.legacyLearnerId = learnerId;
  if (options.contentOnly) payload.contentOnly = true;
  return payload as T;
}
