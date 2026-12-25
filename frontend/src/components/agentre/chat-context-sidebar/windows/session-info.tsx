import { SessionInfoToolWindow } from "../../tool-windows/session-info-tool-window";
import { useChatContextData } from "./context";

/** 「会话信息」工具窗：只读键值列表。 */
export function SessionInfoToolWindowEntry() {
  const { sessionId, sessionInfo } = useChatContextData();
  return <SessionInfoToolWindow sessionId={sessionId} info={sessionInfo} />;
}
