import { useEffect, useId, useRef, useState } from "react";
import { X } from "lucide-react";
import { post } from "./db";
import { createSubmitRequestTracker, importCommitFingerprint } from "./submitRequestId";
import { sync } from "./repository";
import { player } from "./player";
import type { Card, Collection } from "./types";

type ImportInput = { format: "csv" | "xlsx"; data: string; target: "personal" | "public"; collectionId: string; duplicatePolicy: "keep" | "overwrite" };
type ImportPlan = {
  hash: string;
  added: number;
  skipped: number;
  updated: number;
  newCourses?: number;
  newSections?: number;
  newCollections: number;
  ipaFilled: number;
  ipaMissing: number;
  dictionaryAvailable: boolean;
  errors: { line: number; message: string }[];
  rows: {
    line: number;
    course?: string;
    section?: string;
    unitCode?: string;
    sortOrder?: number;
    path?: string;
    collection: string;
    card: Card;
    status: "add" | "skip" | "update";
    previous?: Card;
    reason?: string;
    ipaSource?: "dictionary" | "existing";
  }[];
};
type ImportResult = {
  added: number;
  updated: number;
  skipped: number;
  newCourses?: number;
  newSections?: number;
  newCollections: number;
  collectionIds: string[];
};

function fileData(file: File) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",")[1]);
    reader.onerror = () => reject(new Error("文件读取失败，请重新选择文件"));
    reader.readAsDataURL(file);
  });
}

export function TemplateImport({ isPublic = false, collections = [], onImported }: {
  isPublic?: boolean;
  collections?: Collection[];
  onImported: (ids: string[]) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [file, setFile] = useState<File>();
  const [destination, setDestination] = useState("");
  const [duplicatePolicy, setDuplicatePolicy] = useState<"keep" | "overwrite">("keep");
  const [plan, setPlan] = useState<ImportPlan>();
  const [input, setInput] = useState<ImportInput>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<ImportResult>();
  const [refreshError, setRefreshError] = useState(false);
  // 提交意图 requestId：同文件与参数重新预览/重试复用同一 ID，参数变更（指纹变化）重生成，
  // 提交成功或点「继续导入」后重置（策略见 submitRequestId）。
  const createRequestTrackerRef = useRef<ReturnType<typeof createSubmitRequestTracker>>(undefined);
  createRequestTrackerRef.current ??= createSubmitRequestTracker();
  const fileInput = useRef<HTMLInputElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const titleID = useId();
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!open) {
      if (element.open) element.close();
      return;
    }
    if (!element.open) element.showModal();
  }, [open]);
  // 注意：此处不重置提交意图跟踪器——输入变更后指纹变化会自动换新 ID，
  // 而同文件重新预览必须复用旧 ID 才能在响应丢失后命中后端回执；跟踪器仅在
  // 提交成功与「继续导入」时重置。
  const invalidate = () => {
    setPlan(undefined);
    setInput(undefined);
    setResult(undefined);
    setError("");
    setRefreshError(false);
  };
  const updateView = async (imported: ImportResult) => {
    try {
      if (!isPublic) await sync(true);
      await onImported(imported.collectionIds);
      setRefreshError(false);
    } catch {
      setRefreshError(true);
    }
  };
  return (
    <div className="template-import">
      <button type="button" className="import-toggle" aria-haspopup="dialog" aria-expanded={open} onClick={() => { player.stop(); setOpen(true); }}>
        模板批量导入
      </button>
      <dialog ref={dialog} className="import-dialog" aria-modal="true" aria-labelledby={titleID}
        onKeyDown={(event) => {
          if (event.key !== "Tab") return;
          const focusable = [...event.currentTarget.querySelectorAll<HTMLElement>("button:not(:disabled),a[href],input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex='0']")]
            .filter(element => element.getClientRects().length > 0 && !element.closest("[inert]") && getComputedStyle(element).visibility !== "hidden");
          const first = focusable[0], last = focusable[focusable.length - 1];
          if (!first) { event.preventDefault(); return; }
          if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
          else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
        }}
        onCancel={(event) => { event.preventDefault(); if (!busy) setOpen(false); }}
        onClick={(event) => {
          if (busy || event.target !== event.currentTarget) return;
          const bounds = event.currentTarget.getBoundingClientRect();
          if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) setOpen(false);
        }}>
      <header className="import-dialog-header"><h2 id={titleID}>{isPublic ? "批量导入公共卡片库" : "批量导入我的卡片库"}</h2>
        <button type="button" className="import-dialog-close" aria-label="关闭模板导入" title="关闭" disabled={busy} onClick={() => setOpen(false)}><X size={20} aria-hidden="true" /></button>
      </header>
      <section className="import-panel" aria-label={isPublic ? "公共库模板导入" : "我的卡片库模板导入"}>
        <p className="muted">下载模板，用 Excel 或 WPS 填写后上传。一行一张单词或句子卡片，可一次导入多个卡片库。</p>
        <div className="actions import-templates">
          <a className="import-template-link" href={isPublic ? "/api/admin/import/template" : "/api/import/template"} download>下载 Excel 模板</a>
          <a className="import-template-link" href={isPublic ? "/api/admin/import/template?format=csv" : "/api/import/template?format=csv"} download>下载 CSV 模板</a>
        </div>
        <p className="import-guidance">必填列：类型、英文、中文。单词音标留空时，会从本地词典补全。按模板分组时还需填写“卡片库”列；选择已有卡片库时，以所选卡片库为准。</p>
        <div className="import-fields">
          <label>导入到<select aria-label="导入目标卡片库" disabled={busy} value={destination} onChange={(event) => { setDestination(event.target.value); invalidate(); }}>
            <option value="">按模板“卡片库”列分组</option>
            {collections.filter(c => !c.deleted && !c.archived).map(c => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select></label>
          <label>选择模板文件<input ref={fileInput} aria-label="选择导入文件" type="file" accept=".xlsx,.csv" disabled={busy} onChange={(event) => { setFile(event.target.files?.[0]); setDuplicatePolicy("keep"); invalidate(); }} /></label>
          <label>重复项处理<select aria-label="重复项处理" value={duplicatePolicy} disabled={busy} onChange={(event) => { setDuplicatePolicy(event.target.value as "keep" | "overwrite"); invalidate(); }}><option value="keep">保留已有卡片（默认）</option><option value="overwrite">覆盖已有卡片内容</option></select></label>
        </div>
        <small className="muted">支持 .xlsx 和 UTF-8 CSV，每次最多 5,000 张、2 MB。模板的示例行请替换或删除。</small>
        <p className="import-guidance">同一卡片库内，类型和英文相同即视为重复（忽略大小写、多余空格和句尾标点），中文不同也默认跳过。文件内重复只采用第一条。{isPublic && "新建公共卡片库默认草稿；更改已发布卡片库会立即公开。"}</p>
        {duplicatePolicy === "overwrite" ? <p className="notice">将更新重复卡片的内容，沿用原卡片 ID 和学习进度。单词音标留空时，优先保留原音标，其次查词典。其他空白选填字段会清空。</p> : <p className="import-guidance">默认保留原来的中文、音标、例句及学习进度；重复项不会再次导入。</p>}
        {error && <p className="notice" role="alert">{error}</p>}
        {result ? <div className="import-success" role="status">
          <b>
            导入完成：新增 {result.added} 张，更新 {result.updated || 0} 张，跳过 {result.skipped} 张重复卡片，新建 {result.newCollections} 个卡片库
            {(result.newCourses || 0) > 0 && `，新建 ${result.newCourses} 套教材`}
            {(result.newSections || 0) > 0 && `，新建 ${result.newSections} 个册次`}。
          </b>
          <p>内容已保存到{isPublic ? "公共库" : "当前账号的服务器数据"}。{isPublic ? "新建的卡片库检查后可在公共库管理中发布。" : "可以选择对应卡片库开始学习和练习。"} 录音可到语音库统一生成并下载。</p>
          {refreshError && <p>内容已保存，当前列表刷新失败。<button disabled={busy} onClick={() => { setBusy(true); void updateView(result).finally(() => setBusy(false)); }}>刷新导入结果</button></p>}
          <button type="button" disabled={busy} onClick={() => {
            invalidate();
            createRequestTrackerRef.current?.reset();
            setFile(undefined);
            setDuplicatePolicy("keep");
            if (fileInput.current) fileInput.current.value = "";
          }}>继续导入</button>
        </div> : <>
          <button type="button" disabled={!file || busy} onClick={async () => {
            if (!file || busy) return;
            invalidate();
            setBusy(true);
            try {
              const extension = file.name.split(".").pop()?.toLowerCase();
              if (extension !== "csv" && extension !== "xlsx") throw new Error("请选择 .xlsx 或 .csv 模板");
              if (file.size > 2 * 1024 * 1024) throw new Error("文件不超过 2 MB，请拆分后导入");
              // Flush pending personal edits before calculating duplicate and destination decisions.
              if (!isPublic) {
                const result = await sync(true);
                if (result.failures.some(failure => failure.queue[1] !== "attempts"))
                  throw new Error("请先处理待同步的卡片库或卡片，再预览导入。");
              }
              const payload: ImportInput = { format: extension, data: await fileData(file), target: isPublic ? "public" : "personal", collectionId: destination, duplicatePolicy };
              const preview = await post<ImportPlan>(isPublic ? "/admin/import/preview" : "/import/preview", payload);
              setPlan(preview);
              setInput(payload);
              createRequestTrackerRef.current?.idFor(importCommitFingerprint(payload));
            } catch (err) { setError(err instanceof Error ? err.message : String(err)); }
            finally { setBusy(false); }
          }}>{busy ? "正在处理…" : plan ? "重新校验并预览" : "校验并预览"}</button>
          {plan && <div className="import-preview" aria-label="导入预览">
            <p role="status">
              <b>
                预计新增 {plan.added} 张 · 更新 {plan.updated || 0} 张 · 跳过 {plan.skipped} 张重复卡片 · 新建 {plan.newCollections} 个卡片库
                {(plan.newCourses || 0) > 0 && ` · 新建 ${plan.newCourses} 套教材`}
                {(plan.newSections || 0) > 0 && ` · 新建 ${plan.newSections} 个册次`}
              </b>
            </p>
            {(plan.ipaFilled > 0 || plan.ipaMissing > 0) && <p className="import-guidance" role="status">
              {plan.dictionaryAvailable ? `本地词典补全 ${plan.ipaFilled} 张单词卡的音标。` : "本地词典不可用。"}
              {plan.ipaMissing > 0 && `有 ${plan.ipaMissing} 张单词卡的音标仍为空，可正常导入。`}
            </p>}
            {(plan.skipped > 0 || plan.updated > 0) && <p className="notice" role="status">检测到重复词句：{plan.updated || 0} 张将按你的选择更新，{plan.skipped} 张保留原记录并跳过。学习进度不会被覆盖。</p>}
            {plan.errors.length > 0 && <div className="notice" role="alert"><b>发现 {plan.errors.length}{plan.errors.length === 100 ? " 条以上" : " 条"}错误，请修正文件后重新预览。尚未导入任何内容。</b><ul>{plan.errors.map((issue, index) => <li key={index}>{issue.line ? `第 ${issue.line} 行：` : ""}{issue.message}</li>)}</ul></div>}
            {plan.rows.length > 0 && <>
              <div className="import-table-wrap"><table className="import-table">
                <thead><tr><th>行号</th><th>目录路径 / 卡片库</th><th>类型</th><th>英文</th><th>已有中文</th><th>导入中文</th><th>音标</th><th>处理</th></tr></thead>
                <tbody>{plan.rows.slice(0, 30).map(row => <tr key={row.line}>
                  <td>{row.line}</td><td>{row.path || row.collection}</td><td>{row.card.type === "word" ? "单词" : "句子"}</td>
                  <td>{row.card.word}</td><td>{row.previous?.meaning || "—"}</td><td>{row.card.meaning}</td>
                  <td>
                    {(row.status === "skip" ? row.previous?.ipa : row.card.ipa) || "—"}
                    {row.ipaSource && <small className="import-row-reason">{row.ipaSource === "dictionary" ? "词典补全" : "保留原音标"}</small>}
                  </td>
                  <td>
                    {row.status === "add" ? "新增" : row.status === "update" ? "更新原卡片" : "保留并跳过"}
                    {row.reason && <small className="import-row-reason">{row.reason}</small>}
                  </td>
                </tr>)}</tbody>
              </table></div>
              {plan.rows.length > 30 && <p className="muted">预览前 30 行，已校验全部 {plan.rows.length} 行。</p>}
            </>}
            <button type="button" className="primary" disabled={busy || plan.errors.length > 0 || plan.added + (plan.updated || 0) === 0} onClick={async () => {
              if (!input || busy) return;
              setBusy(true);
              setError("");
              try {
                const saved = await post<ImportResult>(isPublic ? "/admin/import/commit" : "/import/commit", { ...input, previewHash: plan.hash, requestId: createRequestTrackerRef.current?.peek()?.requestId ?? "" });
                setResult(saved);
                createRequestTrackerRef.current?.reset();
                await updateView(saved);
              } catch (err) { setError(err instanceof Error ? err.message : String(err)); }
              finally { setBusy(false); }
            }}>{busy ? "正在导入…" : `确认导入 ${plan.added + (plan.updated || 0)} 张卡片`}</button>
          </div>}
        </>}
      </section>
      </dialog>
    </div>
  );
}
