/**
 * 自动播放开关偏好按账号 + 学习档案保存（与翻译偏好同口径）：
 * 打开后进入每张闪卡即自动播放该卡音频。缺省关闭，首次打开前不播放。
 */
const AUTOPLAY_KEY_PREFIX = "wordy-study-autoplay";

export function autoplayPreferenceKey(account: string, learner: string): string {
  return `${AUTOPLAY_KEY_PREFIX}-${account || "legacy"}-${learner || "none"}`;
}

function readKey(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

export function readAutoplay(account: string, learner: string): boolean {
  return readKey(autoplayPreferenceKey(account, learner)) === "true";
}

export function writeAutoplay(account: string, learner: string, value: boolean): void {
  try {
    localStorage.setItem(autoplayPreferenceKey(account, learner), String(value));
  } catch {
    // 忽略隐私模式或配额导致的本地存储异常
  }
}
