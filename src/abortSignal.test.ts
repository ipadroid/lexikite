import { afterEach, describe, expect, it, vi } from "vitest";
import { mergeAbortSignals } from "./abortSignal";

describe("mergeAbortSignals 手工信号合并（老 WebKit 兼容）", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("任一输入信号中止时合并信号随之中止", () => {
    const a = new AbortController();
    const b = new AbortController();
    const merged = mergeAbortSignals([a.signal, b.signal]);
    expect(merged.signal.aborted).toBe(false);
    b.abort();
    expect(merged.signal.aborted).toBe(true);
    merged.cleanup();
  });

  it("输入信号已中止时合并信号立即中止", () => {
    const a = new AbortController();
    a.abort();
    const merged = mergeAbortSignals([a.signal]);
    expect(merged.signal.aborted).toBe(true);
    merged.cleanup();
  });

  it("超时到点中止，未到点不中止（超时语义与 AbortSignal.timeout 一致）", () => {
    vi.useFakeTimers();
    const merged = mergeAbortSignals([], 10_000);
    vi.advanceTimersByTime(9_999);
    expect(merged.signal.aborted).toBe(false);
    vi.advanceTimersByTime(1);
    expect(merged.signal.aborted).toBe(true);
    merged.cleanup();
  });

  it("cleanup 后超时与外部中止都不再传播", () => {
    vi.useFakeTimers();
    const a = new AbortController();
    const merged = mergeAbortSignals([a.signal], 10_000);
    merged.cleanup();
    vi.advanceTimersByTime(20_000);
    a.abort();
    expect(merged.signal.aborted).toBe(false);
  });

  it("不传超时时不会自行中止", () => {
    vi.useFakeTimers();
    const merged = mergeAbortSignals([], undefined);
    vi.advanceTimersByTime(60_000);
    expect(merged.signal.aborted).toBe(false);
    merged.cleanup();
  });

  it("cleanup 可重复调用且不中止合并信号（多调用点 settle/卸载双路径清理）", () => {
    vi.useFakeTimers();
    const a = new AbortController();
    const merged = mergeAbortSignals([a.signal], 10_000);
    merged.cleanup();
    expect(() => merged.cleanup()).not.toThrow();
    vi.advanceTimersByTime(20_000);
    a.abort();
    expect(merged.signal.aborted).toBe(false);
  });

  it("负超时被忽略，不会自行中止", () => {
    vi.useFakeTimers();
    const merged = mergeAbortSignals([], -1);
    vi.advanceTimersByTime(60_000);
    expect(merged.signal.aborted).toBe(false);
    merged.cleanup();
  });

  it("已中止输入时即使带超时也立即中止", () => {
    vi.useFakeTimers();
    const a = new AbortController();
    a.abort();
    const merged = mergeAbortSignals([a.signal], 10_000);
    expect(merged.signal.aborted).toBe(true);
    merged.cleanup();
  });
});
