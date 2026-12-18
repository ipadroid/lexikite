import { useEffect, useMemo, useState } from "react";
import { AudioControl } from "./AudioControl";
import {
  getResource,
  hasOfflineRecording,
  initializeMedia,
  normalizeRecordingText,
  refreshMedia,
  uploadAudio,
  useOfflineRecordingRevision,
  useResource,
} from "./media";
import { player } from "./player";
import type { Card, Speed } from "./types";
import "./audio-library.css";

const pageSize = 10;
type Filter = "all" | "downloaded" | "pending";

export function AudioLibrary({ cards, speed, engine, automaticAudio, mp3Enabled, onError, allowUpload = true }: {
  cards: Card[];
  speed: Speed;
  engine: string;
  automaticAudio: boolean;
  mp3Enabled: boolean;
  allowUpload?: boolean;
  onError: (message: string) => void;
}) {
  const texts = useMemo(() => [...new Set(cards.flatMap(card => [
    card.word,
    card.example,
    ...((card.type === "sentence" ? card.word : card.example)?.match(/[A-Za-z]+(?:['’][A-Za-z]+)*/g) ?? []),
  ]).filter(Boolean).map(normalizeRecordingText).filter(Boolean))], [cards]);
  const offlineRevision = useOfflineRecordingRevision();
  const { downloaded, pending } = useMemo(() => {
    const downloaded: string[] = [], pending: string[] = [];
    for (const text of texts) {
      const list = hasOfflineRecording(getResource(text, speed)) ? downloaded : pending;
      list.push(text);
    }
    return { downloaded, pending };
  }, [texts, speed, offlineRevision]);
  const [filter, setFilter] = useState<Filter>("all");
  const [page, setPage] = useState(1);
  const [pageInput, setPageInput] = useState("");
  const [ready, setReady] = useState(false);
  const shown = filter === "downloaded" ? downloaded : filter === "pending" ? pending : texts;
  const pageCount = Math.max(1, Math.ceil(shown.length / pageSize));
  const currentPage = Math.min(page, pageCount);
  const start = (currentPage - 1) * pageSize;

  useEffect(() => {
    let active = true;
    void initializeMedia().finally(() => { if (active) setReady(true); }).catch(() => {});
    void refreshMedia().catch(() => {});
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (page > pageCount) setPage(pageCount);
  }, [page, pageCount]);

  const goToPage = (target: number) => {
    if (target !== currentPage) player.stop();
    setPage(target);
    setPageInput("");
  };

  const filters = [
    { value: "all", label: "全部", count: texts.length },
    { value: "downloaded", label: "已下载", count: downloaded.length },
    { value: "pending", label: "未下载", count: pending.length },
  ] as const;

  return (
    <>
      <div className="panel">
        <h3>{engine}</h3>
        <p>整句与单词独立保存；慢速由播放器以 0.7 倍播放（不另存慢速文件）。</p>
        {(automaticAudio || mp3Enabled) && <p className="muted">
          {automaticAudio && "服务端定时准备缺少的常速录音。"}
          {mp3Enabled && "新录音生成 WAV 后即可播放，MP3 转码在后台完成。"}
        </p>}
        <div className="actions">
          <button type="button" onClick={() => void refreshMedia().catch(error => onError(String(error)))}>刷新状态</button>
        </div>
        {allowUpload && <p className="muted audio-library-help">上传支持 MP3 和 PCM 16 位 WAV，单文件最大 10 MB。</p>}
      </div>
      <section className="panel audio-library-list" aria-label="录音列表">
        <div className="audio-library-toolbar">
          <div className="audio-library-filters" role="group" aria-label="下载状态">
            {filters.map(option => <button key={option.value} type="button" className={filter === option.value ? "primary" : ""}
              disabled={!ready && option.value !== "all"} aria-pressed={filter === option.value} onClick={() => {
                if (filter !== option.value) player.stop();
                setFilter(option.value);
                setPage(1);
                setPageInput("");
              }}>{option.label}{(ready || option.value === "all") && `（${option.count}）`}</button>)}
          </div>
          <nav className="audio-library-pagination" aria-label="录音分页">
            <button type="button" disabled={currentPage === 1} onClick={() => goToPage(currentPage - 1)}>上一页</button>
            <span role="status">第 {currentPage} / {pageCount} 页</span>
            <button type="button" disabled={currentPage === pageCount} onClick={() => goToPage(currentPage + 1)}>下一页</button>
            {pageCount > 2 && <form onSubmit={event => {
              event.preventDefault();
              const target = Number(pageInput);
              if (Number.isInteger(target) && target >= 1 && target <= pageCount) goToPage(target);
            }}>
              <input aria-label="跳转页码" type="number" min={1} max={pageCount} required value={pageInput} onChange={event => setPageInput(event.currentTarget.value)} />
              <button type="submit">跳转</button>
            </form>}
          </nav>
        </div>
        {shown.length ? shown.slice(start, start + pageSize).map(text => <AudioRow key={text} text={text} speed={speed} onError={onError} allowUpload={allowUpload} />)
          : <p className="muted">{filter === "all" ? "当前卡片库没有录音条目。" : filter === "downloaded" ? "当前范围没有已下载的录音。" : "当前范围的录音都已下载。"}</p>}
      </section>
    </>
  );
}

function AudioRow({ text, speed, onError, allowUpload }: { text: string; speed: Speed; onError: (message: string) => void; allowUpload: boolean }) {
  const resource = useResource(text, speed);
  const [uploading, setUploading] = useState(false);
  return (
    <div className="library-row">
      <div>
        <b>{text}</b>
        <p className="muted">
          {resource.media?.source === "upload" ? "我的上传录音" : "默认语音 · Heart 美式女声"}{" "}
          · {speed === "slow" ? "播放 0.7x" : "正常"}
          {resource.media?.status === "ready" && (resource.media.format === "mp3" ? " · MP3" : " · WAV")}
        </p>
      </div>
      <AudioControl text={text} speed={speed} />
      {allowUpload && <label className="upload-label">
        {uploading ? "正在上传…" : "上传音频"}
        <input
          type="file"
          aria-label={`上传音频：${text}`}
          accept=".mp3,.wav,audio/mpeg,audio/wav"
          disabled={uploading}
          onChange={async event => {
            const file = event.currentTarget.files?.[0];
            event.currentTarget.value = "";
            if (!file) return;
            setUploading(true);
            try {
              await uploadAudio(text, speed, file);
            } catch (error) {
              onError(error instanceof Error ? error.message : String(error));
            } finally {
              setUploading(false);
            }
          }}
        />
      </label>}
    </div>
  );
}
