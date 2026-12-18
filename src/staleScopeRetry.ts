import { StaleScopeError } from "./db";

/**
 * 学习档案作用域切换（configureSession/invalidateScope 在 db.ts 中 bump epoch 并中止
 * 旧作用域信号）会让在途的 api() 以 StaleScopeError 拒绝——那不是服务端失败，
 * 而是拿着已作废的作用域白跑一趟（请求可能根本没发到服务端）。组件自身仍挂载时，
 * 应以新捕获的作用域自动重拉有限次；重试耗尽仍失败则原样抛出，由调用方落入
 * 可见错误态（含手动重试入口）。非 StaleScope 错误不重试；组件已卸载
 *（isAborted 为真）时立即抛出，由调用方按既有守卫静默丢弃。
 */
export async function retryAfterStaleScope<T>(
  load: () => Promise<T>,
  isAborted: () => boolean,
  maxStaleRetries = 2,
): Promise<T> {
  let retries = 0;
  for (;;) {
    try {
      return await load();
    } catch (error) {
      if (!(error instanceof StaleScopeError) || isAborted() || retries >= maxStaleRetries) throw error;
      retries++;
    }
  }
}
