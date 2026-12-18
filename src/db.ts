import { defaultTabSync, type ScopeIdentity } from "./tabSync";

const stores = [
  "lookups",
  "collections",
  "pendingCollections",
  "cards",
  "attempts",
  "pendingCards",
  "pendingAttempts",
  "media",
  // R07 学习会话（本地持久化，不同步；按账号数据库 + learnerId 隔离）
  "studySessions",
  "studySessionEvents",
  // R13 v2 同步元数据：cursor（按 mode+learner 作用域）与本地版本表（version:<kind>:<id>），
  // 与数据变更在同一 IndexedDB 事务内更新（见 applySyncChangesPage/acknowledgeV2）。
  "syncMeta",
  // 小尾巴二 v6：服务端课程/册次的增量落盘仓库（目录页本地优先组装见 courseCatalogLocal.ts，
  // 本地结构不完整或读取失败回退服务器）；无本地 pending 队列。
  "courses",
  "courseSections",
] as const;
export type Store = (typeof stores)[number];

export type SessionMode = "parent" | "student";
export type DataScope = Readonly<{ account: string; learner: string; mode: SessionMode; epoch: number }>;

let opening: Promise<IDBDatabase> | undefined;
let account = "legacy";
let activeLearner = "";
let mode: SessionMode = "parent";
let epoch = 0;
let scopeController = new AbortController();

function bumpScope() {
  scopeController.abort();
  scopeController = new AbortController();
  epoch++;
}

export function accountID() {
  return account;
}
export function learnerID() {
  return activeLearner;
}
export function captureScope(): DataScope {
  return Object.freeze({ account, learner: activeLearner, mode, epoch });
}
export function isCurrentScope(scope: DataScope) {
  return (
    scope.epoch === epoch &&
    scope.account === account &&
    scope.learner === activeLearner &&
    scope.mode === mode
  );
}
export class StaleScopeError extends Error {
  constructor() {
    super("学习档案已切换");
    this.name = "StaleScopeError";
  }
}
export function assertScope(scope: DataScope) {
  if (!isCurrentScope(scope)) throw new StaleScopeError();
}
export function scopeSignal(scope: DataScope) {
  assertScope(scope);
  return scopeController.signal;
}
export function invalidateScope() {
  bumpScope();
}
// 跨标签广播基线：身份三元组（账号/档案/模式）只经 configureSession/configureAccount
// 这一唯一入口变更，故广播收敛在此而非 App 各切换按钮——新调用方自动覆盖、
// 同值短路天然去重。首次 configureSession（挂载初始化对齐服务端会话）只确立基线不
// 广播，避免冷启动双标签互轰与重载页反向打扰切换方；此后三元组实际变化才广播。
// 代际 epoch 只在本页守卫、标签间不同步，广播与比对一律不含 epoch（见 tabSync.ts）。
let sessionEstablished = false;
function currentScopeIdentity(): ScopeIdentity {
  return { account, learner: activeLearner, mode };
}
function establishOrNoteScopeIdentity() {
  if (!sessionEstablished) defaultTabSync.establishScope(currentScopeIdentity());
  else defaultTabSync.noteScopeIdentity(currentScopeIdentity());
}
export function configureSession(id: string, nextMode: SessionMode) {
  const establishing = !sessionEstablished;
  sessionEstablished = true;
  if (activeLearner === id && mode === nextMode) {
    if (establishing) defaultTabSync.establishScope(currentScopeIdentity());
    return;
  }
  bumpScope();
  activeLearner = id;
  mode = nextMode;
  if (establishing) defaultTabSync.establishScope(currentScopeIdentity());
  else defaultTabSync.noteScopeIdentity(currentScopeIdentity());
}
// 保留兼容入口：AuthGate 与既有调用方仍可只切换档案，模式沿用当前值。
export function configureLearner(id: string) {
  configureSession(id, mode);
}
export function configureAccount(id: string) {
  if (account === id) return;
  bumpScope();
  const old = opening;
  opening = undefined;
  if (old) void old.then((db) => db.close(), () => {});
  account = id;
  activeLearner = "";
  mode = "parent";
  // 未经历首次 configureSession 时只确立基线（冷启动 AuthGate 登录确认、管理端）；
  // 已确立会话后的账号变化才向其他标签页广播。登出/重登录走既有 reload 路径，不由此发。
  establishOrNoteScopeIdentity();
}

async function database(scope: DataScope = captureScope()): Promise<IDBDatabase> {
  assertScope(scope);
  const dbName = scope.account === "legacy" ? "wordy-v2" : "wordy-user-" + scope.account;
  if (!opening) {
    const pending: Promise<IDBDatabase> = new Promise<IDBDatabase>((resolve, reject) => {
      const request = indexedDB.open(dbName, 6);
      request.onupgradeneeded = () => {
        for (const name of stores)
          if (!request.result.objectStoreNames.contains(name))
            request.result.createObjectStore(name, { keyPath: "id" });
      };
      request.onsuccess = () => {
        request.result.onversionchange = () => request.result.close();
        resolve(request.result);
      };
      request.onblocked = () => {
        if (opening === pending) opening = undefined;
        reject(new Error("请关闭其他旧版 LexiKite 页面，再刷新以升级本地数据"));
      };
      request.onerror = () => {
        if (opening === pending) opening = undefined;
        reject(request.error);
      };
    });
    opening = pending;
    pending.catch(() => {
      if (opening === pending) opening = undefined;
    });
  }
  const connection = await opening;
  assertScope(scope);
  return connection;
}

export async function all<T>(store: Store, scope: DataScope = captureScope()): Promise<T[]> {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise((resolve, reject) => {
    const request = connection.transaction(store).objectStore(store).getAll();
    request.onsuccess = () =>
      isCurrentScope(scope) ? resolve(request.result) : reject(new StaleScopeError());
    request.onerror = () =>
      reject(isCurrentScope(scope) ? request.error : new StaleScopeError());
  });
}
export async function count(store: Store, scope: DataScope = captureScope()): Promise<number> {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise((resolve, reject) => {
    const request = connection.transaction(store).objectStore(store).count();
    request.onsuccess = () =>
      isCurrentScope(scope) ? resolve(request.result) : reject(new StaleScopeError());
    request.onerror = () =>
      reject(isCurrentScope(scope) ? request.error : new StaleScopeError());
  });
}
export async function get<T>(store: Store, id: string, scope: DataScope = captureScope()): Promise<T | undefined> {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise((resolve, reject) => {
    const request = connection.transaction(store).objectStore(store).get(id);
    request.onsuccess = () =>
      isCurrentScope(scope) ? resolve(request.result) : reject(new StaleScopeError());
    request.onerror = () =>
      reject(isCurrentScope(scope) ? request.error : new StaleScopeError());
  });
}
export async function put(store: Store, value: { id: string }, scope: DataScope = captureScope()) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise<void>((resolve, reject) => {
    const transaction = connection.transaction(store, "readwrite");
    transaction.objectStore(store).put(value);
    transaction.oncomplete = () =>
      isCurrentScope(scope) ? resolve() : reject(new StaleScopeError());
    transaction.onerror = () =>
      reject(isCurrentScope(scope) ? transaction.error : new StaleScopeError());
    transaction.onabort = () =>
      reject(isCurrentScope(scope) ? transaction.error : new StaleScopeError());
  });
}
export async function remove(store: Store, id: string, scope: DataScope = captureScope()) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise<void>((resolve, reject) => {
    const transaction = connection.transaction(store, "readwrite");
    transaction.objectStore(store).delete(id);
    transaction.oncomplete = () =>
      isCurrentScope(scope) ? resolve() : reject(new StaleScopeError());
    transaction.onerror = () =>
      reject(isCurrentScope(scope) ? transaction.error : new StaleScopeError());
    transaction.onabort = () =>
      reject(isCurrentScope(scope) ? transaction.error : new StaleScopeError());
  });
}
type RecordValue = { id: string };

/**
 * 在单个事务内原子写入多个仓库（如学习会话 + 会话事件），scope 失效时整体中止。
 * 仅供本地持久化扩展使用，不改变既有同步队列语义。
 */
export async function putRecords(
  entries: readonly { store: Store; value: RecordValue }[],
  scope: DataScope = captureScope(),
) {
  assertScope(scope);
  if (entries.length === 0) return;
  const connection = await database(scope);
  assertScope(scope);
  return new Promise<void>((resolve, reject) => {
    const storeNames = [...new Set(entries.map((entry) => entry.store))];
    const tx = connection.transaction(storeNames, "readwrite");
    const signal = scopeSignal(scope);
    const abort = () => {
      try { tx.abort(); } catch { /* 事务已结束 */ }
    };
    signal.addEventListener("abort", abort, { once: true });
    const cleanup = () => signal.removeEventListener("abort", abort);
    tx.oncomplete = () => {
      cleanup();
      if (isCurrentScope(scope)) resolve();
      else reject(new StaleScopeError());
    };
    tx.onabort = () => {
      cleanup();
      reject(isCurrentScope(scope) ? (tx.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
    };
    try {
      for (const entry of entries) tx.objectStore(entry.store).put(entry.value);
    } catch (error) {
      abort();
      cleanup();
      reject(error);
    }
  });
}

async function updatePair(
  pending: Store,
  target: Store,
  write: (queue: IDBObjectStore, local: IDBObjectStore) => void,
  scope: DataScope = captureScope(),
) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise<void>((resolve, reject) => {
    const tx = connection.transaction([pending, target], "readwrite");
    const signal = scopeSignal(scope);
    const abort = () => {
      try { tx.abort(); } catch { /* 事务已结束 */ }
    };
    signal.addEventListener("abort", abort, { once: true });
    const cleanup = () => signal.removeEventListener("abort", abort);
    tx.oncomplete = () => {
      cleanup();
      if (isCurrentScope(scope)) resolve();
      else reject(new StaleScopeError());
    };
    tx.onabort = () => {
      cleanup();
      reject(isCurrentScope(scope) ? (tx.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
    };
    try {
      write(tx.objectStore(pending), tx.objectStore(target));
    } catch (error) {
      abort();
      cleanup();
      reject(error);
    }
  });
}

export function savePending(pending: Store, target: Store, value: RecordValue, scope: DataScope = captureScope()) {
  return savePendingBatch(pending, target, [value], scope);
}

export function savePendingBatch(
  pending: Store,
  target: Store,
  values: RecordValue[],
  scope: DataScope = captureScope(),
) {
  return updatePair(pending, target, (queue, local) => {
    for (const value of values) {
      queue.put(value);
      local.put(value);
    }
  }, scope);
}

export function mergeRemote(
  pending: Store,
  target: Store,
  values: RecordValue[],
  scope: DataScope = captureScope(),
) {
  // 学生模式只合并本档案 attempts；空 learnerId 为服务端确认归属默认档案的历史记录，允许合入。
  const visible = scope.mode === "student" && target === "attempts"
    ? values.filter(value => {
        const learnerId = (value as { learnerId?: string }).learnerId;
        return !learnerId || learnerId === scope.learner;
      })
    : values;
  return updatePair(pending, target, (queue, local) => {
    const request = queue.getAllKeys();
    request.onsuccess = () => {
      const unsent = new Set(request.result);
      for (const value of visible) if (!unsent.has(value.id)) local.put(value);
    };
  }, scope);
}

/**
 * R02 遗留空归属 pending 的确认落盘（单事务改写 pendingAttempts 与 attempts 本地副本）：
 * learnerId 非空的条目只改写 pending 与本地副本的 learnerId，随后走正常推送/ack；
 * learnerId 为 undefined 表示丢弃——仅从 pending 队列移除、不再推送，本地 attempts
 * 副本原样保留（优先不误删历史数据；因其归属仍为空，按档案过滤的视图不可见）。
 * 已被并发修改为非空归属或已不在 pending 的条目跳过，不覆盖新归属。
 */
export function applyLegacyPendingResolutions(
  resolutions: readonly { id: string; learnerId?: string }[],
  scope: DataScope = captureScope(),
) {
  if (resolutions.length === 0) return Promise.resolve();
  return updatePair("pendingAttempts", "attempts", (queue, local) => {
    for (const resolution of resolutions) {
      const request = queue.get(resolution.id);
      request.onsuccess = () => {
        const current = request.result as { id: string; learnerId?: string } | undefined;
        if (!current) return;
        if (current.learnerId && current.learnerId.trim() !== "") return;
        if (resolution.learnerId) {
          const updated = { ...current, learnerId: resolution.learnerId };
          queue.put(updated);
          local.put(updated);
        } else {
          queue.delete(resolution.id);
        }
      };
    }
  }, scope);
}

// A sync response must not erase a newer local move or collection edit.
export async function acknowledge(
  pending: Store,
  target: Store,
  sent: { id: string },
  saved?: RecordValue,
  scope: DataScope = captureScope(),
) {
  return updatePair(pending, target, (queue, local) => {
    const request = queue.get(sent.id);
    request.onsuccess = () => {
      if (JSON.stringify(request.result) === JSON.stringify(sent)) {
        if (saved) local.put(saved);
        else local.delete(sent.id);
        queue.delete(sent.id);
      }
    };
  }, scope);
}

// --- R13 v2：syncMeta（cursor + 本地版本表），与数据同事务更新 ---

export type SyncChangeBody = { id: string; deleted?: boolean; learnerId?: string; [key: string]: unknown };
export type SyncChangeItem = {
  seq: number;
  kind: string;
  id: string;
  learnerId?: string;
  version: number;
  op: string;
  body: SyncChangeBody | null;
};
export type SyncCursorRecord = { id: string; cursor: string; watermark: number; scopeKey: string };
export type SyncVersionRecord = { id: string; kind: string; recordId: string; version: number };

export function syncScopeKey(scope: DataScope): string {
  return `${scope.mode}:${scope.learner}`;
}
function syncCursorRecordID(scope: DataScope): string {
  return `cursor:${scope.mode}:${scope.learner}`;
}
function syncVersionRecordID(kind: string, id: string): string {
  return `version:${kind}:${id}`;
}

export async function getSyncCursor(scope: DataScope = captureScope()): Promise<SyncCursorRecord | undefined> {
  const record = await get<SyncCursorRecord>("syncMeta", syncCursorRecordID(scope), scope);
  // 作用域不一致（模式/档案已切换）视为无 cursor，走重新快照，绝不静默沿用。
  if (!record || record.scopeKey !== syncScopeKey(scope)) return undefined;
  return record;
}

export async function getSyncVersion(kind: string, id: string, scope: DataScope = captureScope()): Promise<number> {
  const record = await get<SyncVersionRecord>("syncMeta", syncVersionRecordID(kind, id), scope);
  return record?.version ?? 0;
}

/**
 * 单事务推进本地版本表（仅 syncMeta 一条记录；put 的单 store readwrite 事务 +
 * 完成时 scope 复检）。供冲突处置「用我的版本覆盖」重定基：pending 与本地目标
 * 不动，下一次推送即以新版本为 baseVersion（CAS 通过后由服务端新版本取代）。
 * serverVersion=0 时也显式落行 0，以清除可能存在的旧基记录。
 */
export async function setSyncVersion(kind: string, id: string, version: number, scope: DataScope = captureScope()) {
  const record: SyncVersionRecord = {
    id: syncVersionRecordID(kind, id), kind, recordId: id, version,
  };
  return put("syncMeta", record, scope);
}

export async function saveSyncCursor(cursor: string, watermark: number, scope: DataScope = captureScope()) {
  const record: SyncCursorRecord = {
    id: syncCursorRecordID(scope), cursor, watermark, scopeKey: syncScopeKey(scope),
  };
  return put("syncMeta", record, scope);
}

/** 410 重置：清除本作用域 cursor 与全部本地版本记录（新快照后以 0 起步）。 */
export async function clearSyncV2Scope(scope: DataScope = captureScope()) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  return new Promise<void>((resolve, reject) => {
    const tx = connection.transaction("syncMeta", "readwrite");
    const store = tx.objectStore("syncMeta");
    const request = store.getAll();
    request.onsuccess = () => {
      const cursorID = syncCursorRecordID(scope);
      for (const record of request.result as SyncCursorRecord[]) {
        if (record.id === cursorID || record.id.startsWith("version:")) store.delete(record.id);
      }
    };
    request.onerror = () => reject(isCurrentScope(scope) ? request.error : new StaleScopeError());
    tx.oncomplete = () => (isCurrentScope(scope) ? resolve() : reject(new StaleScopeError()));
    tx.onabort = () => reject(isCurrentScope(scope) ? (tx.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
  });
}

// courses/course_sections 无本地编辑与 pending 队列（纯服务端落盘），故 pending 省略、不触发同 ID 保护跳过。
const syncKindStores: Record<string, { pending?: Store; target: Store }> = {
  collections: { pending: "pendingCollections", target: "collections" },
  cards: { pending: "pendingCards", target: "cards" },
  attempts: { pending: "pendingAttempts", target: "attempts" },
  courses: { target: "courses" },
  course_sections: { target: "courseSections" },
};

/**
 * 在单个事务内应用一页增量变更：目标数据、本地版本表与新 cursor 原子提交。
 * pending 同 ID 的记录不被远端覆盖/删除（沿 mergeRemote 语义），其版本也不推进——
 * 后续推送以旧 baseVersion 触发服务端 CAS 冲突，进入失败列表而非静默覆盖。
 * op=delete 且无 pending 时从本地目标移除并保留版本墓碑记录。
 * courses/course_sections 无 pending 队列，变更直接落盘、delete 直接移除（版本墓碑同理保留）。
 */
export async function applySyncChangesPage(
  changes: readonly SyncChangeItem[],
  nextCursor: string,
  watermark: number,
  scope: DataScope = captureScope(),
) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  const storeNames = [
    "pendingCollections", "collections",
    "pendingCards", "cards",
    "pendingAttempts", "attempts",
    "syncMeta",
    "courses", "courseSections",
  ] as const;
  const pendingNames = ["pendingCollections", "pendingCards", "pendingAttempts"] as const;
  return new Promise<void>((resolve, reject) => {
    const tx = connection.transaction([...storeNames], "readwrite");
    const signal = scopeSignal(scope);
    const abort = () => { try { tx.abort(); } catch { /* 事务已结束 */ } };
    signal.addEventListener("abort", abort, { once: true });
    const cleanup = () => signal.removeEventListener("abort", abort);
    tx.oncomplete = () => {
      cleanup();
      if (isCurrentScope(scope)) resolve();
      else reject(new StaleScopeError());
    };
    tx.onabort = () => {
      cleanup();
      reject(isCurrentScope(scope) ? (tx.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
    };
    const unsent = new Map<string, Set<string>>();
    const fail = () => {
      abort();
      cleanup();
      reject(isCurrentScope(scope) ? new Error("本地数据读取已中止") : new StaleScopeError());
    };
    const applyAll = () => {
      const meta = tx.objectStore("syncMeta");
      for (const change of changes) {
        const mapping = syncKindStores[change.kind];
        if (!mapping) continue;
        // 学生模式只应用本人 attempts（服务端已过滤，前端防御性再滤一次）。
        if (scope.mode === "student" && change.kind === "attempts" &&
          change.learnerId && change.learnerId !== scope.learner) continue;
        if (mapping.pending && unsent.get(mapping.pending)?.has(change.id)) continue;
        const local = tx.objectStore(mapping.target);
        if (change.op === "delete") {
          local.delete(change.id);
        } else if (change.body) {
          local.put(change.body);
        } else {
          continue;
        }
        meta.put({
          id: syncVersionRecordID(change.kind, change.id),
          kind: change.kind,
          recordId: change.id,
          version: change.version,
        } satisfies SyncVersionRecord);
      }
      meta.put({
        id: syncCursorRecordID(scope), cursor: nextCursor, watermark, scopeKey: syncScopeKey(scope),
      } satisfies SyncCursorRecord);
    };
    const collect = (index: number) => {
      if (index >= pendingNames.length) {
        applyAll();
        return;
      }
      const name = pendingNames[index];
      const request = tx.objectStore(name).getAllKeys();
      request.onsuccess = () => {
        unsent.set(name, new Set(request.result as string[]));
        collect(index + 1);
      };
      request.onerror = fail;
    };
    try {
      collect(0);
    } catch {
      abort();
      cleanup();
      reject(isCurrentScope(scope) ? new Error("本地数据写入已中止") : new StaleScopeError());
    }
  });
}

/**
 * v2 mutation 确认（与 acknowledge 同款 newer-pending 保护，另加版本表）：
 * pending 未被二次编辑时删除 pending 并以服务端记录更新目标（delete 则移除目标）；
 * 已被二次编辑时保留 pending 与本地新目标，仅把版本表推进到服务端版本（rebasing 其 baseVersion）；
 * 版本表与数据在同一事务更新。
 */
export async function acknowledgeV2(
  pending: Store,
  target: Store,
  sent: { id: string },
  saved: RecordValue | undefined,
  version: number,
  op: string,
  scope: DataScope = captureScope(),
) {
  assertScope(scope);
  const connection = await database(scope);
  assertScope(scope);
  const kind = target;
  return new Promise<void>((resolve, reject) => {
    const tx = connection.transaction([pending, target, "syncMeta"], "readwrite");
    const signal = scopeSignal(scope);
    const abort = () => { try { tx.abort(); } catch { /* 事务已结束 */ } };
    signal.addEventListener("abort", abort, { once: true });
    const cleanup = () => signal.removeEventListener("abort", abort);
    tx.oncomplete = () => {
      cleanup();
      if (isCurrentScope(scope)) resolve();
      else reject(new StaleScopeError());
    };
    tx.onabort = () => {
      cleanup();
      reject(isCurrentScope(scope) ? (tx.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
    };
    try {
      const queue = tx.objectStore(pending);
      const local = tx.objectStore(target);
      const meta = tx.objectStore("syncMeta");
      const request = queue.get(sent.id);
      request.onsuccess = () => {
        if (version > 0) {
          meta.put({
            id: syncVersionRecordID(kind, sent.id), kind, recordId: sent.id, version,
          } satisfies SyncVersionRecord);
        }
        if (JSON.stringify(request.result) === JSON.stringify(sent)) {
          if (op === "delete") local.delete(sent.id);
          else if (saved) local.put(saved);
          else local.delete(sent.id);
          queue.delete(sent.id);
        }
      };
      request.onerror = () => {
        abort();
        cleanup();
        reject(isCurrentScope(scope) ? (request.error ?? new Error("本地数据写入已中止")) : new StaleScopeError());
      };
    } catch (error) {
      abort();
      cleanup();
      reject(error);
    }
  });
}

export class APIError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly retryAfterSeconds?: number,
    readonly headers?: Headers,
  ) {
    super(message);
  }
}

const AUTH_EXEMPT_ENDPOINTS = new Set([
  "/auth/login",
  "/auth/register",
  "/auth/me",
  "/auth/status",
  "/auth/captcha",
  "/admin/auth/login",
  "/admin/auth/me",
]);

async function apiResponse(path: string, init: RequestInit = {}, scope: DataScope = captureScope()): Promise<Response> {
  assertScope(scope);
  const headers = new Headers(init.headers);
  const endpoint = path.split("?")[0];
  if (scope.account !== "legacy" && !AUTH_EXEMPT_ENDPOINTS.has(endpoint))
    headers.set("X-Wordy-Account", scope.account);

  // 自行合并 scope 信号、调用方信号与默认超时，不依赖新版合并静态方法（兼容老版 WebKit）。
  const controller = new AbortController();
  const scopeSig = scopeSignal(scope);
  const onAbort = () => controller.abort();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const cleanup = () => {
    if (timer !== undefined) clearTimeout(timer);
    scopeSig.removeEventListener("abort", onAbort);
    init.signal?.removeEventListener("abort", onAbort);
  };
  try {
    if (init.signal) {
      if (init.signal.aborted) controller.abort();
      else init.signal.addEventListener("abort", onAbort, { once: true });
    }
    scopeSig.addEventListener("abort", onAbort, { once: true });
    if (!init.signal) timer = setTimeout(() => controller.abort(), 12000);

    let response: Response;
    try {
      response = await fetch("/api" + path, {
        ...init,
        headers,
        credentials: "same-origin",
        cache: "no-store",
        signal: controller.signal,
      });
    } catch (error) {
      // scope 失效引起的中止不是服务端未提交：转成 StaleScopeError，保留 pending 幂等重试。
      if (!isCurrentScope(scope)) throw new StaleScopeError();
      throw error;
    }
    if (!isCurrentScope(scope)) throw new StaleScopeError();
    if (!response.ok) {
      const message = (await response.text()).trim() || "请求失败";
      if (!isCurrentScope(scope)) throw new StaleScopeError();
      const incorrectUnlockPassword = endpoint === "/session/unlock" && message === "家长密码错误";
      if (response.status === 401 && !endpoint.startsWith("/auth/") && !endpoint.startsWith("/admin/auth/") && !incorrectUnlockPassword) {
        globalThis.window?.dispatchEvent(new Event("wordy-session-expired"));
      }
      throw new APIError(
        response.status,
        message,
        Number(response.headers.get("Retry-After")) || undefined,
        response.headers,
      );
    }
    return response;
  } finally {
    cleanup();
  }
}
export async function api<T>(path: string, init: RequestInit = {}, scope: DataScope = captureScope()): Promise<T> {
  const value = (await (await apiResponse(path, init, scope)).json()) as T;
  assertScope(scope);
  return value;
}
export async function apiFile(path: string, scope: DataScope = captureScope()): Promise<Blob> {
  const value = await (await apiResponse(path, {}, scope)).blob();
  assertScope(scope);
  return value;
}
export function post<T>(path: string, value: unknown, options?: Pick<RequestInit, "signal">, scope: DataScope = captureScope()) {
  return api<T>(path, {
    ...options,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(value),
  }, scope);
}
export async function postWithHeaders<T>(
  path: string,
  value: unknown,
  options?: Pick<RequestInit, "signal">,
  scope: DataScope = captureScope(),
): Promise<{ data: T; headers: Headers }> {
  const response = await apiResponse(path, {
    ...options,
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(value),
  }, scope);
  const data = (await response.json()) as T;
  assertScope(scope);
  return { data, headers: response.headers };
}
