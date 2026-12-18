// 应用的最外层：全局错误边界 → 启动门 → 主界面。主界面要等 Go 端初始化就绪才挂载，
// 它挂载时调用的、依赖数据库的绑定才不会打在没初始化的服务上。

import App from "./App";
import { AppErrorBoundary } from "./components/agentre/boot/app-error-boundary";
import { BootGate } from "./components/agentre/boot/boot-gate";
import { startReportingLanguage } from "./i18n";
import { useTabSettingsStore } from "./stores/tab-settings-store";

/** 后端就绪后才能做的启动期读写：新开标签位置的设置、把界面语言报给后端。 */
function onBootReady() {
  void useTabSettingsStore.getState().load();
  startReportingLanguage();
}

export function AppRoot() {
  return (
    <AppErrorBoundary>
      <BootGate onReady={onBootReady}>
        <App />
      </BootGate>
    </AppErrorBoundary>
  );
}
