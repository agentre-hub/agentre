import * as React from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { toast } from "sonner";

import i18n from "@/i18n";
import {
  derivePendingSessions,
  nextPendingAfterJump,
  type PendingSessionEntry,
} from "@/lib/next-pending-session";
import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { requestLocateSession } from "@/stores/session-locate-store";
import { useSessionMetaStore } from "@/stores/session-meta-store";
import { useSessionReadStore } from "@/stores/session-read-store";
import { useSessionStatusStore } from "@/stores/session-status-store";

import { SESSION_NEXT_PENDING_ID } from "../shortcuts/registry";
import { useShortcutsContext } from "../shortcuts/shortcuts-provider";

export type JumpToNextPendingOptions = {
  pathname?: string;
  navigate?: (to: string) => void;
};

// 上次跳到的条目（跳转当时的档位与时间），只在本次运行内有效。
let lastJump: PendingSessionEntry | null = null;

function currentActiveSessionId(): number | null {
  const { tabs, activeTabId } = useChatTabsStore.getState();
  const activeTab = activeTabId
    ? tabs.find((tab) => tab.id === activeTabId)
    : undefined;
  if (!activeTab || activeTab.meta.kind !== "session") {
    return null;
  }
  const sessionId = activeTab.meta.sessionId;
  return Number.isFinite(sessionId) && sessionId > 0 ? sessionId : null;
}

/**
 * 跳到下一个待处理的对话（⇧⌘A 与 ⌘K 共用入口）。
 *
 * 按调用瞬间读取各 store 快照：有下一个时打开标签、必要时切回 /chat 并发出被动定位
 * （clearFilters=false）；没有其它待处理对话时留在原处并弹出轻提示。
 */
export function jumpToNextPendingSession(
  options?: JumpToNextPendingOptions,
): number | null {
  const ordered = derivePendingSessions(
    useChatAgentsStore.getState().agents,
    useSessionStatusStore.getState().statuses,
    useSessionMetaStore.getState().metas,
    useSessionReadStore.getState().overrides,
  );

  // 在非对话页时，后台对话面板不可见，当前并未在看该会话；把 currentId 置空以便直接切回。
  const onChatPage =
    options?.pathname === undefined || options.pathname === "/chat";
  const currentId = onChatPage ? currentActiveSessionId() : null;
  const targetId = nextPendingAfterJump(ordered, currentId, lastJump);

  if (targetId === null) {
    toast.info(i18n.t("app.nextPending.none"));
    return null;
  }

  lastJump = ordered.find((entry) => entry.id === targetId) ?? null;
  useChatTabsStore.getState().openSession(targetId);
  requestLocateSession(targetId, { clearFilters: false });
  if (options?.navigate && options.pathname !== "/chat") {
    options.navigate("/chat");
  }
  return targetId;
}

// SessionNextPendingShortcuts —— 常驻挂载于 AppLayout，把 ⇧⌘A（SESSION_NEXT_PENDING_ID）
// 接入 ShortcutsProvider，跨路由生效；仅在按键时读 store，不订阅以防随状态变化重渲染。
export function SessionNextPendingShortcuts(): null {
  const { registerAction } = useShortcutsContext();
  const navigate = useNavigate();
  const location = useLocation();
  const navigateRef = React.useRef(navigate);
  const pathnameRef = React.useRef(location.pathname);

  React.useEffect(() => {
    navigateRef.current = navigate;
  }, [navigate]);

  React.useEffect(() => {
    pathnameRef.current = location.pathname;
  }, [location.pathname]);

  React.useEffect(() => {
    return registerAction(SESSION_NEXT_PENDING_ID, () => {
      jumpToNextPendingSession({
        pathname: pathnameRef.current,
        navigate: navigateRef.current,
      });
    });
  }, [registerAction]);

  return null;
}
