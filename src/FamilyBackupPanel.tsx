import { useState } from "react";
import {
  applyFamilyBackup,
  exportFamilyBackup,
  previewFamilyBackup,
  type FamilyBackupPreview,
} from "./familyBackupApi";

// 设置区家庭完整备份：导出 ZIP、选文件预览（展示计数与冲突）、确认恢复。
export function FamilyBackupPanel({
  onUpdated,
  onNotice,
}: {
  onUpdated: () => Promise<void>;
  onNotice: (message: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [file, setFile] = useState<File | undefined>(undefined);
  const [preview, setPreview] = useState<FamilyBackupPreview | undefined>(undefined);

  const downloadBlob = (blob: Blob, filename: string) => {
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename;
    a.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  const handleExport = async () => {
    if (busy) return;
    setBusy(true);
    try {
      const blob = await exportFamilyBackup();
      downloadBlob(blob, "wordy-family-backup.zip");
      onNotice("家庭备份已导出");
    } catch (err) {
      onNotice("家庭备份导出失败：" + String(err instanceof Error ? err.message : err));
    } finally {
      setBusy(false);
    }
  };

  const handleSelect = async (selected: File | undefined) => {
    setFile(selected);
    setPreview(undefined);
    if (!selected) return;
    setBusy(true);
    try {
      const result = await previewFamilyBackup(selected);
      setPreview(result);
    } catch (err) {
      onNotice("备份预览失败：" + String(err instanceof Error ? err.message : err));
      setFile(undefined);
    } finally {
      setBusy(false);
    }
  };

  const handleApply = async () => {
    if (busy || !file || !preview) return;
    setBusy(true);
    try {
      await applyFamilyBackup(file, preview.token);
      onNotice("家庭备份已恢复到当前账号");
      setPreview(undefined);
      setFile(undefined);
      await onUpdated();
    } catch (err) {
      onNotice("恢复失败：" + String(err instanceof Error ? err.message : err));
    } finally {
      setBusy(false);
    }
  };

  const conflictTotal = preview
    ? Object.values(preview.conflicts).reduce((sum, value) => sum + value, 0)
    : 0;

  return (
    <div className="family-backup-panel">
      <h4>家庭完整备份</h4>
      <p className="muted">
        导出学习档案、教材、卡片库、卡片、作答、试卷与作业、复习计划和自定义录音，不含账号密码与会话。
        恢复时将生成全新的学习档案与编号，不与同名档案自动合并。
      </p>
      <div className="account-actions">
        <button type="button" disabled={busy} onClick={handleExport}>
          {busy ? "正在处理…" : "导出家庭备份"}
        </button>
        <label className="upload-label">
          恢复家庭备份
          <input
            type="file"
            accept=".zip,application/zip"
            disabled={busy}
            onChange={e => {
              const selected = e.target.files?.[0];
              e.target.value = "";
              void handleSelect(selected);
            }}
          />
        </label>
      </div>
      {preview && (
        <div className="family-backup-preview">
          <p>
            备份版本 {preview.format} v{preview.version}，导出于 {preview.exportedAt || "未知时间"}
            {preview.timezone ? `（时区 ${preview.timezone}）` : ""}，有效至 {preview.expiresAt}。
          </p>
          <p>
            将恢复：学习档案 {preview.counts.learners ?? 0}、卡片库 {preview.counts.collections ?? 0}、
            卡片 {preview.counts.cards ?? 0}、作答 {preview.counts.attempts ?? 0}、
            试卷 {preview.counts.papers ?? 0}、练习 {preview.counts.runs ?? 0}、
            作业 {preview.counts.assignments ?? 0}、复习计划 {preview.counts.dailyPlans ?? 0}、
            自定义录音 {preview.counts.mediaOverrides ?? 0}。
          </p>
          {conflictTotal > 0 && (
            <p className="notice" role="alert">
              检测到 {conflictTotal} 项编号冲突，恢复时将自动重新编号；
              {preview.blockingConflicts > 0
                ? `其中 ${preview.blockingConflicts} 项自定义录音与现有录音冲突，应用时将整批拒绝。`
                : "不会覆盖现有数据。"}
            </p>
          )}
          <button type="button" className="primary" disabled={busy} onClick={handleApply}>
            {busy ? "正在恢复…" : "确认恢复到当前账号"}
          </button>
        </div>
      )}
    </div>
  );
}
