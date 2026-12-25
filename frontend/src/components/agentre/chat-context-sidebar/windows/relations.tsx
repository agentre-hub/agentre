import { RelationsToolWindow } from "../../tool-windows/relations-tool-window";
import { useChatContextData } from "./context";

/** 「关联」工具窗：关联任务、派发我的、我派发的、同一份代码上在跑。 */
export function RelationsToolWindowEntry() {
  const { sessionId, relations } = useChatContextData();
  return <RelationsToolWindow sessionId={sessionId} relations={relations} />;
}
