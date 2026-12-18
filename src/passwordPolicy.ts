export const PASSWORD_RULE_HINT = "8–16位，需同时包含字母、数字和特殊字符（不含空格）";

const USERNAME_PATTERN = /^[A-Za-z0-9_-]{3,32}$/;
const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;
const PHONE_PATTERN = /^1[3-9]\d{9}$/;

/**
 * 校验用户名。注册时校验 3–32 位字母、数字、下划线或短横线；登录时仅校验非空。
 */
export function validateUsername(raw: string, isRegister: boolean): string {
  const value = raw.trim();
  if (!value) return "请输入用户名";
  if (isRegister && !USERNAME_PATTERN.test(value)) {
    return "用户名需为 3–32 位字母、数字、下划线或短横线";
  }
  return "";
}

/**
 * 校验必填邮箱格式。
 */
export function validateEmail(raw: string): string {
  const value = raw.trim();
  if (!value) return "请填写邮箱地址（用于找回密码等安全通知）";
  if (value.length > 254 || !EMAIL_PATTERN.test(value)) {
    return "邮箱格式不正确，请输入有效的邮箱地址";
  }
  return "";
}

/**
 * 校验可选手机号：留空允许通过，非空需为 11 位中国大陆手机号。
 */
export function validateOptionalPhone(raw: string): string {
  const phone = raw.trim();
  if (!phone) return "";
  return PHONE_PATTERN.test(phone) ? "" : "手机号格式不正确，请填写 11 位手机号或留空";
}

/**
 * 校验密码是否符合安全规则：8–16 位可见 ASCII 字符，且同时包含字母、数字和特殊字符。
 * 返回空字符串表示通过，否则返回包含明确规则的错误提示。
 */
export function validatePassword(password: string): string {
  if (!password) {
    return "请输入密码（" + PASSWORD_RULE_HINT + "）";
  }
  let hasLetter = false;
  let hasDigit = false;
  let hasSpecial = false;
  for (let i = 0; i < password.length; i++) {
    const code = password.charCodeAt(i);
    if (code < 33 || code > 126) {
      return "密码不能包含空格或非可见字符，需为 8–16 位字母、数字和常用特殊字符";
    }
    if ((code >= 65 && code <= 90) || (code >= 97 && code <= 122)) {
      hasLetter = true;
    } else if (code >= 48 && code <= 57) {
      hasDigit = true;
    } else {
      hasSpecial = true;
    }
  }
  if (password.length < 8 || password.length > 16) {
    return `密码长度需为 8–16 个字符（当前 ${password.length} 位），且需同时包含字母、数字和特殊字符`;
  }
  const missing: string[] = [];
  if (!hasLetter) missing.push("字母");
  if (!hasDigit) missing.push("数字");
  if (!hasSpecial) missing.push("特殊字符");
  if (missing.length > 0) {
    return `密码需为 8–16 位且同时包含字母、数字和特殊字符，还缺少：${missing.join("、")}`;
  }
  return "";
}

/**
 * 校验确认密码是否与密码一致。
 */
export function validateConfirmPassword(password: string, confirmPassword: string): string {
  if (!confirmPassword) return "请再次输入密码";
  if (password !== confirmPassword) return "两次输入的密码不一致";
  return "";
}

/**
 * 校验 5 位数字图形验证码。
 */
export function validateCaptchaCode(code: string): string {
  const value = code.trim();
  if (!value) return "请输入图形验证码";
  if (!/^[0-9]{5}$/.test(value)) return "请输入 5 位数字图形验证码";
  return "";
}

/**
 * 校验 6 位数字邮件验证码。
 */
export function validateEmailCode(code: string): string {
  const value = code.trim();
  if (!value) return "请输入邮件验证码";
  if (!/^[0-9]{6}$/.test(value)) return "请输入 6 位数字邮件验证码";
  return "";
}
