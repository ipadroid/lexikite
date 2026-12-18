import { useState } from "react";
import { post } from "./db";
import { ModalDialog } from "./ModalDialog";
import {
  PASSWORD_RULE_HINT,
  validateConfirmPassword,
  validateEmail,
  validateOptionalPhone,
  validatePassword,
} from "./passwordPolicy";
import type { User } from "./types";

type PasswordField = "currentPassword" | "newPassword" | "confirmNewPassword";
type ProfileField = "email" | "phone";

export function AccountSettings({
  user,
  onUserUpdated,
}: {
  user: User;
  onUserUpdated?: (user: User) => void;
  onUpdated: () => Promise<void>;
  onError: (s: string) => void;
}) {
  const [success, setSuccess] = useState("");

  // 绑定 / 修改邮箱与手机号弹窗状态
  const [profileOpen, setProfileOpen] = useState(false);
  const [profileBusy, setProfileBusy] = useState(false);
  const [profileError, setProfileError] = useState("");
  const [email, setEmail] = useState(user.email || "");
  const [phone, setPhone] = useState(user.phone || "");
  const [profileTouched, setProfileTouched] = useState<Partial<Record<ProfileField, boolean>>>({});
  const [profileFieldErrors, setProfileFieldErrors] = useState<Partial<Record<ProfileField, string>>>({});

  // 修改密码弹窗状态
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmNewPassword, setConfirmNewPassword] = useState("");
  const [touched, setTouched] = useState<Partial<Record<PasswordField, boolean>>>({});
  const [fieldErrors, setFieldErrors] = useState<Partial<Record<PasswordField, string>>>({});

  const resetProfileForm = () => {
    setEmail(user.email || "");
    setPhone(user.phone || "");
    setProfileTouched({});
    setProfileFieldErrors({});
    setProfileError("");
  };

  const openProfileModal = () => {
    resetProfileForm();
    setSuccess("");
    setProfileOpen(true);
  };

  const computeProfileError = (
    name: ProfileField,
    overrides?: Partial<Record<ProfileField, string>>,
  ): string => {
    const nextEmail = overrides?.email ?? email;
    const nextPhone = overrides?.phone ?? phone;
    return name === "email" ? validateEmail(nextEmail) : validateOptionalPhone(nextPhone);
  };

  const handleProfileBlur = (name: ProfileField) => {
    setProfileTouched(prev => ({ ...prev, [name]: true }));
    setProfileFieldErrors(prev => ({ ...prev, [name]: computeProfileError(name) }));
  };

  const revalidateProfileIfTouched = (
    name: ProfileField,
    overrides?: Partial<Record<ProfileField, string>>,
  ) => {
    if (!profileTouched[name] && !profileFieldErrors[name]) return;
    setProfileFieldErrors(prev => ({ ...prev, [name]: computeProfileError(name, overrides) }));
  };

  const resetForm = () => {
    setCurrentPassword("");
    setNewPassword("");
    setConfirmNewPassword("");
    setTouched({});
    setFieldErrors({});
    setError("");
  };

  const openModal = () => {
    resetForm();
    setSuccess("");
    setOpen(true);
  };

  const computeError = (
    name: PasswordField,
    overrides?: Partial<Record<PasswordField, string>>,
  ): string => {
    const cur = overrides?.currentPassword ?? currentPassword;
    const next = overrides?.newPassword ?? newPassword;
    const confirm = overrides?.confirmNewPassword ?? confirmNewPassword;
    switch (name) {
      case "currentPassword":
        return cur ? "" : "请输入当前登录密码";
      case "newPassword": {
        const policyErr = validatePassword(next);
        if (policyErr) return policyErr;
        if (cur && next === cur) return "新密码不能与当前密码相同";
        return "";
      }
      case "confirmNewPassword":
        return validateConfirmPassword(next, confirm);
    }
  };

  const handleBlur = (name: PasswordField) => {
    setTouched(prev => ({ ...prev, [name]: true }));
    setFieldErrors(prev => ({ ...prev, [name]: computeError(name) }));
  };

  const revalidateIfTouched = (
    name: PasswordField,
    overrides?: Partial<Record<PasswordField, string>>,
    force = false,
  ) => {
    if (!force && !touched[name] && !fieldErrors[name]) return;
    setFieldErrors(prev => ({ ...prev, [name]: computeError(name, overrides) }));
  };

  return (
    <section className="account-settings">
      <h3>账号与服务器数据</h3>
      <p>
        {user.displayName} · {user.username} · 普通用户
      </p>
      <div className="account-meta">
        <span>邮箱：{user.email || "未设置"}</span>
        <span>手机号：{user.phone || "未设置"}</span>
      </div>
      <p className="muted">
        已提交的练习记录保存到当前账号。浏览器保留独立离线副本，恢复连接后继续同步。
      </p>
      {success && <p className="auth-info" role="status">{success}</p>}
      <div className="account-actions">
        <button type="button" onClick={openProfileModal}>
          {user.email ? "修改邮箱 / 手机号" : "绑定邮箱 / 手机号"}
        </button>
        <button type="button" onClick={openModal}>
          修改密码
        </button>
      </div>

      {/* 界面主题模块已移除：与顶栏主题菜单重复，主题统一在顶栏切换。 */}
      <ModalDialog
        open={profileOpen}
        title={user.email ? "修改邮箱与手机号" : "绑定邮箱与手机号"}
        busy={profileBusy}
        onClose={() => {
          resetProfileForm();
          setProfileOpen(false);
        }}
      >
        <form
          noValidate
          className="card-form"
          onSubmit={async (e) => {
            e.preventDefault();
            if (profileBusy) return;
            const fields: ProfileField[] = ["email", "phone"];
            const nextTouched: Partial<Record<ProfileField, boolean>> = {};
            const nextErrors: Partial<Record<ProfileField, string>> = {};
            for (const name of fields) {
              nextTouched[name] = true;
              nextErrors[name] = computeProfileError(name);
            }
            setProfileTouched(nextTouched);
            setProfileFieldErrors(nextErrors);
            const firstInvalid = fields.find(name => nextErrors[name]);
            if (firstInvalid) {
              const input = e.currentTarget.elements.namedItem(firstInvalid) as HTMLElement | null;
              input?.focus();
              return;
            }
            setProfileBusy(true);
            setProfileError("");
            try {
              const updated = await post<User>("/account/profile", {
                email: email.trim(),
                phone: phone.trim(),
              });
              onUserUpdated?.(updated);
              setProfileOpen(false);
              setSuccess("邮箱与手机号已保存。");
            } catch (err) {
              setProfileError(err instanceof Error ? err.message : String(err));
            } finally {
              setProfileBusy(false);
            }
          }}
        >
          <label>
            邮箱
            <input
              name="email"
              type="email"
              autoComplete="email"
              required
              maxLength={254}
              disabled={profileBusy}
              value={email}
              aria-invalid={Boolean(profileFieldErrors.email)}
              className={profileFieldErrors.email ? "is-invalid" : undefined}
              onChange={e => {
                const val = e.target.value;
                setEmail(val);
                revalidateProfileIfTouched("email", { email: val });
              }}
              onBlur={() => handleProfileBlur("email")}
              placeholder="请输入常用邮箱地址"
            />
            {profileFieldErrors.email
              ? <small className="auth-field-error" role="alert">{profileFieldErrors.email}</small>
              : <small className="auth-field-hint">必填，用于找回密码等账号安全通知。</small>}
          </label>
          <label>
            手机号 <span className="muted">（选填）</span>
            <input
              name="phone"
              type="tel"
              inputMode="numeric"
              autoComplete="tel"
              maxLength={11}
              disabled={profileBusy}
              value={phone}
              aria-invalid={Boolean(profileFieldErrors.phone)}
              className={profileFieldErrors.phone ? "is-invalid" : undefined}
              onChange={e => {
                const val = e.target.value;
                setPhone(val);
                revalidateProfileIfTouched("phone", { phone: val });
              }}
              onBlur={() => handleProfileBlur("phone")}
              placeholder="选填，11位中国大陆手机号"
            />
            {profileFieldErrors.phone && <small className="auth-field-error" role="alert">{profileFieldErrors.phone}</small>}
          </label>
          {profileError && <p className="notice" role="alert">{profileError}</p>}
          <div className="actions">
            <button type="submit" className="primary" disabled={profileBusy}>
              {profileBusy ? "正在保存…" : "保存"}
            </button>
            <button type="button" disabled={profileBusy} onClick={() => setProfileOpen(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>

      <ModalDialog
        open={open}
        title="修改登录密码"
        busy={busy}
        onClose={() => {
          resetForm();
          setOpen(false);
        }}
      >
        <form
          noValidate
          className="card-form"
          onSubmit={async (e) => {
            e.preventDefault();
            if (busy) return;
            const fields: PasswordField[] = ["currentPassword", "newPassword", "confirmNewPassword"];
            const nextTouched: Partial<Record<PasswordField, boolean>> = {};
            const nextErrors: Partial<Record<PasswordField, string>> = {};
            for (const name of fields) {
              nextTouched[name] = true;
              nextErrors[name] = computeError(name);
            }
            setTouched(nextTouched);
            setFieldErrors(nextErrors);
            const firstInvalid = fields.find(name => nextErrors[name]);
            if (firstInvalid) {
              const input = e.currentTarget.elements.namedItem(firstInvalid) as HTMLElement | null;
              input?.focus();
              return;
            }
            setBusy(true);
            setError("");
            try {
              await post<{ ok: boolean }>("/account/password", {
                currentPassword,
                newPassword,
              });
              resetForm();
              setOpen(false);
              setSuccess("密码已修改成功，其他设备的登录状态已自动下线。");
            } catch (err) {
              setError(err instanceof Error ? err.message : String(err));
            } finally {
              setBusy(false);
            }
          }}
        >
          <label>
            当前密码
            <input
              name="currentPassword"
              type="password"
              autoComplete="current-password"
              required
              maxLength={72}
              disabled={busy}
              value={currentPassword}
              aria-invalid={Boolean(fieldErrors.currentPassword)}
              className={fieldErrors.currentPassword ? "is-invalid" : undefined}
              onChange={e => {
                const val = e.target.value;
                setCurrentPassword(val);
                revalidateIfTouched("currentPassword", { currentPassword: val });
                if (touched.newPassword || newPassword) {
                  revalidateIfTouched("newPassword", { currentPassword: val }, true);
                }
              }}
              onBlur={() => handleBlur("currentPassword")}
              placeholder="请输入当前登录密码"
            />
            {fieldErrors.currentPassword && <small className="auth-field-error" role="alert">{fieldErrors.currentPassword}</small>}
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
              value={newPassword}
              aria-invalid={Boolean(fieldErrors.newPassword)}
              className={fieldErrors.newPassword ? "is-invalid" : undefined}
              onChange={e => {
                const val = e.target.value;
                setNewPassword(val);
                revalidateIfTouched("newPassword", { newPassword: val });
                if (touched.confirmNewPassword || confirmNewPassword) {
                  revalidateIfTouched("confirmNewPassword", { newPassword: val }, true);
                }
              }}
              onBlur={() => handleBlur("newPassword")}
              placeholder={PASSWORD_RULE_HINT}
            />
            {fieldErrors.newPassword
              ? <small className="auth-field-error" role="alert">{fieldErrors.newPassword}</small>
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
              value={confirmNewPassword}
              aria-invalid={Boolean(fieldErrors.confirmNewPassword)}
              className={fieldErrors.confirmNewPassword ? "is-invalid" : undefined}
              onChange={e => {
                const val = e.target.value;
                setConfirmNewPassword(val);
                revalidateIfTouched("confirmNewPassword", { confirmNewPassword: val });
              }}
              onBlur={() => handleBlur("confirmNewPassword")}
              placeholder="再次输入新密码"
            />
            {fieldErrors.confirmNewPassword && <small className="auth-field-error" role="alert">{fieldErrors.confirmNewPassword}</small>}
          </label>
          {error && <p className="notice" role="alert">{error}</p>}
          <div className="actions">
            <button type="submit" className="primary" disabled={busy}>
              {busy ? "正在保存…" : "确认修改"}
            </button>
            <button type="button" disabled={busy} onClick={() => setOpen(false)}>
              取消
            </button>
          </div>
        </form>
      </ModalDialog>
    </section>
  );
}
