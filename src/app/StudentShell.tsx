import type { ReactNode } from "react";
import { BookOpen, Home, Pencil, UserRound } from "lucide-react";
import { canNavigateStudent, type StudentPage } from "./studentShellModel";
// 样式位于 src/ 根目录（build-theme-css 按 basename 从 src/ 收集），见 student-shell.css 头注
import "../student-shell.css";

const ITEMS: { id: StudentPage; label: string; Icon: typeof Home }[] = [
  { id: "today", label: "今日", Icon: Home },
  { id: "catalog", label: "教材", Icon: BookOpen },
  { id: "practice", label: "练习", Icon: Pencil },
  { id: "progress", label: "我的", Icon: UserRound },
];

/**
 * 学生外壳（R09）：顶部品牌/当前档案/家长入口 + 底部四入口 Tab（宽屏横屏转窄轨）。
 * 专注模式只隐藏页眉与导航，children 始终渲染——不卸载任何业务组件、不丢会话。
 * 考试锁定时除今日外入口同时 disabled（UI）并在点击时编程拒绝（双保险）；
 * App 侧 navigateStudent 还有第三重守卫。家长入口只打开既有密码解锁弹窗。
 */
export function StudentShell({
  page,
  onNavigate,
  learnerName,
  locked,
  focusMode,
  onParent,
  lockNotice,
  children,
}: {
  /** 无对应 Tab 的内部页（如「学习」会话面）为 undefined，此时不高亮任何入口。 */
  page: StudentPage | undefined;
  onNavigate: (page: StudentPage) => void;
  learnerName: string;
  locked: boolean;
  focusMode: boolean;
  onParent: () => void;
  lockNotice?: ReactNode;
  children: ReactNode;
}) {
  const navigate = (target: StudentPage) => {
    if (!canNavigateStudent(target, locked)) return;
    onNavigate(target);
  };
  return (
    <div className={`student-shell${focusMode ? " is-focus" : ""}`}>
      {!focusMode && (
        <header className="student-header">
          <span className="student-brand">
            <img className="brand-lockup brand-lockup-light" src="/brand/lexikite-horizontal.svg" alt="LexiKite" />
            <img className="brand-lockup brand-lockup-dark" src="/brand/lexikite-horizontal-dark.svg" alt="" aria-hidden="true" />
          </span>
          <span className="learner-label">{learnerName || "我的学习"}</span>
          <button type="button" className="quiet" onClick={onParent}>
            家长入口
          </button>
        </header>
      )}
      {!focusMode && lockNotice}
      <main id="student-main" className="student-main">
        {children}
      </main>
      {!focusMode && (
        <nav className="student-tabs" aria-label="学生导航">
          {ITEMS.map(({ id, label, Icon }) => {
            const disabled = locked && id !== "today";
            return (
              <button
                type="button"
                key={id}
                aria-current={page === id ? "page" : undefined}
                disabled={disabled}
                title={disabled ? "测验进行中，完成后解锁其他页面" : undefined}
                onClick={() => navigate(id)}
              >
                <Icon size={22} aria-hidden="true" />
                <span>{label}</span>
              </button>
            );
          })}
        </nav>
      )}
    </div>
  );
}
