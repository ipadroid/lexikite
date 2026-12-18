import { useEffect, useRef, useState } from "react";
import { BookOpen, Library, Mail, Menu, ScrollText, Settings, Users, X, type LucideIcon } from "lucide-react";
import { mergeAbortSignals } from "./abortSignal";
import { APIError, api, configureAccount, post } from "./db";
import AdminAuditLogs from "./AdminAuditLogs";
import { AdminAudioSettings } from "./AdminAudioSettings";
import { AdminPublicTextbooks } from "./AdminPublicTextbooks";
import AdminUsers from "./AdminUsers";
import { MailSettings } from "./MailSettings";
import { player } from "./player";
import { PublicLibrary } from "./PublicLibrary";
import { ThemeMenu } from "./ThemePicker";
import { BrandDecor } from "./ThemeDecor";
import type { PlatformAdmin } from "./types";
import "./verification.css";
import "./admin.css";

type Captcha = { id: string; image: string };
const adminPages = [
  { id: "public-library", label: "公共卡片库", Icon: BookOpen },
  { id: "textbooks", label: "公共教材", Icon: Library },
  { id: "users", label: "用户管理", Icon: Users },
  { id: "mail-settings", label: "邮件设置", Icon: Mail },
  { id: "settings", label: "系统设置", Icon: Settings },
  { id: "audit-logs", label: "系统日志", Icon: ScrollText },
] as const satisfies readonly { id: string; label: string; Icon: LucideIcon }[];

// 独立 /admin 平台管理入口：仅使用平台管理员会话，绝不读取家庭学习数据。
export default function AdminApp() {
  const [admin, setAdmin] = useState<PlatformAdmin>();
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [page, setPage] = useState<(typeof adminPages)[number]>(adminPages[0]);
  const [navOpen, setNavOpen] = useState(false);
  const navToggle = useRef<HTMLButtonElement>(null);
  const pageHeading = useRef<HTMLHeadingElement>(null);
  const [captcha, setCaptcha] = useState<Captcha>();
  const [captchaCode, setCaptchaCode] = useState("");
  const [captchaError, setCaptchaError] = useState("");
  const [captchaRevision, setCaptchaRevision] = useState(0);

  const refreshCaptcha = () => {
    setCaptcha(undefined);
    setCaptchaCode("");
    setCaptchaError("");
    setCaptchaRevision((value) => value + 1);
  };

  const checkSession = () => {
    setLoading(true);
    setError("");
    void api<PlatformAdmin>("/admin/auth/me")
      .then((value) => {
        configureAccount(value.id);
        setAdmin(value);
      })
      .catch(() => {
        setAdmin(undefined);
      })
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    checkSession();
  }, []);

  useEffect(() => {
    if (!admin) return;
    const controller = new AbortController();
    let checking = false;
    const checkAdminSession = () => {
      if (checking) return;
      checking = true;
      const merged = mergeAbortSignals([controller.signal], 12000);
      void api<PlatformAdmin>("/admin/auth/me", {
        signal: merged.signal,
      }).catch((err: unknown) => {
        if (!controller.signal.aborted && err instanceof APIError && err.status === 401) {
          player.stop();
          setAdmin(undefined);
          setNavOpen(false);
          setError("平台管理员会话已过期，请重新登录。");
        }
      }).finally(() => {
        checking = false;
        merged.cleanup();
      });
    };
    window.addEventListener("wordy-session-expired", checkAdminSession);
    return () => {
      controller.abort();
      window.removeEventListener("wordy-session-expired", checkAdminSession);
    };
  }, [admin]);

  useEffect(() => {
    pageHeading.current?.focus();
  }, [page]);

  useEffect(() => {
    if (admin || loading) return;
    const controller = new AbortController();
    const merged = mergeAbortSignals([controller.signal], 10000);
    void api<Captcha>("/auth/captcha?purpose=admin_login", {
      signal: merged.signal,
    })
      .then((value) => {
        if (!controller.signal.aborted) setCaptcha(value);
      })
      .catch((err: unknown) => {
        if (!controller.signal.aborted)
          setCaptchaError(err instanceof Error ? err.message : "验证码加载失败");
      })
      .finally(() => merged.cleanup());
    return () => { controller.abort(); merged.cleanup(); };
  }, [admin, captchaRevision, loading]);

  if (loading) {
    return (
      <div className="auth-shell">
        <div className="auth-card">正在确认平台管理员会话…</div>
      </div>
    );
  }

  if (!admin) {
    return (
      <main className="auth-shell admin-login">
        <section className="auth-card">
          <div className="brand">
            <img className="admin-brand-icon" src="/brand/lexikite-icon.svg" alt="" aria-hidden="true" />
            <span>LexiKite 平台管理</span>
          </div>
          <form
            className="card-form auth-form"
            aria-label="平台管理员登录"
            aria-busy={busy}
            onSubmit={async (e) => {
              e.preventDefault();
              if (busy || !captcha) return;
              const data = new FormData(e.currentTarget);
              setBusy(true);
              setError("");
              try {
                const loggedIn = await post<PlatformAdmin>("/admin/auth/login", {
                  username: data.get("username"),
                  password: data.get("password"),
                  captchaId: captcha.id,
                  captchaCode,
                });
                configureAccount(loggedIn.id);
                setAdmin(loggedIn);
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
                refreshCaptcha();
              } finally {
                setBusy(false);
              }
            }}
          >
            <label>
              用户名
              <input
                name="username"
                autoComplete="username"
                required
                disabled={busy}
                minLength={3}
                maxLength={32}
                pattern={"[A-Za-z0-9_\\-]+"}
                placeholder="输入用户名"
              />
            </label>
            <label>
              密码
              <input
                name="password"
                type="password"
                autoComplete="current-password"
                required
                disabled={busy}
                minLength={8}
                maxLength={72}
                placeholder="输入管理员密码"
              />
            </label>
            <div className="captcha-block">
              {/* 验证码图与换一张放在输入框之后（与家庭登录同一布局），图面略缩小。 */}
              <div className="captcha-field">
                <label>
                  图形验证码
                  <input
                    name="captchaCode"
                    inputMode="numeric"
                    autoComplete="off"
                    required
                    disabled={busy || !captcha}
                    value={captchaCode}
                    onChange={(e) => setCaptchaCode(e.target.value)}
                    placeholder="输入图中的 5 位数字"
                  />
                </label>
                <div className="admin-captcha-side">
                  {captcha ? (
                    <img
                      className="captcha-image"
                      src={captcha.image}
                      alt="图形验证码"
                      width={116}
                      height={39}
                    />
                  ) : (
                    <div className="captcha-placeholder">
                      {captchaError || "加载验证码…"}
                    </div>
                  )}
                  <button
                    type="button"
                    className="admin-captcha-refresh"
                    disabled={busy}
                    onClick={refreshCaptcha}
                  >
                    换一张
                  </button>
                </div>
              </div>
            </div>
            {error && (
              <div className="notice" role="alert">
                {error}
              </div>
            )}
            <div className="auth-actions">
              <button type="submit" className="primary" disabled={busy || !captcha}>
                {busy ? "正在登录…" : "登录平台管理后台"}
              </button>
            </div>
          </form>
          <p className="admin-login-return">
            <a href="/">返回家庭学习端</a>
          </p>
        </section>
      </main>
    );
  }

  return (
    <div className="admin-shell">
      <aside className="admin-sidebar" onKeyDown={(event) => {
        if (event.key === "Escape" && navOpen && navToggle.current?.offsetWidth) {
          setNavOpen(false);
          navToggle.current.focus();
        }
      }}>
        <div className="admin-sidebar-header">
          <div className="brand">
            <img className="brand-mark" src="/brand/lexikite-icon.svg" alt="" aria-hidden="true" />
            <img className="brand-word brand-word-light" src="/brand/lexikite-wordmark.svg" alt="LexiKite" />
            <img className="brand-word brand-word-dark" src="/brand/lexikite-wordmark-dark.svg" alt="" aria-hidden="true" />
            <BrandDecor />
          </div>
          <button
            type="button"
            className="admin-nav-toggle"
            ref={navToggle}
            aria-controls="admin-sidebar-content"
            aria-expanded={navOpen}
            onClick={() => setNavOpen((open) => !open)}
          >
            {navOpen ? <X size={18} aria-hidden="true" /> : <Menu size={18} aria-hidden="true" />}
            导航
          </button>
        </div>
        <div id="admin-sidebar-content" className={navOpen ? "admin-sidebar-content is-open" : "admin-sidebar-content"}>
          <nav className="admin-nav" aria-label="平台管理导航">
            {adminPages.map((item) => (
              <button
                key={item.id}
                type="button"
                aria-current={page.id === item.id ? "page" : undefined}
                onClick={() => {
                  setNavOpen(false);
                  if (page.id === item.id) pageHeading.current?.focus();
                  else {
                    player.stop();
                    setNotice("");
                    setPage(item);
                  }
                }}
              >
                <item.Icon size={19} aria-hidden="true" />
                {item.label}
              </button>
            ))}
          </nav>
          <div className="admin-account">
            <div className="admin-account-profile">
              <span className="admin-account-avatar" aria-hidden="true">
                {Array.from(admin.displayName.trim())[0]?.toLocaleUpperCase() || "管"}
              </span>
              <div>
                <b>{admin.displayName}</b>
                <small>平台管理员</small>
              </div>
            </div>
            <div className="admin-account-actions">
              <button
                type="button"
                onClick={async () => {
                  try {
                    await post("/admin/auth/logout", {});
                    player.stop();
                    setAdmin(undefined);
                    setNavOpen(false);
                    refreshCaptcha();
                  } catch (e) {
                    setNotice(String(e));
                  }
                }}
              >
                退出登录
              </button>
              <a href="/">返回学习端</a>
            </div>
          </div>
        </div>
      </aside>
      <main className="admin-main">
        <header className="admin-page-header">
          <div>
            <h1 ref={pageHeading} tabIndex={-1}>{page.label}</h1>
            <p className="muted">平台管理会话与家庭学习数据完全隔离。</p>
          </div>
          <ThemeMenu />
        </header>
        {notice && (
          <div className="notice" role="alert">
            {notice}
            <button type="button" onClick={() => setNotice("")}>
              关闭
            </button>
          </div>
        )}
        {page.id === "public-library" && (
          <PublicLibrary
            admin={true}
            speed="normal"
            onCopied={async () => {}}
            onError={setNotice}
          />
        )}
        {page.id === "textbooks" && <AdminPublicTextbooks />}
        {page.id === "users" && <AdminUsers />}
        {page.id === "mail-settings" && (
          <section className="panel">
            <MailSettings />
          </section>
        )}
        {page.id === "settings" && (
          <section className="panel">
            <AdminAudioSettings />
          </section>
        )}
        {page.id === "audit-logs" && <AdminAuditLogs />}
      </main>
    </div>
  );
}
