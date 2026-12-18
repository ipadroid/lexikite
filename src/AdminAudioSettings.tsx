import { useEffect, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api, post } from "./db";

type AudioSettings = {
  configured: string;
  format: string;
  effectiveMp3: boolean;
  encoderAvailable: boolean;
};

const settingsPath = "/admin/settings/audio";

// 系统设置：生成音频是否转码为 MP3（即时生效，只影响新生成音频）。
export function AdminAudioSettings() {
  const [settings, setSettings] = useState<AudioSettings>();
  const [format, setFormat] = useState("mp3");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 10000);
    void api<AudioSettings>(settingsPath, { signal: merged.signal })
      .then(result => {
        if (!controller.signal.aborted) {
          setSettings(result);
          setFormat(result.format);
        }
      })
      .catch(err => {
        if (!controller.signal.aborted) setError(err instanceof Error ? err.message : String(err));
      })
      .finally(() => {
        merged.cleanup();
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => { controller.abort(); merged.cleanup(); };
  }, []);

  const save = async () => {
    if (saving) return;
    setSaving(true);
    setError("");
    setNotice("");
    try {
      const result = await post<AudioSettings>(settingsPath, { format });
      setSettings(result);
      setFormat(result.format);
      setNotice("已保存。设置即时生效，只影响之后新生成的音频，已生成的 MP3/WAV 文件保持不变。");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div>
      <h3>生成音频格式</h3>
      <p className="muted">
        新生成的共享音频（在线生成与批量生成的语音）是否在生成后转码为 MP3。设置即时生效，只影响新生成的音频。
      </p>
      {loading && <p role="status">正在读取音频设置…</p>}
      {error && <div className="notice" role="alert">{error}</div>}
      {notice && <p className="notice" role="status">{notice}</p>}
      {settings && <>
        <label className="audio-format-option">
          <input
            type="radio"
            name="audio-format"
            value="mp3"
            checked={format === "mp3"}
            disabled={saving}
            onChange={() => setFormat("mp3")}
          />
          转为 MP3
          <span className="audio-format-desc">体积约为 WAV 的 1/4～1/5，适合服务器部署节省流量；需服务器安装 ffmpeg（启动时已自动探测）。</span>
        </label>
        <label className="audio-format-option">
          <input
            type="radio"
            name="audio-format"
            value="wav"
            checked={format === "wav"}
            disabled={saving}
            onChange={() => setFormat("wav")}
          />
          保持 WAV
          <span className="audio-format-desc">无需 ffmpeg，任何环境开箱可用；但体积较大，服务器部署时流量与存储占用更高。</span>
        </label>
        {!settings.encoderAvailable && (
          <p className="notice" role="status">
            启动时未检测到可用的 ffmpeg 编码器：即使选择 MP3，实际仍会生成 WAV。在服务器上安装 ffmpeg 后重启即可生效。
          </p>
        )}
        <p className="muted" role="status">
          当前实际生效：{settings.effectiveMp3 ? "新生成的音频会转码为 MP3" : "新生成的音频保持 WAV"}
        </p>
        <div className="textbook-actions">
          <button type="button" className="primary" disabled={saving || loading} onClick={() => void save()}>
            {saving ? "正在保存…" : "保存音频设置"}
          </button>
        </div>
      </>}
    </div>
  );
}
