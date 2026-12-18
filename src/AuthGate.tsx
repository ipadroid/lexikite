import { useEffect, useState } from "react";
import { api, post, configureAccount, configureSession, accountID } from "./db";
import { mergeAbortSignals } from "./abortSignal";
import type { User } from "./types";
import App from "./App";
import { ThemeMenu } from "./ThemePicker";
import { BrandDecor } from "./ThemeDecor";
import {
  PASSWORD_RULE_HINT,
  validateCaptchaCode,
  validateConfirmPassword,
  validateEmail,
  validateEmailCode,
  validateOptionalPhone,
  validatePassword,
  validateUsername,
} from "./passwordPolicy";
import "./verification.css";

type Captcha = { id: string; image: string };
type AuthMode = "login" | "register" | "reset";
type FieldErrors = Record<string, string>;
type TouchedFields = Record<string, boolean>;

const REMEMBERED_USERNAME_KEY = "wordy_remembered_username";

function loadRememberedUsername(): string {
  try {
    return localStorage.getItem(REMEMBERED_USERNAME_KEY) || "";
  } catch {
    return "";
  }
}

function saveRememberedUsername(username: string, remember: boolean) {
  try {
    if (remember && username.trim()) {
      localStorage.setItem(REMEMBERED_USERNAME_KEY, username.trim());
    } else {
      localStorage.removeItem(REMEMBERED_USERNAME_KEY);
    }
  } catch {
    // 忽略浏览器隐私模式下的存储异常
  }
}

export default function AuthGate() {
  const [user, setUser] = useState<User>(),
    [loading, setLoading] = useState(true),
    [mode, setMode] = useState<AuthMode>("login"),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(""),
    [info, setInfo] = useState(""),
    [connectionError, setConnectionError] = useState(false);

  // 登录 / 注册受控表单字段
  const [rememberMe, setRememberMe] = useState(false);
  const [username, setUsername] = useState(() => loadRememberedUsername());
  const [email, setEmail] = useState("");
  const [phone, setPhone] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");

  // 图形验证码
  const [captcha, setCaptcha] = useState<Captcha>();
  const [captchaCode, setCaptchaCode] = useState("");
  const [captchaError, setCaptchaError] = useState("");
  const [captchaRevision, setCaptchaRevision] = useState(0);

  // 忘记密码受控字段
  const [resetEmail, setResetEmail] = useState("");
  const [resetChallengeId, setResetChallengeId] = useState("");
  const [resetCode, setResetCode] = useState("");
  const [resetPassword, setResetPassword] = useState("");
  const [resetConfirmPassword, setResetConfirmPassword] = useState("");
  const [resetCooldown, setResetCooldown] = useState(0);
  const [sendingReset, setSendingReset] = useState(false);

  // 字段级校验状态（失焦即校验、修改即更新）
  const [touched, setTouched] = useState<TouchedFields>({});
  const [fieldErrors, setFieldErrors] = useState<FieldErrors>({});

  const register = mode === "register";

  const clearFieldValidation = () => {
    setTouched({});
    setFieldErrors({});
  };

  const refreshCaptcha = () => {
    setCaptcha(undefined);
    setCaptchaCode("");
    setCaptchaError("");
    setFieldErrors(prev => {
      if (!prev.captchaCode) return prev;
      const next = { ...prev };
      delete next.captchaCode;
      return next;
    });
    setTouched(prev => {
      if (!prev.captchaCode) return prev;
      const next = { ...prev };
      delete next.captchaCode;
      return next;
    });
    setCaptchaRevision(value => value + 1);
  };

  const check = () => {
    setLoading(true);
    setError("");
    setConnectionError(false);
    void api<User>("/auth/me")
      .then((u) => {
        if (accountID() !== "legacy" && accountID() !== u.id) {
          window.location.reload();
          return;
        }
        configureAccount(u.id);
        // 登录确认完成时即确立学习者+模式作用域（与 App 挂载时的 configureSession 同值），
        // 避免子组件首拉请求在途时被 App 挂载的二次 configureSession bump 作用域而整体失败。
        configureSession(u.activeLearnerId || "", u.sessionMode === "student" ? "student" : "parent");
        setUser(u);
      })
      .catch(() => {
        setUser(undefined);
      })
      .finally(() => setLoading(false));
    void api<{ registrationOpen: boolean }>("/auth/status")
      .catch(() => setConnectionError(true));
  };

  const switchMode = (next: AuthMode, focusTab = false) => {
    if (busy || sendingReset) return;
    if (mode !== next) refreshCaptcha();
    setMode(next);
    setError("");
    setInfo("");
    clearFieldValidation();
    setPassword("");
    setConfirmPassword("");
    if (next === "login") {
      setUsername(loadRememberedUsername());
    } else if (next === "register") {
      setUsername("");
      setEmail("");
      setPhone("");
    }
    if (next !== "reset") {
      setResetChallengeId("");
      setResetCode("");
      setResetPassword("");
      setResetConfirmPassword("");
    }
    if (focusTab && (next === "login" || next === "register")) {
      document.getElementById(next === "register" ? "register-tab" : "login-tab")?.focus();
    }
  };

  useEffect(() => {
    check();
    const expired = () => {
      setUser(undefined);
      setError("登录已过期或账号已在其他页面切换，请重新登录。");
    };
    window.addEventListener("wordy-session-expired", expired);
    return () => window.removeEventListener("wordy-session-expired", expired);
  }, []);

  useEffect(() => {
    if (resetCooldown <= 0) return;
    const timer = window.setTimeout(() => setResetCooldown(v => Math.max(0, v - 1)), 1000);
    return () => window.clearTimeout(timer);
  }, [resetCooldown]);

  useEffect(() => {
    if (user || loading || connectionError) return;
    const controller = new AbortController();
    // 手工合并外部中止与 10 秒超时（不依赖新版合并静态方法，兼容老版 WebKit），超时语义不变。
    const merged = mergeAbortSignals([controller.signal], 10000);
    const intent = mode === "register" ? "register" : mode === "reset" ? "password_reset" : "login";
    void api<Captcha>("/auth/captcha?purpose=" + intent, {
      signal: merged.signal,
    }).then(value => {
      if (!controller.signal.aborted) setCaptcha(value);
    }).catch((err: unknown) => {
      if (!controller.signal.aborted) setCaptchaError(err instanceof Error ? err.message : "验证码加载失败");
    }).finally(() => merged.cleanup());
    return () => {
      controller.abort();
      merged.cleanup();
    };
  }, [captchaRevision, connectionError, loading, mode, user]);

  // 单个字段校验分发
  const computeFieldError = (
    name: string,
    overrides?: Partial<{
      username: string;
      email: string;
      phone: string;
      password: string;
      confirmPassword: string;
      captchaCode: string;
      resetEmail: string;
      resetCode: string;
      resetPassword: string;
      resetConfirmPassword: string;
    }>,
  ): string => {
    const vUsername = overrides?.username ?? username;
    const vEmail = overrides?.email ?? email;
    const vPhone = overrides?.phone ?? phone;
    const vPassword = overrides?.password ?? password;
    const vConfirmPassword = overrides?.confirmPassword ?? confirmPassword;
    const vCaptchaCode = overrides?.captchaCode ?? captchaCode;
    const vResetEmail = overrides?.resetEmail ?? resetEmail;
    const vResetCode = overrides?.resetCode ?? resetCode;
    const vResetPassword = overrides?.resetPassword ?? resetPassword;
    const vResetConfirmPassword = overrides?.resetConfirmPassword ?? resetConfirmPassword;

    switch (name) {
      case "username":
        return validateUsername(vUsername, register);
      case "email":
        return validateEmail(vEmail);
      case "phone":
        return validateOptionalPhone(vPhone);
      case "password":
        return register
          ? validatePassword(vPassword)
          : (vPassword ? "" : "请输入密码");
      case "confirmPassword":
        return validateConfirmPassword(vPassword, vConfirmPassword);
      case "captchaCode":
        return validateCaptchaCode(vCaptchaCode);
      case "resetEmail":
        return validateEmail(vResetEmail);
      case "resetCode":
        return validateEmailCode(vResetCode);
      case "resetPassword":
        return validatePassword(vResetPassword);
      case "resetConfirmPassword":
        return validateConfirmPassword(vResetPassword, vResetConfirmPassword);
      default:
        return "";
    }
  };

  // 光标离开输入框时立即校验
  const handleBlur = (name: string) => {
    setTouched(prev => ({ ...prev, [name]: true }));
    const msg = computeFieldError(name);
    setFieldErrors(prev => ({ ...prev, [name]: msg }));
  };

  // 已触发过失焦或已有错误时，输入过程中实时刷新校验结果
  const revalidateIfTouched = (
    name: string,
    overrides?: Parameters<typeof computeFieldError>[1],
    force = false,
  ) => {
    if (!force && !touched[name] && !fieldErrors[name]) return;
    const msg = computeFieldError(name, overrides);
    setFieldErrors(prev => ({ ...prev, [name]: msg }));
  };

  const focusFirstInvalid = (form: HTMLFormElement, names: string[], nextErrors: FieldErrors) => {
    const first = names.find(name => nextErrors[name]);
    if (!first) return;
    const domName = first === "resetEmail" ? "email"
      : first === "resetCode" ? "code"
        : first === "resetPassword" ? "newPassword"
          : first === "resetConfirmPassword" ? "confirmNewPassword"
            : first;
    const input = form.elements.namedItem(domName) as HTMLElement | null;
    input?.focus();
  };

  const handleSendResetCode = async () => {
    if (sendingReset || busy || !captcha || resetCooldown > 0) return;
    const emailErr = validateEmail(resetEmail);
    const captchaErr = validateCaptchaCode(captchaCode);
    setTouched(prev => ({ ...prev, resetEmail: true, captchaCode: true }));
    setFieldErrors(prev => ({ ...prev, resetEmail: emailErr, captchaCode: captchaErr }));
    if (emailErr || captchaErr) return;

    setSendingReset(true);
    setError("");
    setInfo("");
    try {
      const result = await post<{ challengeId: string; expiresIn: number; message: string }>(
        "/auth/password/reset/send",
        {
          email: resetEmail.trim(),
          captchaId: captcha.id,
          captchaCode,
        },
      );
      setResetChallengeId(result.challengeId);
      setInfo(result.message || "如果该邮箱已注册，验证码已发送至你的邮箱，请注意查收");
      setResetCooldown(60);
      refreshCaptcha();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      refreshCaptcha();
    } finally {
      setSendingReset(false);
    }
  };

  if (loading)
    return (
      <div className="auth-shell">
        <div className="auth-card">正在确认登录状态…</div>
      </div>
    );
  if (user) return <App user={user} onUserUpdated={setUser} />;

  return (
    <main className="auth-shell">
      <section className="auth-card">
        <div className="auth-card-head">
          <div>
            <div className="brand">
              <img className="brand-mark" src="/brand/lexikite-icon.svg" alt="" aria-hidden="true" />
              <img className="brand-word brand-word-light" src="/brand/lexikite-wordmark.svg" alt="LexiKite" />
              <img className="brand-word brand-word-dark" src="/brand/lexikite-wordmark-dark.svg" alt="" aria-hidden="true" />
              <BrandDecor />
            </div>
            <p className="auth-slogan">学习、探索、快乐成长</p>
          </div>
          <ThemeMenu />
        </div>

        {mode !== "reset" && (
          <div
            className="auth-tabs"
            role="tablist"
            aria-label="账号入口"
            onKeyDown={(event) => {
              const next: AuthMode | undefined =
                event.key === "Home" ? "login"
                  : event.key === "End" ? "register"
                    : event.key === "ArrowLeft" || event.key === "ArrowRight" ? (register ? "login" : "register")
                      : undefined;
              if (next !== undefined) {
                event.preventDefault();
                switchMode(next, true);
              }
            }}
          >
            <button
              type="button"
              id="login-tab"
              role="tab"
              aria-selected={!register}
              aria-controls="login-panel"
              tabIndex={register ? -1 : 0}
              disabled={busy}
              onClick={() => switchMode("login")}
            >
              登录
            </button>
            <button
              type="button"
              id="register-tab"
              role="tab"
              aria-selected={register}
              aria-controls="register-panel"
              tabIndex={register ? 0 : -1}
              disabled={busy}
              onClick={() => switchMode("register")}
            >
              注册
            </button>
          </div>
        )}

        {mode === "reset" ? (
          <div id="reset-panel">
            <header className="auth-heading">
              <h1>找回密码</h1>
              <p>输入注册邮箱并通过图形验证码后，系统将向你的邮箱发送重置验证码。</p>
            </header>
            {connectionError && (
              <div className="notice" role="alert">
                无法连接登录服务，请确认服务已启动。
                <button type="button" onClick={check} disabled={busy || sendingReset}>重试连接</button>
              </div>
            )}
            <form
              noValidate
              className="card-form auth-form"
              aria-label="找回密码"
              aria-busy={busy || sendingReset}
              onSubmit={async (e) => {
                e.preventDefault();
                if (busy || sendingReset) return;
                if (!resetChallengeId) {
                  setError("请先发送邮件验证码。");
                  return;
                }
                const fields = ["resetEmail", "resetCode", "resetPassword", "resetConfirmPassword"];
                const nextTouched: TouchedFields = { ...touched };
                const nextErrors: FieldErrors = { ...fieldErrors };
                for (const name of fields) {
                  nextTouched[name] = true;
                  nextErrors[name] = computeFieldError(name);
                }
                setTouched(nextTouched);
                setFieldErrors(nextErrors);
                if (fields.some(name => nextErrors[name])) {
                  focusFirstInvalid(e.currentTarget, fields, nextErrors);
                  return;
                }

                setBusy(true);
                setError("");
                try {
                  await post<{ ok: boolean }>("/auth/password/reset", {
                    email: resetEmail.trim(),
                    challengeId: resetChallengeId,
                    code: resetCode.trim(),
                    newPassword: resetPassword,
                  });
                  setMode("login");
                  setResetChallengeId("");
                  setResetCode("");
                  setResetPassword("");
                  setResetConfirmPassword("");
                  clearFieldValidation();
                  setError("");
                  setInfo("密码已重置，请使用新密码登录。");
                  refreshCaptcha();
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                } finally {
                  setBusy(false);
                }
              }}
            >
              <label>
                注册邮箱
                <input
                  name="email"
                  type="email"
                  autoComplete="email"
                  required
                  disabled={busy || sendingReset}
                  value={resetEmail}
                  aria-invalid={Boolean(fieldErrors.resetEmail)}
                  className={fieldErrors.resetEmail ? "is-invalid" : undefined}
                  onChange={(e) => {
                    const nextVal = e.target.value;
                    setResetEmail(nextVal);
                    if (resetChallengeId) setResetChallengeId("");
                    revalidateIfTouched("resetEmail", { resetEmail: nextVal });
                  }}
                  onBlur={() => handleBlur("resetEmail")}
                  placeholder="请输入注册时填写的邮箱"
                />
                {fieldErrors.resetEmail && <small className="auth-field-error" role="alert">{fieldErrors.resetEmail}</small>}
              </label>

              <div className="captcha-field-wrap">
                <div className="captcha-field">
                  <label>
                    图形验证码
                    <input
                      name="captchaCode"
                      value={captchaCode}
                      aria-invalid={Boolean(fieldErrors.captchaCode)}
                      className={fieldErrors.captchaCode ? "is-invalid" : undefined}
                      onChange={event => {
                        const nextVal = event.target.value.replace(/[^0-9]/g, "");
                        setCaptchaCode(nextVal);
                        revalidateIfTouched("captchaCode", { captchaCode: nextVal });
                      }}
                      onBlur={() => handleBlur("captchaCode")}
                      inputMode="numeric"
                      autoComplete="off"
                      maxLength={5}
                      disabled={busy || sendingReset}
                      placeholder="输入 5 位数字"
                    />
                  </label>
                  <button
                    className="captcha-image-button"
                    type="button"
                    disabled={busy || sendingReset || connectionError}
                    onClick={refreshCaptcha}
                    title="刷新图形验证码"
                    aria-label="刷新图形验证码"
                  >
                    {captcha ? <img width="142" height="48" src={captcha.image} alt="五位数字图形验证码" />
                      : <span>{captchaError || connectionError ? "重新获取" : "正在加载…"}</span>}
                  </button>
                </div>
                {fieldErrors.captchaCode && <small className="auth-field-error" role="alert">{fieldErrors.captchaCode}</small>}
              </div>

              <div className="auth-reset-send-row">
                <button
                  type="button"
                  disabled={busy || sendingReset || connectionError || !captcha || resetCooldown > 0}
                  onClick={() => void handleSendResetCode()}
                >
                  {sendingReset ? "正在发送…" : resetCooldown > 0 ? `重新发送 (${resetCooldown}s)` : "发送邮件验证码"}
                </button>
              </div>

              {resetChallengeId && (
                <>
                  <label>
                    邮件验证码
                    <input
                      name="code"
                      value={resetCode}
                      aria-invalid={Boolean(fieldErrors.resetCode)}
                      className={fieldErrors.resetCode ? "is-invalid" : undefined}
                      onChange={event => {
                        const nextVal = event.target.value.replace(/[^0-9]/g, "");
                        setResetCode(nextVal);
                        revalidateIfTouched("resetCode", { resetCode: nextVal });
                      }}
                      onBlur={() => handleBlur("resetCode")}
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      maxLength={6}
                      required
                      disabled={busy}
                      placeholder="输入邮箱收到的 6 位数字验证码"
                    />
                    {fieldErrors.resetCode && <small className="auth-field-error" role="alert">{fieldErrors.resetCode}</small>}
                  </label>
                  <label>
                    新密码
                    <input
                      name="newPassword"
                      type="password"
                      autoComplete="new-password"
                      required
                      maxLength={16}
                      disabled={busy}
                      value={resetPassword}
                      aria-invalid={Boolean(fieldErrors.resetPassword)}
                      className={fieldErrors.resetPassword ? "is-invalid" : undefined}
                      onChange={e => {
                        const nextVal = e.target.value;
                        setResetPassword(nextVal);
                        revalidateIfTouched("resetPassword", { resetPassword: nextVal });
                        if (touched.resetConfirmPassword || resetConfirmPassword) {
                          revalidateIfTouched("resetConfirmPassword", { resetPassword: nextVal }, true);
                        }
                      }}
                      onBlur={() => handleBlur("resetPassword")}
                      placeholder={PASSWORD_RULE_HINT}
                    />
                    {fieldErrors.resetPassword
                      ? <small className="auth-field-error" role="alert">{fieldErrors.resetPassword}</small>
                      : <small className="auth-field-hint">{PASSWORD_RULE_HINT}</small>}
                  </label>
                  <label>
                    确认新密码
                    <input
                      name="confirmNewPassword"
                      type="password"
                      autoComplete="new-password"
                      required
                      maxLength={16}
                      disabled={busy}
                      value={resetConfirmPassword}
                      aria-invalid={Boolean(fieldErrors.resetConfirmPassword)}
                      className={fieldErrors.resetConfirmPassword ? "is-invalid" : undefined}
                      onChange={e => {
                        const nextVal = e.target.value;
                        setResetConfirmPassword(nextVal);
                        revalidateIfTouched("resetConfirmPassword", { resetConfirmPassword: nextVal });
                      }}
                      onBlur={() => handleBlur("resetConfirmPassword")}
                      placeholder="再次输入新密码"
                    />
                    {fieldErrors.resetConfirmPassword && <small className="auth-field-error" role="alert">{fieldErrors.resetConfirmPassword}</small>}
                  </label>
                </>
              )}

              {captchaError && <p className="notice" role="alert">{captchaError}</p>}
              {info && <p className="auth-info" role="status">{info}</p>}
              {error && <p className="notice" role="alert">{error}</p>}

              <div className="auth-actions">
                {resetChallengeId && (
                  <button type="submit" className="primary" disabled={busy || sendingReset || connectionError}>
                    {busy ? "正在重置密码…" : "确认重置密码"}
                  </button>
                )}
                <button
                  type="button"
                  className="auth-link-button"
                  disabled={busy || sendingReset}
                  onClick={() => switchMode("login")}
                >
                  返回登录
                </button>
              </div>
            </form>
          </div>
        ) : (
          <>
            <div id={register ? "register-panel" : "login-panel"} role="tabpanel" aria-labelledby={register ? "register-tab" : "login-tab"}>
              <header className="auth-heading">
                <h1>{register ? "创建学习账号" : "欢迎回来"}</h1>
                <p>{register ? "保存卡片库和练习进度，开启每天的进步。" : "登录账号，继续你的英语学习。"}</p>
              </header>
              {connectionError && (
                <div className="notice" role="alert">
                  无法连接登录服务，请确认服务已启动。
                  <button type="button" onClick={check} disabled={busy}>重试连接</button>
                </div>
              )}
              <form
                key={mode}
                noValidate
                className="card-form auth-form"
                aria-label={register ? "注册账号" : "登录账号"}
                aria-busy={busy}
                onSubmit={async (e) => {
                  e.preventDefault();
                  if (busy || !captcha) return;
                  const fields = register
                    ? ["username", "email", "phone", "password", "confirmPassword", "captchaCode"]
                    : ["username", "password", "captchaCode"];
                  const nextTouched: TouchedFields = { ...touched };
                  const nextErrors: FieldErrors = { ...fieldErrors };
                  for (const name of fields) {
                    nextTouched[name] = true;
                    nextErrors[name] = computeFieldError(name);
                  }
                  setTouched(nextTouched);
                  setFieldErrors(nextErrors);
                  if (fields.some(name => nextErrors[name])) {
                    focusFirstInvalid(e.currentTarget, fields, nextErrors);
                    return;
                  }

                  setBusy(true);
                  setError("");
                  setInfo("");
                  try {
                    if (register) {
                      await post<User>("/auth/register", {
                        username: username.trim(),
                        password,
                        email: email.trim(),
                        phone: phone.trim(),
                        captchaId: captcha.id,
                        captchaCode,
                      });
                    } else {
                      await post<User>("/auth/login", {
                        username: username.trim(),
                        password,
                        rememberMe,
                        captchaId: captcha.id,
                        captchaCode,
                      });
                      saveRememberedUsername(username, rememberMe);
                    }
                    window.location.reload();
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
                    maxLength={32}
                    value={username}
                    aria-invalid={Boolean(fieldErrors.username)}
                    className={fieldErrors.username ? "is-invalid" : undefined}
                    onChange={e => {
                      const nextVal = e.target.value;
                      setUsername(nextVal);
                      revalidateIfTouched("username", { username: nextVal });
                    }}
                    onBlur={() => handleBlur("username")}
                    placeholder={register ? "3–32位字母、数字、下划线或短横线" : "输入用户名"}
                  />
                  {fieldErrors.username && <small className="auth-field-error" role="alert">{fieldErrors.username}</small>}
                </label>
                {register && (
                  <>
                    <label>
                      邮箱
                      <input
                        name="email"
                        type="email"
                        autoComplete="email"
                        required
                        maxLength={254}
                        disabled={busy}
                        value={email}
                        aria-invalid={Boolean(fieldErrors.email)}
                        className={fieldErrors.email ? "is-invalid" : undefined}
                        onChange={e => {
                          const nextVal = e.target.value;
                          setEmail(nextVal);
                          revalidateIfTouched("email", { email: nextVal });
                        }}
                        onBlur={() => handleBlur("email")}
                        placeholder="请输入常用邮箱地址"
                      />
                      {fieldErrors.email
                        ? <small className="auth-field-error" role="alert">{fieldErrors.email}</small>
                        : <small className="auth-field-hint">必填，用于找回密码等账号安全通知，请填写真实可用邮箱。</small>}
                    </label>
                    <label>
                      手机号 <span className="muted">（选填）</span>
                      <input
                        name="phone"
                        type="tel"
                        inputMode="numeric"
                        autoComplete="tel"
                        maxLength={11}
                        disabled={busy}
                        value={phone}
                        aria-invalid={Boolean(fieldErrors.phone)}
                        className={fieldErrors.phone ? "is-invalid" : undefined}
                        onChange={e => {
                          const nextVal = e.target.value;
                          setPhone(nextVal);
                          revalidateIfTouched("phone", { phone: nextVal });
                        }}
                        onBlur={() => handleBlur("phone")}
                        placeholder="选填，11位中国大陆手机号"
                      />
                      {fieldErrors.phone && <small className="auth-field-error" role="alert">{fieldErrors.phone}</small>}
                    </label>
                  </>
                )}
                <label>
                  密码
                  <input
                    name="password"
                    type="password"
                    autoComplete={register ? "new-password" : "current-password"}
                    required
                    disabled={busy}
                    maxLength={register ? 16 : 72}
                    value={password}
                    aria-invalid={Boolean(fieldErrors.password)}
                    className={fieldErrors.password ? "is-invalid" : undefined}
                    onChange={e => {
                      const nextVal = e.target.value;
                      setPassword(nextVal);
                      revalidateIfTouched("password", { password: nextVal });
                      if (register && (touched.confirmPassword || confirmPassword)) {
                        revalidateIfTouched("confirmPassword", { password: nextVal }, true);
                      }
                    }}
                    onBlur={() => handleBlur("password")}
                    placeholder={register ? PASSWORD_RULE_HINT : "输入密码"}
                  />
                  {fieldErrors.password
                    ? <small className="auth-field-error" role="alert">{fieldErrors.password}</small>
                    : register && <small className="auth-field-hint">{PASSWORD_RULE_HINT}</small>}
                </label>
                {register && (
                  <label>
                    确认密码
                    <input
                      name="confirmPassword"
                      type="password"
                      autoComplete="new-password"
                      required
                      maxLength={16}
                      disabled={busy}
                      value={confirmPassword}
                      aria-invalid={Boolean(fieldErrors.confirmPassword)}
                      className={fieldErrors.confirmPassword ? "is-invalid" : undefined}
                      onChange={e => {
                        const nextVal = e.target.value;
                        setConfirmPassword(nextVal);
                        revalidateIfTouched("confirmPassword", { confirmPassword: nextVal });
                      }}
                      onBlur={() => handleBlur("confirmPassword")}
                      placeholder="再次输入密码"
                    />
                    {fieldErrors.confirmPassword && <small className="auth-field-error" role="alert">{fieldErrors.confirmPassword}</small>}
                  </label>
                )}

                <div className="captcha-field-wrap">
                  <div className="captcha-field">
                    <label>
                      图形验证码
                      <input
                        name="captchaCode"
                        value={captchaCode}
                        aria-invalid={Boolean(fieldErrors.captchaCode)}
                        className={fieldErrors.captchaCode ? "is-invalid" : undefined}
                        onChange={event => {
                          const nextVal = event.target.value.replace(/[^0-9]/g, "");
                          setCaptchaCode(nextVal);
                          revalidateIfTouched("captchaCode", { captchaCode: nextVal });
                        }}
                        onBlur={() => handleBlur("captchaCode")}
                        inputMode="numeric"
                        autoComplete="off"
                        maxLength={5}
                        required
                        disabled={busy}
                        placeholder="输入 5 位数字"
                      />
                    </label>
                    <button
                      className="captcha-image-button"
                      type="button"
                      disabled={busy || connectionError}
                      onClick={refreshCaptcha}
                      title="刷新图形验证码"
                      aria-label="刷新图形验证码"
                    >
                      {captcha ? <img width="142" height="48" src={captcha.image} alt="五位数字图形验证码" />
                        : <span>{captchaError || connectionError ? "重新获取" : "正在加载…"}</span>}
                    </button>
                  </div>
                  {fieldErrors.captchaCode && <small className="auth-field-error" role="alert">{fieldErrors.captchaCode}</small>}
                </div>

                {!register && (
                  <div className="auth-login-row">
                    <label className="auth-remember">
                      <input
                        type="checkbox"
                        checked={rememberMe}
                        disabled={busy}
                        onChange={(e) => setRememberMe(e.target.checked)}
                      />
                      <span>记住我（30天）</span>
                    </label>
                    <button
                      type="button"
                      className="auth-link-button"
                      disabled={busy}
                      onClick={() => switchMode("reset")}
                    >
                      忘记密码？
                    </button>
                  </div>
                )}

                {captchaError && <p className="notice" role="alert">{captchaError}</p>}
                {info && <p className="auth-info" role="status">{info}</p>}
                {error && <p className="notice" role="alert">{error}</p>}
                <div className="auth-actions">
                  <button type="submit" className="primary" disabled={busy || connectionError || !captcha}>
                    {busy ? (register ? "正在创建账号…" : "正在登录…") : register ? "创建账号" : "登录"}
                  </button>
                </div>
              </form>
            </div>
            <div id={register ? "login-panel" : "register-panel"} role="tabpanel" aria-labelledby={register ? "login-tab" : "register-tab"} hidden />
          </>
        )}
      </section>
    </main>
  );
}
