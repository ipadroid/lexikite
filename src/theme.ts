import { useSyncExternalStore } from "react";

/** 界面主题标识：经典为默认基线，其余四套为可选外观。 */
export type ThemeId = "classic" | "night" | "dawn" | "starlight" | "strawberry";

export const DEFAULT_THEME: ThemeId = "classic";

/** 主题在浏览器本地存储中的键名（当前浏览器记忆用户选择）。 */
export const THEME_STORAGE_KEY = "wordy_ui_theme";

export type ThemeDefinition = {
  id: ThemeId;
  /** 主题名称，显示在选择器中。 */
  name: string;
  /** 一句话说明，帮助用户区分主题。 */
  description: string;
  /** 预览色板，依次为背景、卡片、主色。 */
  swatches: readonly [string, string, string];
};

export const THEMES: readonly ThemeDefinition[] = [
  {
    id: "classic",
    name: "经典",
    description: "清爽的冷灰背景与柔和的紫色按钮。",
    swatches: ["#f6f7fb", "#ffffff", "#7166e8"],
  },
  {
    id: "night",
    name: "深夜",
    description: "深蓝灰背景与分层深色表面，浅色文字配淡紫强调。",
    swatches: ["#121527", "#1c2135", "#6f5ce7"],
  },
  {
    id: "dawn",
    name: "晨光",
    description: "暖象牙白背景与纸白卡片，深青色操作按钮。",
    swatches: ["#faf4ea", "#fffdf8", "#0f6b6b"],
  },
  {
    id: "starlight",
    name: "星空探险",
    description: "天蓝与靛蓝配橙黄点缀，卡片角落有火箭与星轨装饰。",
    swatches: ["#eaf3ff", "#ffffff", "#2a62cc"],
  },
  {
    id: "strawberry",
    name: "草莓花园",
    description: "浅粉底与莓红按钮，卡片角落有草莓与花朵装饰。",
    swatches: ["#fff2f6", "#ffffff", "#cf3564"],
  },
] as const;

const THEME_IDS = new Set<string>(THEMES.map((theme) => theme.id));

/** 判断任意值是否为受支持的主题标识。 */
export function isThemeId(value: unknown): value is ThemeId {
  return typeof value === "string" && THEME_IDS.has(value);
}

/** 归一化主题标识：无效或缺失时回退到默认主题「经典」。 */
export function normalizeTheme(value: unknown): ThemeId {
  return isThemeId(value) ? value : DEFAULT_THEME;
}

/** 取得可用的本地存储，浏览器隐私模式下可能不可用。 */
function storage(): Storage | undefined {
  try {
    if (typeof window !== "undefined" && window.localStorage) return window.localStorage;
    if (typeof localStorage !== "undefined") return localStorage;
  } catch {
    // 忽略存储访问异常
  }
  return undefined;
}

/** 读取本地存储中的主题，存储不可用或内容无效时回退到默认主题。 */
export function readStoredTheme(): ThemeId {
  try {
    return normalizeTheme(storage()?.getItem(THEME_STORAGE_KEY));
  } catch {
    // 隐私模式等场景下 localStorage 可能不可用
    return DEFAULT_THEME;
  }
}

/** 写入本地存储；写入失败不影响当前会话的主题显示。 */
export function storeTheme(id: ThemeId): void {
  try {
    storage()?.setItem(THEME_STORAGE_KEY, id);
  } catch {
    // 忽略存储异常
  }
}

/** 把主题标识写入根元素，供样式表按主题切换配色。 */
export function applyThemeToDocument(id: ThemeId): void {
  if (typeof document === "undefined") return;
  const root = document.documentElement;
  root.setAttribute("data-theme", id);
  // data-themed 标记「非经典主题」，经典主题直接沿用原始样式表。
  if (id === DEFAULT_THEME) root.removeAttribute("data-themed");
  else root.setAttribute("data-themed", id);
  syncThemeColor(root);
}

/** 让浏览器地址栏等处的 theme-color 跟随当前主题的页面底色。 */
function syncThemeColor(root: HTMLElement): void {
  if (typeof getComputedStyle !== "function") return;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (!meta) return;
  const background = getComputedStyle(root).getPropertyValue("--wc-bg").trim();
  if (background) meta.setAttribute("content", background);
}

let activeTheme: ThemeId = DEFAULT_THEME;
const listeners = new Set<(theme: ThemeId) => void>();

/** 当前生效的主题标识。 */
export function currentTheme(): ThemeId {
  return activeTheme;
}

/** 其他标签页改写主题时，同步当前页面的主题与根元素标记。 */
function handleStorage(event: { key: string | null; newValue: string | null }): void {
  if (event.key !== THEME_STORAGE_KEY && event.key !== null) return;
  const next = event.key === null ? readStoredTheme() : normalizeTheme(event.newValue);
  if (next === activeTheme) return;
  activeTheme = next;
  applyThemeToDocument(next);
  listeners.forEach((listener) => listener(next));
}

/** 订阅主题变化，返回取消订阅函数。 */
export function subscribeTheme(listener: (theme: ThemeId) => void): () => void {
  listeners.add(listener);
  if (listeners.size === 1 && typeof window !== "undefined") {
    window.addEventListener("storage", handleStorage);
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && typeof window !== "undefined") {
      window.removeEventListener("storage", handleStorage);
    }
  };
}

/**
 * 切换主题：即时写入 DOM、记录到本地存储并通知所有订阅者。
 * 无效标识回退到经典主题。
 */
export function setTheme(id: unknown): ThemeId {
  const next = normalizeTheme(id);
  if (next === activeTheme) return activeTheme;
  activeTheme = next;
  applyThemeToDocument(next);
  storeTheme(next);
  listeners.forEach((listener) => listener(next));
  return next;
}

/** 初始化主题：读取本地存储并应用到文档，供应用启动时调用。 */
export function initTheme(): ThemeId {
  const stored = readStoredTheme();
  activeTheme = stored;
  applyThemeToDocument(stored);
  return stored;
}

/** React 订阅入口，返回当前主题与切换函数。 */
export function useTheme(): [ThemeId, (id: unknown) => void] {
  const theme = useSyncExternalStore(
    subscribeTheme,
    currentTheme,
    () => DEFAULT_THEME,
  );
  return [theme, setTheme];
}
