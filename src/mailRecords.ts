import { localDateBoundToISO } from "./localDate";

export type MailRecordType = "admin_test" | "password_reset";
export type MailRecordStatus = "accepted" | "failed" | "uncertain" | "sending";
export type MailRecordActorType = "platform_admin" | "family_user";

export type MailSendRecord = {
  id: string;
  referenceId: string;
  createdAt: string;
  completedAt?: string;
  mailType: MailRecordType;
  status: MailRecordStatus;
  recipientMasked: string;
  actorType: MailRecordActorType;
  actorId?: string;
  actorUsername?: string;
  actorDisplayName?: string;
  senderEmail: string;
  smtpHost?: string;
  smtpPort?: number;
  smtpTls?: string;
  durationMs: number;
  failureStage?: string;
  failureReason?: string;
  failureSummary?: string;
};

export type MailSendRecordPage = {
  records: MailSendRecord[];
  total: number;
  page: number;
  pageSize: number;
};

export type MailRecordFilters = {
  fromDate: string;
  toDate: string;
  type: "" | MailRecordType;
  status: "" | "accepted" | "failed" | "uncertain";
  q: string;
};

function pad2(value: number): string {
  return String(value).padStart(2, "0");
}

/**
 * 格式化本地日期为 YYYY-MM-DD。
 */
export function formatLocalDateInput(date: Date): string {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

/**
 * 默认最近 7 天（含今天，共 7 个自然日）。
 */
export function defaultMailRecordDateRange(now: Date = new Date()): { fromDate: string; toDate: string } {
  const end = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const start = new Date(end.getFullYear(), end.getMonth(), end.getDate() - 6);
  return {
    fromDate: formatLocalDateInput(start),
    toDate: formatLocalDateInput(end),
  };
}

export function createDefaultMailRecordFilters(now: Date = new Date()): MailRecordFilters {
  const { fromDate, toDate } = defaultMailRecordDateRange(now);
  return {
    fromDate,
    toDate,
    type: "",
    status: "",
    q: "",
  };
}

export function buildMailRecordsQuery(filters: MailRecordFilters, page: number, pageSize = 20): URLSearchParams {
  const params = new URLSearchParams();
  const fromISO = localDateBoundToISO(filters.fromDate, false);
  const toISO = localDateBoundToISO(filters.toDate, true);
  if (fromISO) params.set("from", fromISO);
  if (toISO) params.set("to", toISO);
  if (filters.type) params.set("type", filters.type);
  if (filters.status) params.set("status", filters.status);
  const keyword = filters.q.trim();
  if (keyword) params.set("q", keyword);
  params.set("page", String(Math.max(1, page)));
  params.set("pageSize", String(pageSize));
  return params;
}

export function mailTypeLabel(type: string): string {
  switch (type) {
    case "admin_test":
      return "测试验证码";
    case "password_reset":
      return "密码重置";
    default:
      return type || "未知类型";
  }
}

export function mailStatusLabel(status: string): string {
  switch (status) {
    case "accepted":
      return "SMTP 已接收";
    case "failed":
      return "发送失败";
    case "uncertain":
      return "结果不确定";
    case "sending":
      return "发送中";
    default:
      return status || "未知状态";
  }
}

export function mailStatusHint(status: string): string {
  switch (status) {
    case "accepted":
      return "仅表示 SMTP 服务器已接收该次投递请求，不代表邮件已送达收件箱。";
    case "failed":
      return "本次发信尝试在 SMTP 确认接收前已明确失败，不会自动重试。";
    case "uncertain":
      return "邮件载荷可能已发出，但未收到 SMTP 最终确认或进程中断，结果不确定，不会自动重试。";
    default:
      return "";
  }
}

export function mailActorTypeLabel(actorType: string): string {
  switch (actorType) {
    case "platform_admin":
      return "平台管理员";
    case "family_user":
      return "家庭账号";
    default:
      return "关联账号";
  }
}

export function mailFailureStageLabel(stage?: string): string {
  switch (stage) {
    case "connect":
      return "连接 SMTP 服务器";
    case "tls":
      return "TLS 握手";
    case "greeting":
      return "SMTP 会话建立";
    case "starttls":
      return "STARTTLS 升级";
    case "auth":
      return "SMTP 身份认证";
    case "envelope":
      return "发件人/收件人校验";
    case "data":
      return "准备邮件内容";
    case "data_commit":
      return "提交邮件内容与确认";
    case "delivery":
      return "邮件投递";
    case "process_interrupted":
      return "服务进程中断";
    default:
      return stage || "—";
  }
}

export function formatMailDuration(durationMs: number): string {
  if (!Number.isFinite(durationMs) || durationMs < 0) return "—";
  if (durationMs < 1000) return `${Math.round(durationMs)} ms`;
  return `${(durationMs / 1000).toFixed(2)} s`;
}

export function formatMailActorSummary(record: Pick<MailSendRecord, "actorType" | "actorUsername" | "actorDisplayName">): string {
  const role = mailActorTypeLabel(record.actorType);
  if (record.actorDisplayName && record.actorUsername) {
    return `${role}：${record.actorDisplayName} (@${record.actorUsername})`;
  }
  if (record.actorUsername) return `${role}：@${record.actorUsername}`;
  if (record.actorDisplayName) return `${role}：${record.actorDisplayName}`;
  return role;
}
