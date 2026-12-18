import { useEffect, useId, useRef, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api, get, put } from "./db";
import { dictionaryCardFields, lookupKey, type DictionaryResult } from "./lookup";
import type { Card } from "./types";

type Field = "ipa" | "meaning";

export function CardWordFields({ card, type, admin = false }: { card: Card | null; type: Card["type"]; admin?: boolean }) {
  const [word, setWord] = useState(card?.word || "");
  const [ipa, setIPA] = useState(card?.ipa || "");
  const [meaning, setMeaning] = useState(card?.meaning || "");
  const [status, setStatus] = useState("输入英文后自动填入音标和中文释义，手填内容会保留。");
  const [revision, setRevision] = useState(0);
  const manual = useRef({ ipa: !!card?.ipa?.trim(), meaning: !!card?.meaning?.trim() });
  const edits = useRef({ ipa: 0, meaning: 0 });
  const version = useRef(0);
  const forcedVersion = useRef(-1);
  const request = useRef<AbortController>();
  const statusID = useId();
  const invalidate = () => { version.current++; request.current?.abort(); };
  useEffect(() => {
    const text = lookupKey(word);
    const generation = version.current;
    const forced = forcedVersion.current === generation;
    forcedVersion.current = -1;
    const startingEdits = { ...edits.current };
    if (type !== "word" || !/[a-z]/i.test(text) || (manual.current.ipa && manual.current.meaning && !forced)) return;
    let current = true;
    const controller = new AbortController();
    request.current = controller;
    const valid = () => current && generation === version.current && !controller.signal.aborted;
    const canFill = (field: Field) => !manual.current[field] || (forced && edits.current[field] === startingEdits[field]);
    setStatus("正在查询本地词典…");
    const timer = window.setTimeout(() => {
      void (async () => {
        const fill = (result: DictionaryResult, cached: boolean) => {
          if (!valid()) return;
          const values = dictionaryCardFields(text, result);
          const filled: string[] = [], missing: string[] = [];
          for (const field of ["ipa", "meaning"] as const) {
            if (!canFill(field)) continue;
            const label = field === "ipa" ? "音标" : "中文释义";
            if (values[field]) {
              if (field === "ipa") setIPA(values.ipa); else setMeaning(values.meaning);
              manual.current[field] = false;
              filled.push(label);
            } else missing.push(label);
          }
          let message = filled.length ? `已从本地词典${cached ? "缓存" : ""}填入${filled.join("和")}，可继续修改。` : "已保留手动填写的内容。";
          if (missing.length) message = (filled.length ? message : "") + (result.installed ? `词典暂无该词条的${missing.join("和")}，请手动填写。` : "本地词典未安装，请手动填写。");
          if (values.meaningTruncated && filled.includes("中文释义")) message += "释义较长，已截取前300字，请确认或精简。";
          setStatus(message);
        };
        try {
          const cached = await get<DictionaryResult>("lookups", text).catch(() => undefined);
          if (!valid()) return;
          const values = dictionaryCardFields(text, cached);
          if (cached && ((canFill("ipa") && values.ipa) || (canFill("meaning") && values.meaning))) { fill(cached, true); return; }
          const path = admin ? "/admin/dictionary" : "/dictionary";
          const merged = mergeAbortSignals([controller.signal], 8000);
          let result: DictionaryResult;
          try {
            result = await api<DictionaryResult>(path + "?" + new URLSearchParams({ text }), {
              signal: merged.signal,
            });
          } finally {
            merged.cleanup();
          }
          if (!valid()) return;
          fill(result, false);
          if (result.installed) void put("lookups", { ...result, id: text }).catch(() => {});
        } catch {
          if (valid()) setStatus("暂时无法查询本地词典，可手动填写或点击重试；已有内容保持不变。");
        }
      })();
    }, 350);
    return () => { current = false; window.clearTimeout(timer); controller.abort(); };
  }, [word, type, revision, admin]);
  const changeField = (field: Field, value: string) => {
    manual.current[field] = true;
    edits.current[field]++;
    if (field === "ipa") setIPA(value); else setMeaning(value);
    setStatus("已保留手填内容，其他空白字段仍可自动补全。");
  };
  return <>
    <label>英文<input name="word" required maxLength={300} value={word} onChange={event => {
      invalidate();
      setWord(event.target.value);
      if (!manual.current.ipa || !ipa.trim()) { manual.current.ipa = false; setIPA(""); }
      if (!manual.current.meaning || !meaning.trim()) { manual.current.meaning = false; setMeaning(""); }
      setStatus("自动填入的内容会随英文更新；手填内容已保留，请核对或从词典重新获取。");
    }} /></label>
    {type === "word" && <label>音标（选填）<input name="ipa" value={ipa} aria-describedby={statusID} onChange={event => changeField("ipa", event.target.value)} /></label>}
    <label>{type === "word" ? "中文含义（自动填入，可修改）" : "中文译文"}
      <textarea className="card-meaning-input" name="meaning" required maxLength={300} rows={3} value={meaning}
        aria-describedby={type === "word" ? statusID : undefined} onChange={event => changeField("meaning", event.target.value)} />
    </label>
    {type === "word" && <div className="card-dictionary-help">
        <small id={statusID} role="status">{status}</small>
        <button type="button" disabled={!/[a-z]/i.test(word)} title="用词典内容替换音标和中文释义；未收录的内容保留原值" onClick={() => {
          invalidate();
          forcedVersion.current = version.current;
          setRevision(value => value + 1);
        }}>从词典获取</button>
    </div>}
  </>;
}
