// 全局错误边界：任一处渲染异常都会卸掉整棵 React 树，留下一块空白窗口。这里接住它，
// 换成崩溃页，并把错误写进应用日志。Go 端与正在运行的会话不受前端崩溃影响，所以
// 「重新加载」只重载界面。

import * as React from "react";
import { Button } from "@agentre-hub/agentre-ui";
import { useTranslation } from "react-i18next";

import {
  BootStatus,
  ConfirmQuit,
  LogClient,
  OpenLogsDir,
} from "../../../../wailsjs/go/app/App";

import { BootPanel, buildLine, type BootStatusView } from "./boot-screens";

/** 崩溃页显示的组件栈行数：够定位是哪个组件，又不把错误块撑满。 */
const COMPONENT_STACK_LINES = 6;

type AppErrorBoundaryProps = {
  children: React.ReactNode;
  /** 「重新加载」：默认重载整个页面，测试可替换。 */
  reload?: () => void;
};

type AppErrorBoundaryState = {
  error: Error | null;
  componentStack: string;
};

export class AppErrorBoundary extends React.Component<
  AppErrorBoundaryProps,
  AppErrorBoundaryState
> {
  state: AppErrorBoundaryState = { error: null, componentStack: "" };

  static getDerivedStateFromError(
    error: unknown,
  ): Partial<AppErrorBoundaryState> {
    return { error: error instanceof Error ? error : new Error(String(error)) };
  }

  componentDidCatch(error: unknown, info: React.ErrorInfo) {
    const componentStack = info.componentStack ?? "";
    this.setState({ componentStack });
    void LogClient({
      level: "error",
      scope: "app-error-boundary",
      message: describeError(error),
      fields: { componentStack },
    }).catch(() => {
      // 没有 Go 端（浏览器预览）时写不了日志，崩溃页照样显示。
    });
  }

  render() {
    const { error, componentStack } = this.state;
    if (!error) return this.props.children;
    return (
      <AppCrashPage
        detail={crashDetail(error, componentStack)}
        onReload={this.props.reload ?? (() => window.location.reload())}
      />
    );
  }
}

function describeError(error: unknown): string {
  if (error instanceof Error) return `${error.name}: ${error.message}`;
  return String(error);
}

function crashDetail(error: Error, componentStack: string): string {
  const frames = componentStack
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .slice(0, COMPONENT_STACK_LINES)
    .map((line) => `    ${line}`);
  return [describeError(error), ...frames].join("\n");
}

function useCrashBootStatus(): BootStatusView | null {
  const [status, setStatus] = React.useState<BootStatusView | null>(null);
  React.useEffect(() => {
    let mounted = true;
    BootStatus()
      .then((s) => {
        if (mounted) setStatus(s);
      })
      .catch(() => {
        // 浏览器预览：不显示构建与日志位置。
      });
    return () => {
      mounted = false;
    };
  }, []);
  return status;
}

function AppCrashPage({
  detail,
  onReload,
}: {
  detail: string;
  onReload: () => void;
}) {
  const { t } = useTranslation();
  const status = useCrashBootStatus();
  const name = status?.displayName || "Agentre";
  return (
    <BootPanel
      title={t("boot.crash.title", { name })}
      description={t("boot.crash.description")}
      detail={detail}
      build={status ? buildLine(status) : ""}
      locations={
        status
          ? [
              {
                label: t("boot.location.logs"),
                path: status.logsDir,
                onOpen: () => void OpenLogsDir(),
              },
            ]
          : []
      }
      actions={
        <>
          {/* 退出确认框挂在已经崩掉的那棵树里，弹不出来：这里直接退出（与在确认框里选「退出」相同）。 */}
          <Button
            size="sm"
            variant="secondary"
            onClick={() => void ConfirmQuit()}
          >
            {t("boot.crash.quit")}
          </Button>
          <Button size="sm" autoFocus onClick={onReload}>
            {t("boot.crash.reload")}
          </Button>
        </>
      }
    />
  );
}
