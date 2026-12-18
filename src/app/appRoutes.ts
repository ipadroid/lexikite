/**
 * 学生/家长应用 URL 路由纯模型（R14 第三步，History API）。
 *
 * 路径 ↔ App 内部中文页面字符串的双向映射集中在此表驱动；App 只负责把
 * 解析结果写入 page 状态并同步地址栏（pushState / replaceState / popstate）。
 * 本模块无 DOM/React 依赖，可表驱动单测。它不处理 /admin 管理端路径。
 *
 * 路径集须与服务端 cmd/api/frontend.go 的 appRoutePaths 白名单一致
 * （前端负责按模式/考试锁纠正，服务端只按白名单回退 index.html）。
 */
import type { SessionMode } from "../types";

export type AppRouteMode = SessionMode;
export type AppPage = string;

type RouteDef = {
  path: string;
  pageByMode: Partial<Record<AppRouteMode, string>>;
};

const ROUTES: readonly RouteDef[] = [
  { path: "/today", pageByMode: { student: "任务" } },
  { path: "/tasks", pageByMode: { parent: "任务" } },
  { path: "/study", pageByMode: { student: "学习", parent: "学习" } },
  { path: "/practice", pageByMode: { student: "练习", parent: "练习" } },
  { path: "/catalog", pageByMode: { student: "学生教材", parent: "教材目录" } },
  { path: "/progress", pageByMode: { student: "进度" } },
  { path: "/cards", pageByMode: { parent: "卡片库" } },
  { path: "/library", pageByMode: { parent: "公共资料库" } },
  { path: "/audio", pageByMode: { parent: "语音库" } },
  { path: "/records", pageByMode: { parent: "学习记录" } },
  { path: "/settings", pageByMode: { parent: "设置" } },
];

/** 全部应用路由路径（不含根 "/" 与 /admin），供测试与服务端白名单对齐。 */
export const APP_ROUTE_PATHS: readonly string[] = ROUTES.map((route) => route.path);

/**
 * 各模式默认页：学生「任务」（/today），家长「学习」（/study）。
 * 与 App 既有初值口径一致（学生挂载默认任务、家长默认学习）。
 */
export function defaultPageForMode(mode: AppRouteMode): string {
  return mode === "student" ? "任务" : "学习";
}

/** 内部页面 → 本模式 canonical 路径；该模式不允许此页（或未知页）返回 undefined。 */
export function pathForPage(page: string, mode: AppRouteMode): string | undefined {
  return ROUTES.find((route) => route.pageByMode[mode] === page)?.path;
}

function normalizePathname(pathname: string): string {
  if (!pathname) return "/";
  let normalized = pathname;
  while (normalized.length > 1 && normalized.endsWith("/")) {
    normalized = normalized.slice(0, -1);
  }
  return normalized;
}

export type ParsedAppPath = {
  /** 应落到的内部页面（纠正后）。 */
  page: string;
  /** 该页在本模式的 canonical 路径（corrected 时调用方应 replaceState 到此）。 */
  path: string;
  /** 输入是否为非 canonical 形态：根别名、未知/模式不允许、尾斜杠或考试锁拦截。 */
  corrected: boolean;
};

/**
 * 解析路径：
 * - canonical 合法路径 → 对应页，corrected=false；
 * - "/"（及空串）→ 本模式默认页，corrected=true（纠正到 canonical 路径）；
 * - trailing slash（/study/）归一为同页，corrected=true，由调用方 replaceState 纠正，不留脏地址；
 * - 未知路径或本模式不允许 → 默认页，corrected=true；
 * - examLocked=true（仅学生有意义）时仅「任务」可达，其余页回落任务并 corrected=true；
 *   家长模式忽略锁标志。
 */
export function parseAppPath(
  pathname: string,
  mode: AppRouteMode,
  examLocked = false,
): ParsedAppPath {
  const fallbackPage = defaultPageForMode(mode);
  const fallbackPath = pathForPage(fallbackPage, mode) as string;
  const normalized = normalizePathname(pathname);

  let page: string;
  let corrected: boolean;
  if (normalized === "/") {
    page = fallbackPage;
    corrected = true;
  } else {
    const route = ROUTES.find((candidate) => candidate.path === normalized);
    const routedPage = route?.pageByMode[mode];
    if (route && routedPage) {
      page = routedPage;
      corrected = normalized !== pathname;
    } else {
      page = fallbackPage;
      corrected = true;
    }
  }

  if (mode === "student" && examLocked && page !== "任务") {
    return { page: "任务", path: pathForPage("任务", mode) as string, corrected: true };
  }
  return { page, path: pathForPage(page, mode) as string, corrected };
}
