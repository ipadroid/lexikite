/**
 * 翻译开关偏好按账号 + 学习档案保存（非隐私信息，但仍按 scope 隔离）。
 * 旧全局键仅作迁移回退：无 scope 值时读取旧值，写入只写 scope 键。
 */
const LEGACY_KEY = "wordy-study-show-translation";

export function translationPreferenceKey(account: string, learner: string): string {
  return `wordy-study-show-translation-${account || "legacy"}-${learner || "none"}`;
}

function readKey(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

export function readShowTranslation(account: string, learner: string): boolean {
  const scoped = readKey(translationPreferenceKey(account, learner));
  if (scoped !== null) return scoped === "true";
  return readKey(LEGACY_KEY) === "true";
}

export function writeShowTranslation(account: string, learner: string, value: boolean): void {
  try {
    localStorage.setItem(translationPreferenceKey(account, learner), String(value));
  } catch {
    // 忽略隐私模式或配额导致的本地存储异常
  }
}
