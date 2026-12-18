import { beforeEach, expect, test, vi } from "vitest";

vi.mock("./db", async importOriginal => ({
  ...(await importOriginal<typeof import("./db")>()),
  all: vi.fn(async () => []),
  api: vi.fn(),
  post: vi.fn(),
  mergeRemote: vi.fn(async () => {}),
  savePending: vi.fn(async () => {}),
  savePendingBatch: vi.fn(async () => {}),
  acknowledge: vi.fn(),
  applyLegacyPendingResolutions: vi.fn(async () => {}),
}));

import { acknowledge, all, api, APIError, applyLegacyPendingResolutions, captureScope, configureLearner, configureSession, isCurrentScope, learnerID, mergeRemote, post, savePending, savePendingBatch, StaleScopeError } from "./db";
import { discardLegacyPendingAttempts, discardSyncFailure, LegacyPendingConfirmationRequired, listEmptyLearnerPendingAttempts, resolveLegacyPendingAttempts, saveAttempt, saveCard, saveCollection, saveCollections, sync, type SyncFailure } from "./repository";
import type { Attempt, Collection } from "./types";

const anyScope = expect.objectContaining({
  account: "legacy",
  learner: expect.any(String),
  mode: "parent",
  epoch: expect.any(Number),
});

beforeEach(() => {
  vi.clearAllMocks();
  configureSession("", "parent");
  vi.mocked(all).mockReset().mockResolvedValue([]);
});

test("an import refresh pulls again when an older sync is still in flight", async () => {
  let finishOldPull!: (value: unknown[]) => void;
  const oldPull = new Promise<unknown[]>(resolve => { finishOldPull = resolve; });
  let cardPulls = 0;
  vi.mocked(api).mockImplementation(async path => {
    if (path !== "/cards") return [];
    cardPulls++;
    if (cardPulls === 1) return oldPull;
    return [{ id: "newly-imported-card" }];
  });
  const oldSync = sync();
  await vi.waitFor(() => expect(cardPulls).toBe(1));
  const afterImport = sync(true);
  expect(cardPulls).toBe(1);
  finishOldPull([]);
  await Promise.all([oldSync, afterImport]);
  expect(cardPulls).toBe(2);
  expect(mergeRemote).toHaveBeenCalledWith("pendingCards", "cards", [{ id: "newly-imported-card" }], anyScope);
});

test("manual sync includes all three queues saved during an older sync", async () => {
  let release!: (value: unknown[]) => void;
  const oldPull = new Promise<unknown[]>(resolve => { release = resolve; });
  let pulls = 0;
  vi.mocked(api).mockImplementation(async path => {
    if (path === "/cards" && ++pulls === 1) return oldPull;
    return [];
  });
  const oldSync = sync();
  await vi.waitFor(() => expect(pulls).toBe(1));

  const collection = { id: "offline-set", name: "离线卡片库" };
  const card = { id: "offline-card", collectionId: collection.id, word: "apple" };
  const attempt = { id: "offline-answer", cardId: card.id, answer: "apple" };
  const queues: Record<string, { id: string }[]> = {
    pendingCollections: [collection], pendingCards: [card], pendingAttempts: [attempt],
  };
  vi.mocked(all).mockImplementation(async store => queues[store] || []);
  vi.mocked(post).mockResolvedValueOnce(collection).mockResolvedValueOnce(card).mockResolvedValueOnce(attempt);
  vi.mocked(acknowledge).mockImplementation(async store => { queues[store] = []; });

  const manualSync = sync(true);
  expect(post).not.toHaveBeenCalled();
  release([]);
  await Promise.all([oldSync, manualSync]);
  expect(vi.mocked(post).mock.calls).toEqual([
    ["/collections", collection, undefined, anyScope],
    ["/cards", card, undefined, anyScope],
    ["/attempts", attempt, undefined, anyScope],
  ]);
  expect(acknowledge).toHaveBeenCalledTimes(3);
  expect(Object.values(queues).flat()).toEqual([]);
  expect(pulls).toBe(2);
});

test("manual sync retries after the older sync fails", async () => {
  let fail!: (reason: Error) => void;
  const oldPull = new Promise<unknown[]>((_resolve, reject) => { fail = reject; });
  let pulls = 0;
  vi.mocked(api).mockImplementation(async path => {
    if (path === "/cards" && ++pulls === 1) return oldPull;
    return [];
  });
  const oldSync = sync().catch(() => {});
  await vi.waitFor(() => expect(pulls).toBe(1));
  const manualSync = sync(true);
  fail(new Error("connection lost"));
  await Promise.all([oldSync, manualSync]);
  expect(pulls).toBe(2);
});

test("a rejected record stays queued while unrelated records upload and download", async () => {
  const invalid = { id: "invalid", name: "" };
  const valid = { id: "valid", word: "apple" };
  vi.mocked(all).mockImplementation(async store =>
    store === "pendingCollections" ? [invalid] : store === "pendingCards" ? [valid] : [],
  );
  vi.mocked(post).mockRejectedValueOnce(new APIError(400, "卡片库名称必填")).mockResolvedValueOnce(valid);
  vi.mocked(api).mockResolvedValue([]);
  const result = await sync(true);
  expect(result.failures).toEqual([{ queue: ["pendingCollections", "collections", "/collections"], item: invalid, message: "卡片库名称必填" }]);
  expect(acknowledge).toHaveBeenCalledTimes(1);
  expect(acknowledge).toHaveBeenCalledWith("pendingCards", "cards", valid, valid, anyScope);
  expect(mergeRemote).toHaveBeenCalledTimes(3);
});

test("unchanged server revisions skip full pulls until an edit arrives", async () => {
  let revision = 42;
  vi.mocked(api).mockImplementation(async path => path === "/sync-revision" ? { revision } : []);
  expect((await sync(true)).changed).toBe(true);
  vi.mocked(api).mockClear();
  expect((await sync()).changed).toBe(false);
  // R13 v2：每轮先协商 meta（此处 mock 返回空数组形状无效 → 回退 v1），再查 sync-revision。
  expect(vi.mocked(api).mock.calls).toEqual([
    ["/sync/v2/meta", {}, anyScope],
    ["/sync-revision", {}, anyScope],
  ]);
  revision++;
  expect((await sync()).changed).toBe(true);
  expect(api).toHaveBeenCalledWith("/cards", {}, anyScope);
});

test("existing cards can be moved when Go emits null for optional answers", async () => {
  const card = {
    id: "legacy", collectionId: "destination", word: "apple", meaning: "苹果", ipa: "",
    example: "", translation: "", type: "word" as const, emoji: "🍎", answers: null,
  };
  await saveCard(card);
  expect(savePending).toHaveBeenCalledWith("pendingCards", "cards", card, anyScope);
});

test("offline pending attempts keep original learnerId after switching learners", async () => {
  const pendingAttempts: Attempt[] = [];
  vi.mocked(savePending).mockImplementation(async (pending, _target, value) => {
    if (pending === "pendingAttempts") pendingAttempts.push(value as Attempt);
  });
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [...pendingAttempts] : []));
  vi.mocked(post).mockImplementation(async (_path, item) => item);
  vi.mocked(acknowledge).mockImplementation(async (_pending, _target, sent) => {
    const index = pendingAttempts.findIndex(item => item.id === sent.id);
    if (index >= 0) pendingAttempts.splice(index, 1);
  });
  vi.mocked(api).mockImplementation(async path => (path === "/sync-revision" ? { revision: 10 } : []));

  // 档案 A 断网作答
  configureLearner("learner-a");
  await saveAttempt({
    id: "att-a",
    cardId: "apple",
    mode: "translate",
    answer: "apple",
    hint: false,
    revealed: false,
    replays: 0,
    durationMs: 1200,
    createdAt: "2026-12-03T01:00:00Z",
    result: "correct",
    ruleVersion: 1,
  });

  // 切换到档案 B 后再作答
  configureLearner("learner-b");
  await saveAttempt({
    id: "att-b",
    cardId: "apple",
    mode: "translate",
    answer: "apple",
    hint: false,
    revealed: false,
    replays: 0,
    durationMs: 900,
    createdAt: "2026-12-03T01:01:00Z",
    result: "correct",
    ruleVersion: 1,
  });

  expect(pendingAttempts.map(item => [item.id, item.learnerId])).toEqual([
    ["att-a", "learner-a"],
    ["att-b", "learner-b"],
  ]);

  // 断网重连同步，两条记录各自携带原 learnerId，不串档；同步本身贯穿当前（B）scope
  const syncScope = captureScope();
  await sync(true);
  expect(vi.mocked(post).mock.calls).toEqual([
    ["/attempts", expect.objectContaining({ id: "att-a", learnerId: "learner-a" }), undefined, syncScope],
    ["/attempts", expect.objectContaining({ id: "att-b", learnerId: "learner-b" }), undefined, syncScope],
  ]);
  expect(pendingAttempts).toEqual([]);
});

test("saveCollection normalizes personal labels, distinguishes explicit clear from absent, and enforces bounds", async () => {
  const legacy: Collection = { id: "c-legacy", name: "旧卡片库", description: "", archived: false };
  await saveCollection(legacy);
  expect(savePending).toHaveBeenLastCalledWith("pendingCollections", "collections", legacy, anyScope);
  expect("labels" in (vi.mocked(savePending).mock.calls.at(-1)?.[2] as Record<string, unknown>)).toBe(false);

  await saveCollection({
    id: "c-tagged",
    name: "三年级",
    description: "",
    archived: false,
    labels: ["  绘本 ", "Unit  1", "unit 1"],
  });
  expect(savePending).toHaveBeenLastCalledWith(
    "pendingCollections",
    "collections",
    expect.objectContaining({ id: "c-tagged", labels: ["绘本", "Unit 1"] }),
    anyScope,
  );

  await saveCollection({
    id: "c-cleared",
    name: "清空标签",
    description: "",
    archived: false,
    labels: [],
  });
  expect(savePending).toHaveBeenLastCalledWith(
    "pendingCollections",
    "collections",
    expect.objectContaining({ id: "c-cleared", labels: [] }),
    anyScope,
  );

  expect(() =>
    saveCollection({
      id: "c-invalid",
      name: "超限",
      description: "",
      archived: false,
      labels: ["1", "2", "3", "4", "5", "6", "7", "8", "9"],
    }),
  ).toThrow("卡片库标签最多 8 个");
});

test("a collection batch validates all updates before writing either local store", async () => {
  const first: Collection = { id: "first", name: "第一课", description: "", archived: false, labels: [" 课内 ", "课内"] };
  const second: Collection = { id: "second", name: "第二课", description: "", archived: false, labels: [] };
  expect(() => saveCollections([first, { ...second, name: "" }])).toThrow("请输入卡片库名称");
  expect(savePendingBatch).not.toHaveBeenCalled();

  await saveCollections([first, second]);
  expect(savePendingBatch).toHaveBeenCalledExactlyOnceWith("pendingCollections", "collections", [
    { ...first, labels: ["课内"] },
    second,
  ], anyScope);
});

test("延迟响应在切换学习档案后不写入新档案（A→B）", async () => {
  configureSession("learner-a", "parent");
  const scopeA = captureScope();
  const attempt = {
    id: "att-late", cardId: "apple", learnerId: "learner-a", mode: "translate" as const,
    answer: "apple", hint: false, revealed: false, replays: 0, durationMs: 10,
    createdAt: "2026-12-03T01:00:00Z", result: "correct" as const, ruleVersion: 1,
  };
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [attempt] : []));
  let resolvePost!: (value: unknown) => void;
  vi.mocked(post).mockImplementation((() => new Promise(resolve => { resolvePost = resolve; })) as never);
  vi.mocked(api).mockResolvedValue({ revision: 1 });

  const pending = sync(true);
  await vi.waitFor(() => expect(post).toHaveBeenCalled());
  expect(vi.mocked(post).mock.calls[0][3]).toEqual(scopeA);

  configureSession("learner-b", "parent");
  resolvePost(attempt);

  await expect(pending).rejects.toBeInstanceOf(StaleScopeError);
  expect(acknowledge).not.toHaveBeenCalled();
  expect(mergeRemote).not.toHaveBeenCalled();
});

test("A→B→A 的 ABA 晚到响应被代际捕获，同名档案也不放行", async () => {
  configureSession("learner-a", "parent");
  const scopeA = captureScope();
  const attempt = {
    id: "att-aba", cardId: "apple", learnerId: "learner-a", mode: "translate" as const,
    answer: "apple", hint: false, revealed: false, replays: 0, durationMs: 10,
    createdAt: "2026-12-03T01:00:00Z", result: "correct" as const, ruleVersion: 1,
  };
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [attempt] : []));
  let resolvePost!: (value: unknown) => void;
  vi.mocked(post).mockImplementation((() => new Promise(resolve => { resolvePost = resolve; })) as never);
  vi.mocked(api).mockResolvedValue({ revision: 1 });

  const pending = sync(true);
  await vi.waitFor(() => expect(post).toHaveBeenCalled());

  configureSession("learner-b", "parent");
  configureSession("learner-a", "parent");
  expect(learnerID()).toBe("learner-a");
  expect(isCurrentScope(scopeA)).toBe(false);
  resolvePost(attempt);

  await expect(pending).rejects.toBeInstanceOf(StaleScopeError);
  expect(acknowledge).not.toHaveBeenCalled();
  expect(mergeRemote).not.toHaveBeenCalled();
});

test("学生模式遇 403 只记录失败并继续后续 attempts，且不推送卡片与其他档案记录", async () => {
  configureSession("learner-a", "student");
  const first = { id: "att-403", cardId: "apple", learnerId: "learner-a", answer: "x" };
  const second = { id: "att-ok", cardId: "apple", learnerId: "learner-a", answer: "y" };
  const other = { id: "att-other", cardId: "apple", learnerId: "learner-b", answer: "z" };
  const card = { id: "card-1", word: "banana" };
  vi.mocked(all).mockImplementation(async store =>
    store === "pendingAttempts" ? [first, second, other] : store === "pendingCards" ? [card] : [],
  );
  vi.mocked(post)
    .mockRejectedValueOnce(new APIError(403, "无权操作"))
    .mockResolvedValueOnce(second as never);
  vi.mocked(api).mockImplementation(async path => (path === "/sync-revision" ? { revision: 7 } : []));

  const result = await sync(true);

  expect(result.failures).toEqual([
    { queue: ["pendingAttempts", "attempts", "/attempts"], item: first, message: "无权操作" },
  ]);
  expect(vi.mocked(post).mock.calls.map(call => call[1])).toEqual([first, second]);
  expect(acknowledge).toHaveBeenCalledTimes(1);
});

test("并行 sync(fresh) 在同一 scope 只排队一次额外同步", async () => {
  configureSession("learner-par", "parent");
  let release!: (value: unknown[]) => void;
  const oldPull = new Promise<unknown[]>(resolve => { release = resolve; });
  let pulls = 0;
  vi.mocked(api).mockImplementation(async path => {
    if (path === "/sync-revision") return { revision: 3 };
    if (path === "/cards" && ++pulls === 1) return oldPull;
    return [];
  });
  const first = sync(true);
  await vi.waitFor(() => expect(pulls).toBe(1));

  const freshA = sync(true);
  const freshB = sync(true);
  const joined = sync(false);
  expect(freshA).toBe(freshB);
  expect(joined).toBe(first);

  release([]);
  await Promise.all([first, freshA]);
  expect(pulls).toBe(2);
});

test("discardSyncFailure 在学生模式被拒绝且不调用服务端或 ack", async () => {
  configureSession("learner-a", "student");
  const failure: SyncFailure = {
    queue: ["pendingAttempts", "attempts", "/attempts"],
    item: {
      id: "att-x", cardId: "apple", learnerId: "learner-a", mode: "translate",
      answer: "x", hint: false, revealed: false, replays: 0, durationMs: 1,
      createdAt: "2026-12-03T01:00:00Z", result: "correct", ruleVersion: 1,
    },
    message: "无权操作",
  };
  await expect(discardSyncFailure(failure)).rejects.toThrow(/家长/);
  expect(api).not.toHaveBeenCalled();
  expect(acknowledge).not.toHaveBeenCalled();
});

test("discardSyncFailure 在家长模式贯穿同一 scope 并以服务端版本 ack", async () => {
  configureSession("learner-a", "parent");
  const scope = captureScope();
  const item = {
    id: "att-x", cardId: "apple", learnerId: "learner-a", mode: "translate" as const,
    answer: "x", hint: false, revealed: false, replays: 0, durationMs: 1,
    createdAt: "2026-12-03T01:00:00Z", result: "correct" as const, ruleVersion: 1,
  };
  const server = { ...item, answer: "server" };
  const failure: SyncFailure = { queue: ["pendingAttempts", "attempts", "/attempts"], item, message: "校验失败" };
  vi.mocked(api).mockResolvedValue([server]);

  await discardSyncFailure(failure);

  expect(api).toHaveBeenCalledWith("/attempts", {}, scope);
  expect(acknowledge).toHaveBeenCalledWith("pendingAttempts", "attempts", item, server, scope);
});

// --- R02 遗留空归属 pending ---

function legacyAttempt(id: string, learnerId?: string) {
  return {
    id, cardId: "apple", learnerId, mode: "translate" as const,
    answer: "x", hint: false, revealed: false, replays: 0, durationMs: 1,
    createdAt: "2026-12-03T01:00:00Z", result: "correct" as const, ruleVersion: 1,
  };
}

test("家长模式有空归属 pending 时同步在入口暂停：不推送不拉取不 ack，条目留队", async () => {
  configureSession("learner-a", "parent");
  const scope = captureScope();
  const empty = legacyAttempt("legacy-empty");
  const mine = legacyAttempt("att-mine", "learner-a");
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [empty, mine] : []));

  const error = await sync(true).catch(e => e);
  expect(error).toBeInstanceOf(LegacyPendingConfirmationRequired);
  expect((error as LegacyPendingConfirmationRequired).ids).toEqual(["legacy-empty"]);
  expect(post).not.toHaveBeenCalled();
  expect(api).not.toHaveBeenCalled();
  expect(acknowledge).not.toHaveBeenCalled();
  expect(mergeRemote).not.toHaveBeenCalled();
  expect(scope).toEqual(captureScope());
  // 再次同步仍被拦截（节流是 App 层提示策略，repository 层始终不放行空归属出站）
  await expect(sync(true)).rejects.toBeInstanceOf(LegacyPendingConfirmationRequired);
  expect(post).not.toHaveBeenCalled();
});

test("学生模式不拦截空归属同步：空归属被过滤留队、本人记录照常推送", async () => {
  configureSession("learner-a", "student");
  const empty = legacyAttempt("legacy-empty");
  const mine = legacyAttempt("att-mine", "learner-a");
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [empty, mine] : []));
  vi.mocked(post).mockImplementation(async (_path, item) => item);
  vi.mocked(api).mockImplementation(async path => (path === "/sync-revision" ? { revision: 1 } : []));

  const result = await sync(true);
  expect(result.failures).toEqual([]);
  expect(vi.mocked(post).mock.calls.map(call => (call[1] as { id: string }).id)).toEqual(["att-mine"]);
});

test("回填只改写空归属条目并贯穿同一 scope，已归属条目不进 resolutions", async () => {
  configureSession("learner-a", "parent");
  const scope = captureScope();
  const empty = legacyAttempt("legacy-empty");
  const blank = legacyAttempt("legacy-blank", "");
  const mine = legacyAttempt("att-mine", "learner-a");
  const other = legacyAttempt("att-other", "learner-b");
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [empty, mine, blank, other] : []));

  const assigned = await resolveLegacyPendingAttempts("learner-b");
  expect(assigned.map(item => [item.id, item.learnerId])).toEqual([
    ["legacy-empty", "learner-b"],
    ["legacy-blank", "learner-b"],
  ]);
  expect(applyLegacyPendingResolutions).toHaveBeenCalledWith([
    { id: "legacy-empty", learnerId: "learner-b" },
    { id: "legacy-blank", learnerId: "learner-b" },
  ], scope);
});

test("丢弃只对空归属条目发出移除决议（无 learnerId），学生模式拒绝回填与丢弃", async () => {
  configureSession("learner-a", "parent");
  const scope = captureScope();
  const empty = legacyAttempt("legacy-empty");
  const mine = legacyAttempt("att-mine", "learner-a");
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [empty, mine] : []));

  const discarded = await discardLegacyPendingAttempts();
  expect(discarded.map(item => item.id)).toEqual(["legacy-empty"]);
  expect(applyLegacyPendingResolutions).toHaveBeenCalledWith([{ id: "legacy-empty" }], scope);

  vi.mocked(applyLegacyPendingResolutions).mockClear();
  configureSession("learner-a", "student");
  await expect(resolveLegacyPendingAttempts("learner-b")).rejects.toThrow(/家长/);
  await expect(discardLegacyPendingAttempts()).rejects.toThrow(/家长/);
  expect(applyLegacyPendingResolutions).not.toHaveBeenCalled();
  // 学生模式仅列出空归属供提示，不改写队列
  await expect(listEmptyLearnerPendingAttempts()).resolves.toEqual([empty]);
});

test("回填后同步走正常推送：空归属消失且条目携带新 learnerId 出站并 ack", async () => {
  configureSession("learner-a", "parent");
  const pendingAttempts = [legacyAttempt("legacy-empty"), legacyAttempt("att-mine", "learner-a")];
  vi.mocked(all).mockImplementation(async store => (store === "pendingAttempts" ? [...pendingAttempts] : []));
  vi.mocked(applyLegacyPendingResolutions).mockImplementation(async resolutions => {
    for (const r of resolutions) {
      const index = pendingAttempts.findIndex(item => item.id === r.id);
      if (index >= 0 && r.learnerId) pendingAttempts[index] = { ...pendingAttempts[index], learnerId: r.learnerId };
      if (index >= 0 && !r.learnerId) pendingAttempts.splice(index, 1);
    }
  });
  vi.mocked(post).mockImplementation(async (_path, item) => item);
  vi.mocked(acknowledge).mockImplementation(async (_pending, _target, sent) => {
    const index = pendingAttempts.findIndex(item => item.id === sent.id);
    if (index >= 0) pendingAttempts.splice(index, 1);
  });
  vi.mocked(api).mockImplementation(async path => (path === "/sync-revision" ? { revision: 1 } : []));

  await resolveLegacyPendingAttempts("learner-b");
  expect(pendingAttempts.map(item => item.learnerId)).toEqual(["learner-b", "learner-a"]);

  await sync(true);
  expect(vi.mocked(post).mock.calls.map(call => (call[1] as { id: string; learnerId?: string }).learnerId)).toEqual(["learner-b", "learner-a"]);
  expect(pendingAttempts).toEqual([]);
});
