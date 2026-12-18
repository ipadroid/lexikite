import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { readFileSync } from "node:fs";
import {
  DEFAULT_THEME,
  THEMES,
  THEME_STORAGE_KEY,
  applyThemeToDocument,
  currentTheme,
  initTheme,
  isThemeId,
  normalizeTheme,
  readStoredTheme,
  storeTheme,
  subscribeTheme,
  type ThemeId,
} from "./theme";

function createMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear() {
      data.clear();
    },
    getItem(key: string) {
      return data.has(key) ? data.get(key)! : null;
    },
    key(index: number) {
      return Array.from(data.keys())[index] ?? null;
    },
    removeItem(key: string) {
      data.delete(key);
    },
    setItem(key: string, value: string) {
      data.set(key, String(value));
    },
  };
}

/** 各主题的页面底色，仅用于模拟浏览器读取 --wc-bg 的结果。 */
const PAGE_BACKGROUNDS: Record<string, string> = {
  classic: "#f6f7fb",
  night: "#121527",
  dawn: "#faf4ea",
  starlight: "#eaf3ff",
  strawberry: "#fff2f6",
};

/** 模拟一个带 theme-color 元信息的文档，返回根元素属性表与元信息。 */
function fakeDocument() {
  const attributes = new Map<string, string>();
  const root = {
    getAttribute: (key: string) => attributes.get(key) ?? null,
    setAttribute: (key: string, value: string) => {
      attributes.set(key, value);
    },
    removeAttribute: (key: string) => {
      attributes.delete(key);
    },
  };
  const meta = {
    content: "",
    setAttribute(name: string, value: string) {
      if (name === "content") this.content = value;
    },
  };
  Object.defineProperty(globalThis, "document", {
    value: {
      documentElement: root,
      querySelector: (selector: string) =>
        selector === 'meta[name="theme-color"]' ? meta : null,
    },
    configurable: true,
  });
  Object.defineProperty(globalThis, "getComputedStyle", {
    value: () => ({
      getPropertyValue: (name: string) =>
        name === "--wc-bg" ? PAGE_BACKGROUNDS[root.getAttribute("data-theme") ?? ""] ?? "" : "",
    }),
    configurable: true,
  });
  return { attributes, meta };
}

/** 模拟 window 的事件监听，记录 storage 事件处理函数。 */
function fakeWindow() {
  const handlers = new Map<string, (event: { key: string | null; newValue: string | null }) => void>();
  Object.defineProperty(globalThis, "window", {
    value: {
      addEventListener: (type: string, handler: (event: { key: string | null; newValue: string | null }) => void) => {
        handlers.set(type, handler);
      },
      removeEventListener: (type: string) => {
        handlers.delete(type);
      },
    },
    configurable: true,
  });
  return handlers;
}

beforeEach(() => {
  Object.defineProperty(globalThis, "localStorage", {
    value: createMemoryStorage(),
    configurable: true,
  });
  fakeDocument();
  fakeWindow();
  initTheme();
});

afterEach(() => {
  Reflect.deleteProperty(globalThis, "window");
  Reflect.deleteProperty(globalThis, "getComputedStyle");
});

describe("主题清单", () => {
  it("提供五套带名称与预览的主题", () => {
    expect(THEMES).toHaveLength(5);
    expect(THEMES.map((theme) => theme.name)).toEqual([
      "经典",
      "深夜",
      "晨光",
      "星空探险",
      "草莓花园",
    ]);
    for (const theme of THEMES) {
      expect(theme.description.length).toBeGreaterThan(0);
      expect(theme.swatches).toHaveLength(3);
      expect(theme.swatches.every((color) => /^#[0-9a-f]{6}$/i.test(color))).toBe(true);
    }
  });
});

describe("主题标识归一化", () => {
  it("接受受支持的标识", () => {
    expect(isThemeId("night")).toBe(true);
    expect(normalizeTheme("strawberry")).toBe("strawberry");
  });

  it("无效、缺失或非字符串值回退到经典主题", () => {
    expect(normalizeTheme("neon")).toBe(DEFAULT_THEME);
    expect(normalizeTheme(undefined)).toBe(DEFAULT_THEME);
    expect(normalizeTheme(null)).toBe(DEFAULT_THEME);
    expect(normalizeTheme(42)).toBe(DEFAULT_THEME);
    expect(isThemeId("neon")).toBe(false);
  });
});

describe("本地存储", () => {
  it("读取已保存的主题", () => {
    localStorage.setItem(THEME_STORAGE_KEY, "dawn");
    expect(readStoredTheme()).toBe("dawn");
  });

  it("存储内容无效时回退到经典主题", () => {
    localStorage.setItem(THEME_STORAGE_KEY, "unknown-theme");
    expect(readStoredTheme()).toBe(DEFAULT_THEME);
  });

  it("首次访问没有记录时回退到经典主题", () => {
    expect(readStoredTheme()).toBe(DEFAULT_THEME);
  });

  it("写入主题后可以再次读出", () => {
    storeTheme("starlight");
    expect(localStorage.getItem(THEME_STORAGE_KEY)).toBe("starlight");
    expect(readStoredTheme()).toBe("starlight");
  });
});

describe("根元素标记", () => {
  it("经典主题只标记 data-theme", () => {
    const { attributes } = fakeDocument();
    applyThemeToDocument("classic");
    expect(attributes.get("data-theme")).toBe("classic");
    expect(attributes.has("data-themed")).toBe(false);
  });

  it("非经典主题额外挂上 data-themed", () => {
    const { attributes } = fakeDocument();
    applyThemeToDocument("night");
    expect(attributes.get("data-theme")).toBe("night");
    expect(attributes.get("data-themed")).toBe("night");
  });

  it("切回经典主题时移除 data-themed", () => {
    const { attributes } = fakeDocument();
    applyThemeToDocument("strawberry");
    applyThemeToDocument("classic");
    expect(attributes.get("data-theme")).toBe("classic");
    expect(attributes.has("data-themed")).toBe(false);
  });

  it("切换主题时同步浏览器主题色", () => {
    const { meta } = fakeDocument();
    applyThemeToDocument("night");
    expect(meta.content).toBe("#121527");
    applyThemeToDocument("classic");
    expect(meta.content).toBe("#f6f7fb");
  });
});

describe("多标签页同步", () => {
  it("其他标签页修改主题后同步当前页面", () => {
    const handlers = fakeWindow();
    const seen: ThemeId[] = [];
    const unsubscribe = subscribeTheme((theme) => seen.push(theme));
    handlers.get("storage")?.({ key: THEME_STORAGE_KEY, newValue: "dawn" });
    expect(currentTheme()).toBe("dawn");
    expect(seen).toEqual(["dawn"]);
    unsubscribe();
    expect(handlers.has("storage")).toBe(false);
  });

  it("取消一个订阅后仍能通知其他订阅者", () => {
    const handlers = fakeWindow();
    const first = subscribeTheme(() => {});
    const seen: ThemeId[] = [];
    const second = subscribeTheme((theme) => seen.push(theme));
    first();
    handlers.get("storage")?.({ key: THEME_STORAGE_KEY, newValue: "night" });
    expect(seen).toEqual(["night"]);
    second();
    expect(handlers.has("storage")).toBe(false);
  });

  it("忽略其他键，主题值无效时回退经典", () => {
    const handlers = fakeWindow();
    const unsubscribe = subscribeTheme(() => {});
    handlers.get("storage")?.({ key: "other", newValue: "night" });
    expect(currentTheme()).toBe(DEFAULT_THEME);
    handlers.get("storage")?.({ key: THEME_STORAGE_KEY, newValue: "dawn" });
    handlers.get("storage")?.({ key: THEME_STORAGE_KEY, newValue: "neon" });
    expect(currentTheme()).toBe(DEFAULT_THEME);
    unsubscribe();
  });
});

describe("主题令牌与覆盖层", () => {
  const overrides = readFileSync(new URL("./theme-overrides.css", import.meta.url), "utf8");
  const tokens = readFileSync(new URL("./theme.css", import.meta.url), "utf8");

  it("覆盖层只对非经典主题生效", () => {
    expect(overrides).toContain(":root[data-themed]");
    expect(overrides).not.toContain('[data-theme="classic"]');
  });

  it("覆盖层用到的令牌都在主题样式表中有定义", () => {
    const used = new Set(
      [...overrides.matchAll(/var\((--wc-[a-z0-9-]+)\)/g)].map((match) => match[1]),
    );
    expect(used.size).toBeGreaterThan(20);
    for (const token of used) {
      expect(tokens, `缺少令牌定义：${token}`).toContain(`${token}:`);
    }
  });

  it("语义别名只指向已存在的令牌", () => {
    const aliases: Record<string, string> = {
      "--wc-primary": "--wc-accent",
      "--wc-muted": "--wc-text-2",
      "--wc-page-bg": "--wc-bg",
    };
    for (const [alias, target] of Object.entries(aliases)) {
      expect(tokens, `缺少语义别名 ${alias}`).toContain(`${alias}: var(${target});`);
      expect(tokens, `别名 ${alias} 指向的令牌 ${target} 不存在`).toContain(`${target}:`);
    }
    for (const size of ["--wc-space-1", "--wc-space-4", "--wc-radius-card", "--wc-touch", "--wc-action-height"]) {
      expect(tokens, `缺少尺寸令牌 ${size}`).toContain(`${size}:`);
    }
  });

  it("五套主题都定义了完整的令牌", () => {
    // 经典主题的令牌写在 :root 默认块里，其余四套按 data-theme 覆盖。
    const blocks: Record<string, string> = {
      classic: tokens.match(/^:root\s*\{([^}]*)\}/m)?.[1] ?? "",
    };
    for (const theme of ["night", "dawn", "starlight", "strawberry"]) {
      blocks[theme] =
        tokens.match(new RegExp(`:root\\[data-theme="${theme}"\\]\\s*\\{([^}]*)\\}`))?.[1] ?? "";
    }
    for (const [theme, block] of Object.entries(blocks)) {
      expect(block, `缺少 ${theme} 主题令牌`).not.toBe("");
      expect(block).toContain("--wc-bg:");
      expect(block).toContain("--wc-surface:");
      expect(block).toContain("--wc-text:");
      expect(block).toContain("--wc-accent:");
    }
  });
});

describe("色板与入口脚本一致性", () => {
  const tokens = readFileSync(new URL("./theme.css", import.meta.url), "utf8");
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");

  it("预览色板与页面、卡片及主色令牌一致", () => {
    const blocks: Record<string, string> = {
      classic: tokens.match(/^:root\s*\{([^}]*)\}/m)?.[1] ?? "",
    };
    for (const theme of ["night", "dawn", "starlight", "strawberry"]) {
      blocks[theme] =
        tokens.match(new RegExp(`:root\\[data-theme="${theme}"\\]\\s*\\{([^}]*)\\}`))?.[1] ?? "";
    }
    for (const theme of THEMES) {
      const block = blocks[theme.id];
      const value = (name: string) =>
        block.match(new RegExp(`${name}:\\s*(#[0-9a-f]{6})`, "i"))?.[1];
      expect(value("--wc-bg"), `${theme.id} 缺少 --wc-bg`).toBe(theme.swatches[0]);
      expect(value("--wc-surface"), `${theme.id} 缺少 --wc-surface`).toBe(theme.swatches[1]);
      expect(value("--wc-accent"), `${theme.id} 缺少 --wc-accent`).toBe(theme.swatches[2]);
    }
  });

  it("首屏内联脚本覆盖全部主题标识", () => {
    for (const theme of THEMES) {
      expect(html, `index.html 缺少主题 ${theme.id}`).toContain(`t==="${theme.id}"`);
    }
  });
});
