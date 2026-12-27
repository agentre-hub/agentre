import { WebPreviewToolWindow } from "../../tool-windows/web-preview-tool-window";
import { useChatContextData } from "./context";

/** 「网页预览」工具窗：会话监听的端口成标签；远端会话标出执行设备。 */
export function WebPreviewToolWindowEntry() {
  const { sessionId, remote, sessionInfo, refreshProcesses } =
    useChatContextData();
  return (
    <WebPreviewToolWindow
      sessionId={sessionId}
      remote={remote}
      deviceName={sessionInfo.session?.deviceName ?? ""}
      onRefreshPorts={refreshProcesses}
    />
  );
}
