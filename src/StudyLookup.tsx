import { useEffect, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api, get, put } from "./db";
import { AudioControl } from "./AudioControl";
import {
  cardDefinition,
  lookupKey,
  mergeEntries,
  type DictionaryResult,
} from "./lookup";
import type { Card, Speed } from "./types";

export function StudyLookup({
  text,
  active,
  cards,
  speed,
  audience = "manager",
}: {
  text: string;
  active: boolean;
  cards: Card[];
  speed: Speed;
  // 受众：学生学习入口传 "student" 显示友好音频状态；默认保持既有行为。
  audience?: "student" | "manager";
}) {
  const [result, setResult] = useState<DictionaryResult>(),
    [loading, setLoading] = useState(false),
    [status, setStatus] = useState("");
  useEffect(() => {
    if (!text || !active) return;
    let current = true;
    const controller = new AbortController();
    setResult(undefined);
    setLoading(true);
    setStatus("");
    const id = lookupKey(text);
    void (async () => {
      try {
        const cached = await get<DictionaryResult & { id: string }>(
          "lookups",
          id,
        );
        if (!current) return;
        if (cached) setResult(cached);
        const merged = mergeAbortSignals([controller.signal], 12000);
        try {
          const fresh = await api<DictionaryResult>(
            "/dictionary?" + new URLSearchParams({ text }),
            {
              signal: merged.signal,
            },
          );
          if (!current) return;
          setResult(fresh);
          setStatus(
            fresh.installed
              ? "本地词典 · 无需联网"
              : "本地词典未安装，可显示卡片已有释义",
          );
          if (fresh.installed) await put("lookups", { ...fresh, id });
        } catch {
          if (current)
            setStatus(
              cached ? "离线 · 已查询缓存" : "查询服务未连接，显示卡片已有内容",
            );
        } finally {
          merged.cleanup();
        }
      } catch {
        if (current) setStatus("浏览器缓存不可用，可重选文字后重试");
      } finally {
        if (current) setLoading(false);
      }
    })();
    return () => {
      current = false;
      controller.abort();
    };
  }, [text, active]);
  const local = text ? cardDefinition(text, cards) : undefined,
    entries = mergeEntries(text, result, cards),
    single = /^[A-Za-z]+(?:['’-][A-Za-z]+)*[.!?]?$/.test(text),
    main = entries.length === 1 ? entries[0] : undefined;
  const meaning =
    local?.meaning || (main?.found ? main.meaning || main.definition : "");
  const ipa = local?.ipa || (main?.ipa ? `/${main.ipa.replace(/^[/\[]|[/\]]$/g, "")}/` : "");
  return (
    <div className="lookup-content" aria-label="选中内容查询">
      <div className="lookup-heading">
        <h2 className="lookup-title">{text}</h2>
        {(ipa || single) && <span className="lookup-ipa">{ipa || (loading ? "查询中…" : "暂无音标")}</span>}
        <AudioControl variant="icon" text={text} speed={speed} audience={audience} label={single ? "播放选中单词" : "播放选中句子"} />
      </div>
      <p className="lookup-meaning">
        {meaning || (loading ? "正在查询…" : single ? "暂未收录词义" : "尚未保存这句话的中文译文，可查看下方逐词释义。")}
      </p>
      <div role="status" className="lookup-status">
        {loading ? "正在查询音标和词义…" : status === "本地词典 · 无需联网" ? "" : status}
      </div>
      {(!single || entries.length > 1) && (
        <section>
          <h4>逐词查看</h4>
          {entries.map((entry, index) => (
            <div className="lookup-entry" key={entry.word + index}>
              <div className="lookup-heading">
                <b>{entry.word}</b>
                {entry.ipa && <span className="lookup-ipa">/{entry.ipa.replace(/^[/\[]|[/\]]$/g, "")}/</span>}
                <AudioControl variant="icon" text={entry.word} speed={speed} audience={audience} label={"播放 " + entry.word} />
              </div>
              <p>{entry.meaning || entry.definition || "暂未收录词义"}</p>
            </div>
          ))}
        </section>
      )}
    </div>
  );
}
