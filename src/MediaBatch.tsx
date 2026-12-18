import { useEffect, useState } from "react";
import { api, post } from "./db";
import type { Speed } from "./types";

type Batch = { total: number; ready: number; failed: number; running: boolean; waitingUntil: number };

// 方案 A：批量只生成正常速（慢速由播放器 0.7 调速）。常量即 UI 选项来源，
// 组件测试以之断言无慢速选项；入参 speed（全局播放偏好）保留签名但不决定生成语速。
export const mediaBatchSpeeds: Speed[] = ["normal"];

export function MediaBatch({ collection, speed: _initialSpeed, compact = false }: { collection: string; speed: Speed; compact?: boolean }) {
  const [speed, setSpeed] = useState<Speed>("normal");
  const path = "/admin/media/batches/" + encodeURIComponent(collection) + "/" + speed;
  const [batch, setBatch] = useState<Batch>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      try {
        const result = await api<Batch>(path, { signal: controller.signal });
        if (controller.signal.aborted) return;
        setBatch(result);
        setError("");
        if (result.running) timer = setTimeout(refresh, 2000);
      } catch (error) {
        if (controller.signal.aborted) return;
        setError(String(error));
        timer = setTimeout(refresh, 4000);
      }
    };
    void refresh();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [path, busy]);

  const submit = async (retry: boolean) => {
    setBusy(true);
    setError("");
    try {
      setBatch(await post<Batch>(path, { retry }));
    } catch (error) {
      setError(String(error));
    } finally {
      setBusy(false);
    }
  };
  return <section className={compact ? "media-batch is-compact" : "panel media-batch"} aria-label="批量生成语音">
    <div className="actions">
      <label>生成语速 <select value={speed} disabled={busy} onChange={event => {
        setBatch(undefined);
        setSpeed(event.currentTarget.value as Speed);
      }}>{mediaBatchSpeeds.map(option => <option key={option} value={option}>{option === "slow" ? "慢速" : "正常"}</option>)}</select></label>
      <button type="button" className="primary" disabled={!batch || busy || batch.running} onClick={() => void submit(false)}>批量生成语音</button>
      {!!batch?.failed && !batch.running && <button type="button" disabled={busy} onClick={() => void submit(true)}>重试失败项</button>}
    </div>
    {error && <p role="alert">{error}</p>}
    {batch && <p role="status">{batch.running ? "正在生成" : batch.total ? "生成结束" : "暂无生成进度"} · 已就绪 {batch.ready}/{batch.total} 项 · 失败 {batch.failed} 项
      {batch.running && batch.waitingUntil * 1000 > Date.now() && " · 等待语音引擎重试间隔"}
    </p>}
  </section>;
}
