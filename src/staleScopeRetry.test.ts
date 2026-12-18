import { afterEach, expect, it, vi } from "vitest";
import { api, configureAccount, configureSession, StaleScopeError } from "./db";
import { retryAfterStaleScope } from "./staleScopeRetry";

afterEach(() => vi.unstubAllGlobals());

it("作用域切换的 StaleScope 在组件仍挂载时自动以新作用域重拉并成功", async () => {
  let attempts = 0;
  const load = vi.fn(async () => {
    attempts++;
    if (attempts === 1) throw new StaleScopeError();
    return { courses: [{ id: "c1" }] };
  });

  await expect(retryAfterStaleScope(load, () => false)).resolves.toEqual({ courses: [{ id: "c1" }] });
  expect(load).toHaveBeenCalledTimes(2);
});

it("StaleScope 持续发生时只重试有限次并原样抛出（由调用方落入可见错误态）", async () => {
  const load = vi.fn(async () => { throw new StaleScopeError(); });

  await expect(retryAfterStaleScope(load, () => false)).rejects.toBeInstanceOf(StaleScopeError);
  expect(load).toHaveBeenCalledTimes(3);
});

it("非 StaleScope 错误不重试", async () => {
  const load = vi.fn(async () => { throw new Error("服务不可用"); });

  await expect(retryAfterStaleScope(load, () => false)).rejects.toThrow("服务不可用");
  expect(load).toHaveBeenCalledTimes(1);
});

it("组件已卸载（自身 signal 已中止）时不重试", async () => {
  let aborted = false;
  const load = vi.fn(async () => {
    aborted = true;
    throw new StaleScopeError();
  });

  await expect(retryAfterStaleScope(load, () => aborted)).rejects.toBeInstanceOf(StaleScopeError);
  expect(load).toHaveBeenCalledTimes(1);
});

// 与真实 db.api() 联动：首拉在途时 configureSession bump 作用域，旧在途 fetch 被中止并转成
// StaleScopeError（服务端收不到请求）；重拉捕获新作用域后发出第二请求并成功——
// 这正是公共教材页签冷启动直达 /library 时的竞态（App 挂载后 loadLearners 再切换档案）。
it("在途请求被作用域切换中止后，自动重拉发出新请求并返回目录", async () => {
  configureAccount("pubcat-user");
  configureSession("learner-a", "parent");
  vi.stubGlobal("window", { dispatchEvent: vi.fn() });
  const fetchMock = vi.fn((_url: string, init?: RequestInit) => {
    if (fetchMock.mock.calls.length === 1) {
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener(
          "abort",
          () => reject(new DOMException("aborted", "AbortError")),
          { once: true },
        );
      });
    }
    return Promise.resolve(new Response(JSON.stringify({ courses: [{ id: "c1" }] }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }));
  });
  vi.stubGlobal("fetch", fetchMock);

  const pending = retryAfterStaleScope(
    () => api<{ courses: { id: string }[] }>("/public/catalog"),
    () => false,
  );
  await vi.waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(1));

  configureSession("learner-b", "parent");

  await expect(pending).resolves.toEqual({ courses: [{ id: "c1" }] });
  expect(fetchMock).toHaveBeenCalledTimes(2);
  expect(String(fetchMock.mock.calls[1][0])).toContain("/api/public/catalog");
});
