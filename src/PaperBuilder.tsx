import { useMemo, useRef, useState } from "react";
import { sortCardsByEnglish } from "./collections";
import { createSubmitRequestTracker, paperCreateFingerprint } from "./submitRequestId";
import { post } from "./db";
import { practiceModeNames, practiceModes, type PracticeScope } from "./practiceQuestionModel";
import { sync } from "./repository";
import type { PaperConfig, PaperPreview, PracticeRun } from "./paperPracticeTypes";
import type { Card } from "./types";

const questionLimit = 50;
const pickerPageSize = 12;

export function PaperBuilder({ cards, collectionId, collectionName, onStart }: {
  cards: Card[]; collectionId: string; collectionName: string; onStart: (run: PracticeRun) => void;
}) {
  const [config, setConfig] = useState<PaperConfig>(() => {
    const total = Math.max(1, Math.min(10, cards.length));
    const part = Math.floor(total / 3);
    return { title: collectionName.slice(0, 65) + " · 组卷练习", collectionId, scope: "all", selection: "random",
      counts: { translate: total - part * 2, "en-to-zh": part, dictation: part } };
  });
  const [query, setQuery] = useState("");
  const [pickerPage, setPickerPage] = useState(1);
  const [preview, setPreview] = useState<(PaperPreview & { requestId: string })>();
  const [busy, setBusy] = useState<"preview" | "start">();
  const [error, setError] = useState("");
  // 创建意图 requestId：同指纹重新预览复用、意图变更重生成（策略见 submitRequestId）。
  const createRequestTrackerRef = useRef<ReturnType<typeof createSubmitRequestTracker>>(undefined);
  createRequestTrackerRef.current ??= createSubmitRequestTracker();
  const sorted = useMemo(() => sortCardsByEnglish(cards), [cards]);
  const searched = useMemo(() => {
    const value = query.trim().toLowerCase();
    return sorted.filter(card => card.word.toLowerCase().includes(value) || card.meaning.toLowerCase().includes(value));
  }, [sorted, query]);
  // 预设模板：只填充既有表单配置（范围/配额/选题方式），仍走下方既有预览→保存并开始流程，
  // 服务端预览哈希与建卷口径不变；不跳过预览直接建卷。
  const presetTotal = Math.max(1, Math.min(questionLimit, cards.length));
  const third = Math.floor(presetTotal / 3);
  const presets: { key: string; badge: string; title: string; desc: string; apply: () => void }[] = [
    {
      key: "quick",
      badge: "约 2 分钟",
      title: "课前小测 · 5 题",
      desc: "听写 + 中译英快速热身",
      apply: () => change({
        title: `${collectionName.slice(0, 65)} · 课前小测`,
        scope: "due", selection: "random",
        counts: { dictation: 2, translate: 3 },
      }),
    },
    {
      key: "unit",
      badge: "综合验收",
      title: "单元摸底 · 全词",
      desc: "覆盖当前单元全部核心词（三题型配额）",
      apply: () => change({
        title: `${collectionName.slice(0, 65)} · 单元摸底`,
        scope: "all", selection: "random",
        counts: { translate: presetTotal - third * 2, "en-to-zh": third, dictation: third },
      }),
    },
    {
      key: "mistakes",
      badge: "精准提分",
      title: "错题专项重练",
      desc: "只抽需要再练的词",
      apply: () => change({
        title: `${collectionName.slice(0, 65)} · 错题专项`,
        scope: "mistakes", selection: "random",
        counts: { translate: 2, "en-to-zh": 1, dictation: 2 },
      }),
    },
  ];
  const count = Object.values(config.counts).reduce((sum, items) => sum + items, 0);
  const selected = config.cardIds ?? [];
  const pages = Math.max(1, Math.ceil(searched.length / pickerPageSize));
  const page = Math.min(pickerPage, pages);
  const canPreview = cards.length > 0 && count >= 1 && count <= questionLimit && config.title.trim() !== "" &&
    (config.selection !== "manual" || selected.length > 0);
  const change = (next: Partial<PaperConfig>) => {
    setConfig(previous => ({ ...previous, ...next }));
    setPreview(undefined);
    setError("");
  };
  const makePreview = async () => {
    setBusy("preview");
    setError("");
    setPreview(undefined);
    try {
      const options = await sync(true);
      if (options.failures.some(failure => failure.queue[1] !== "attempts" || config.scope !== "all")) {
        throw new Error("请先处理待同步的卡片、卡片库或作答记录，再组卷。");
      }
      const result = await post<PaperPreview>("/practice-papers/preview", config);
      const picks = result.questions.map(({ cardId, mode }) => ({ cardId, mode }));
      const requestId = createRequestTrackerRef.current?.idFor(paperCreateFingerprint(config, picks, result.previewHash)) ?? crypto.randomUUID();
      setPreview({ ...result, requestId });
    } catch (err) { setError(err instanceof Error ? err.message : String(err)); }
    finally { setBusy(undefined); }
  };
  const start = async () => {
    if (!preview) return;
    setBusy("start");
    setError("");
    try {
      const { questions, previewHash, requestId } = preview;
      const run = await post<PracticeRun>("/practice-papers", {
        config, questions: questions.map(({ cardId, mode }) => ({ cardId, mode })), previewHash, requestId,
      });
      createRequestTrackerRef.current?.reset();
      onStart(run);
    } catch (err) { setError(err instanceof Error ? err.message : String(err)); }
    finally { setBusy(undefined); }
  };
  return (
    <section className="panel paper-builder" aria-label="组卷配置">
      <div className="section-head"><h2>新建练习任务</h2><span className="badge">{collectionName} · {cards.length} 张卡片</span></div>
      <div className="paper-presets" role="group" aria-label="组卷模板">
        {presets.map(preset => (
          <button type="button" key={preset.key} className="paper-preset-card" onClick={preset.apply}>
            <span className="badge">{preset.badge}</span>
            <strong>{preset.title}</strong>
            <small>{preset.desc}</small>
            <span className="paper-preset-action">用此模板填充下方表单</span>
          </button>
        ))}
      </div>
      <form onSubmit={event => { event.preventDefault(); if (canPreview && !busy) void makePreview(); }}>
        <fieldset disabled={!!busy}>
          <div className="paper-fields">
            <label>任务名称<input value={config.title} maxLength={80} required onChange={event => change({ title: event.currentTarget.value })} /></label>
            <label>出题范围<select value={config.scope} onChange={event => change({ scope: event.currentTarget.value as PracticeScope })}>
              <option value="all">全部卡片</option><option value="due">待复习与新卡</option><option value="mistakes">需要再练</option>
            </select></label>
            <label>选题方式<select value={config.selection} onChange={event => change({
              selection: event.currentTarget.value === "manual" ? "manual" : "random",
              cardIds: event.currentTarget.value === "manual" ? [] : undefined,
            })}>
              <option value="random">系统随机抽题</option><option value="manual">手动勾选卡片</option>
            </select></label>
          </div>
          {config.selection === "manual" && <div className="paper-picker">
            <div className="section-head">
              <label>搜索卡片<input type="search" placeholder="输入英文或中文" value={query}
                onChange={event => { setQuery(event.currentTarget.value); setPickerPage(1); }} /></label>
              <span>已选 {selected.length} 张</span>
            </div>
            <div className="paper-card-options">
              {searched.slice((page - 1) * pickerPageSize, page * pickerPageSize).map(card => (
                <label key={card.id}><input type="checkbox" checked={selected.includes(card.id)}
                  disabled={selected.length === questionLimit && !selected.includes(card.id)}
                  onChange={event => change({ cardIds: event.currentTarget.checked ? [...selected, card.id] : selected.filter(id => id !== card.id) })} />
                  <span>{card.word}<small>{card.type === "word" ? "单词" : "句子"}</small></span>
                </label>
              ))}
              {!searched.length && <p className="muted">没有找到匹配的卡片。</p>}
            </div>
            {pages > 1 && <div className="actions">
              <button type="button" disabled={page <= 1} onClick={() => setPickerPage(page - 1)}>上一页</button>
              <span>第 {page} / {pages} 页</span>
              <button type="button" disabled={page >= pages} onClick={() => setPickerPage(page + 1)}>下一页</button>
            </div>}
          </div>}
          <div className="paper-quotas" role="group" aria-label="题型与题数">
            {practiceModes.map(mode => <label key={mode}>{practiceModeNames[mode]}
              <input type="number" min={0} max={questionLimit} step={1} inputMode="numeric" value={config.counts[mode] || ""}
                placeholder="0" onChange={event => change({ counts: { ...config.counts, [mode]: event.currentTarget.valueAsNumber || 0 } })} />
            </label>)}
          </div>
        </fieldset>
        <div className="actions paper-create-actions">
          <span role="status">共 {count} 题{count > questionLimit && " · 每套最多 50 题"}</span>
          <button type="submit" disabled={!canPreview || !!busy}>{busy === "preview" ? "正在组卷…" : preview ? "重新组卷" : "预览试题"}</button>
        </div>
      </form>
      {error && <p className="notice" role="alert">{error}</p>}
      {preview && <section className="paper-preview" aria-label="试题预览">
        <h3>试题预览</h3>
        <ol>{preview.questions.map(item => <li key={item.cardId}><strong>{item.text}</strong><span className="badge">{practiceModeNames[item.mode]}</span></li>)}</ol>
        <button type="button" className="primary" disabled={!!busy} onClick={() => void start()}>{busy === "start" ? "正在保存…" : "保存并开始"}</button>
      </section>}
    </section>
  );
}
