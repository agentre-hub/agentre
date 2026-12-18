// 启动门：Go 端先开窗口、在后台初始化，这里轮询 BootStatus。初始化完成前只显示加载页，
// 失败时显示失败页；主界面（以及它挂载时要调的、依赖数据库的绑定）要等「就绪」才挂上。

import { useEffect, useRef, useState, type ReactNode } from "react";

import {
  BootStatus,
  Info,
  OpenDataDir,
  OpenLogsDir,
  RestartApp,
} from "../../../../wailsjs/go/app/App";
import { Quit } from "../../../../wailsjs/runtime/runtime";
import { usePersistedWindowSize } from "@/hooks/use-persisted-window-size";
import type { RuntimeMode } from "@/lib/platform";

import {
  BootFailurePage,
  BootLoadingScreen,
  type BootStatusView,
} from "./boot-screens";

/** 初始化期间的轮询间隔。 */
export const BOOT_POLL_MS = 250;

const READY: BootStatusView = {
  phase: "ready",
  step: "",
  error: "",
  displayName: "",
  version: "",
  commit: "",
  platform: "",
  logsDir: "",
  dataDir: "",
  dataDirExists: false,
};

function useBootStatus(): BootStatusView | null {
  const [status, setStatus] = useState<BootStatusView | null>(null);

  useEffect(() => {
    let cancelled = false;
    let timer: number | undefined;
    const poll = async () => {
      let next: BootStatusView;
      try {
        next = await BootStatus();
      } catch {
        // 没有 Go 端（浏览器预览）：没有要等的初始化。
        next = READY;
      }
      if (cancelled) return;
      setStatus(next);
      if (next.phase === "booting") {
        timer = window.setTimeout(() => void poll(), BOOT_POLL_MS);
      }
    };
    void poll();
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, []);

  return status;
}

function useRuntimeMode(): RuntimeMode {
  const [mode, setMode] = useState<RuntimeMode>("unknown");
  useEffect(() => {
    let mounted = true;
    Info()
      .then((info) => {
        const m = info?.runtimeMode;
        if (mounted) {
          setMode(m === "interactive" || m === "headless" ? m : "unknown");
        }
      })
      .catch(() => {
        // 浏览器预览没有 Wails 绑定：保持 unknown，不碰原生窗口。
      });
    return () => {
      mounted = false;
    };
  }, []);
  return mode;
}

type BootGateProps = {
  children: ReactNode;
  /** 初始化完成、主界面挂上之前调用一次：放那些依赖数据库的启动期读取。 */
  onReady?: () => void;
};

export function BootGate({ children, onReady }: BootGateProps) {
  const status = useBootStatus();
  // 窗口尺寸恢复与显示不等初始化：加载页、失败页都要在窗口里看得见。
  usePersistedWindowSize(useRuntimeMode());

  useEffect(() => {
    // index.html 在脚本加载前画的那张内联启动页，交给 React 接手。
    document.getElementById("boot")?.remove();
  }, []);

  const readyFired = useRef(false);
  const ready = status?.phase === "ready";
  useEffect(() => {
    if (ready && !readyFired.current) {
      readyFired.current = true;
      onReady?.();
    }
  }, [ready, onReady]);

  if (!status || status.phase === "booting") {
    return <BootLoadingScreen step={status?.step ?? ""} />;
  }
  if (status.phase === "failed") {
    return (
      <BootFailurePage
        status={status}
        onOpenLogs={() => void OpenLogsDir()}
        onOpenData={() => void OpenDataDir()}
        onRetry={() => void RestartApp()}
        onQuit={() => Quit()}
      />
    );
  }
  return <>{children}</>;
}
