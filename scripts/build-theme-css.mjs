// 生成主题覆盖层：把 src/*.css 中写死的颜色替换为语义化令牌，
// 输出 src/theme-overrides.css（非经典主题生效，经典主题保持原样）。
//
// 覆盖规则用 :where(:root[data-themed]) 包裹，特异性与原规则完全一致，
// 因此文件顺序必须与浏览器加载样式文件的顺序相同（见 collectCssOrder）。
//
// 用法：node scripts/build-theme-css.mjs
import { existsSync, readFileSync, statSync } from "node:fs";
import { readdir, readFile, writeFile } from "node:fs/promises";
import { basename, dirname, join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const SOURCE_DIR = "src";
const OUTPUT_FILE = "src/theme-overrides.css";
// 这些文件本身是主题实现，不能作为覆盖来源。
const SKIP_FILES = new Set(["theme.css", "theme-overrides.css"]);

/* ------------------------------------------------------------------ 颜色解析 */

export function parseColor(literal) {
  const text = literal.trim();
  if (text.startsWith("#")) {
    const hex = text.slice(1);
    const expand = (part) => parseInt(part.length === 1 ? part + part : part, 16);
    if (hex.length === 3 || hex.length === 4) {
      return {
        r: expand(hex[0]),
        g: expand(hex[1]),
        b: expand(hex[2]),
        a: hex.length === 4 ? expand(hex[3]) / 255 : 1,
      };
    }
    if (hex.length === 6 || hex.length === 8) {
      return {
        r: expand(hex.slice(0, 2)),
        g: expand(hex.slice(2, 4)),
        b: expand(hex.slice(4, 6)),
        a: hex.length === 8 ? expand(hex.slice(6, 8)) / 255 : 1,
      };
    }
    return null;
  }
  const match = text.match(/^rgba?\(([^)]+)\)$/i);
  if (!match) return null;
  const parts = match[1].split(/[,/\s]+/).filter(Boolean);
  if (parts.length < 3) return null;
  const channel = (value) =>
    value.endsWith("%")
      ? Math.round((parseFloat(value) / 100) * 255)
      : parseFloat(value);
  const alpha = parts[3] === undefined ? 1 : parseFloat(parts[3]);
  return {
    r: channel(parts[0]),
    g: channel(parts[1]),
    b: channel(parts[2]),
    a: Number.isFinite(alpha) ? alpha : 1,
  };
}

export function toHsl({ r, g, b }) {
  const rn = r / 255;
  const gn = g / 255;
  const bn = b / 255;
  const max = Math.max(rn, gn, bn);
  const min = Math.min(rn, gn, bn);
  const l = (max + min) / 2;
  const chroma = max - min;
  if (max === min) return { h: 0, l, chroma: 0 };
  let h;
  if (max === rn) h = ((gn - bn) / chroma + (gn < bn ? 6 : 0)) * 60;
  else if (max === gn) h = ((bn - rn) / chroma + 2) * 60;
  else h = ((rn - gn) / chroma + 4) * 60;
  return { h: ((h % 360) + 360) % 360, l, chroma };
}

/**
 * 把颜色归入语义色族，返回 null 表示接近中性灰。
 * 用彩度（max-min）而不是 HSL 饱和度判断，因为近白色相的 HSL 饱和度并不可靠。
 */
export function familyOf({ h, chroma }, minChroma) {
  if (chroma < minChroma) return null;
  if (h >= 240 && h < 330) return "accent";
  if (h >= 190 && h < 240) return "info";
  if (h >= 85 && h < 190) return "success";
  if (h >= 25 && h < 85) return "warning";
  return "danger";
}

// 彩度阈值：实色用于按钮、徽章等；淡色用于提示底色与描边。
const SOLID_CHROMA = 0.25;
const TINT_CHROMA = 0.035;
// 文字彩度阈值：经典主题的中性文字是带紫的灰（彩度约 0.09–0.22），
// 真正的强调色与语义色彩度都在 0.3 以上，阈值取 0.22 才能把两者分开。
const TEXT_CHROMA = 0.22;

/* --------------------------------------------------------------- 令牌映射 */

// 自定义属性无法从取值判断用途，只改写含义明确的已知变量，其余保持原样。
const CUSTOM_PROPERTY_TOKENS = {
  "--records-ink": "--wc-text",
  "--records-muted": "--wc-text-2",
  "--records-subtle": "--wc-text-3",
  "--records-border": "--wc-border",
  "--records-surface": "--wc-surface-2",
  "--records-tint": "--wc-accent-soft",
  "--records-accent": "--wc-text-accent",
  "--records-accent-strong": "--wc-text-accent",
};

// 实色按钮上的文字令牌：底色是警告 / 危险 / 成功 / 信息色时使用各自的文字色。
const SOLID_BACKGROUND_FAMILIES = new Set(["warning", "danger", "success", "info"]);

const NEUTRAL_SURFACES = [
  [0.995, "surface"],
  [0.955, "surface-2"],
  [0.93, "surface-3"],
  [0.9, "surface-4"],
  [0.78, "border"],
  [0.32, "border-2"],
  [0, "inverse"],
];

function neutralToken(level) {
  for (const [limit, name] of NEUTRAL_SURFACES) {
    if (level >= limit) return `--wc-${name}`;
  }
  return "--wc-border-2";
}

export function textTokenFor(rgba, options = {}) {
  const hsl = toHsl(rgba);
  // 纯白文字：出现在深色底上是反色文字，出现在主色按钮上是按钮文字。
  if (hsl.l >= 0.985 && hsl.chroma < 0.02) {
    return options.onDarkSurface ? "--wc-text-inverse" : "--wc-on-accent";
  }
  const family = familyOf(hsl, TEXT_CHROMA);
  if (!family) {
    if (hsl.l >= 0.88) return "--wc-text-4";
    if (hsl.l >= 0.72) return "--wc-text-3";
    if (hsl.l >= 0.5) return "--wc-text-2";
    return "--wc-text";
  }
  if (family === "accent") {
    return hsl.l >= 0.78 ? "--wc-text-accent-soft" : "--wc-text-accent";
  }
  return `--wc-text-${family}`;
}

export function backgroundTokenFor(rgba) {
  const hsl = toHsl(rgba);
  // 深色底（提示条、悬浮提示）统一走反色表面。
  if (hsl.l < 0.32) return "--wc-inverse";
  const solid = familyOf(hsl, SOLID_CHROMA);
  if (solid) {
    if (solid === "accent") return "--wc-accent";
    return `--wc-${solid}`;
  }
  const tint = familyOf(hsl, TINT_CHROMA);
  if (tint) {
    if (tint === "accent") return "--wc-accent-soft";
    return `--wc-${tint}-soft`;
  }
  return neutralToken(hsl.l);
}

export function borderTokenFor(rgba) {
  const hsl = toHsl(rgba);
  const solid = familyOf(hsl, SOLID_CHROMA);
  // 高彩度描边表示选中 / 激活态，映射到主色或语义色本身，而不是柔和的描边色。
  if (solid) return solid === "accent" ? "--wc-accent" : `--wc-${solid}`;
  const tint = familyOf(hsl, TINT_CHROMA);
  if (tint) return `--wc-border-${tint}`;
  if (hsl.l >= 0.85) return "--wc-border";
  return "--wc-border-2";
}

export function shadowTokenFor(rgba) {
  const hsl = toHsl(rgba);
  const family = familyOf(hsl, SOLID_CHROMA);
  if (family === "accent") return "--wc-shadow-accent";
  if (rgba.a <= 0.08) return "--wc-shadow-1";
  if (rgba.a <= 0.18) return "--wc-shadow-2";
  if (rgba.a <= 0.32) return "--wc-shadow-3";
  return "--wc-shadow-4";
}

/** 按声明属性挑选令牌。 */
export function tokenFor(rgba, property, options = {}) {
  const prop = property.toLowerCase();
  if (prop === "box-shadow" || prop === "filter" || prop === "text-shadow") {
    return shadowTokenFor(rgba);
  }
  if (prop === "outline" || prop === "outline-color") return "--wc-ring";
  if (prop === "background" || prop === "background-color") {
    return backgroundTokenFor(rgba);
  }
  if (prop.startsWith("border") || prop === "outline-offset") {
    return borderTokenFor(rgba);
  }
  if (prop === "color" || prop === "fill" || prop === "stroke" || prop === "caret-color" || prop === "text-decoration-color") {
    return textTokenFor(rgba, options);
  }
  return backgroundTokenFor(rgba);
}

/* ------------------------------------------------------------------ CSS 解析 */

export function findBlockEnd(css, start) {
  // start 指向块内部（已越过左花括号），因此初始深度为 1。
  let depth = 1;
  for (let i = start; i < css.length; i += 1) {
    const ch = css[i];
    if (ch === '"' || ch === "'") {
      const quote = ch;
      i += 1;
      while (i < css.length && css[i] !== quote) {
        if (css[i] === "\\") i += 1;
        i += 1;
      }
      continue;
    }
    if (ch === "/" && css[i + 1] === "*") {
      const end = css.indexOf("*/", i + 2);
      i = end === -1 ? css.length : end + 1;
      continue;
    }
    if (ch === "{") depth += 1;
    else if (ch === "}") {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  return css.length;
}

export function parseNodes(css) {
  const nodes = [];
  let buffer = "";
  let index = 0;
  while (index < css.length) {
    const ch = css[index];
    if (ch === "{") {
      const prelude = buffer.trim();
      buffer = "";
      const bodyEnd = findBlockEnd(css, index + 1);
      const body = css.slice(index + 1, bodyEnd);
      if (prelude.startsWith("@")) {
        const name = prelude.slice(1).split(/[\s(]/)[0].toLowerCase();
        nodes.push({ type: "at", name, prelude, children: parseNodes(body) });
      } else {
        nodes.push({ type: "rule", selector: prelude, body });
      }
      index = bodyEnd + 1;
      continue;
    }
    if (ch === "}") {
      buffer = "";
      index += 1;
      continue;
    }
    buffer += ch;
    index += 1;
  }
  return nodes;
}

function splitCssList(body, separator) {
  const parts = [];
  let current = "";
  let depth = 0;
  for (let i = 0; i < body.length; i += 1) {
    const ch = body[i];
    if (ch === '"' || ch === "'") {
      const quote = ch;
      current += ch;
      i += 1;
      while (i < body.length && body[i] !== quote) {
        current += body[i];
        if (body[i] === "\\") {
          i += 1;
          current += body[i] ?? "";
        }
        i += 1;
      }
      current += body[i] ?? "";
      continue;
    }
    if (ch === "(" || ch === "[") depth += 1;
    if (ch === ")" || ch === "]") depth -= 1;
    if (ch === separator && depth === 0) {
      parts.push(current);
      current = "";
      continue;
    }
    current += ch;
  }
  if (current.trim()) parts.push(current);
  return parts.map((part) => part.trim()).filter(Boolean);
}

export function splitDeclarations(body) {
  return splitCssList(body, ";");
}

const COLOR_PATTERN = /#[0-9a-fA-F]{3,8}\b|rgba?\([^)]*\)/g;
// 具名颜色关键字，只在独立成词时才算颜色值。
const KEYWORD_PATTERN = /(?<=^|[\s:,(])(white|black)(?=$|[\s;,)])/g;

/** 替换声明值里的颜色字面量为令牌引用。 */
export function tokenizeValue(value, property, report, options) {
  const replaced = value.replace(COLOR_PATTERN, (literal) => {
    const rgba = parseColor(literal);
    if (!rgba) return literal;
    if (rgba.a < 1 && !/box-shadow|filter|backdrop/.test(property)) {
      // 半透明颜色保留原样，避免改变既有叠加效果。
      return literal;
    }
    const token = tokenFor(rgba, property, options);
    report.set(token, (report.get(token) ?? 0) + 1);
    return `var(${token})`;
  });
  return replaced.replace(KEYWORD_PATTERN, (literal) => {
    const rgba = parseColor(literal === "white" ? "#ffffff" : "#000000");
    const token = tokenFor(rgba, property, options);
    report.set(token, (report.get(token) ?? 0) + 1);
    return `var(${token})`;
  });
}

/** 实色按钮上的纯白文字改用该底色对应的文字令牌。 */
function onColorToken(token, options) {
  return token === "--wc-on-accent" && options.onColorToken ? options.onColorToken : token;
}

// 覆盖层只对非经典主题生效：经典主题直接沿用原始样式表。
// data-themed 由 src/theme.ts 在切换到非经典主题时挂到根元素上。
const OVERRIDE_SCOPE = ":root[data-themed]";
// 后代规则用 :where() 包裹，:where 不贡献特异性，覆盖规则因此与原规则同级，
// 靠「后加载」取胜，原有组件样式之间的优先级关系保持不变。
const DESCENDANT_SCOPE = ":where(:root[data-themed])";

/** 去掉选择器里的注释并压缩空白，避免注释中的逗号被当成选择器分隔符。 */
function normalizeSelector(selector) {
  return selector.replace(/\/\*[\s\S]*?\*\//g, " ").replace(/\s+/g, " ").trim();
}

/** 为逗号分隔的每个选择器加上作用域前缀。 */
export function scopeSelector(selector) {
  return splitCssList(normalizeSelector(selector), ",")
    .map((part) => {
      // 根元素本身不能作为自己的后代，作用域直接落在根元素上。
      if (part === ":root") return `:root:where(${OVERRIDE_SCOPE})`;
      if (part === "html") return `html:where(${OVERRIDE_SCOPE})`;
      return `${DESCENDANT_SCOPE} ${part}`;
    })
    .join(",\n");
}

/** 找出规则里实色按钮底色对应的文字令牌（警告 / 危险 / 成功 / 信息）。 */
function solidBackgroundToken(declarations) {
  for (const declaration of declarations) {
    const colon = declaration.indexOf(":");
    if (colon === -1) continue;
    const property = declaration.slice(0, colon).trim().toLowerCase();
    if (property !== "background" && property !== "background-color") continue;
    const literal = declaration.slice(colon + 1).match(COLOR_PATTERN)?.[0];
    const rgba = literal ? parseColor(literal) : null;
    if (!rgba || rgba.a < 1) continue;
    const token = backgroundTokenFor(rgba);
    const family = token.replace(/^--wc-/, "");
    if (SOLID_BACKGROUND_FAMILIES.has(family)) return `--wc-on-${family}`;
  }
  return undefined;
}

/** 判断规则自身是否使用深色底（用于区分反色文字与按钮文字）。 */
export function hasDarkBackground(declarations) {
  for (const declaration of declarations) {
    const colon = declaration.indexOf(":");
    if (colon === -1) continue;
    const property = declaration.slice(0, colon).trim().toLowerCase();
    if (property !== "background" && property !== "background-color") continue;
    const value = declaration.slice(colon + 1).trim();
    const literal = value.match(COLOR_PATTERN);
    if (!literal) continue;
    const rgba = parseColor(literal[0]);
    if (rgba && toHsl(rgba).l < 0.35) return true;
  }
  return false;
}

/** 生成单条规则的覆盖样式；无颜色变化时返回空串。 */
export function buildOverride(node, report) {
  if (node.type !== "rule") return "";
  const declarations = splitDeclarations(node.body);
  const options = {
    onDarkSurface: hasDarkBackground(declarations),
    onColorToken: solidBackgroundToken(declarations),
  };
  // 页面级背景单独用底色令牌，便于深色主题统一压暗整页。
  const isPageLevel = /^(html|body|:root)$/.test(normalizeSelector(node.selector));
  const changed = [];
  for (const declaration of declarations) {
    const colon = declaration.indexOf(":");
    if (colon === -1) continue;
    const property = declaration.slice(0, colon).trim();
    const rawValue = declaration.slice(colon + 1).trim();
    // !important 只在末尾保留一份，避免生成浏览器会丢弃的非法声明。
    const important = /!important\s*$/i.test(rawValue);
    const value = important ? rawValue.replace(/\s*!important\s*$/i, "") : rawValue;
    if (property.startsWith("--")) {
      const token = CUSTOM_PROPERTY_TOKENS[property.toLowerCase()];
      if (!token) continue;
      report.set(token, (report.get(token) ?? 0) + 1);
      changed.push(`${property}:var(${token})${important ? "!important" : ""};`);
      continue;
    }
    COLOR_PATTERN.lastIndex = 0;
    KEYWORD_PATTERN.lastIndex = 0;
    if (!COLOR_PATTERN.test(value) && !KEYWORD_PATTERN.test(value)) continue;
    COLOR_PATTERN.lastIndex = 0;
    KEYWORD_PATTERN.lastIndex = 0;
    let next = isPageLevel && /^background(-color)?$/i.test(property)
      ? value.replace(COLOR_PATTERN, "var(--wc-bg)")
      : tokenizeValue(value, property, report, options);
    COLOR_PATTERN.lastIndex = 0;
    if (next === value) continue;
    if (/^color$/i.test(property)) {
      next = next.replace(/var\(--wc-on-accent\)/g, `var(${onColorToken("--wc-on-accent", options)})`);
    }
    changed.push(`${property}:${next}${important ? "!important" : ""};`);
  }
  if (!changed.length) return "";
  return `${scopeSelector(node.selector)}{${changed.join("")}}`;
}

export function emitNodes(nodes, report, depth = 0) {
  const chunks = [];
  for (const node of nodes) {
    if (node.type === "at") {
      if (node.name === "keyframes") {
        const inner = emitNodes(node.children, report, depth + 1);
        if (inner.trim()) chunks.push(`@keyframes ${node.prelude.replace(/^@keyframes\s+/i, "")}{${inner}}`);
        continue;
      }
      const inner = emitNodes(node.children, report, depth + 1);
      if (inner.trim()) chunks.push(`${node.prelude}{${inner}}`);
      continue;
    }
    const rule = buildOverride(node, report);
    if (rule) chunks.push(rule);
  }
  return chunks.join("\n");
}

/* -------------------------------------------------------------------- 主流程 */

const MODULE_EXTENSIONS = ["", ".tsx", ".ts", ".mts", ".js", ".mjs", ".css"];
const IMPORT_PATTERN = /(?:^|\n)\s*import\s+(?:[^"']*?\sfrom\s*)?["'](\.[^"']*)["']/g;

/**
 * 从入口文件出发，按 ES 模块求值顺序（深度优先、后序）收集样式文件。
 * 覆盖规则与原规则特异性相同，顺序错了就会盖错，所以不能按文件名排序。
 */
export function collectCssOrder(sourceDir, entry = "main.tsx") {
  const order = [];
  const visited = new Set();
  const visit = (file) => {
    if (visited.has(file)) return;
    visited.add(file);
    if (file.endsWith(".css")) {
      const name = basename(file);
      if (!SKIP_FILES.has(name)) order.push(name);
      return;
    }
    let source;
    try {
      source = readFileSync(file, "utf8");
    } catch {
      return;
    }
    for (const match of source.matchAll(IMPORT_PATTERN)) {
      const base = resolve(dirname(file), match[1]);
      const found = MODULE_EXTENSIONS.map((extension) => base + extension).find(
        (candidate) => existsSync(candidate) && statSync(candidate).isFile(),
      );
      if (found) visit(found);
    }
  };
  visit(join(sourceDir, entry));
  return order;
}

/** 读取源目录并写出覆盖层，返回文件顺序与令牌使用统计。 */
export async function buildThemeCss({
  sourceDir = SOURCE_DIR,
  outputFile = OUTPUT_FILE,
} = {}) {
  const allFiles = (await readdir(sourceDir))
    .filter((name) => name.endsWith(".css") && !SKIP_FILES.has(name))
    .sort();
  const ordered = collectCssOrder(sourceDir);
  // 入口文件没有引用到的样式文件按文件名排在最后，避免遗漏。
  const files = [...ordered, ...allFiles.filter((name) => !ordered.includes(name))];

  const report = new Map();
  const blocks = [];
  for (const file of files) {
    const css = await readFile(`${sourceDir}/${file}`, "utf8");
    const nodes = parseNodes(css);
    const emitted = emitNodes(nodes, report);
    if (emitted.trim()) blocks.push(`/* 来自 ${file} */\n${emitted}`);
  }

  const header = `/* 本文件由 scripts/build-theme-css.mjs 自动生成，请勿手工修改。
   经典主题沿用原始样式，其余主题通过语义令牌重新着色。 */\n`;

  await writeFile(outputFile, header + blocks.join("\n\n") + "\n");
  return { files, report };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { report } = await buildThemeCss();
  const summary = [...report.entries()].sort((a, b) => b[1] - a[1]);
  console.log(`已生成 ${OUTPUT_FILE}，覆盖 ${summary.length} 个令牌：`);
  for (const [token, count] of summary) console.log(`  ${token}: ${count}`);
}
