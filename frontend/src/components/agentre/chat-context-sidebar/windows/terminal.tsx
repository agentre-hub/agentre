import { TerminalToolWindow } from "../../tool-windows/terminal-tool-window";
import { useChatContextData } from "./context";

/** 「终端」工具窗：本会话的终端标签；面板由常驻的 SessionTerminalsHost 持有。 */
export function TerminalToolWindowEntry() {
  const { sessionId } = useChatContextData();
  return <TerminalToolWindow sessionId={sessionId} />;
}
