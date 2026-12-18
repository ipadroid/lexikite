import type { ReactNode, RefObject } from "react";
import { Menu, X, type LucideIcon } from "lucide-react";
import { BrandDecor } from "../ThemeDecor";

type NavIcon = LucideIcon;

/**
 * 家长外壳（R09）：仅抽取 App 原有侧栏 + 顶栏骨架 JSX，元素、className 与
 * 既有交互路径（移动端导航折叠、Esc 关闭、失焦关闭、主区点击关闭）逐字保持。
 * 账号徽标/同步按钮/档案切换等动态块仍由 App 以 ReactNode 传入，业务状态
 * 全部留在 App —— Shell 不持有状态、不改变家长端任何行为。
 */
export function ParentShell({
  pageLabel,
  navItems,
  navigationOpen,
  navToggleRef,
  onToggleNavigation,
  onNavigate,
  onCloseNavigation,
  sidebarFooter,
  topActions,
  contentClassName,
  children,
}: {
  pageLabel: string;
  /** 导航项：[页面键, 图标, 显示名?]——显示名缺省用页面键（教材目录显示为「教材」即走此路，页面键不变）。 */
  navItems: readonly (readonly [string, NavIcon] | readonly [string, NavIcon, string])[];
  navigationOpen: boolean;
  navToggleRef: RefObject<HTMLButtonElement>;
  onToggleNavigation: () => void;
  onNavigate: (name: string) => void;
  /** focusToggle=true 时关闭后把焦点还给导航开关（导航点击/Esc），否则仅收起。 */
  onCloseNavigation: (focusToggle: boolean) => void;
  sidebarFooter: ReactNode;
  topActions: ReactNode;
  contentClassName: string;
  children: ReactNode;
}) {
  return (
    <div className="app-shell">
      <aside
        className="sidebar"
        onBlur={(event) => {
          if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) {
            onCloseNavigation(false);
          }
        }}
        onKeyDown={(event) => {
          if (navigationOpen && event.key === "Escape") onCloseNavigation(true);
        }}
      >
        <button
          ref={navToggleRef}
          type="button"
          className="sidebar-toggle"
          aria-label="主导航"
          aria-expanded={navigationOpen}
          aria-controls="sidebar-content"
          onClick={onToggleNavigation}
        >
          {navigationOpen ? <X size={21} aria-hidden="true" /> : <Menu size={21} aria-hidden="true" />}
        </button>
        <div id="sidebar-content" className={`sidebar-content${navigationOpen ? " is-open" : ""}`}>
          <div className="brand">
            <img className="brand-mark" src="/brand/lexikite-icon.svg" alt="" aria-hidden="true" />
            <img className="brand-word brand-word-light" src="/brand/lexikite-wordmark.svg" alt="LexiKite" />
            <img className="brand-word brand-word-dark" src="/brand/lexikite-wordmark-dark.svg" alt="" aria-hidden="true" />
            <BrandDecor />
          </div>
          <div className="nav-label">学习、探索、快乐成长</div>
          <nav className="sidebar-nav" aria-label="页面导航">
            {navItems.map(([name, Icon, label]) => (
              <button
                type="button"
                title={label ?? name}
                aria-label={label ?? name}
                aria-current={pageLabel === name ? "page" : undefined}
                key={name}
                className={"nav-item " + (pageLabel === name ? "active" : "")}
                onClick={() => onNavigate(name)}
              >
                <Icon size={19} aria-hidden="true" />
                <span>{label ?? name}</span>
              </button>
            ))}
          </nav>
          <div className="sidebar-bottom">{sidebarFooter}</div>
        </div>
      </aside>
      <main
        className="main-area"
        onClick={() => {
          if (navigationOpen) onCloseNavigation(false);
        }}
      >
        <header className="topbar">
          <div className="crumb">
            <span className="crumb-root">我的英语空间</span>
            <span className="crumb-divider">/</span>
            <b>{pageLabel === "教材目录" ? "教材" : pageLabel}</b>
          </div>
          <div className="top-actions">{topActions}</div>
        </header>
        <div className={contentClassName}>{children}</div>
      </main>
    </div>
  );
}
