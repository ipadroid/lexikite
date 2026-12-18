/**
 * 手工合并多个 AbortSignal 与可选超时，不依赖新版合并/超时静态方法
 * （兼容老版 WebKit，与 db.ts apiResponse 同一模式）。
 * 调用方负责在结束时调用 cleanup() 移除监听并清除定时器；cleanup 可重复调用。
 */
export function mergeAbortSignals(
  signals: readonly AbortSignal[],
  timeoutMs?: number,
): { signal: AbortSignal; cleanup: () => void } {
  const controller = new AbortController();
  const onAbort = () => {
    if (!controller.signal.aborted) controller.abort();
  };
  let timer: ReturnType<typeof setTimeout> | undefined;
  const cleanup = () => {
    if (timer !== undefined) {
      clearTimeout(timer);
      timer = undefined;
    }
    for (const signal of signals) signal.removeEventListener("abort", onAbort);
  };
  for (const signal of signals) {
    if (signal.aborted) controller.abort();
    else signal.addEventListener("abort", onAbort, { once: true });
  }
  if (timeoutMs !== undefined && timeoutMs >= 0 && !controller.signal.aborted) {
    timer = setTimeout(onAbort, timeoutMs);
  }
  return { signal: controller.signal, cleanup };
}
