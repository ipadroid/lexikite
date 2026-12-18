import {
  acknowledge, acknowledgeV2, all, api, APIError, applyLegacyPendingResolutions, applySyncChangesPage, captureScope,
  clearSyncV2Scope, getSyncCursor, getSyncVersion, isCurrentScope, learnerID, mergeRemote,
  post, putRecords, savePending, savePendingBatch, saveSyncCursor, setSyncVersion, StaleScopeError,
  type DataScope, type SyncChangeItem,
} from "./db";
import {
  assignLearnerToAttempts, emptyLearnerAttempts, shouldPauseForLegacyPending,
} from "./legacyPending";
import { validateCollectionLabels } from "./collectionLabels";
import type { StudySession, StudySessionEvent } from "./features/study/session";
import type { Attempt, Card, Collection } from "./types";

const queues = [
  ["pendingCollections", "collections", "/collections"],
  ["pendingCards", "cards", "/cards"],
  ["pendingAttempts", "attempts", "/attempts"],
] as const;
type Queue = typeof queues[number];
type RecordValue = Card | Collection | Attempt;
export type SyncFailure = {
  queue: Queue;
  item: RecordValue;
  message: string;
  // 仅 v2 CAS 冲突（cards/collections）填充：服务端当前版本与记录体（记录体可能缺失，走拉取回退）。
  conflict?: { serverVersion: number; serverRecord?: RecordValue };
};
export type SyncResult = { failures: SyncFailure[]; changed: boolean };

/**
 * R02 遗留：家长模式同步前发现空归属 pending attempts 时抛出（sync 入口拦截）。
 * pending 原样保留、不推送、不 ack、不丢数据；由 App 层弹窗让家长指定档案或丢弃，
 * 处理后重新同步即走正常推送/CAS/ack 流程。ids 为本批空归属条目 id（节流与计数用）。
 */
export class LegacyPendingConfirmationRequired extends Error {
  constructor(readonly ids: string[]) {
    super(`有 ${ids.length} 条历史答题记录尚未确认归属`);
    this.name = "LegacyPendingConfirmationRequired";
  }
}

/** 列出本地 pending attempts 中的空归属条目（学生模式仅供状态提示，不做回填/丢弃）。 */
export async function listEmptyLearnerPendingAttempts(
  scope: DataScope = captureScope(),
): Promise<Attempt[]> {
  const items = await all<Attempt>("pendingAttempts", scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  return emptyLearnerAttempts(items);
}

/**
 * 家长确认后指定档案回填：仅空归属条目改写 learnerId（pending 与本地副本同事务），
 * 已归属条目不受影响；返回回填后的空归属条目供调用方确认，推送仍由下一次 sync 正常完成。
 */
export async function resolveLegacyPendingAttempts(
  targetLearnerId: string,
  scope: DataScope = captureScope(),
): Promise<Attempt[]> {
  if (scope.mode !== "parent") throw new Error("仅家长模式可以确认历史记录归属");
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const items = await all<Attempt>("pendingAttempts", scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const empty = emptyLearnerAttempts(items);
  const assigned = assignLearnerToAttempts(empty, targetLearnerId);
  await applyLegacyPendingResolutions(assigned.map((item) => ({ id: item.id, learnerId: item.learnerId })), scope);
  return assigned;
}

/** 家长确认丢弃：仅从 pending 队列移除空归属条目（不再推送），本地 attempts 副本保留不删。 */
export async function discardLegacyPendingAttempts(
  scope: DataScope = captureScope(),
): Promise<Attempt[]> {
  if (scope.mode !== "parent") throw new Error("仅家长模式可以丢弃历史记录");
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const items = await all<Attempt>("pendingAttempts", scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const empty = emptyLearnerAttempts(items);
  await applyLegacyPendingResolutions(empty.map((item) => ({ id: item.id })), scope);
  return empty;
}

function normalizeCollectionForSave(collection: Collection): Collection {
  if (!collection.name.trim()) throw new Error("请输入卡片库名称");
  if (collection.labels === undefined) return collection;
  const validated = validateCollectionLabels(collection.labels);
  if (validated.error) throw new Error(validated.error);
  return { ...collection, labels: validated.labels };
}

export function saveCollection(collection: Collection) {
  const normalized = normalizeCollectionForSave(collection);
  return savePending("pendingCollections", "collections", normalized, captureScope());
}

export function saveCollections(collections: Collection[]) {
  const normalized = collections.map(normalizeCollectionForSave);
  return savePendingBatch("pendingCollections", "collections", normalized, captureScope());
}

export function saveCard(card: Card) {
  const bytes = new TextEncoder();
  if (!card.word.trim() || !card.meaning.trim()) throw new Error("请填写英文和中文");
  if (bytes.encode(card.meaning).length > 1000 || bytes.encode(card.translation).length > 1000)
    throw new Error("中文或例句译文过长，请缩短后保存");
  const answers = card.answers ?? [];
  if (answers.length > 20 || answers.some(answer => Array.from(answer).length > 300))
    throw new Error("其他答案最多 20 条，每条不超过 300 字符");
  return savePending("pendingCards", "cards", card, captureScope());
}
export function saveAttempt(attempt: Attempt) {
  if (new TextEncoder().encode(attempt.answer).length > 2000) throw new Error("答案过长，请缩短后提交");
  const scope = captureScope();
  if (attempt.learnerId && scope.learner && attempt.learnerId !== scope.learner)
    throw new Error("答题记录属于其他学习档案，已拒绝保存");
  const record: Attempt = !attempt.learnerId && scope.learner ? { ...attempt, learnerId: scope.learner } : attempt;
  return savePending("pendingAttempts", "attempts", record, scope);
}

/**
 * 学习会话本地持久化（R07）：会话与事件在单个事务内原子写入，按账号数据库隔离并校验 learnerId 归属；
 * 不进入同步队列、不写 attempts，不改变既有 scope 同步语义。
 */
export function saveStudySession(
  session: StudySession,
  event?: StudySessionEvent,
  scope: DataScope = captureScope(),
) {
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  if (scope.learner && session.learnerId !== scope.learner)
    throw new Error("学习会话属于其他学习档案，已拒绝保存");
  if (event && event.sessionId !== session.id)
    throw new Error("学习会话事件与会话不匹配，已拒绝保存");
  return putRecords(
    [
      { store: "studySessions", value: session },
      ...(event ? [{ store: "studySessionEvents" as const, value: event }] : []),
    ],
    scope,
  );
}

export async function listStudySessions(
  scope: DataScope = captureScope(),
): Promise<StudySession[]> {
  const sessions = await all<StudySession>("studySessions", scope);
  if (!scope.learner) return sessions;
  return sessions.filter((session) => session.learnerId === scope.learner);
}

/** 当前 scope 下最近更新的未完成学习会话（恢复用）；无则 undefined。 */
export async function findActiveStudySession(
  scope: DataScope = captureScope(),
): Promise<StudySession | undefined> {
  const sessions = await listStudySessions(scope);
  return sessions
    .filter((session) => session.status === "active")
    .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))[0];
}

export async function listAttemptsForLearner(
  targetLearnerId = learnerID(),
  scope: DataScope = captureScope(),
): Promise<Attempt[]> {
  const attempts = await all<Attempt>("attempts", scope);
  if (!targetLearnerId) return attempts;
  return attempts.filter(item => item.learnerId === targetLearnerId);
}

type ActiveSync = {
  scope: DataScope;
  promise: Promise<SyncResult>;
  queuedFresh?: Promise<SyncResult>;
};
let currentSync: ActiveSync | undefined;
let lastPull: { epoch: number; revision: number } | undefined;

export function sync(fresh = false): Promise<SyncResult> {
  const scope = captureScope();
  const active = currentSync;
  if (!active) return startSync(scope, fresh);
  if (active.scope.epoch === scope.epoch) {
    if (!fresh) return active.promise;
    // 同一 scope 的多个 fresh 请求共享同一次“等当前批次结束后重跑”，不重复执行。
    active.queuedFresh ??= active.promise.then(
      () => continueSync(scope),
      () => continueSync(scope),
    );
    return active.queuedFresh;
  }
  // scope 已切换：不复用旧 promise；等旧批次因过期校验收敛后再以新 scope 启动自己的批次。
  return active.promise.then(
    () => continueSync(scope, fresh),
    () => continueSync(scope, fresh),
  );
}

function continueSync(scope: DataScope, fresh = true): Promise<SyncResult> {
  if (!isCurrentScope(scope)) return Promise.reject(new StaleScopeError());
  const active = currentSync;
  if (active && active.scope.epoch === scope.epoch) {
    if (!fresh) return active.promise;
    active.queuedFresh ??= active.promise.then(
      () => continueSync(scope),
      () => continueSync(scope),
    );
    return active.queuedFresh;
  }
  return startSync(scope, fresh);
}

function startSync(scope: DataScope, fresh: boolean): Promise<SyncResult> {
  const promise = runScopedSync(scope, fresh).finally(() => {
    if (currentSync?.promise === promise) currentSync = undefined;
  });
  currentSync = { scope, promise };
  return promise;
}

async function runScopedSync(scope: DataScope, fresh: boolean): Promise<SyncResult> {
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  // R02 遗留拦截（同步入口，保证 App 与各处直调 sync() 都绕不过）：家长模式且当前
  // 作用域有档案时，若 pending attempts 含空归属条目，本轮整轮暂停（不推送、不拉取、
  // 不 ack），pending 原样保留待家长在确认 UI 中指定档案/丢弃；无空归属时下文逐字不变。
  // 学生模式不进入此拦截，维持其现行过滤排除（空归属条目留队待家长处理）。
  if (scope.mode === "parent" && scope.learner) {
    const pendingAttempts = await all<Attempt>("pendingAttempts", scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    if (shouldPauseForLegacyPending(scope.mode, scope.learner, pendingAttempts)) {
      throw new LegacyPendingConfirmationRequired(emptyLearnerAttempts(pendingAttempts).map((item) => item.id));
    }
  }
  // R13 v2 协商：先取 meta（同时捕获首次快照的 watermark）。meta 不可用（404/
  // 响应形状不合协议）整程回退 v1；401 与 scope 过期不回退、直接上抛。
  let meta: SyncV2Meta | undefined;
  try {
    const raw = await api<unknown>("/sync/v2/meta", {}, scope);
    if (isSyncV2Meta(raw)) meta = raw;
  } catch (error) {
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    if (error instanceof APIError && error.status === 401) throw error;
    meta = undefined;
  }
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  return meta ? runSyncV2(scope, meta) : runSyncV1(scope, fresh);
}

/** v1 全量路径逐字保留（meta 不可用时的整程回退）。 */
async function runSyncV1(scope: DataScope, fresh: boolean): Promise<SyncResult> {
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const failures: SyncFailure[] = [];
  let changed = false;
  for (const queue of queues) {
    const [pending, target, path] = queue;
    if (scope.mode === "student" && pending !== "pendingAttempts") continue;
    const items = await all<RecordValue>(pending, scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    for (const item of items) {
      if (
        scope.mode === "student" &&
        pending === "pendingAttempts" &&
        (item as Attempt).learnerId !== scope.learner
      ) continue;
      try {
        const saved = await post<RecordValue>(path, item, undefined, scope);
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        await acknowledge(pending, target, item, saved, scope);
        changed = true;
      } catch (error) {
        // scope 过期（含请求被中止）优先于业务失败：不 ack、不丢弃，pending 保留待幂等重试。
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        if (!(error instanceof APIError) || ![400, 403, 409, 422].includes(error.status)) throw error;
        failures.push({ queue, item, message: error.message });
      }
    }
  }
  const { revision } = await api<{ revision: number }>("/sync-revision", {}, scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  if (fresh || revision === undefined || lastPull?.epoch !== scope.epoch || lastPull.revision !== revision) {
    const snapshots = await Promise.all(queues.map(([, , path]) => api<RecordValue[]>(path, {}, scope)));
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    for (let index = 0; index < queues.length; index++) {
      const [pending, target] = queues[index];
      await mergeRemote(pending, target, snapshots[index], scope);
      if (!isCurrentScope(scope)) throw new StaleScopeError();
    }
    // Read the revision before the snapshot so concurrent changes will be pulled on the next round.
    lastPull = { epoch: scope.epoch, revision };
    changed = true;
  }
  return { failures, changed };
}

// --- R13 v2 增量协议 ---

type SyncV2Meta = { watermark: number; cursor: string; protocolVersion?: number };
type SyncV2Mutation = {
  mutationId: string;
  kind: string;
  id: string;
  baseVersion: number;
  op: string;
  body: RecordValue;
};
type SyncV2Result = {
  mutationId: string;
  status: string;
  version?: number;
  serverVersion?: number;
  serverRecord?: RecordValue;
  op?: string;
  record?: RecordValue;
  message?: string;
};
type SyncV2Changes = { items: SyncChangeItem[]; nextCursor: string; hasMore: boolean; watermark: number };

function isSyncV2Meta(value: unknown): value is SyncV2Meta {
  if (!value || typeof value !== "object") return false;
  const meta = value as Record<string, unknown>;
  return (
    typeof meta.watermark === "number" && Number.isFinite(meta.watermark) && meta.watermark >= 0 &&
    typeof meta.cursor === "string" && meta.cursor.length > 0 &&
    (meta.protocolVersion === undefined || meta.protocolVersion === 2)
  );
}

function stableStringify(value: unknown): string {
  if (value === null || typeof value !== "object") return JSON.stringify(value) ?? "null";
  if (Array.isArray(value)) return `[${value.map(stableStringify).join(",")}]`;
  const entries = Object.entries(value as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return `{${entries.map(([k, v]) => `${JSON.stringify(k)}:${stableStringify(v)}`).join(",")}}`;
}

function fallbackHash(text: string): string {
  // 无 crypto.subtle 的环境回退：双 FNV-1a 64-bit 拼接，仍满足重启/重推确定性。
  const seeds = [0xcbf29ce484222325n, 0x84222325cbf29ce4n];
  return seeds.map(seed => {
    let hash = seed;
    for (let i = 0; i < text.length; i++) {
      hash ^= BigInt(text.charCodeAt(i));
      hash = (hash * 0x100000001b3n) & 0xffffffffffffffffn;
    }
    return hash.toString(16).padStart(16, "0");
  }).join("");
}

async function contentHash(text: string): Promise<string> {
  const subtle = globalThis.crypto?.subtle;
  if (subtle) {
    const digest = await subtle.digest("SHA-256", new TextEncoder().encode(text));
    return [...new Uint8Array(digest)].map(b => b.toString(16).padStart(2, "0")).join("");
  }
  return fallbackHash(text);
}

/**
 * 确定性 mutationId：kind + id + op + 稳定序列化内容的哈希。
 * 同一 pending 内容在重启/重推后得到相同 mutationId（网络重试幂等）；
 * 内容变化产生新 mutationId；baseVersion 不参与（冲突重定基后同内容以新基重求值）。
 */
export async function deterministicMutationId(
  kind: string,
  id: string,
  op: string,
  body: unknown,
): Promise<string> {
  const digest = await contentHash(`${kind} ${id} ${op} ${stableStringify(body)}`);
  return `m-${digest.slice(0, 48)}`;
}

const syncV2BatchSize = 100;
const syncV2PageLimit = 500;

async function snapshotThenCursor(scope: DataScope, meta: SyncV2Meta): Promise<string> {
  // meta.watermark 已在同步开始时捕获：快照合并成功后把 cursor 置于该水位，
  // 期间发生的并发写入 seq > watermark，会被随后的增量拉取逐条补齐（不重不漏）。
  const snapshots = await Promise.all(queues.map(([, , path]) => api<RecordValue[]>(path, {}, scope)));
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  for (let index = 0; index < queues.length; index++) {
    const [pending, target] = queues[index];
    await mergeRemote(pending, target, snapshots[index], scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
  }
  await saveSyncCursor(meta.cursor, meta.watermark, scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  return meta.cursor;
}

async function runSyncV2(scope: DataScope, initialMeta: SyncV2Meta): Promise<SyncResult> {
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const failures: SyncFailure[] = [];
  let changed = false;
  // 推送 pending（每队列、每批 ≤100；逐项结果独立，一项失败不阻断其余）。
  for (const queue of queues) {
    const [pending, target] = queue;
    const kind = target;
    if (scope.mode === "student" && pending !== "pendingAttempts") continue;
    const items = await all<RecordValue>(pending, scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    const sendable = items.filter(item =>
      !(scope.mode === "student" && pending === "pendingAttempts" &&
        (item as Attempt).learnerId !== scope.learner),
    );
    for (let offset = 0; offset < sendable.length; offset += syncV2BatchSize) {
      const chunk = sendable.slice(offset, offset + syncV2BatchSize);
      const mutations: SyncV2Mutation[] = [];
      for (const item of chunk) {
        const op = kind !== "attempts" && (item as Card | Collection).deleted ? "delete" : "upsert";
        // 本地版本表读 baseVersion；旧 pending 无版本记录以 0 起步，冲突时进失败列表。
        const baseVersion = await getSyncVersion(kind, item.id, scope);
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        mutations.push({
          mutationId: await deterministicMutationId(kind, item.id, op, item),
          kind,
          id: item.id,
          baseVersion,
          op,
          body: item,
        });
      }
      let results: SyncV2Result[];
      try {
        const resp = await post<{ results: SyncV2Result[] }>("/sync/v2/mutations", { mutations }, undefined, scope);
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        results = resp.results ?? [];
      } catch (error) {
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        if (!(error instanceof APIError) || ![400, 403, 409, 422].includes(error.status)) throw error;
        for (const item of chunk) failures.push({ queue, item, message: error.message });
        continue;
      }
      const byMutation = new Map(results.map(result => [result.mutationId, result]));
      for (let i = 0; i < chunk.length; i++) {
        const item = chunk[i];
        const result = byMutation.get(mutations[i].mutationId);
        if (!result) {
          failures.push({ queue, item, message: "同步未返回该记录结果" });
          continue;
        }
        if (result.status === "ok") {
          await acknowledgeV2(
            pending, target, item,
            result.record as RecordValue | undefined,
            result.version ?? 0,
            result.op ?? mutations[i].op,
            scope,
          );
          if (!isCurrentScope(scope)) throw new StaleScopeError();
          changed = true;
        } else {
          // conflict/校验与权限类逐项失败：保留 pending，不自动丢弃（既有 SyncFailure 语义）。
          // 仅 cards/collections 的 CAS 冲突携带服务端版本/记录，供失败列表做冲突处置；
          // attempts 冲突与非冲突失败维持现行语义（无 conflict 字段）。
          const conflict = result.status === "conflict" && kind !== "attempts"
            ? {
                serverVersion: result.serverVersion ?? 0,
                ...(result.serverRecord ? { serverRecord: result.serverRecord } : {}),
              }
            : undefined;
          failures.push({
            queue,
            item,
            message: result.message ||
              (result.status === "conflict" ? "同步冲突：服务器已有更新版本" : "同步失败"),
            ...(conflict ? { conflict } : {}),
          });
        }
      }
    }
  }
  // 拉取增量（循环至 hasMore=false；410 时清作用域并重新快照衔接一次）。
  let cursor = (await getSyncCursor(scope))?.cursor;
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  if (!cursor) cursor = await snapshotThenCursor(scope, initialMeta);
  let resetRetried = false;
  for (let page = 0; page < 1000; page++) {
    let resp: SyncV2Changes;
    try {
      resp = await api<SyncV2Changes>(
        `/sync/v2/changes?since=${encodeURIComponent(cursor)}&limit=${syncV2PageLimit}`,
        {},
        scope,
      );
    } catch (error) {
      if (!isCurrentScope(scope)) throw new StaleScopeError();
      if (error instanceof APIError && error.status === 410 && !resetRetried) {
        resetRetried = true;
        await clearSyncV2Scope(scope);
        if (!isCurrentScope(scope)) throw new StaleScopeError();
        const freshMeta = await api<unknown>("/sync/v2/meta", {}, scope);
        if (!isSyncV2Meta(freshMeta)) throw error;
        cursor = await snapshotThenCursor(scope, freshMeta);
        changed = true;
        continue;
      }
      throw error;
    }
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    if (!resp || !Array.isArray(resp.items) || typeof resp.nextCursor !== "string" || typeof resp.hasMore !== "boolean") {
      throw new Error("同步变更响应无效");
    }
    await applySyncChangesPage(resp.items, resp.nextCursor, resp.watermark, scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    if (resp.items.length > 0) changed = true;
    cursor = resp.nextCursor;
    if (!resp.hasMore) break;
    if (page === 999) throw new Error("同步增量分页未收敛");
  }
  return { failures, changed };
}

export async function discardSyncFailure(
  { queue, item }: SyncFailure,
  scope: DataScope = captureScope(),
) {
  if (scope.mode !== "parent") throw new Error("仅家长模式可以丢弃同步失败记录");
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  const [pending, target, path] = queue;
  const serverRecords = await api<RecordValue[]>(path, {}, scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  await acknowledge(pending, target, item, serverRecords.find(record => record.id === item.id), scope);
}

// --- v2 CAS 冲突处置（仅家长模式、仅 cards/collections 的 conflict 失败项）---
// v1 回退路径无版本表可依，不做处置：其失败项不带 conflict，App 仍只显示「丢弃本地修改」。
// 非冲突失败与 attempts 失败维持现行丢弃语义，同样不走下面两个函数。

function assertConflictDisposal(failure: SyncFailure, scope: DataScope) {
  if (scope.mode !== "parent") throw new Error("仅家长模式可以处理同步冲突");
  if (!isCurrentScope(scope)) throw new StaleScopeError();
  if (!failure.conflict) throw new Error("仅同步冲突记录可以这样处理");
  if (failure.queue[1] === "attempts") throw new Error("仅卡片与卡片库的同步冲突可以这样处理");
}

/**
 * 「用我的版本覆盖」：单事务把本地版本表推进到服务端版本，pending 与本地目标
 * 不动；随后正常同步即以新 baseVersion 重新推送（确定性 mutationId 不含
 * baseVersion、服务端冲突回执不落回执，重推以新基重新求值，CAS 通过后由
 * 服务端新版本取代，属用户显式决策）。
 */
export async function rebaseToServerVersion(
  failure: SyncFailure,
  scope: DataScope = captureScope(),
) {
  assertConflictDisposal(failure, scope);
  const conflict = failure.conflict!;
  await setSyncVersion(failure.queue[1], failure.item.id, conflict.serverVersion, scope);
  if (!isCurrentScope(scope)) throw new StaleScopeError();
}

/**
 * 「恢复服务器版本」：复用 acknowledgeV2 语义（删 pending、目标=服务端记录、
 * 版本表=serverVersion 同事务）。与 v1 discardSyncFailure 的关键差别是版本表
 * 一同推进——否则下次编辑同一记录仍以旧 baseVersion 推送而再次冲突。
 * 服务端记录缺失时回退既有拉取路径找服务端记录，仍同样推进版本表；
 * 服务端版本为 0 时 acknowledgeV2 不落行，再显式 setSyncVersion 清旧基。
 * 若停留期间 pending 已被二次编辑，acknowledgeV2 的保护生效：不删新 pending、
 * 不覆盖新目标，仅推进版本表，避免误删家长后续修改。
 */
export async function takeServerVersion(
  failure: SyncFailure,
  scope: DataScope = captureScope(),
) {
  assertConflictDisposal(failure, scope);
  const conflict = failure.conflict!;
  const [pending, target, path] = failure.queue;
  let saved = conflict.serverRecord;
  if (!saved) {
    const serverRecords = await api<RecordValue[]>(path, {}, scope);
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    saved = serverRecords.find(record => record.id === failure.item.id);
  }
  const op = saved && (saved as Card | Collection).deleted ? "delete" : "upsert";
  await acknowledgeV2(pending, target, failure.item, saved, conflict.serverVersion, op, scope);
  if (conflict.serverVersion === 0) {
    await setSyncVersion(target, failure.item.id, 0, scope);
  }
  if (!isCurrentScope(scope)) throw new StaleScopeError();
}
