import { afterEach, expect, it, vi } from "vitest";
import {
  acknowledge, acknowledgeV2, all, api, applySyncChangesPage, captureScope, configureAccount,
  configureLearner, configureSession, get, getSyncCursor, getSyncVersion, isCurrentScope,
  learnerID, mergeRemote, post, put, savePending, saveSyncCursor, StaleScopeError,
} from "./db";
import {
  deterministicMutationId, discardLegacyPendingAttempts, LegacyPendingConfirmationRequired,
  listEmptyLearnerPendingAttempts, listStudySessions, rebaseToServerVersion, resolveLegacyPendingAttempts,
  saveCard, saveStudySession, sync, takeServerVersion, type SyncFailure,
} from "./repository";
import type { Card } from "./types";
import {
  createStudySession, createStudySessionEvent, stepStudy,
} from "./features/study/session";

afterEach(() => vi.unstubAllGlobals());

it.each([
  { message: "家长密码错误", expiresSession: false },
  { message: "请先登录", expiresSession: true },
])("handles an unlock 401 with $message", async ({ message, expiresSession }) => {
  const dispatchEvent = vi.fn();
  vi.stubGlobal("window", { dispatchEvent });
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(message + "\n", { status: 401 })));

  await expect(post("/session/unlock", { password: "test-password" }))
    .rejects.toMatchObject({ status: 401, message });

  expect(dispatchEvent).toHaveBeenCalledTimes(expiresSession ? 1 : 0);
  if (expiresSession) expect(dispatchEvent).toHaveBeenCalledWith(new Event("wordy-session-expired"));
});

// 最小内存 IndexedDB 替身：仅支持 db.ts 实际使用的 open/transaction/get/getAll/getAllKeys/put/delete/count 与 abort 快照回滚，
// 支持版本号跟踪与升级事件（open 请求版本大于已存版本或新库时触发 onupgradeneeded），
// 不支持 blocked/indexes/游标等完整语义；其覆盖边界见 R02 汇报。
type FakeRecord = { id: string; [key: string]: unknown };
function createFakeIndexedDB() {
  const databases = new Map<string, Map<string, Map<string, FakeRecord>>>();
  const versions = new Map<string, number>();
  const clone = <T,>(value: T): T => (value === undefined ? value : structuredClone(value));
  const storesOf = (name: string) => {
    let stores = databases.get(name);
    if (!stores) { stores = new Map(); databases.set(name, stores); }
    return stores;
  };
  function makeTransaction(dbName: string, storeNames: string[], mode: string) {
    const data = storesOf(dbName);
    const snapshot = new Map<string, Map<string, FakeRecord>>();
    if (mode === "readwrite") {
      for (const name of storeNames) {
        snapshot.set(name, new Map([...(data.get(name) ?? [])].map(([k, v]) => [k, clone(v)])));
      }
    }
    const jobs: Array<() => void> = [];
    let aborted = false;
    let scheduled = false;
    let completeQueued = false;
    const tx: Record<string, unknown> = {
      oncomplete: null, onabort: null, onerror: null, error: null,
      objectStore(name: string) {
        const ensure = () => {
          let store = data.get(name);
          if (!store) { store = new Map(); data.set(name, store); }
          return store;
        };
        return {
          get: (id: string) => enqueue(() => clone(data.get(name)?.get(id))),
          getAll: () => enqueue(() => [...(data.get(name)?.values() ?? [])].map(v => clone(v))),
          getAllKeys: () => enqueue(() => [...(data.get(name)?.keys() ?? [])]),
          put: (value: FakeRecord) => enqueue(() => { ensure().set(value.id, clone(value)); return value.id; }),
          delete: (id: string) => enqueue(() => { data.get(name)?.delete(id); return undefined; }),
          count: () => enqueue(() => data.get(name)?.size ?? 0),
        };
      },
      abort() {
        if (aborted) return;
        aborted = true;
        jobs.length = 0;
        for (const [name, store] of snapshot) data.set(name, new Map([...store].map(([k, v]) => [k, clone(v)])));
        queueMicrotask(() => (tx.onabort as (() => void) | null)?.());
      },
    };
    function enqueue<T>(compute: () => T) {
      const request: Record<string, unknown> = { result: undefined, error: null, onsuccess: null, onerror: null };
      jobs.push(() => {
        try {
          request.result = compute();
          (request.onsuccess as (() => void) | null)?.();
        } catch (error) {
          request.error = error;
          (request.onerror as (() => void) | null)?.();
        }
      });
      schedule();
      return request;
    }
    function schedule() {
      if (scheduled) return;
      scheduled = true;
      queueMicrotask(() => { scheduled = false; processJobs(); });
    }
    function processJobs() {
      while (jobs.length > 0 && !aborted) jobs.shift()?.();
      if (!aborted && jobs.length === 0 && !completeQueued) {
        completeQueued = true;
        queueMicrotask(() => { if (!aborted) (tx.oncomplete as (() => void) | null)?.(); });
      }
    }
    return tx;
  }
  function makeDatabase(name: string) {
    const stores = storesOf(name);
    return {
      name,
      onversionchange: null as (() => void) | null,
      objectStoreNames: { contains: (n: string) => stores.has(n) },
      createObjectStore(n: string) { if (!stores.has(n)) stores.set(n, new Map()); return {}; },
      transaction(storeNames: string | string[], mode = "readonly") {
        return makeTransaction(name, Array.isArray(storeNames) ? storeNames : [storeNames], mode);
      },
      close() {},
    };
  }
  return {
    open(name: string, version?: number) {
      const request: Record<string, unknown> = {
        result: undefined, error: null, onsuccess: null, onerror: null, onupgradeneeded: null, onblocked: null,
      };
      queueMicrotask(() => {
        const isNew = !databases.has(name);
        const storedVersion = versions.get(name) ?? 0;
        const isUpgrade = version !== undefined && version > storedVersion;
        if (version !== undefined) versions.set(name, Math.max(storedVersion, version));
        storesOf(name);
        request.result = makeDatabase(name);
        if (isNew || isUpgrade) (request.onupgradeneeded as (() => void) | null)?.();
        (request.onsuccess as (() => void) | null)?.();
      });
      return request;
    },
  };
}
function installFakeIDB() {
  vi.stubGlobal("indexedDB", createFakeIndexedDB());
}

it("acknowledge 不删除二次编辑后的 pending 新版本（内存 IndexedDB）", async () => {
  installFakeIDB();
  configureAccount("ack-user");
  const sent = { id: "card-1", word: "apple", meaning: "苹果" };
  const edited = { ...sent, word: "apples" };
  const saved = { ...sent, word: "apple（服务端）" };
  await savePending("pendingCards", "cards", sent);
  await savePending("pendingCards", "cards", edited);

  await acknowledge("pendingCards", "cards", sent, saved);
  expect(await all("pendingCards")).toEqual([edited]);
  expect(await all("cards")).toEqual([edited]);

  await acknowledge("pendingCards", "cards", edited, edited);
  expect(await all("pendingCards")).toEqual([]);
  expect(await all("cards")).toEqual([edited]);
});

it("学生 scope 下 mergeRemote 只合并本档案 attempts 并保留未发送记录", async () => {
  installFakeIDB();
  configureAccount("student-user");
  configureSession("learner-a", "student");
  const scope = captureScope();
  const pendingMine = { id: "att-pending", cardId: "c1", learnerId: "learner-a", answer: "local" };
  await savePending("pendingAttempts", "attempts", pendingMine, scope);
  const mine = { id: "att-mine", cardId: "c1", learnerId: "learner-a", answer: "srv-mine" };
  const other = { id: "att-other", cardId: "c1", learnerId: "learner-b", answer: "srv-other" };
  const legacy = { id: "att-legacy", cardId: "c1", learnerId: "", answer: "srv-legacy" };
  const pendingSrv = { ...pendingMine, answer: "srv-overwrite" };

  await mergeRemote("pendingAttempts", "attempts", [mine, other, legacy, pendingSrv], scope);

  const attempts = await all<FakeRecord>("attempts", scope);
  expect(attempts.map(item => item.id).sort()).toEqual(["att-legacy", "att-mine", "att-pending"]);
  expect(attempts.find(item => item.id === "att-pending")?.answer).toBe("local");
});

it("过期 scope 的 acknowledge 被拒绝且保留 pending", async () => {
  installFakeIDB();
  configureAccount("stale-user");
  configureSession("learner-a", "parent");
  const scopeA = captureScope();
  const value = { id: "card-9", word: "x" };
  await savePending("pendingCards", "cards", value, scopeA);

  configureSession("learner-b", "parent");
  await expect(acknowledge("pendingCards", "cards", value, value, scopeA))
    .rejects.toBeInstanceOf(StaleScopeError);
  expect(await all<{ id: string }>("pendingCards")).toEqual([value]);
});

it("旧账号的 401 不触发新会话过期事件", async () => {
  configureAccount("user-old");
  const dispatchEvent = vi.fn();
  vi.stubGlobal("window", { dispatchEvent });
  let resolveFetch!: (response: Response) => void;
  const fetchMock = vi.fn(() => new Promise<Response>(resolve => { resolveFetch = resolve; }));
  vi.stubGlobal("fetch", fetchMock);

  const pending = post("/cards", { id: "x" });
  await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled());
  configureAccount("user-new");
  resolveFetch(new Response("请先登录", { status: 401 }));

  await expect(pending).rejects.toBeInstanceOf(StaleScopeError);
  expect(dispatchEvent).not.toHaveBeenCalled();
});

it("过期 scope 的 api 调用在发请求前被拒绝（ABA 代际）", async () => {
  configureAccount("aba-user");
  configureSession("learner-a", "parent");
  const scopeA = captureScope();
  configureSession("learner-b", "parent");
  configureSession("learner-a", "parent");
  expect(learnerID()).toBe("learner-a");
  expect(isCurrentScope(scopeA)).toBe(false);

  const fetchMock = vi.fn(async () => new Response("[]", {
    status: 200, headers: { "Content-Type": "application/json" },
  }));
  vi.stubGlobal("fetch", fetchMock);
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });

  await expect(api("/cards", {}, scopeA)).rejects.toBeInstanceOf(StaleScopeError);
  expect(fetchMock).not.toHaveBeenCalled();
});

it("scope 失效会中止在途请求的合并信号", async () => {
  configureAccount("signal-user");
  configureLearner("learner-a");
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  let capturedInit: RequestInit | undefined;
  let resolveFetch!: (response: Response) => void;
  const fetchMock = vi.fn((_url: string, init?: RequestInit) => {
    capturedInit = init;
    return new Promise<Response>(resolve => { resolveFetch = resolve; });
  });
  vi.stubGlobal("fetch", fetchMock);

  const pending = post("/cards", { id: "x" });
  await vi.waitFor(() => expect(capturedInit).toBeDefined());
  configureLearner("learner-b");
  const aborted = capturedInit?.signal?.aborted === true;
  resolveFetch(new Response(JSON.stringify({ id: "x" }), {
    status: 200, headers: { "Content-Type": "application/json" },
  }));

  await expect(pending).rejects.toBeInstanceOf(StaleScopeError);
  expect(aborted).toBe(true);
});

// 以下为 R07 会话持久化测试。fake IDB 已支持版本号跟踪（见 createFakeIndexedDB 注释），
// 可模拟 v3 旧库以更高版本重开时的升级事件；不支持 blocked 等边缘语义。
type FakeDbHandle = ReturnType<typeof createFakeIndexedDB> extends never ? never : {
  transaction: (store: string, mode?: string) => {
    objectStore: (name: string) => { put: (value: FakeRecord) => unknown };
    oncomplete: (() => void) | null;
    onerror: (() => void) | null;
    error: unknown;
  };
};
function openFakeDb(fake: ReturnType<typeof createFakeIndexedDB>, name: string, version: number) {
  return new Promise<FakeDbHandle>((resolve, reject) => {
    const request = fake.open(name, version) as unknown as {
      result: FakeDbHandle;
      onsuccess: (() => void) | null;
      onerror: (() => void) | null;
      error: unknown;
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

it("IndexedDB v3 旧库升级到 v4 保留既存卡片并创建会话仓库", async () => {
  const fake = createFakeIndexedDB();
  vi.stubGlobal("indexedDB", fake);
  const dbName = "wordy-user-upg-user";
  const seedDb = await openFakeDb(fake, dbName, 3);
  await new Promise<void>((resolve, reject) => {
    const tx = seedDb.transaction("cards", "readwrite");
    tx.objectStore("cards").put({ id: "old-card", word: "apple" });
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });

  configureAccount("upg-user");
  // 升级后旧数据仍在，新仓库可读可写
  expect(await all<{ id: string }>("cards")).toEqual([{ id: "old-card", word: "apple" }]);
  expect(await all("studySessions")).toEqual([]);
  const session = { id: "sess-1", learnerId: "kid-1", cardIds: ["old-card"], index: 0 };
  await put("studySessions", session);
  expect(await get("studySessions", "sess-1")).toEqual(session);
  expect(await get<{ id: string }>("cards", "old-card")).toEqual({ id: "old-card", word: "apple" });
});

it("学习会话按 scope 保存、浏览不写 attempts、切档案不串", async () => {
  installFakeIDB();
  configureAccount("sess-user");
  configureSession("kid-1", "student");
  const scopeKid1 = captureScope();

  const created = createStudySession("kid-1", "unit-1", ["a", "b", "c"]);
  await saveStudySession(created, createStudySessionEvent(created, "created"), scopeKid1);
  const stepped = stepStudy(created, "next");
  await saveStudySession(stepped, createStudySessionEvent(stepped, "next"), scopeKid1);

  const mine = await listStudySessions(scopeKid1);
  expect(mine).toHaveLength(1);
  expect(mine[0].viewed).toEqual(["a"]);
  expect(mine[0].index).toBe(1);

  // 会话浏览只是本地会话/事件仓库，不产生 attempts（本地与待同步均为零）
  expect(await all("attempts", scopeKid1)).toEqual([]);
  expect(await all("pendingAttempts", scopeKid1)).toEqual([]);

  // 切到另一档案：列表按 scope 过滤为空，且旧 scope 写入被拒绝
  configureSession("kid-2", "student");
  expect(await listStudySessions()).toEqual([]);
  expect(() => saveStudySession(stepped, undefined, scopeKid1)).toThrow(StaleScopeError);
  // 归属不符的会话在当前 scope 下也被拒绝（同步抛出，与 saveAttempt 校验风格一致）
  expect(() => saveStudySession(stepped)).toThrow();
});

// --- R13 v2 前端：syncMeta v5、增量应用、mutations 推送与回退 ---

function testCard(id: string, word: string): Card {
  return {
    id, word, meaning: `释义-${word}`, ipa: "", example: "", translation: "",
    type: "word", emoji: "", answers: [],
  };
}

function jsonResponse(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

it("IndexedDB v4 旧库升级到 v5 保留卡片并创建 syncMeta 仓库", async () => {
  const fake = createFakeIndexedDB();
  vi.stubGlobal("indexedDB", fake);
  const dbName = "wordy-user-v5-user";
  const seedDb = await openFakeDb(fake, dbName, 4);
  await new Promise<void>((resolve, reject) => {
    const tx = seedDb.transaction("cards", "readwrite");
    tx.objectStore("cards").put({ id: "old-card-v5", word: "apple" });
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });

  configureAccount("v5-user");
  expect(await all<{ id: string }>("cards")).toEqual([{ id: "old-card-v5", word: "apple" }]);
  expect(await all("syncMeta")).toEqual([]);
  const metaRecord = { id: "cursor:parent:", cursor: "c-1", watermark: 3, scopeKey: "parent:" };
  await put("syncMeta", metaRecord);
  expect(await getSyncCursor(captureScope())).toMatchObject({ cursor: "c-1", watermark: 3 });
});

it("IndexedDB v5 旧库升级到 v6 保留既存数据并创建 courses/courseSections 仓库", async () => {
  const fake = createFakeIndexedDB();
  vi.stubGlobal("indexedDB", fake);
  const dbName = "wordy-user-v6-user";
  const seedDb = await openFakeDb(fake, dbName, 5);
  await new Promise<void>((resolve, reject) => {
    const tx = seedDb.transaction("cards", "readwrite");
    tx.objectStore("cards").put({ id: "old-card-v6", word: "apple" });
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });
  await new Promise<void>((resolve, reject) => {
    const tx = seedDb.transaction("syncMeta", "readwrite");
    tx.objectStore("syncMeta").put({ id: "cursor:parent:", cursor: "c-5", watermark: 5, scopeKey: "parent:" });
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
  });

  configureAccount("v6-user");
  // 升级仅补建新仓库：v5 的 cards 与 syncMeta 原样保留
  expect(await all<{ id: string }>("cards")).toEqual([{ id: "old-card-v6", word: "apple" }]);
  expect(await getSyncCursor(captureScope())).toMatchObject({ cursor: "c-5", watermark: 5 });
  expect(await all("courses")).toEqual([]);
  expect(await all("courseSections")).toEqual([]);
  const course = { id: "course-1", name: "英语教材" };
  const section = { id: "section-1", courseId: "course-1", name: "第一册" };
  await put("courses", course);
  await put("courseSections", section);
  expect(await get("courses", "course-1")).toEqual(course);
  expect(await get("courseSections", "section-1")).toEqual(section);
});

it("applySyncChangesPage 应用 courses/course_sections 变更与删除，pending 同 ID 保护沿用（不覆盖、版本不推进）", async () => {
  installFakeIDB();
  configureAccount("v6course-user");
  configureSession("learner-a", "parent");
  const scope = captureScope();
  await savePending("pendingCards", "cards", testCard("card-pending", "local"), scope);
  const goneCourse: FakeRecord = { id: "course-gone", name: "待删课程" };
  const goneSection: FakeRecord = { id: "section-gone", courseId: "course-gone", name: "待删册次" };
  await put("courses", goneCourse, scope);
  await put("courseSections", goneSection, scope);

  await applySyncChangesPage([
    { seq: 1, kind: "courses", id: "course-1", learnerId: "", version: 2, op: "upsert", body: { id: "course-1", name: "新课程" } },
    { seq: 2, kind: "course_sections", id: "section-1", learnerId: "", version: 3, op: "upsert", body: { id: "section-1", courseId: "course-1", name: "新册次" } },
    { seq: 3, kind: "courses", id: "course-gone", learnerId: "", version: 4, op: "delete", body: null },
    { seq: 4, kind: "course_sections", id: "section-gone", learnerId: "", version: 5, op: "delete", body: null },
    { seq: 5, kind: "cards", id: "card-pending", learnerId: "", version: 6, op: "delete", body: null },
  ], "cur-5", 5, scope);

  expect(await all<{ id: string }>("courses", scope)).toEqual([{ id: "course-1", name: "新课程" }]);
  expect(await all<{ id: string }>("courseSections", scope)).toEqual([{ id: "section-1", courseId: "course-1", name: "新册次" }]);
  expect(await getSyncVersion("courses", "course-1", scope)).toBe(2);
  expect(await getSyncVersion("course_sections", "section-1", scope)).toBe(3);
  expect(await getSyncVersion("courses", "course-gone", scope)).toBe(4);
  expect(await getSyncVersion("course_sections", "section-gone", scope)).toBe(5);
  // 混合页内 pending 同 ID 的既有保护不变：本地 pending 卡不被远端删除覆盖、其版本不推进
  expect((await all<Card>("cards", scope)).map(c => c.id)).toEqual(["card-pending"]);
  expect(await getSyncVersion("cards", "card-pending", scope)).toBe(0);
  expect(await getSyncCursor(scope)).toMatchObject({ cursor: "cur-5", watermark: 5 });
});

it("applySyncChangesPage 同事务更新数据/版本表/cursor，pending 同 ID 不覆盖不删除", async () => {
  installFakeIDB();
  configureAccount("v2page-user");
  configureSession("learner-a", "parent");
  const scope = captureScope();
  await savePending("pendingCards", "cards", testCard("card-pending", "local"), scope);
  await put("cards", testCard("card-gone", "gone"), scope);

  await applySyncChangesPage([
    { seq: 1, kind: "cards", id: "card-new", learnerId: "", version: 2, op: "upsert", body: testCard("card-new", "srv") },
    { seq: 2, kind: "cards", id: "card-gone", learnerId: "", version: 3, op: "delete", body: null },
    { seq: 3, kind: "cards", id: "card-pending", learnerId: "", version: 5, op: "delete", body: null },
  ], "cur-3", 3, scope);

  const cards = await all<Card>("cards", scope);
  expect(cards.map(c => c.id).sort()).toEqual(["card-new", "card-pending"]);
  expect(cards.find(c => c.id === "card-pending")?.word).toBe("local");
  expect(await getSyncVersion("cards", "card-new", scope)).toBe(2);
  expect(await getSyncVersion("cards", "card-gone", scope)).toBe(3);
  // pending 冲突保留：版本不推进，后续推送将以旧基版本触发冲突。
  expect(await getSyncVersion("cards", "card-pending", scope)).toBe(0);
  expect(await getSyncCursor(scope)).toMatchObject({ cursor: "cur-3", watermark: 3 });

  // acknowledgeV2：二次编辑保护 + 版本表推进。
  const sent = testCard("card-new", "sent");
  const edited = testCard("card-new", "edited");
  await savePending("pendingCards", "cards", sent, scope);
  await savePending("pendingCards", "cards", edited, scope);
  await acknowledgeV2("pendingCards", "cards", sent, testCard("card-new", "srv"), 7, "upsert", scope);
  expect((await all<Card>("pendingCards", scope)).filter(c => c.id === "card-new")).toEqual([edited]);
  expect(await all("cards", scope)).toContainEqual(edited);
  expect(await getSyncVersion("cards", "card-new", scope)).toBe(7);
  await acknowledgeV2("pendingCards", "cards", edited, edited, 8, "upsert", scope);
  expect((await all<Card>("pendingCards", scope)).filter(c => c.id === "card-new")).toEqual([]);
  expect(await getSyncVersion("cards", "card-new", scope)).toBe(8);
});

it("v2 同步：确定性 mutationId 推送、首次快照衔接 watermark、分页拉取至 hasMore=false", async () => {
  installFakeIDB();
  configureAccount("v2flow-user");
  configureSession("", "parent");
  const sentCard = testCard("local-card", "local");
  await saveCard(sentCard);
  await put("cards", testCard("gone-card", "gone"));

  const mutationBodies: Array<{ mutations: Array<Record<string, unknown>> }> = [];
  const changesSince: string[] = [];
  let snapshotCards = 0;
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", vi.fn(async (url: unknown, init?: RequestInit) => {
    const path = String(url);
    const method = init?.method ?? "GET";
    if (path === "/api/sync/v2/meta") return jsonResponse({ watermark: 10, cursor: "cur-10", protocolVersion: 2 });
    if (path === "/api/sync/v2/mutations" && method === "POST") {
      const body = JSON.parse(String(init?.body)) as { mutations: Array<Record<string, unknown>> };
      mutationBodies.push(body);
      return jsonResponse({
        results: body.mutations.map(m => ({
          mutationId: m.mutationId, status: "ok", version: 4, op: m.op, record: m.body,
        })),
      });
    }
    if (path.startsWith("/api/sync/v2/changes")) {
      const since = new URLSearchParams(path.split("?")[1] ?? "").get("since") ?? "";
      changesSince.push(since);
      if (since === "cur-10") {
        return jsonResponse({
          items: [
            { seq: 11, kind: "cards", id: "remote-card", learnerId: "", version: 2, op: "upsert", body: testCard("remote-card", "remote") },
            { seq: 12, kind: "cards", id: "gone-card", learnerId: "", version: 3, op: "delete", body: null },
          ],
          nextCursor: "cur-12", hasMore: true, watermark: 12,
        });
      }
      return jsonResponse({ items: [], nextCursor: "cur-12", hasMore: false, watermark: 12 });
    }
    if (path === "/api/cards" && method === "GET") {
      snapshotCards++;
      return jsonResponse([testCard("snap-card", "snap")]);
    }
    if (path === "/api/collections" || path === "/api/attempts") return jsonResponse([]);
    return new Response("unexpected " + path, { status: 404 });
  }));

  const result = await sync(true);
  expect(result.failures).toEqual([]);
  expect(mutationBodies).toHaveLength(1);
  const mutation = mutationBodies[0].mutations[0] as Record<string, unknown>;
  expect(mutation).toMatchObject({ kind: "cards", id: "local-card", baseVersion: 0, op: "upsert" });
  // mutationId 由确定性摘要生成：同一内容重算一致。
  expect(mutation.mutationId).toBe(await deterministicMutationId("cards", "local-card", "upsert", sentCard));
  expect(snapshotCards).toBe(1);
  expect(changesSince).toEqual(["cur-10", "cur-12"]);
  const cards = await all<Card>("cards");
  expect(cards.map(c => c.id).sort()).toEqual(["local-card", "remote-card", "snap-card"]);
  expect(await all("pendingCards")).toEqual([]);
  expect(await getSyncVersion("cards", "local-card")).toBe(4);
  expect((await getSyncCursor(captureScope()))?.cursor).toBe("cur-12");

  // 二次编辑推送携带 ack 落定的本地版本（baseVersion=4），不以 0 起步。
  await saveCard(testCard("local-card", "local2"));
  await sync(true);
  expect(mutationBodies).toHaveLength(2);
  expect(mutationBodies[1].mutations[0]).toMatchObject({ id: "local-card", baseVersion: 4 });
});

it("v2 同步：meta 404 时整程回退 v1（旧端点推送+全量快照）", async () => {
  installFakeIDB();
  configureAccount("v2fb-user");
  configureSession("", "parent");
  await saveCard(testCard("fb-card", "fallback"));
  const seen: string[] = [];
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", vi.fn(async (url: unknown, init?: RequestInit) => {
    const path = String(url);
    const method = init?.method ?? "GET";
    seen.push(`${method} ${path}`);
    if (path === "/api/sync/v2/meta") return new Response("not found", { status: 404 });
    if (path === "/api/cards" && method === "POST") return jsonResponse(JSON.parse(String(init?.body)));
    if (path === "/api/sync-revision") return jsonResponse({ revision: 5 });
    if (method === "GET") return jsonResponse([]);
    return new Response("unexpected", { status: 500 });
  }));

  const result = await sync(true);
  expect(result.failures).toEqual([]);
  expect(seen.some(s => s.includes("/sync/v2/mutations"))).toBe(false);
  expect(seen).toContain("POST /api/cards");
  expect(seen).toContain("GET /api/sync-revision");
  expect(await all("pendingCards")).toEqual([]);
});

it("v2 同步：changes 返回 410 时清空作用域、重新快照并以新 meta 水位续拉", async () => {
  installFakeIDB();
  configureAccount("v2reset-user");
  configureSession("", "parent");
  const scope = captureScope();
  await saveSyncCursor("stale-cur", 9, scope);
  let metaCalls = 0;
  const changesSince: string[] = [];
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", vi.fn(async (url: unknown) => {
    const path = String(url);
    if (path === "/api/sync/v2/meta") {
      metaCalls++;
      return jsonResponse({ watermark: 20, cursor: "cur-20", protocolVersion: 2 });
    }
    if (path.startsWith("/api/sync/v2/changes")) {
      const since = new URLSearchParams(path.split("?")[1] ?? "").get("since") ?? "";
      changesSince.push(since);
      if (since === "stale-cur") return new Response("RESET_REQUIRED", { status: 410 });
      return jsonResponse({ items: [], nextCursor: "cur-20", hasMore: false, watermark: 20 });
    }
    if (path === "/api/cards") return jsonResponse([testCard("snap2-card", "snap2")]);
    if (path === "/api/collections" || path === "/api/attempts") return jsonResponse([]);
    return new Response("unexpected " + path, { status: 404 });
  }));

  const result = await sync(true);
  expect(result.failures).toEqual([]);
  expect(metaCalls).toBe(2);
  expect(changesSince).toEqual(["stale-cur", "cur-20"]);
  expect((await all<Card>("cards")).map(c => c.id)).toContain("snap2-card");
  expect((await getSyncCursor(scope))?.cursor).toBe("cur-20");
});

it("R02 遗留空归属 pending：家长同步前拦截、回填/丢弃落盘正确，学生模式不回填不丢弃", async () => {
  installFakeIDB();
  configureAccount("r02legacy-user");
  configureSession("learner-a", "parent");
  const scope = captureScope();
  const legacy = { id: "att-legacy", cardId: "card-1", mode: "translate", answer: "x", hint: false, revealed: false, replays: 0, durationMs: 1, createdAt: "2026-01-01T00:00:00Z", result: "correct", ruleVersion: 1 };
  const mine = { ...legacy, id: "att-mine", learnerId: "learner-a" };
  // 直接以空归属播种 pending 与本地副本（模拟作用域引入前的旧数据，绕过 saveAttempt 回填）
  await savePending("pendingAttempts", "attempts", legacy, scope);
  await savePending("pendingAttempts", "attempts", mine, scope);

  const fetchMock = vi.fn(async () => jsonResponse({ watermark: 1, cursor: "cur-1", protocolVersion: 2 }));
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", fetchMock);

  await expect(listEmptyLearnerPendingAttempts(scope)).resolves.toMatchObject([{ id: "att-legacy" }]);
  const blocked = await sync(true).catch(e => e);
  expect(blocked).toBeInstanceOf(LegacyPendingConfirmationRequired);
  expect((blocked as LegacyPendingConfirmationRequired).ids).toEqual(["att-legacy"]);
  expect(fetchMock).not.toHaveBeenCalled();
  expect((await all<{ id: string }>("pendingAttempts", scope)).map(r => r.id).sort()).toEqual(["att-legacy", "att-mine"]);

  await resolveLegacyPendingAttempts("learner-b", scope);
  expect((await get("pendingAttempts", "att-legacy", scope) as { learnerId?: string }).learnerId).toBe("learner-b");
  expect((await get("attempts", "att-legacy", scope) as { learnerId?: string }).learnerId).toBe("learner-b");
  expect((await get("pendingAttempts", "att-mine", scope) as { learnerId?: string }).learnerId).toBe("learner-a");

  const legacy2 = { ...legacy, id: "att-legacy-2" };
  await savePending("pendingAttempts", "attempts", legacy2, scope);
  await discardLegacyPendingAttempts(scope);
  expect(await get("pendingAttempts", "att-legacy-2", scope)).toBeUndefined();
  // 丢弃只出队列：本地 attempts 副本保留（不误删历史），归属仍为空
  expect(await get("attempts", "att-legacy-2", scope)).toMatchObject({ id: "att-legacy-2" });

  // 学生模式：拒绝回填/丢弃，空归属继续留队等待家长，且本人记录照常推送
  configureSession("learner-a", "student");
  const studentScope = captureScope();
  const legacy3 = { ...legacy, id: "att-legacy-3" };
  const mine2 = { ...legacy, id: "att-mine-2", learnerId: "learner-a" };
  await savePending("pendingAttempts", "attempts", legacy3, studentScope);
  await savePending("pendingAttempts", "attempts", mine2, studentScope);
  await expect(resolveLegacyPendingAttempts("learner-b", studentScope)).rejects.toThrow(/家长/);
  await expect(discardLegacyPendingAttempts(studentScope)).rejects.toThrow(/家长/);
  await expect(listEmptyLearnerPendingAttempts(studentScope)).resolves.toMatchObject([{ id: "att-legacy-3" }]);

  const posted: Array<{ id: string }> = [];
  vi.stubGlobal("fetch", vi.fn(async (url: unknown, init?: RequestInit) => {
    const path = String(url);
    const method = init?.method ?? "GET";
    if (path === "/api/sync/v2/meta") return new Response("not found", { status: 404 });
    if (path === "/api/attempts" && method === "POST") {
      const body = JSON.parse(String(init?.body)) as { id: string };
      posted.push(body);
      return jsonResponse(body);
    }
    if (path === "/api/sync-revision") return jsonResponse({ revision: 9 });
    if (method === "GET") return jsonResponse([]);
    return new Response("unexpected", { status: 500 });
  }));
  const result = await sync(true);
  expect(result.failures).toEqual([]);
  expect(posted.map(r => r.id).sort()).toEqual(["att-mine", "att-mine-2"]);
  expect(await get("pendingAttempts", "att-legacy-3", studentScope)).toMatchObject({ id: "att-legacy-3" });
  expect(await get("pendingAttempts", "att-mine-2", studentScope)).toBeUndefined();
});

// --- v2 CAS 冲突处置（卡片 revision）---

type ConflictFetchState = {
  serverVersion: number;
  serverCard: Card;
  mutationBodies: Array<{ mutations: Array<Record<string, unknown>> }>;
  failStatus?: string;
};

/** 播种本地版本表旧基（version:cards:<id> 行）。 */
async function seedSyncVersion(id: string, version: number, scope: ReturnType<typeof captureScope>) {
  const record = { id: `version:cards:${id}`, kind: "cards", recordId: id, version };
  await put("syncMeta", record, scope);
}

/** 内存 fake fetch：模拟服务端 CAS（baseVersion 与服务端版本不一致回 conflict 并带 serverRecord）。 */
function installConflictFetch(state: ConflictFetchState) {
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", vi.fn(async (url: unknown, init?: RequestInit) => {
    const path = String(url);
    const method = init?.method ?? "GET";
    if (path === "/api/sync/v2/meta") return jsonResponse({ watermark: 10, cursor: "cur-10", protocolVersion: 2 });
    if (path === "/api/sync/v2/mutations" && method === "POST") {
      const body = JSON.parse(String(init?.body)) as { mutations: Array<Record<string, unknown>> };
      state.mutationBodies.push(body);
      return jsonResponse({
        results: body.mutations.map(m => {
          if (state.failStatus) return { mutationId: m.mutationId, status: state.failStatus, message: "校验失败" };
          if (m.baseVersion !== state.serverVersion) {
            return {
              mutationId: m.mutationId, status: "conflict", message: "记录已被其他设备更新",
              serverVersion: state.serverVersion, version: state.serverVersion, serverRecord: state.serverCard,
            };
          }
          state.serverVersion++;
          return { mutationId: m.mutationId, status: "ok", version: state.serverVersion, op: m.op, record: m.body };
        }),
      });
    }
    if (path.startsWith("/api/sync/v2/changes")) {
      return jsonResponse({ items: [], nextCursor: "cur-10", hasMore: false, watermark: 10 });
    }
    if (method === "GET") return jsonResponse([]);
    return new Response("unexpected " + path, { status: 404 });
  }));
}

it("v2 冲突失败携带 serverVersion/serverRecord；重定基后同 mutationId 以新基推送成功", async () => {
  installFakeIDB();
  configureAccount("conflict-rebase-user");
  configureSession("", "parent");
  const scope = captureScope();
  const localCard = testCard("card-conflict", "local");
  const serverCard = testCard("card-conflict", "server");
  const state: ConflictFetchState = { serverVersion: 3, serverCard, mutationBodies: [] };
  installConflictFetch(state);
  // 本地版本表旧基为 1；本地 pending 为已编辑版本。
  await seedSyncVersion("card-conflict", 1, scope);
  await saveCard(localCard);

  const first = await sync(true);
  expect(first.failures).toHaveLength(1);
  const failure = first.failures[0];
  expect(failure).toMatchObject({
    queue: ["pendingCards", "cards", "/cards"],
    item: localCard,
    conflict: { serverVersion: 3, serverRecord: serverCard },
  });
  // 冲突保留现场：pending 与本地目标不动、版本表仍为旧基。
  expect(await all("pendingCards", scope)).toEqual([localCard]);
  expect(await all<Card>("cards", scope)).toEqual([localCard]);
  expect(await getSyncVersion("cards", "card-conflict", scope)).toBe(1);
  expect(state.mutationBodies[0].mutations[0]).toMatchObject({ baseVersion: 1 });

  await rebaseToServerVersion(failure, scope);
  expect(await getSyncVersion("cards", "card-conflict", scope)).toBe(3);
  expect(await all("pendingCards", scope)).toEqual([localCard]);
  expect(await all<Card>("cards", scope)).toEqual([localCard]);

  const second = await sync(true);
  expect(second.failures).toEqual([]);
  expect(state.mutationBodies).toHaveLength(2);
  expect(state.mutationBodies[1].mutations[0]).toMatchObject({ baseVersion: 3 });
  // 确定性 mutationId 不含 baseVersion：重定基后同内容同 mutationId，服务端重新求值成功。
  expect(state.mutationBodies[1].mutations[0].mutationId).toBe(state.mutationBodies[0].mutations[0].mutationId);
  expect(await all("pendingCards", scope)).toEqual([]);
  expect(await all<Card>("cards", scope)).toEqual([localCard]);
  expect(await getSyncVersion("cards", "card-conflict", scope)).toBe(4);
});

it("v2 用服务器版本：删 pending、目标=服务端记录、版本表推进，下次编辑不再冲突", async () => {
  installFakeIDB();
  configureAccount("conflict-take-user");
  configureSession("", "parent");
  const scope = captureScope();
  const localCard = testCard("card-take", "local");
  const serverCard = testCard("card-take", "server");
  const state: ConflictFetchState = { serverVersion: 3, serverCard, mutationBodies: [] };
  installConflictFetch(state);
  await seedSyncVersion("card-take", 1, scope);
  await saveCard(localCard);

  const first = await sync(true);
  expect(first.failures).toHaveLength(1);
  await takeServerVersion(first.failures[0], scope);

  expect(await all("pendingCards", scope)).toEqual([]);
  expect(await all<Card>("cards", scope)).toEqual([serverCard]);
  expect(await getSyncVersion("cards", "card-take", scope)).toBe(3);
  expect(state.mutationBodies).toHaveLength(1);

  // 下次编辑以服务端版本 3 为基，不再触发冲突。
  const edited = testCard("card-take", "after");
  await saveCard(edited);
  const second = await sync(true);
  expect(second.failures).toEqual([]);
  expect(state.mutationBodies[1].mutations[0]).toMatchObject({ baseVersion: 3 });
  expect(await all<Card>("cards", scope)).toEqual([edited]);
  expect(await getSyncVersion("cards", "card-take", scope)).toBe(4);
});

it("v2 用服务器版本回退拉取路径：无 serverRecord 时拉服务端列表并同样推进版本表", async () => {
  installFakeIDB();
  configureAccount("conflict-fallback-user");
  configureSession("", "parent");
  const scope = captureScope();
  const localCard = testCard("card-fallback", "local");
  const serverCard = testCard("card-fallback", "server");
  await seedSyncVersion("card-fallback", 1, scope);
  await saveCard(localCard);
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  vi.stubGlobal("fetch", vi.fn(async (url: unknown, init?: RequestInit) => {
    const path = String(url);
    if (path === "/api/cards" && (init?.method ?? "GET") === "GET") return jsonResponse([serverCard]);
    return new Response("unexpected " + path, { status: 404 });
  }));

  const failure: SyncFailure = {
    queue: ["pendingCards", "cards", "/cards"],
    item: localCard,
    message: "记录已被其他设备更新",
    conflict: { serverVersion: 5 },
  };
  await takeServerVersion(failure, scope);

  expect(await all("pendingCards", scope)).toEqual([]);
  expect(await all<Card>("cards", scope)).toEqual([serverCard]);
  expect(await getSyncVersion("cards", "card-fallback", scope)).toBe(5);
});

it("v2 非冲突失败不携带 conflict 且行为不变；冲突处置守卫拒绝学生、非冲突与 attempts", async () => {
  installFakeIDB();
  configureAccount("conflict-guard-user");
  configureSession("", "parent");
  const scope = captureScope();
  const localCard = testCard("card-invalid", "local");
  const state: ConflictFetchState = { serverVersion: 3, serverCard: testCard("card-invalid", "server"), mutationBodies: [], failStatus: "invalid" };
  installConflictFetch(state);
  await saveCard(localCard);

  const first = await sync(true);
  expect(first.failures).toHaveLength(1);
  expect(first.failures[0].message).toBe("校验失败");
  expect(first.failures[0].conflict).toBeUndefined();
  expect(await all("pendingCards", scope)).toEqual([localCard]);

  // 非冲突失败不可走冲突处置。
  await expect(rebaseToServerVersion(first.failures[0], scope)).rejects.toThrow(/冲突/);
  await expect(takeServerVersion(first.failures[0], scope)).rejects.toThrow(/冲突/);

  // attempts 失败维持现行语义，不适用冲突处置（即使手工带上 conflict 也不放行）。
  const attemptFailure: SyncFailure = {
    queue: ["pendingAttempts", "attempts", "/attempts"],
    item: { id: "att-c", cardId: "card-invalid", learnerId: "", mode: "translate", answer: "x", hint: false, revealed: false, replays: 0, durationMs: 1, createdAt: "2026-01-01T00:00:00Z", result: "correct", ruleVersion: 1 } as SyncFailure["item"],
    message: "答题记录冲突",
    conflict: { serverVersion: 2 },
  };
  await expect(rebaseToServerVersion(attemptFailure, scope)).rejects.toThrow(/卡片与卡片库/);
  await expect(takeServerVersion(attemptFailure, scope)).rejects.toThrow(/卡片与卡片库/);

  // 学生模式拒绝且不改动版本表（沿 discardSyncFailure 的家长守卫）。
  configureSession("", "student");
  const failure: SyncFailure = {
    queue: ["pendingCards", "cards", "/cards"],
    item: localCard,
    message: "记录已被其他设备更新",
    conflict: { serverVersion: 3, serverRecord: state.serverCard },
  };
  await expect(rebaseToServerVersion(failure)).rejects.toThrow(/家长/);
  await expect(takeServerVersion(failure)).rejects.toThrow(/家长/);
  expect(await getSyncVersion("cards", "card-invalid", captureScope())).toBe(0);
});
