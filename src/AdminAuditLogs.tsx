import { useEffect, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api } from "./db";
import { localDateBoundToISO } from "./localDate";
import "./admin-audit-logs.css";

type AuditFieldChange = {
  from: unknown;
  to: unknown;
};

type AuditLogRecord = {
  id: number;
  createdAt: string;
  actorType: "family" | "platform" | string;
  actorId: string;
  actorName: string;
  sessionMode?: string;
  learnerId?: string;
  area: string;
  module: string;
  action: string;
  targetType: string;
  targetId: string;
  targetLabel?: string;
  summary: string;
  changedFields: string[];
  details: Record<string, unknown>;
};

type AuditLogPage = {
  items: AuditLogRecord[];
  total: number;
  page: number;
  pageSize: number;
};

type AuditFilterState = {
  dateFrom: string;
  dateTo: string;
  actorType: string;
  actor: string;
  module: string;
  action: string;
  target: string;
};

const emptyFilters: AuditFilterState = {
  dateFrom: "",
  dateTo: "",
  actorType: "",
  actor: "",
  module: "",
  action: "",
  target: "",
};

const moduleLabels: Record<string, string> = {
  collections: "卡片库",
  cards: "卡片",
  textbooks: "教材与册次",
  learners: "学习档案",
  assignments: "家庭任务",
  papers: "练习卷",
  imports: "模板导入",
  backups: "备份恢复",
  users: "家庭用户",
  mail: "邮件设置",
};

const actionLabels: Record<string, string> = {
  create: "新建",
  update: "更新",
  delete: "删除",
  restore: "恢复",
  archive: "归档",
  unarchive: "取消归档",
  publish: "发布",
  unpublish: "取消发布",
  reorder: "调整排序",
  assign: "挂接卡片库",
  remove: "移出卡片库",
  copy: "复制公共内容",
  import: "模板导入",
  backup_restore: "备份恢复",
  withdraw: "撤回任务",
  enable: "启用账号",
  disable: "停用账号",
};

const fieldLabels: Record<string, string> = {
  labels: "标签",
  name: "名称",
  description: "简介",
  collectionId: "所属卡片库",
  word: "英文",
  meaning: "中文释义",
  ipa: "音标",
  example: "例句",
  translation: "例句翻译",
  archived: "归档状态",
  deleted: "删除状态",
  published: "发布状态",
};

const areaLabels: Record<string, string> = {
  personal: "个人空间",
  public: "公共资源库",
  platform: "平台管理",
};

const dateTimeFormat = new Intl.DateTimeFormat("zh-CN", {
  dateStyle: "medium",
  timeStyle: "medium",
  hour12: false,
});

function formatTimestamp(raw: string): string {
  const date = new Date(raw);
  return Number.isFinite(date.getTime()) ? dateTimeFormat.format(date) : raw;
}

function formatDetailValue(value: unknown): string {
  if (value === null || value === undefined) return "（空）";
  if (typeof value === "boolean") return value ? "是" : "否";
  if (typeof value === "string") return value === "" ? "（空）" : value;
  if (typeof value === "number") return String(value);
  if (Array.isArray(value)) return value.map((item) => String(item)).join(", ") || "（空）";
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

function isFieldChangeMap(value: unknown): value is Record<string, AuditFieldChange> {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  return true;
}

export default function AdminAuditLogs() {
  const [draft, setDraft] = useState<AuditFilterState>(emptyFilters);
  const [request, setRequest] = useState<{ filters: AuditFilterState; page: number }>({
    filters: emptyFilters,
    page: 1,
  });
  const [result, setResult] = useState<AuditLogPage>();
  const [loadError, setLoadError] = useState("");
  const [expandedIds, setExpandedIds] = useState<Record<number, boolean>>({});
  const loading = !result && !loadError;

  useEffect(() => {
    const controller = new AbortController();
    const params = new URLSearchParams({
      page: String(request.page),
      pageSize: "20",
    });
    const { filters } = request;
    if (filters.dateFrom) params.set("dateFrom", localDateBoundToISO(filters.dateFrom, false));
    if (filters.dateTo) params.set("dateTo", localDateBoundToISO(filters.dateTo, true));
    if (filters.actorType) params.set("actorType", filters.actorType);
    if (filters.actor) params.set("actor", filters.actor);
    if (filters.module) params.set("module", filters.module);
    if (filters.action) params.set("action", filters.action);
    if (filters.target) params.set("target", filters.target);

    const merged = mergeAbortSignals([controller.signal], 12000);
    void api<AuditLogPage>(`/admin/audit-logs?${params}`, {
      signal: merged.signal,
    }).then(
      (value) => {
        if (!controller.signal.aborted) setResult(value);
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setLoadError(error instanceof Error && error.message ? error.message : "无法加载系统日志");
        }
      },
    ).finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [request]);

  function load(filters: AuditFilterState, page: number) {
    setResult(undefined);
    setLoadError("");
    setExpandedIds({});
    setRequest({ filters, page });
  }

  function hasActiveFilter(filters: AuditFilterState): boolean {
    return Object.values(filters).some((value) => value.trim() !== "");
  }

  function toggleExpanded(id: number) {
    setExpandedIds((current) => ({ ...current, [id]: !current[id] }));
  }

  const pageCount = result ? Math.max(1, Math.ceil(result.total / result.pageSize)) : 1;

  return (
    <section className="admin-audit panel" aria-label="系统操作审计日志">
      <p className="admin-audit-intro">
        仅记录服务端实际生效的数据变更，按时间倒序展示；私有学习内容与敏感凭证已自动脱敏隔离。
      </p>

      <form
        role="search"
        aria-label="筛选系统日志"
        className="admin-audit-filters"
        onSubmit={(event) => {
          event.preventDefault();
          load(
            {
              dateFrom: draft.dateFrom.trim(),
              dateTo: draft.dateTo.trim(),
              actorType: draft.actorType,
              actor: draft.actor.trim(),
              module: draft.module,
              action: draft.action,
              target: draft.target.trim(),
            },
            1,
          );
        }}
      >
        <label>
          开始日期
          <input
            type="date"
            value={draft.dateFrom}
            onChange={(event) => setDraft((prev) => ({ ...prev, dateFrom: event.target.value }))}
          />
        </label>
        <label>
          结束日期
          <input
            type="date"
            value={draft.dateTo}
            onChange={(event) => setDraft((prev) => ({ ...prev, dateTo: event.target.value }))}
          />
        </label>
        <label>
          操作人类型
          <select
            value={draft.actorType}
            onChange={(event) => setDraft((prev) => ({ ...prev, actorType: event.target.value }))}
          >
            <option value="">全部</option>
            <option value="platform">平台管理员</option>
            <option value="family">家庭账号</option>
          </select>
        </label>
        <label>
          操作人
          <input
            type="search"
            maxLength={100}
            placeholder="用户名或操作人 ID"
            value={draft.actor}
            onChange={(event) => setDraft((prev) => ({ ...prev, actor: event.target.value }))}
          />
        </label>
        <label>
          模块
          <select
            value={draft.module}
            onChange={(event) => setDraft((prev) => ({ ...prev, module: event.target.value }))}
          >
            <option value="">全部模块</option>
            {Object.entries(moduleLabels).map(([key, label]) => (
              <option key={key} value={key}>{label}</option>
            ))}
          </select>
        </label>
        <label>
          操作动作
          <select
            value={draft.action}
            onChange={(event) => setDraft((prev) => ({ ...prev, action: event.target.value }))}
          >
            <option value="">全部动作</option>
            {Object.entries(actionLabels).map(([key, label]) => (
              <option key={key} value={key}>{label}</option>
            ))}
          </select>
        </label>
        <label>
          目标
          <input
            type="search"
            maxLength={100}
            placeholder="目标 ID、标签或摘要"
            value={draft.target}
            onChange={(event) => setDraft((prev) => ({ ...prev, target: event.target.value }))}
          />
        </label>
        <div className="admin-audit-filter-actions">
          <button className="primary" type="submit">查询</button>
          <button
            type="button"
            onClick={() => {
              setDraft(emptyFilters);
              load(emptyFilters, 1);
            }}
          >
            重置
          </button>
        </div>
      </form>

      {loading && <p role="status">正在加载系统日志…</p>}
      {loadError && (
        <div className="admin-audit-load-error">
          <p role="alert">{loadError}</p>
          <button type="button" onClick={() => load(request.filters, request.page)}>重新加载</button>
        </div>
      )}
      {result && (
        <>
          <p className="admin-audit-count" role="status">共 {result.total} 条审计记录</p>
          {result.items.length ? (
            <ul className="admin-audit-list" aria-label="系统操作日志列表">
              {result.items.map((item) => {
                const expanded = Boolean(expandedIds[item.id]);
                const rawChanges = item.details?.changes;
                const changes = isFieldChangeMap(rawChanges) ? Object.entries(rawChanges) : [];
                const extraDetails = Object.entries(item.details || {}).filter(([key]) => key !== "changes");
                const actorRoleLabel = item.actorType === "platform" ? "平台管理员" : "家庭账号";
                const modeSuffix = item.sessionMode === "student"
                  ? " · 学生模式"
                  : item.sessionMode === "parent"
                    ? " · 家长模式"
                    : "";

                return (
                  <li key={item.id} className="admin-audit-item">
                    <div className="admin-audit-row">
                      <div className="admin-audit-main">
                        <div className="admin-audit-badges">
                          <span className="admin-audit-badge" data-kind="area">
                            {areaLabels[item.area] || item.area}
                          </span>
                          <span className="admin-audit-badge" data-kind="module">
                            {moduleLabels[item.module] || item.module}
                          </span>
                          <span className="admin-audit-badge" data-kind="action" data-action={item.action}>
                            {actionLabels[item.action] || item.action}
                          </span>
                          <time className="admin-audit-time" dateTime={item.createdAt}>
                            {formatTimestamp(item.createdAt)}
                          </time>
                        </div>
                        <p className="admin-audit-summary">{item.summary}</p>
                        <div className="admin-audit-meta">
                          <span>
                            操作人：<strong>@{item.actorName}</strong>（{actorRoleLabel}{modeSuffix}）
                          </span>
                          <span>
                            目标：{item.targetLabel || item.targetType} <code>{item.targetId}</code>
                          </span>
                        </div>
                        {item.changedFields.length > 0 && (
                          <div className="admin-audit-fields">
                            <span>变更字段：</span>
                            {item.changedFields.map((field) => (
                              <code key={field}>{fieldLabels[field] || field}</code>
                            ))}
                          </div>
                        )}
                      </div>
                      <button
                        type="button"
                        className="admin-audit-toggle"
                        aria-expanded={expanded}
                        onClick={() => toggleExpanded(item.id)}
                      >
                        {expanded ? "收起详情" : "查看详情"}
                      </button>
                    </div>

                    {expanded && (
                      <div className="admin-audit-details">
                        <dl className="admin-audit-kv">
                          <div>
                            <dt>日志编号</dt>
                            <dd>#{item.id}</dd>
                          </div>
                          <div>
                            <dt>操作人 ID</dt>
                            <dd><code>{item.actorId}</code></dd>
                          </div>
                          {item.learnerId && (
                            <div>
                              <dt>学习档案 ID</dt>
                              <dd><code>{item.learnerId}</code></dd>
                            </div>
                          )}
                          <div>
                            <dt>目标类型</dt>
                            <dd><code>{item.targetType}</code></dd>
                          </div>
                          <div>
                            <dt>目标 ID</dt>
                            <dd><code>{item.targetId}</code></dd>
                          </div>
                        </dl>

                        {changes.length > 0 && (
                          <div className="admin-audit-changes">
                            <h4>安全字段变更值</h4>
                            <table>
                              <thead>
                                <tr>
                                  <th>字段</th>
                                  <th>变更前</th>
                                  <th>变更后</th>
                                </tr>
                              </thead>
                              <tbody>
                                {changes.map(([field, diff]) => (
                                  <tr key={field}>
                                    <td><code>{fieldLabels[field] || field}</code></td>
                                    <td>{formatDetailValue(diff?.from)}</td>
                                    <td>{formatDetailValue(diff?.to)}</td>
                                  </tr>
                                ))}
                              </tbody>
                            </table>
                          </div>
                        )}

                        {extraDetails.length > 0 && (
                          <div className="admin-audit-extra">
                            <h4>附加统计与元数据</h4>
                            <dl className="admin-audit-kv">
                              {extraDetails.map(([key, value]) => (
                                <div key={key}>
                                  <dt><code>{key}</code></dt>
                                  <dd>{formatDetailValue(value)}</dd>
                                </div>
                              ))}
                            </dl>
                          </div>
                        )}

                        {changes.length === 0 && extraDetails.length === 0 && (
                          <p className="admin-audit-redacted-note">
                            本次变更仅涉及私密或敏感字段，系统按隔离策略仅记录字段名，不展示具体内容。
                          </p>
                        )}
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          ) : (
            <p>{hasActiveFilter(request.filters) ? "没有找到匹配条件的系统日志。" : "暂无系统操作日志。"}</p>
          )}
          {(pageCount > 1 || result.page > 1) && (
            <nav className="admin-audit-pages" aria-label="系统日志分页">
              <button
                type="button"
                disabled={result.page <= 1}
                onClick={() => load(request.filters, result.page - 1)}
              >
                上一页
              </button>
              <span>第 {result.page} / {pageCount} 页</span>
              <button
                type="button"
                disabled={result.page >= pageCount}
                onClick={() => load(request.filters, result.page + 1)}
              >
                下一页
              </button>
            </nav>
          )}
        </>
      )}
    </section>
  );
}
