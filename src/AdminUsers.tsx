import { useEffect, useState } from "react";
import { mergeAbortSignals } from "./abortSignal";
import { api } from "./db";
import "./admin-users.css";

type FamilyUser = {
  id: string;
  username: string;
  displayName: string;
  createdAt: string;
  disabled: boolean;
};

type FamilyUserPage = {
  users: FamilyUser[];
  total: number;
  page: number;
  pageSize: number;
};

const dateFormat = new Intl.DateTimeFormat("zh-CN", { dateStyle: "medium" });

export default function AdminUsers() {
  const [keyword, setKeyword] = useState("");
  const [request, setRequest] = useState({ query: "", page: 1 });
  const [result, setResult] = useState<FamilyUserPage>();
  const [loadError, setLoadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [notice, setNotice] = useState("");
  const [changingUser, setChangingUser] = useState<string>();
  const loading = !result && !loadError;

  useEffect(() => {
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 12000);
    const params = new URLSearchParams({ q: request.query, page: String(request.page) });
    void api<FamilyUserPage>(`/admin/users?${params}`, {
      signal: merged.signal,
    }).then(
      (value) => {
        if (!controller.signal.aborted) setResult(value);
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setLoadError(error instanceof Error && error.message ? error.message : "无法加载家庭用户");
        }
      },
    ).finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [request]);

  function load(query: string, page: number) {
    setResult(undefined);
    setLoadError("");
    setActionError("");
    setNotice("");
    setRequest({ query, page });
  }

  async function changeStatus(user: FamilyUser) {
    const disabled = !user.disabled;
    const action = disabled ? "停用" : "恢复";
    const effect = disabled ? "账号将退出所有会话，并且无法再次登录。" : "用户可以重新登录，原有会话仍会失效。";
    if (!window.confirm(`${action}账号「${user.username}」？\n${effect}`)) return;
    setChangingUser(user.id);
    setActionError("");
    setNotice("");
    try {
      const updated = await api<{ disabled: boolean }>(
        `/admin/users/${encodeURIComponent(user.id)}/status`,
        {
          method: "PATCH",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ disabled }),
        },
      );
      setResult((current) => current && {
        ...current,
        users: current.users.map((item) => item.id === user.id ? { ...item, disabled: updated.disabled } : item),
      });
      setNotice(`账号「${user.username}」已${action}。`);
    } catch (error) {
      setActionError(error instanceof Error && error.message ? error.message : "无法更新家庭用户状态");
    } finally {
      setChangingUser(undefined);
    }
  }

  const pageCount = result ? Math.max(1, Math.ceil(result.total / result.pageSize)) : 1;

  return (
    <section className="admin-users panel" aria-label="家庭用户管理">
      <form
        role="search"
        aria-label="搜索家庭用户"
        className="admin-users-search"
        onSubmit={(event) => {
          event.preventDefault();
          if (!changingUser) load(keyword.trim(), 1);
        }}
      >
        <label>
          搜索家庭用户
          <input
            type="search"
            placeholder="用户名或显示名称"
            maxLength={100}
            value={keyword}
            onChange={(event) => setKeyword(event.target.value)}
          />
        </label>
        <button className="primary" type="submit" disabled={Boolean(changingUser)}>搜索</button>
      </form>

      {actionError && <p className="notice" role="alert">{actionError}</p>}
      {notice && <p className="admin-users-feedback" role="status">{notice}</p>}
      {loading && <p role="status">正在加载家庭用户…</p>}
      {loadError && (
        <div className="admin-users-load-error">
          <p role="alert">{loadError}</p>
          <button type="button" onClick={() => load(request.query, request.page)}>重新加载</button>
        </div>
      )}
      {result && (
        <>
          <p className="admin-users-count" role="status">共 {result.total} 个家庭账号</p>
          {result.users.length ? (
            <ul className="admin-users-list" aria-label="家庭账号">
              {result.users.map((user) => {
                const created = new Date(user.createdAt);
                const hasDate = Number.isFinite(created.getTime());
                const action = user.disabled ? "恢复" : "停用";
                return (
                  <li key={user.id}>
                    <div className="admin-users-name">
                      <strong>{user.displayName}</strong>
                      <span>@{user.username}</span>
                    </div>
                    <div className="admin-users-created">
                      <span>注册时间</span>
                      {hasDate ? <time dateTime={user.createdAt}>{dateFormat.format(created)}</time> : <span>未知</span>}
                    </div>
                    <span className="admin-users-status" data-disabled={user.disabled}>
                      {user.disabled ? "已停用" : "正常"}
                    </span>
                    <button
                      type="button"
                      className="admin-users-action"
                      disabled={Boolean(changingUser)}
                      onClick={() => void changeStatus(user)}
                    >
                      {changingUser === user.id ? "处理中…" : action}
                      <span className="admin-users-visually-hidden">账号 {user.username}</span>
                    </button>
                  </li>
                );
              })}
            </ul>
          ) : <p>{request.query ? "没有找到匹配的家庭账号。" : "暂无家庭账号。"}</p>}
          {(pageCount > 1 || result.page > 1) && (
            <nav className="admin-users-pages" aria-label="家庭账号列表分页">
              <button
                type="button"
                disabled={Boolean(changingUser) || result.page <= 1}
                onClick={() => load(request.query, result.page - 1)}
              >上一页</button>
              <span>第 {result.page} / {pageCount} 页</span>
              <button
                type="button"
                disabled={Boolean(changingUser) || result.page >= pageCount}
                onClick={() => load(request.query, result.page + 1)}
              >下一页</button>
            </nav>
          )}
        </>
      )}
    </section>
  );
}
