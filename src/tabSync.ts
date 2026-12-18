/**
 * 跨标签页作用域同步（BroadcastChannel）。
 *
 * 只同步「身份三元组」账号/档案/模式（account/learner/mode）：作用域里的代际 epoch
 * 是各标签页自己的计数、标签间不同步，绝不参与比对（epoch 仍只做本页 scope 守卫）。
 *
 * 无 BroadcastChannel（旧 WebKit、测试环境等）时全部静默降级：广播返回 false、
 * 订阅为 no-op，调用方不感知异常，单标签行为与降级前完全一致（风格同 db.ts 的
 * AbortSignal 手工合并、theme.ts 的 storage 特性检测：typeof 探测 + try/catch）。
 */
export type ScopeIdentity = { account: string; learner: string; mode: "parent" | "student" };

export const TAB_SYNC_CHANNEL = "wordy-scope-sync-v1";
export const SCOPE_CHANGED_TYPE = "wordy-scope-changed";
export const SCOPE_CHANGED_VERSION = 1;

export type ScopeChangeMessage = {
  type: typeof SCOPE_CHANGED_TYPE;
  version: typeof SCOPE_CHANGED_VERSION;
  identity: ScopeIdentity;
};

const MODES = new Set<string>(["parent", "student"]);

/** 从任意值提取身份三元组；字段类型/模式枚举不合法返回 null（额外字段如 epoch 被忽略）。 */
export function parseScopeIdentity(value: unknown): ScopeIdentity | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  if (typeof record.account !== "string" || typeof record.learner !== "string") return null;
  if (typeof record.mode !== "string" || !MODES.has(record.mode)) return null;
  return { account: record.account, learner: record.learner, mode: record.mode as ScopeIdentity["mode"] };
}

/** 三元组全等才算同一身份；任一入参无效判为不一致。只比 account/learner/mode，不比 epoch。 */
export function sameScopeIdentity(a: unknown, b: unknown): boolean {
  const left = parseScopeIdentity(a);
  const right = parseScopeIdentity(b);
  if (!left || !right) return false;
  return left.account === right.account && left.learner === right.learner && left.mode === right.mode;
}

/** 构造广播消息（只带三元组，克隆源对象，不携带 epoch）。 */
export function buildScopeChangeMessage(identity: ScopeIdentity): ScopeChangeMessage {
  return {
    type: SCOPE_CHANGED_TYPE,
    version: SCOPE_CHANGED_VERSION,
    identity: { account: identity.account, learner: identity.learner, mode: identity.mode },
  };
}

/** 校验通道消息；结构不符（坏消息/异版本/异来源协议）返回 null，接收方丢弃。 */
export function parseScopeChangeMessage(value: unknown): ScopeChangeMessage | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  if (record.type !== SCOPE_CHANGED_TYPE || record.version !== SCOPE_CHANGED_VERSION) return null;
  const identity = parseScopeIdentity(record.identity);
  if (!identity) return null;
  return { type: SCOPE_CHANGED_TYPE, version: SCOPE_CHANGED_VERSION, identity };
}

/** 本模块所需的 BroadcastChannel 最小面（真实实例与测试替身共用）。 */
export type BroadcastChannelLike = {
  postMessage(message: unknown): void;
  addEventListener(type: "message", listener: (event: { data: unknown }) => void): void;
  removeEventListener(type: "message", listener: (event: { data: unknown }) => void): void;
  close?: () => void;
  /** Node 特有：浏览器实例无此方法；有则调用，避免通道保活测试进程。 */
  unref?: () => void;
};
export type BroadcastChannelFactory = (name: string) => BroadcastChannelLike | undefined;

function defaultFactory(name: string): BroadcastChannelLike | undefined {
  try {
    const ctor = (globalThis as { BroadcastChannel?: unknown }).BroadcastChannel;
    if (typeof ctor !== "function") return undefined;
    const channel = new (ctor as new (name: string) => BroadcastChannelLike)(name);
    try {
      channel.unref?.();
    } catch {
      // unref 仅为测试进程清理的尽力而为，失败不影响浏览器语义
    }
    return channel;
  } catch {
    return undefined;
  }
}

export type TabSync = {
  /** 向其他标签页广播身份变化；无通道或发送失败静默返回 false。 */
  broadcastScope(identity: ScopeIdentity): boolean;
  /** 订阅其他标签页的身份变化；无通道时返回 no-op 退订函数。 */
  subscribeScope(handler: (identity: ScopeIdentity) => void): () => void;
  /** 只确立基线不广播（冷启动初始化：避免双标签启动互轰、重载页反向打扰切换方）。 */
  establishScope(identity: ScopeIdentity): void;
  /**
   * 记录一次身份变更：基线未建立时只确立不广播；与基线同值不广播；
   * 实际变化时先更新基线再广播。返回是否已发出广播。
   */
  noteScopeIdentity(identity: ScopeIdentity): boolean;
};

export function createTabSync(factory: BroadcastChannelFactory = defaultFactory): TabSync {
  let channel: BroadcastChannelLike | null | undefined;
  let baseline: ScopeIdentity | null = null;

  function getChannel(): BroadcastChannelLike | null {
    if (channel !== undefined) return channel;
    try {
      channel = factory(TAB_SYNC_CHANNEL) ?? null;
    } catch {
      channel = null;
    }
    return channel;
  }

  function broadcastScope(identity: ScopeIdentity): boolean {
    const target = getChannel();
    if (!target) return false;
    try {
      target.postMessage(buildScopeChangeMessage(identity));
      return true;
    } catch {
      return false;
    }
  }

  function subscribeScope(handler: (identity: ScopeIdentity) => void): () => void {
    const target = getChannel();
    if (!target) return () => {};
    const listener = (event: { data: unknown }) => {
      const message = parseScopeChangeMessage(event.data);
      if (message) handler(message.identity);
    };
    try {
      target.addEventListener("message", listener);
    } catch {
      return () => {};
    }
    return () => {
      try {
        target.removeEventListener("message", listener);
      } catch {
        // 退订失败静默：通道本身可能已随页面销毁
      }
    };
  }

  function establishScope(identity: ScopeIdentity): void {
    baseline = { account: identity.account, learner: identity.learner, mode: identity.mode };
  }

  function noteScopeIdentity(identity: ScopeIdentity): boolean {
    if (baseline && sameScopeIdentity(baseline, identity)) return false;
    const isFirst = baseline === null;
    establishScope(identity);
    if (isFirst) return false;
    return broadcastScope(identity);
  }

  return { broadcastScope, subscribeScope, establishScope, noteScopeIdentity };
}

/** 应用级共享实例：db.ts 发送与 App.tsx 接收共用同一通道（发送方不回声由浏览器语义保证）。 */
export const defaultTabSync: TabSync = createTabSync();
