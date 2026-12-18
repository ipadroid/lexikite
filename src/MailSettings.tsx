import { useEffect, useRef, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { APIError, api, post, postWithHeaders } from "./db";
import { ModalDialog } from "./ModalDialog";
import {
  buildMailRecordsQuery,
  createDefaultMailRecordFilters,
  formatMailActorSummary,
  formatMailDuration,
  mailFailureStageLabel,
  mailStatusHint,
  mailStatusLabel,
  mailTypeLabel,
  type MailRecordFilters,
  type MailRecordStatus,
  type MailRecordType,
  type MailSendRecord,
  type MailSendRecordPage,
} from "./mailRecords";
import "./verification.css";
import "./mail-records.css";

type SMTPSettings = {
  host: string;
  port: number;
  tls: "tls" | "starttls";
  username: string;
  from: string;
  configured: boolean;
  hasPassword: boolean;
};

type MailSettingsTab = "config" | "records";

const settingsPath = "/admin/mail/settings";
const recordsPath = "/admin/mail/records";
const message = (error: unknown) => (error instanceof Error ? error.message : String(error));
const dateTimeFormat = new Intl.DateTimeFormat("zh-CN", {
  dateStyle: "short",
  timeStyle: "medium",
  hour12: false,
});

function formatTimestamp(value?: string): string {
  if (!value) return "—";
  const parsed = new Date(value);
  if (!Number.isFinite(parsed.getTime())) return value;
  return dateTimeFormat.format(parsed);
}

export function MailSettings() {
  const [activeTab, setActiveTab] = useState<MailSettingsTab>("config");
  const configTabRef = useRef<HTMLButtonElement>(null);
  const recordsTabRef = useRef<HTMLButtonElement>(null);

  // 配置与测试状态
  const [settings, setSettings] = useState<SMTPSettings>();
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");
  const [recipient, setRecipient] = useState("");
  const [challengeId, setChallengeId] = useState("");
  const [verified, setVerified] = useState(false);
  const [loadAttempt, setLoadAttempt] = useState(0);
  const [lastAttemptRecordId, setLastAttemptRecordId] = useState("");

  // 发送记录状态
  const [draftFilters, setDraftFilters] = useState<MailRecordFilters>(() => createDefaultMailRecordFilters());
  const [recordsQuery, setRecordsQuery] = useState<{
    filters: MailRecordFilters;
    page: number;
    revision: number;
  }>(() => ({
    filters: createDefaultMailRecordFilters(),
    page: 1,
    revision: 0,
  }));
  const [recordsPage, setRecordsPage] = useState<MailSendRecordPage>();
  const [recordsError, setRecordsError] = useState("");
  const [recordsLoading, setRecordsLoading] = useState(false);
  const [filterError, setFilterError] = useState("");

  // 详情弹窗状态
  const [selectedRecordId, setSelectedRecordId] = useState("");
  const [detailRecord, setDetailRecord] = useState<MailSendRecord>();
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [detailAttempt, setDetailAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 10000);
    void api<SMTPSettings>(settingsPath, {
      signal: merged.signal,
    })
      .then(setSettings)
      .catch((err) => {
        if (!controller.signal.aborted) setError(message(err));
      })
      .finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [loadAttempt]);

  useEffect(() => {
    if (activeTab !== "records") return;
    const controller = new AbortController();
    setRecordsLoading(true);
    setRecordsError("");
    const params = buildMailRecordsQuery(recordsQuery.filters, recordsQuery.page, 20);
    const merged = mergeAbortSignals([controller.signal], 12000);
    void api<MailSendRecordPage>(`${recordsPath}?${params}`, {
      signal: merged.signal,
    })
      .then((value) => {
        if (!controller.signal.aborted) setRecordsPage(value);
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setRecordsPage(undefined);
          setRecordsError(message(err) || "无法加载邮件发送记录");
        }
      })
      .finally(() => {
        merged.cleanup();
        if (!controller.signal.aborted) setRecordsLoading(false);
      });
    return () => { controller.abort(); merged.cleanup(); };
  }, [activeTab, recordsQuery]);

  useEffect(() => {
    if (!selectedRecordId) {
      setDetailRecord(undefined);
      setDetailError("");
      setDetailLoading(false);
      return;
    }
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 10000);
    setDetailLoading(true);
    setDetailError("");
    void api<MailSendRecord>(`${recordsPath}/${encodeURIComponent(selectedRecordId)}`, {
      signal: merged.signal,
    })
      .then((value) => {
        if (!controller.signal.aborted) setDetailRecord(value);
      })
      .catch((err) => {
        if (!controller.signal.aborted) {
          setDetailRecord(undefined);
          setDetailError(message(err) || "无法读取发送记录详情");
        }
      })
      .finally(() => {
        merged.cleanup();
        if (!controller.signal.aborted) setDetailLoading(false);
      });
    return () => { controller.abort(); merged.cleanup(); };
  }, [selectedRecordId, detailAttempt]);

  async function run(action: () => Promise<void>, options?: { keepLastRecord?: boolean }) {
    if (busy) return;
    setBusy(true);
    setStatus("");
    setError("");
    if (!options?.keepLastRecord) setLastAttemptRecordId("");
    try {
      await action();
    } catch (err) {
      setError(message(err));
    } finally {
      setBusy(false);
    }
  }

  function openAttemptRecord(recordId: string) {
    if (!recordId) return;
    const defaults = createDefaultMailRecordFilters();
    setDraftFilters(defaults);
    setFilterError("");
    setActiveTab("records");
    setRecordsQuery((current) => ({
      filters: defaults,
      page: 1,
      revision: current.revision + 1,
    }));
    setSelectedRecordId(recordId);
    setDetailAttempt((value) => value + 1);
  }

  function submitRecordFilters(event: React.FormEvent) {
    event.preventDefault();
    if (draftFilters.fromDate && draftFilters.toDate && draftFilters.fromDate > draftFilters.toDate) {
      setFilterError("开始日期不能晚于结束日期");
      return;
    }
    setFilterError("");
    setRecordsQuery((current) => ({
      filters: { ...draftFilters },
      page: 1,
      revision: current.revision + 1,
    }));
  }

  function resetRecordFilters() {
    const defaults = createDefaultMailRecordFilters();
    setDraftFilters(defaults);
    setFilterError("");
    setRecordsQuery((current) => ({
      filters: defaults,
      page: 1,
      revision: current.revision + 1,
    }));
  }

  const pageCount = recordsPage ? Math.max(1, Math.ceil(recordsPage.total / recordsPage.pageSize)) : 1;
  const hasExtraFilter = Boolean(
    recordsQuery.filters.type || recordsQuery.filters.status || recordsQuery.filters.q.trim(),
  );

  return (
    <section className="mail-settings" aria-labelledby="mail-settings-title">
      <h3 id="mail-settings-title">邮件服务与发送记录</h3>
      <div
        className="mail-settings-tabs"
        role="tablist"
        aria-label="邮件设置分页"
        onKeyDown={(event) => {
          if (event.key === "ArrowRight" || event.key === "ArrowLeft") {
            event.preventDefault();
            const next: MailSettingsTab = activeTab === "config" ? "records" : "config";
            setActiveTab(next);
            if (next === "config") configTabRef.current?.focus();
            else recordsTabRef.current?.focus();
          }
        }}
      >
        <button
          ref={configTabRef}
          id="mail-tab-config"
          type="button"
          role="tab"
          className="mail-settings-tab"
          aria-selected={activeTab === "config"}
          aria-controls="mail-panel-config"
          tabIndex={activeTab === "config" ? 0 : -1}
          onClick={() => setActiveTab("config")}
        >
          配置与测试
        </button>
        <button
          ref={recordsTabRef}
          id="mail-tab-records"
          type="button"
          role="tab"
          className="mail-settings-tab"
          aria-selected={activeTab === "records"}
          aria-controls="mail-panel-records"
          tabIndex={activeTab === "records" ? 0 : -1}
          onClick={() => {
            setActiveTab("records");
            setRecordsQuery((current) => ({ ...current, revision: current.revision + 1 }));
          }}
        >
          发送记录
        </button>
      </div>

      {activeTab === "config" && (
        <div id="mail-panel-config" role="tabpanel" aria-labelledby="mail-tab-config">
          {!settings && !error && <p role="status">正在读取邮件设置…</p>}
          {!settings && error && (
            <button
              type="button"
              onClick={() => {
                setError("");
                setLoadAttempt((value) => value + 1);
              }}
            >
              重新读取配置
            </button>
          )}
          {settings && (
            <>
              <form
                className="card-form mail-config"
                aria-label="SMTP 配置"
                onSubmit={(event) => {
                  event.preventDefault();
                  const form = event.currentTarget;
                  const data = new FormData(form);
                  void run(async () => {
                    const saved = await post<SMTPSettings>(settingsPath, {
                      host: data.get("host"),
                      port: Number(data.get("port")),
                      tls: data.get("tls"),
                      username: data.get("username"),
                      from: data.get("from"),
                      password: data.get("password"),
                    });
                    setSettings(saved);
                    const password = form.elements.namedItem("password");
                    if (password instanceof HTMLInputElement) password.value = "";
                    setStatus("SMTP 配置已保存");
                  });
                }}
              >
                <fieldset disabled={busy}>
                  <legend>发件账号配置</legend>
                  <div className="mail-fields">
                    <label>
                      SMTP 服务器
                      <input
                        name="host"
                        required
                        maxLength={253}
                        placeholder="smtp.example.com"
                        defaultValue={settings.host}
                      />
                    </label>
                    <label>
                      端口
                      <input
                        name="port"
                        type="number"
                        min={1}
                        max={65535}
                        required
                        defaultValue={settings.port}
                      />
                    </label>
                    <label>
                      加密方式
                      <select name="tls" defaultValue={settings.tls}>
                        <option value="tls">TLS（通常为 465）</option>
                        <option value="starttls">STARTTLS（通常为 587）</option>
                      </select>
                    </label>
                    <label>
                      发件邮箱
                      <input
                        name="from"
                        type="email"
                        required
                        maxLength={254}
                        defaultValue={settings.from}
                      />
                    </label>
                    <label>
                      SMTP 登录账号
                      <input
                        name="username"
                        required
                        maxLength={254}
                        defaultValue={settings.username}
                        autoComplete="off"
                      />
                    </label>
                    <label>
                      SMTP 授权码
                      <input
                        name="password"
                        type="password"
                        required={!settings.hasPassword}
                        maxLength={1024}
                        autoComplete="new-password"
                        placeholder={settings.hasPassword ? "已保存，留空保留" : "输入邮箱服务商提供的授权码"}
                      />
                    </label>
                  </div>
                  <button type="submit" className="primary">
                    保存邮件配置
                  </button>
                </fieldset>
              </form>

              <form
                className="card-form mail-test"
                aria-label="发送测试验证码"
                onSubmit={(event) => {
                  event.preventDefault();
                  void run(async () => {
                    try {
                      const { data, headers } = await postWithHeaders<{ challengeId: string }>(
                        "/admin/mail/code/send",
                        { email: recipient },
                      );
                      setChallengeId(data.challengeId);
                      setVerified(false);
                      setLastAttemptRecordId(headers.get("X-Wordy-Mail-Record-Id") ?? "");
                      setStatus("验证码已交给邮件服务器（SMTP 已接收），请检查收件箱。10 分钟内有效。");
                    } catch (err) {
                      if (err instanceof APIError) {
                        const recordId = err.headers?.get("X-Wordy-Mail-Record-Id") ?? "";
                        setLastAttemptRecordId(recordId);
                      }
                      throw err;
                    }
                  });
                }}
              >
                <label>
                  测试收件邮箱
                  <input
                    name="recipient"
                    type="email"
                    required
                    maxLength={254}
                    value={recipient}
                    onChange={(event) => {
                      setRecipient(event.target.value);
                      setChallengeId("");
                      setVerified(false);
                    }}
                    disabled={busy}
                    placeholder="输入可收信的邮箱"
                  />
                </label>
                <button type="submit" disabled={busy || !settings.configured}>
                  发送测试验证码
                </button>
              </form>

              {challengeId && !verified && (
                <form
                  className="card-form mail-test"
                  aria-label="验证测试邮件"
                  onSubmit={(event) => {
                    event.preventDefault();
                    const code = new FormData(event.currentTarget).get("code");
                    void run(
                      async () => {
                        await post("/admin/mail/code/verify", { email: recipient, challengeId, code });
                        setVerified(true);
                        setStatus("测试邮件验证码验证成功");
                      },
                      { keepLastRecord: true },
                    );
                  }}
                >
                  <label>
                    邮件中的验证码
                    <input
                      name="code"
                      required
                      inputMode="numeric"
                      autoComplete="off"
                      maxLength={6}
                      pattern="[0-9]{6}"
                      disabled={busy}
                      placeholder="输入 6 位数字"
                    />
                  </label>
                  <button type="submit" className="primary" disabled={busy}>
                    验证测试码
                  </button>
                </form>
              )}
            </>
          )}
          {status && (
            <div className="mail-feedback-bar is-status" role="status">
              <p>{status}</p>
              {lastAttemptRecordId && (
                <button
                  type="button"
                  className="mail-shortcut-button"
                  onClick={() => openAttemptRecord(lastAttemptRecordId)}
                >
                  查看本次发送记录
                </button>
              )}
            </div>
          )}
          {error && (
            <div className="mail-feedback-bar is-error" role="alert">
              <p>{error}</p>
              {lastAttemptRecordId && (
                <button
                  type="button"
                  className="mail-shortcut-button"
                  onClick={() => openAttemptRecord(lastAttemptRecordId)}
                >
                  查看本次发送记录
                </button>
              )}
            </div>
          )}
        </div>
      )}

      {activeTab === "records" && (
        <div
          id="mail-panel-records"
          role="tabpanel"
          aria-labelledby="mail-tab-records"
          className="mail-records-panel"
        >
          <p className="mail-records-note">
            仅记录真实发起的 SMTP 发送尝试（管理员测试与忘记密码重置），不含限流、参数校验或未注册/已停用账号的静默响应。
            「SMTP 已接收」仅代表邮件服务器已受理投递请求，不代表邮件已送达用户收件箱。
          </p>

          <form
            className="mail-records-filters"
            role="search"
            aria-label="筛选邮件发送记录"
            onSubmit={submitRecordFilters}
          >
            <label>
              开始日期
              <input
                type="date"
                value={draftFilters.fromDate}
                max={draftFilters.toDate || undefined}
                onChange={(event) => setDraftFilters((current) => ({ ...current, fromDate: event.target.value }))}
              />
            </label>
            <label>
              结束日期
              <input
                type="date"
                value={draftFilters.toDate}
                min={draftFilters.fromDate || undefined}
                onChange={(event) => setDraftFilters((current) => ({ ...current, toDate: event.target.value }))}
              />
            </label>
            <label>
              邮件类型
              <select
                value={draftFilters.type}
                onChange={(event) =>
                  setDraftFilters((current) => ({ ...current, type: event.target.value as "" | MailRecordType }))
                }
              >
                <option value="">全部类型</option>
                <option value="admin_test">测试验证码</option>
                <option value="password_reset">密码重置</option>
              </select>
            </label>
            <label>
              发送结果
              <select
                value={draftFilters.status}
                onChange={(event) =>
                  setDraftFilters((current) => ({
                    ...current,
                    status: event.target.value as "" | Exclude<MailRecordStatus, "sending">,
                  }))
                }
              >
                <option value="">全部结果</option>
                <option value="accepted">SMTP 已接收</option>
                <option value="failed">发送失败</option>
                <option value="uncertain">结果不确定</option>
              </select>
            </label>
            <label className="mail-records-search-field">
              精确邮箱 / 账号 / 参考编号
              <input
                type="search"
                maxLength={254}
                placeholder="输入完整收件邮箱、账号名或参考编号"
                value={draftFilters.q}
                onChange={(event) => setDraftFilters((current) => ({ ...current, q: event.target.value }))}
              />
            </label>
            <div className="mail-records-filter-actions">
              <button type="submit" className="primary" disabled={recordsLoading}>
                查询
              </button>
              <button type="button" disabled={recordsLoading} onClick={resetRecordFilters}>
                最近 7 天
              </button>
            </div>
          </form>

          {filterError && (
            <p className="notice" role="alert">
              {filterError}
            </p>
          )}

          {recordsLoading && <p role="status">正在加载邮件发送记录…</p>}

          {!recordsLoading && recordsError && (
            <div className="mail-records-load-error">
              <p role="alert">{recordsError}</p>
              <button
                type="button"
                onClick={() => setRecordsQuery((current) => ({ ...current, revision: current.revision + 1 }))}
              >
                重新加载
              </button>
            </div>
          )}

          {!recordsLoading && !recordsError && recordsPage && (
            <>
              <div className="mail-records-meta" role="status">
                <p>共 {recordsPage.total} 条发送记录（按时间倒序）</p>
                <button
                  type="button"
                  onClick={() => setRecordsQuery((current) => ({ ...current, revision: current.revision + 1 }))}
                >
                  刷新列表
                </button>
              </div>

              {recordsPage.records.length > 0 ? (
                <ul className="mail-records-list" aria-label="邮件发送记录列表">
                  {recordsPage.records.map((record) => (
                    <li key={record.id} className="mail-records-item">
                      <div className="mail-records-cell">
                        <strong>{mailTypeLabel(record.mailType)}</strong>
                        <time dateTime={record.createdAt}>{formatTimestamp(record.createdAt)}</time>
                        <span className="mail-records-ref">{record.referenceId}</span>
                      </div>
                      <div className="mail-records-cell">
                        <strong>{record.recipientMasked}</strong>
                        <span className="mail-records-muted">{formatMailActorSummary(record)}</span>
                        <span className="mail-records-muted">发件人：{record.senderEmail}</span>
                      </div>
                      <div className="mail-records-cell">
                        <span>耗时：{formatMailDuration(record.durationMs)}</span>
                        {record.failureSummary ? (
                          <span className="mail-records-muted">{record.failureSummary}</span>
                        ) : (
                          <span className="mail-records-muted">无异常原因</span>
                        )}
                      </div>
                      <span className="mail-record-badge" data-status={record.status}>
                        {mailStatusLabel(record.status)}
                      </span>
                      <button
                        type="button"
                        className="mail-records-detail-btn"
                        onClick={() => setSelectedRecordId(record.id)}
                      >
                        详情
                      </button>
                    </li>
                  ))}
                </ul>
              ) : (
                <div className="mail-records-empty">
                  <p>
                    {hasExtraFilter
                      ? "当前筛选条件下没有找到匹配的发送记录。"
                      : "选定日期范围内暂无邮件发送记录。"}
                  </p>
                  {hasExtraFilter && (
                    <button type="button" onClick={resetRecordFilters}>
                      清空筛选并查看最近 7 天
                    </button>
                  )}
                </div>
              )}

              {(pageCount > 1 || recordsPage.page > 1) && (
                <nav className="mail-records-pages" aria-label="邮件发送记录分页">
                  <button
                    type="button"
                    disabled={recordsLoading || recordsPage.page <= 1}
                    onClick={() =>
                      setRecordsQuery((current) => ({ ...current, page: Math.max(1, recordsPage.page - 1) }))
                    }
                  >
                    上一页
                  </button>
                  <span>
                    第 {recordsPage.page} / {pageCount} 页
                  </span>
                  <button
                    type="button"
                    disabled={recordsLoading || recordsPage.page >= pageCount}
                    onClick={() => setRecordsQuery((current) => ({ ...current, page: recordsPage.page + 1 }))}
                  >
                    下一页
                  </button>
                </nav>
              )}
            </>
          )}
        </div>
      )}

      <ModalDialog
        open={Boolean(selectedRecordId)}
        title="邮件发送记录详情"
        wide={true}
        onClose={() => setSelectedRecordId("")}
      >
        {detailLoading && <p role="status">正在读取发送记录详情…</p>}
        {!detailLoading && detailError && (
          <div className="mail-records-load-error">
            <p role="alert">{detailError}</p>
            <button type="button" onClick={() => setDetailAttempt((value) => value + 1)}>
              重新加载详情
            </button>
          </div>
        )}
        {!detailLoading && !detailError && detailRecord && (
          <div className="mail-record-detail">
            <div className="mail-record-detail-banner">
              <span className="mail-record-badge" data-status={detailRecord.status}>
                {mailStatusLabel(detailRecord.status)}
              </span>
              <span>{mailStatusHint(detailRecord.status)}</span>
            </div>

            <dl className="mail-record-detail-list">
              <div>
                <dt>参考编号</dt>
                <dd className="mail-records-ref">{detailRecord.referenceId}</dd>
              </div>
              <div>
                <dt>邮件类型</dt>
                <dd>{mailTypeLabel(detailRecord.mailType)}</dd>
              </div>
              <div>
                <dt>发起时间</dt>
                <dd>{formatTimestamp(detailRecord.createdAt)}</dd>
              </div>
              <div>
                <dt>完成时间</dt>
                <dd>{formatTimestamp(detailRecord.completedAt)}</dd>
              </div>
              <div>
                <dt>收件邮箱（已脱敏）</dt>
                <dd>{detailRecord.recipientMasked}</dd>
              </div>
              <div>
                <dt>耗时</dt>
                <dd>{formatMailDuration(detailRecord.durationMs)}</dd>
              </div>
              <div>
                <dt>关联账号</dt>
                <dd>{formatMailActorSummary(detailRecord)}</dd>
              </div>
              <div>
                <dt>发件邮箱</dt>
                <dd>{detailRecord.senderEmail}</dd>
              </div>
              <div className="mail-record-detail-wide">
                <dt>SMTP 服务器</dt>
                <dd>
                  {detailRecord.smtpHost
                    ? `${detailRecord.smtpHost}:${detailRecord.smtpPort || ""} (${(detailRecord.smtpTls || "").toUpperCase()})`
                    : "—"}
                </dd>
              </div>
              {detailRecord.status !== "accepted" && (
                <>
                  <div>
                    <dt>异常阶段</dt>
                    <dd>{mailFailureStageLabel(detailRecord.failureStage)}</dd>
                  </div>
                  <div>
                    <dt>安全原因码</dt>
                    <dd className="mail-records-ref">{detailRecord.failureReason || "—"}</dd>
                  </div>
                  <div className="mail-record-detail-wide">
                    <dt>原因说明</dt>
                    <dd>{detailRecord.failureSummary || "—"}</dd>
                  </div>
                </>
              )}
            </dl>
          </div>
        )}
      </ModalDialog>
    </section>
  );
}
