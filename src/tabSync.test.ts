import { afterEach, describe, expect, it, vi } from "vitest";
import {
  TAB_SYNC_CHANNEL,
  buildScopeChangeMessage,
  createTabSync,
  parseScopeChangeMessage,
  parseScopeIdentity,
  sameScopeIdentity,
  type ScopeIdentity,
} from "./tabSync";

// 内存 BroadcastChannel 伪实现：同名实例间投递（发送方不回声，与浏览器语义一致），
// 供双实例互通、坏消息丢弃与降级测试，不依赖 jsdom/真实标签页。
class FakeBroadcastChannel {
  static instances = new Set<FakeBroadcastChannel>();
  static reset() {
    FakeBroadcastChannel.instances.clear();
  }
  name: string;
  listeners = new Set<(event: { data: unknown }) => void>();
  closed = false;
  constructor(name: string) {
    this.name = name;
    FakeBroadcastChannel.instances.add(this);
  }
  postMessage(message: unknown) {
    if (this.closed) return;
    for (const peer of [...FakeBroadcastChannel.instances]) {
      if (peer === this || peer.closed || peer.name !== this.name) continue;
      for (const listener of [...peer.listeners]) listener({ data: message });
    }
  }
  addEventListener(_type: string, listener: (event: { data: unknown }) => void) {
    void _type;
    this.listeners.add(listener);
  }
  removeEventListener(_type: string, listener: (event: { data: unknown }) => void) {
    void _type;
    this.listeners.delete(listener);
  }
  close() {
    this.closed = true;
    FakeBroadcastChannel.instances.delete(this);
  }
  unref() {}
  /** 直接向本实例的监听者投递任意数据（模拟其他标签页发来的协议外消息）。 */
  deliver(data: unknown) {
    for (const listener of [...this.listeners]) listener({ data });
  }
}

const fakeFactory = (name: string) => new FakeBroadcastChannel(name);

const identity = (overrides: Partial<ScopeIdentity> = {}): ScopeIdentity => ({
  account: "user-1",
  learner: "learner-a",
  mode: "parent",
  ...overrides,
});

afterEach(() => {
  FakeBroadcastChannel.reset();
  vi.unstubAllGlobals();
});

describe("sameScopeIdentity 身份三元组比对", () => {
  it.each([
    { name: "三元组全等", a: identity(), b: identity(), expected: true },
    { name: "仅 epoch 不同、身份相同", a: { ...identity(), epoch: 1 }, b: { ...identity(), epoch: 99 }, expected: true },
    { name: "账号不同", a: identity(), b: identity({ account: "user-2" }), expected: false },
    { name: "档案不同", a: identity(), b: identity({ learner: "learner-b" }), expected: false },
    { name: "模式不同", a: identity(), b: identity({ mode: "student" }), expected: false },
    { name: "双方档案均为空", a: identity({ learner: "" }), b: identity({ learner: "" }), expected: true },
    { name: "空档案与非空档案", a: identity({ learner: "" }), b: identity(), expected: false },
    { name: "legacy 账号与真实账号", a: identity({ account: "legacy" }), b: identity(), expected: false },
  ])("$name", ({ a, b, expected }) => {
    expect(sameScopeIdentity(a, b)).toBe(expected);
    // 比对应对称（接收端以本地作用域对远端广播，顺序不影响结论）
    expect(sameScopeIdentity(b, a)).toBe(expected);
  });

  it.each([null, undefined, "user-1", 42, {}, { account: "user-1" }])(
    "任一入参无效时判为不一致：%j",
    (bad) => {
      expect(sameScopeIdentity(bad, identity())).toBe(false);
      expect(sameScopeIdentity(identity(), bad)).toBe(false);
    },
  );
});

describe("parseScopeIdentity 结构校验", () => {
  it.each([
    { name: "合法身份", value: identity(), expected: identity() },
    { name: "合法学生模式", value: identity({ mode: "student" }), expected: identity({ mode: "student" }) },
    { name: "携带 epoch 的作用域对象只取三元组", value: { ...identity(), epoch: 7 }, expected: identity() },
    { name: "模式非法", value: identity({ mode: "admin" as ScopeIdentity["mode"] }), expected: null },
    { name: "账号非字符串", value: { ...identity(), account: 1 }, expected: null },
    { name: "档案缺失", value: { account: "user-1", mode: "parent" }, expected: null },
    { name: "非对象", value: "user-1", expected: null },
    { name: "null", value: null, expected: null },
    { name: "数组", value: [identity()], expected: null },
  ])("$name", ({ value, expected }) => {
    expect(parseScopeIdentity(value)).toEqual(expected);
  });
});

describe("通道消息构造与校验", () => {
  it("构造的消息只含类型/版本/身份三元组，不携带 epoch", () => {
    const source = identity();
    const message = buildScopeChangeMessage(source);
    expect(message).toEqual({ type: "wordy-scope-changed", version: 1, identity: identity() });
    expect(message.identity).not.toBe(source);
    expect("epoch" in message.identity).toBe(false);
  });

  it.each([
    { name: "合法消息", value: buildScopeChangeMessage(identity()), expected: identity() },
    { name: "类型不符", value: { type: "other", version: 1, identity: identity() }, expected: null },
    { name: "版本不符", value: { type: "wordy-scope-changed", version: 2, identity: identity() }, expected: null },
    { name: "缺身份", value: { type: "wordy-scope-changed", version: 1 }, expected: null },
    { name: "身份模式非法", value: { type: "wordy-scope-changed", version: 1, identity: identity({ mode: "admin" as never }) }, expected: null },
    { name: "非对象消息", value: "wordy-scope-changed", expected: null },
    { name: "null 消息", value: null, expected: null },
  ])("$name 时丢弃或解析", ({ value, expected }) => {
    const parsed = parseScopeChangeMessage(value);
    expect(parsed?.identity ?? null).toEqual(expected);
  });
});

describe("通道广播与监听", () => {
  it("一页广播另一页收到，发送方自身不回声", () => {
    const sender = createTabSync(fakeFactory);
    const receiver = createTabSync(fakeFactory);
    const seenBySender: ScopeIdentity[] = [];
    const seenByReceiver: ScopeIdentity[] = [];
    const offSender = sender.subscribeScope((id) => seenBySender.push(id));
    const offReceiver = receiver.subscribeScope((id) => seenByReceiver.push(id));

    expect(sender.broadcastScope(identity({ learner: "learner-b" }))).toBe(true);
    expect(seenByReceiver).toEqual([identity({ learner: "learner-b" })]);
    expect(seenBySender).toEqual([]);

    offReceiver();
    sender.broadcastScope(identity({ learner: "learner-c" }));
    expect(seenByReceiver).toHaveLength(1);
    offSender();
  });

  it("坏消息被丢弃：仅合法消息回调", () => {
    const receiver = createTabSync(fakeFactory);
    const seen: ScopeIdentity[] = [];
    const off = receiver.subscribeScope((id) => seen.push(id));
    const channel = [...FakeBroadcastChannel.instances].find((c) => c.name === TAB_SYNC_CHANNEL);
    expect(channel).toBeDefined();
    channel!.deliver({ type: "wordy-scope-changed", version: 1, identity: identity({ mode: "admin" as ScopeIdentity["mode"] }) });
    channel!.deliver("garbage");
    channel!.deliver(buildScopeChangeMessage(identity({ learner: "learner-b" })));
    expect(seen).toEqual([identity({ learner: "learner-b" })]);
    off();
  });

  it("noteScopeIdentity 只在身份相对基线实际变化时广播", () => {
    const tab = createTabSync(fakeFactory);
    const peer = createTabSync(fakeFactory);
    const seen: ScopeIdentity[] = [];
    const off = peer.subscribeScope((id) => seen.push(id));

    // 基线未建立：首次 note 只确立基线不广播
    expect(tab.noteScopeIdentity(identity())).toBe(false);
    // 同值不广播
    expect(tab.noteScopeIdentity(identity())).toBe(false);
    // 档案变化广播一次
    expect(tab.noteScopeIdentity(identity({ learner: "learner-b" }))).toBe(true);
    // 重复同值不再广播
    expect(tab.noteScopeIdentity(identity({ learner: "learner-b" }))).toBe(false);
    // 模式变化广播
    expect(tab.noteScopeIdentity(identity({ learner: "learner-b", mode: "student" }))).toBe(true);

    expect(seen).toEqual([
      identity({ learner: "learner-b" }),
      identity({ learner: "learner-b", mode: "student" }),
    ]);
    off();
  });

  it("establishScope 只更新基线：后续同值不广播、变化才广播", () => {
    const tab = createTabSync(fakeFactory);
    const peer = createTabSync(fakeFactory);
    const seen: ScopeIdentity[] = [];
    const off = peer.subscribeScope((id) => seen.push(id));

    tab.establishScope(identity());
    expect(tab.noteScopeIdentity(identity())).toBe(false);
    expect(tab.noteScopeIdentity(identity({ account: "user-2" }))).toBe(true);
    expect(seen).toEqual([identity({ account: "user-2" })]);
    off();
  });
});

describe("无 BroadcastChannel 时静默降级", () => {
  it.each([
    { name: "工厂抛错", factory: () => { throw new Error("no BroadcastChannel"); } },
    { name: "工厂返回不可用", factory: () => undefined },
  ])("$name：广播/监听/基线记录均不抛错", ({ factory }) => {
    const tab = createTabSync(factory as never);
    const handler = vi.fn();
    expect(() => tab.establishScope(identity())).not.toThrow();
    expect(() => {
      tab.broadcastScope(identity());
    }).not.toThrow();
    expect(tab.broadcastScope(identity())).toBe(false);
    let unsubscribe: (() => void) | undefined;
    expect(() => {
      unsubscribe = tab.subscribeScope(handler);
    }).not.toThrow();
    expect(() => unsubscribe?.()).not.toThrow();
    expect(handler).not.toHaveBeenCalled();
    expect(() => tab.noteScopeIdentity(identity({ learner: "learner-b" }))).not.toThrow();
  });

  it("默认工厂在当前（node）环境不抛错", () => {
    const tab = createTabSync();
    expect(typeof tab.broadcastScope(identity())).toBe("boolean");
    const off = tab.subscribeScope(() => {});
    expect(() => off()).not.toThrow();
  });
});

describe("db 层发送点：冷启动确立不发、真实切换才发", () => {
  it("configureAccount/configureSession 序列去重", async () => {
    vi.stubGlobal("BroadcastChannel", FakeBroadcastChannel);
    const { configureAccount, configureSession } = await import("./db");
    const observer = createTabSync(fakeFactory);
    const seen: ScopeIdentity[] = [];
    const off = observer.subscribeScope((id) => seen.push(id));

    // 冷启动：账号确立 + 首次档案/模式确立均不广播
    configureAccount("tab-sync-user");
    configureSession("learner-a", "parent");
    // 同值重复调用不广播
    configureSession("learner-a", "parent");
    expect(seen).toEqual([]);

    // 真实档案切换广播（仅账号/档案/模式三元组）
    configureSession("learner-b", "parent");
    expect(seen).toEqual([{ account: "tab-sync-user", learner: "learner-b", mode: "parent" }]);

    // 真实模式切换广播
    configureSession("learner-b", "student");
    expect(seen).toEqual([
      { account: "tab-sync-user", learner: "learner-b", mode: "parent" },
      { account: "tab-sync-user", learner: "learner-b", mode: "student" },
    ]);

    // 账号变化广播：重置档案/模式后以新三元组通知
    configureAccount("tab-sync-user-2");
    expect(seen).toEqual([
      { account: "tab-sync-user", learner: "learner-b", mode: "parent" },
      { account: "tab-sync-user", learner: "learner-b", mode: "student" },
      { account: "tab-sync-user-2", learner: "", mode: "parent" },
    ]);

    off();
  });
});
