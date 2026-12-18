import { Component, type ErrorInfo, type ReactNode } from "react";

type ErrorBoundaryProps = { children: ReactNode };
type ErrorBoundaryState = { failed: boolean };

/**
 * 可恢复渲染错误边界（R14 第一步）。
 *
 * 包裹层级：main.tsx 在 StrictMode 内分别包裹 AuthGate 与 AdminApp（按入口路径分发）。
 * 本步不做业务区局部边界：那需要逐页核对各业务组件的 scope/key 与在途状态，成本与风险
 * 高于收益，留待后续按 feature 引入；当前任一渲染异常都会落到这里的恢复界面。
 *
 * 恢复语义：只显示提示与「重新打开」按钮（用户点击才 reload），不自动重载、
 * 不清 localStorage/IndexedDB/未同步队列。reload 后持久化的本地记录与 pending 队列
 * 仍在；内存中未落盘的界面状态会丢失，这是显式取舍而非静默清理。
 * 异步/接口错误不归这里处理，仍由各业务 hook 的 catch 走 notice 提示。
 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  state: ErrorBoundaryState = { failed: false };

  static getDerivedStateFromError(_error: unknown): ErrorBoundaryState {
    return { failed: true };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    // 只记错误名与组件栈：错误消息可能带入孩子姓名、答案等用户数据，不进控制台输出。
    console.error("LexiKite render error", error.name, info.componentStack);
  }

  render() {
    if (this.state.failed) {
      return (
        <main className="panel" role="alert">
          <h1>页面暂时无法显示</h1>
          <p>已经保存的学习记录不会因重新打开而删除。如果仍无法显示，请先联网后重试。</p>
          <button type="button" onClick={() => window.location.reload()}>重新打开</button>
        </main>
      );
    }
    return this.props.children;
  }
}
