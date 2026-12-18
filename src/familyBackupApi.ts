import { accountID } from "./db";

// 家庭备份 v2 前端 API：导出 ZIP、预览签发令牌、凭令牌应用恢复。
// 请求体为 ZIP 二进制；应用时令牌走 X-Backup-Restore-Token 头，服务端以文件摘要复核绑定。

export interface FamilyBackupPreview {
  token: string;
  digest: string;
  format: string;
  version: number;
  exportedAt: string;
  timezone: string;
  expiresAt: string;
  counts: Record<string, number>;
  conflicts: Record<string, number>;
  blockingConflicts: number;
  nonMigratable: number;
}

export interface FamilyBackupRestoreResult {
  status: string;
  digest: string;
  counts: Record<string, number>;
  exportedAt: string;
  timezone: string;
}

async function backupFetch(path: string, init: RequestInit): Promise<Response> {
  const headers = new Headers(init.headers);
  const account = accountID();
  if (account !== "legacy") headers.set("X-Wordy-Account", account);
  const response = await fetch("/api" + path, {
    ...init,
    headers,
    credentials: "same-origin",
    cache: "no-store",
  });
  if (!response.ok) {
    const message = (await response.text()).trim() || "请求失败";
    throw new Error(message);
  }
  return response;
}

export async function exportFamilyBackup(): Promise<Blob> {
  const response = await backupFetch("/backup/v2", { method: "POST" });
  return response.blob();
}

export async function previewFamilyBackup(file: Blob): Promise<FamilyBackupPreview> {
  const response = await backupFetch("/restore/v2/preview", {
    method: "POST",
    headers: { "Content-Type": "application/zip" },
    body: file,
  });
  return (await response.json()) as FamilyBackupPreview;
}

export async function applyFamilyBackup(file: Blob, token: string): Promise<FamilyBackupRestoreResult> {
  const response = await backupFetch("/restore/v2/apply", {
    method: "POST",
    headers: {
      "Content-Type": "application/zip",
      "X-Backup-Restore-Token": token,
    },
    body: file,
  });
  return (await response.json()) as FamilyBackupRestoreResult;
}
