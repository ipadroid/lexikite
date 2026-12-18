import { createElement } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ErrorBoundary } from "./ErrorBoundary";

// 无 DOM 基建（vitest 默认 node 环境、无 jsdom 依赖）：只测纯逻辑部分——
// getDerivedStateFromError 状态迁移、初始状态、render 在两种状态下的返回值、
// componentDidCatch 的日志脱敏。真实 DOM 渲染/点击恢复需浏览器环境验证，见交付汇报边界说明。

afterEach(() => {
  vi.restoreAllMocks();
});

describe("ErrorBoundary 纯逻辑", () => {
  it("初始未失败时 render 返回 children", () => {
    const boundary = new ErrorBoundary({ children: createElement("span", null, "内容") });
    expect(boundary.state).toEqual({ failed: false });
    expect(boundary.render()).toBe(boundary.props.children);
  });

  it("getDerivedStateFromError 把状态迁移到 failed", () => {
    expect(ErrorBoundary.getDerivedStateFromError(new Error("boom"))).toEqual({ failed: true });
  });

  it("失败态 render 返回恢复界面元素（提示重新打开，不自动重载、不清存储）", () => {
    const boundary = new ErrorBoundary({ children: createElement("span", null, "内容") });
    boundary.state = { failed: true };
    const fallback = boundary.render() as ReturnType<ErrorBoundary["render"]>;
    // React 元素：type 为 main、role=alert，子元素含说明文字与按钮。
    const element = fallback as unknown as {
      type: unknown;
      props: { role?: string; children?: unknown };
    };
    expect(element.type).toBe("main");
    expect(element.props.role).toBe("alert");
    const text = JSON.stringify(element.props.children);
    expect(text).toContain("页面暂时无法显示");
    expect(text).toContain("重新打开");
    expect(text).toContain("不会");
    // 失败界面不得包含自动清存储/自动重载指令：唯一恢复入口是用户点击按钮。
    expect(text).not.toContain("localStorage.clear");
    expect(text).not.toContain("sessionStorage");
  });

  it("componentDidCatch 只记录错误名与组件栈，不记录错误消息中的敏感内容", () => {
    const spy = vi.spyOn(console, "error").mockImplementation(() => {});
    const boundary = new ErrorBoundary({ children: null });
    const secretMessage = "SECRET_CHILD_NAME 的渲染失败 SECRET_PASSWORD_VALUE";
    boundary.componentDidCatch(new Error(secretMessage), {
      componentStack: "\n    at Practice (Practice.tsx:1:1)",
    } as never);
    expect(spy).toHaveBeenCalledTimes(1);
    const logged = spy.mock.calls[0].map(String).join(" ");
    expect(logged).not.toContain("SECRET_CHILD_NAME");
    expect(logged).not.toContain("SECRET_PASSWORD_VALUE");
    expect(logged).toContain("Error");
  });
});
