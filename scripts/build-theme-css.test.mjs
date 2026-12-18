import { describe, expect, it } from "vitest";
import { mkdtemp, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  borderTokenFor,
  buildOverride,
  buildThemeCss,
  collectCssOrder,
  parseColor,
  parseNodes,
  scopeSelector,
  textTokenFor,
} from "./build-theme-css.mjs";

/** 把一段 CSS 的第一条规则转成覆盖样式。 */
function overrideOf(css) {
  return buildOverride(parseNodes(css)[0], new Map());
}

describe("作用域拼接", () => {
  it("后代选择器用 :where 包裹，保持原选择器特异性", () => {
    expect(scopeSelector(".nav-item")).toBe(":where(:root[data-themed]) .nav-item");
  });

  it("根元素选择器直接落在根元素上", () => {
    expect(scopeSelector(":root")).toBe(":root:where(:root[data-themed])");
    expect(scopeSelector("html, body")).toBe("html:where(:root[data-themed]),\n:where(:root[data-themed]) body");
  });

  it("选择器前的注释不参与拼接", () => {
    expect(scopeSelector("/* 说明, 带逗号 */ .a")).toBe(":where(:root[data-themed]) .a");
  });

  it("仅拆分选择器列表顶层的逗号", () => {
    expect(scopeSelector('.a:is(button, label), [title="a,b"]')).toBe(
      ':where(:root[data-themed]) .a:is(button, label),\n:where(:root[data-themed]) [title="a,b"]',
    );
  });
});

describe("颜色归类", () => {
  it("带紫的中性深色文字归为正文", () => {
    expect(textTokenFor(parseColor("#413c5d"))).toBe("--wc-text");
  });

  it("高彩度紫色文字归为强调文字", () => {
    expect(textTokenFor(parseColor("#5e50cf"))).toBe("--wc-text-accent");
  });

  it("高彩度紫色描边映射到主色", () => {
    expect(borderTokenFor(parseColor("#7166e8"))).toBe("--wc-accent");
  });

  it("低彩度紫色描边映射到强调描边", () => {
    expect(borderTokenFor(parseColor("#ddd9ee"))).toBe("--wc-border-accent");
  });
});

describe("单条规则覆盖", () => {
  it("保留单个 !important", () => {
    expect(overrideOf(".s{color:#7a70db!important}")).toBe(
      ":where(:root[data-themed]) .s{color:var(--wc-text-accent)!important;}",
    );
  });

  it("已知自定义属性改写为语义令牌", () => {
    expect(overrideOf(".learning-records{--records-ink:#2a2740;--records-surface:#f8f7fc;display:grid}")).toBe(
      ":where(:root[data-themed]) .learning-records{--records-ink:var(--wc-text);--records-surface:var(--wc-surface-2);}",
    );
  });

  it("未知自定义属性保持原样", () => {
    expect(overrideOf(".x{--brand:#123456}")).toBe("");
  });

  it("警告色按钮上的白字使用警告色文字令牌", () => {
    expect(overrideOf(".b{background:#f59e0b;color:#fff}")).toBe(
      ":where(:root[data-themed]) .b{background:var(--wc-warning);color:var(--wc-on-warning);}",
    );
  });

  it("主色按钮上的白字仍使用主色文字令牌", () => {
    expect(overrideOf(".b{background:#7166e8;color:white}")).toBe(
      ":where(:root[data-themed]) .b{background:var(--wc-accent);color:var(--wc-on-accent);}",
    );
  });
});

describe("样式文件顺序", () => {
  it("按入口文件的真实导入顺序排列", () => {
    const order = collectCssOrder("src");
    const at = (name) => order.indexOf(name);
    expect(at("style.css")).toBeGreaterThanOrEqual(0);
    expect(at("speed-switch.css")).toBeLessThan(at("style.css"));
    expect(at("style.css")).toBeLessThan(at("study-deck.css"));
    expect(at("study-deck.css")).toBeLessThan(at("typing-practice.css"));
    expect(at("typing-practice.css")).toBeLessThan(at("library.css"));
  });

  it("覆盖全部非主题样式文件", () => {
    const order = collectCssOrder("src");
    expect(order).toContain("learning-records.css");
    expect(order).toContain("admin.css");
    expect(order).not.toContain("theme.css");
    expect(order).not.toContain("theme-overrides.css");
    expect(new Set(order).size).toBe(order.length);
  });
});

describe("生成的覆盖层", () => {
  it("不含重复 !important，且每条规则都带主题作用域", async () => {
    const dir = await mkdtemp(join(tmpdir(), "wordy-theme-css-"));
    const outputFile = join(dir, "theme-overrides.css");
    await buildThemeCss({ outputFile });
    const css = await readFile(outputFile, "utf8");
    expect(css).not.toContain("!important !important");
    // 先去掉注释，避免把「来自 xxx.css」这样的说明行算进选择器。
    const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const selectors = [...withoutComments.matchAll(/(^|\n)([^{}@\n][^{}]*)\{/g)].map((match) => match[2].trim());
    expect(selectors.length).toBeGreaterThan(100);
    for (const selector of selectors) {
      expect(selector).toContain(":where(:root[data-themed])");
    }
  });

  it("学习记录页的自定义属性已改写", async () => {
    const dir = await mkdtemp(join(tmpdir(), "wordy-theme-css-"));
    const outputFile = join(dir, "theme-overrides.css");
    await buildThemeCss({ outputFile });
    const css = await readFile(outputFile, "utf8");
    expect(css).toContain("--records-ink:var(--wc-text)");
    expect(css).toContain("--records-surface:var(--wc-surface-2)");
    expect(css).toContain("--records-accent:var(--wc-text-accent)");
  });
});
