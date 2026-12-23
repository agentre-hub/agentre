import { ListChatSessionsByIDs } from "../../wailsjs/go/app/App";
import { useChatTabsStore, type ChatTab } from "./chat-tabs-store";

async function sessionExists(sessionId: number): Promise<boolean> {
  try {
    const res = await ListChatSessionsByIDs({ ids: [sessionId] });
    if (!res || typeof res !== "object") return true;
    return (res.sessions ?? []).some((s) => s.id === sessionId);
  } catch {
    // 查询本身失败时宁可恢复，不把用户刚关掉的标签静默吞掉。
    return true;
  }
}

function hasOpenSession(tabs: readonly ChatTab[], sessionId: number): boolean {
  return tabs.some(
    (t) => t.meta.kind === "session" && t.meta.sessionId === sessionId,
  );
}

async function reopenOne(): Promise<ChatTab | null> {
  const store = useChatTabsStore.getState();
  while (true) {
    const entry = store.popClosedTab();
    if (!entry) return null;

    if (
      entry.meta.kind === "session" &&
      !hasOpenSession(useChatTabsStore.getState().tabs, entry.meta.sessionId)
    ) {
      const exists = await sessionExists(entry.meta.sessionId);
      if (!exists) continue;
    }

    return useChatTabsStore.getState().restoreClosedTab(entry);
  }
}

// 串行化并发调用：快速连按 ⇧⌘T 时按序找回下一条，避免重复恢复同一条或乱序丢条。
let inFlight: Promise<void> | null = null;

/**
 * 重新打开最近关闭的一枚可恢复对话标签（session / peer）。
 * 已删除的本机会话会跳过并继续尝试栈中下一条；栈空或全已删时返回 null。
 */
export function reopenClosedTab(): Promise<ChatTab | null> {
  const prev = inFlight;
  const run = (async () => {
    if (prev) await prev;
    return reopenOne();
  })();
  const settled = run.then(
    () => undefined,
    () => undefined,
  );
  inFlight = settled;
  void settled.then(() => {
    if (inFlight === settled) inFlight = null;
  });
  return run;
}
