// 应用的最外层：全局错误边界 → 启动门 → 主界面。主界面要等 Go 端初始化就绪才挂载，
// 它挂载时调用的、依赖数据库的绑定才不会打在没初始化的服务上。

import App from "./App";
import { AppErrorBoundary } from "./components/agentre/boot/app-error-boundary";
import { BootGate } from "./components/agentre/boot/boot-gate";
import { useTabSettingsStore } from "./stores/tab-settings-store";

/** 主界面挂载前要读好的设置（新开标签的位置要用）。 */
function loadStartupSettings() {
  void useTabSettingsStore.getState().load();
}

export function AppRoot() {
  return (
    <AppErrorBoundary>
      <BootGate onReady={loadStartupSettings}>
        <App />
      </BootGate>
    </AppErrorBoundary>
  );
}
