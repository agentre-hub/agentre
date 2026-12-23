import * as React from "react";
import { useLocation, useNavigate } from "react-router-dom";

import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { requestLocateSession } from "@/stores/session-locate-store";

import { SESSION_LOCATE_ID } from "../shortcuts/registry";
import { useShortcutsContext } from "../shortcuts/shortcuts-provider";

export type LocateActiveSessionOptions = {
  pathname?: string;
  navigate?: (to: string) => void;
};

/**
 * 定位当前激活标签对应的本机已保存对话（⇧⌘E 与 ⌘K 共用入口）。
 *
 * 新建未发送、终端、远端 peer 或无激活标签时不做任何事并返回 false；
 * 否则发出 clearFilters=true 的定位请求并在需要时切回 /chat，返回 true。
 */
export function locateActiveSession(
  options?: LocateActiveSessionOptions,
): boolean {
  const { tabs, activeTabId } = useChatTabsStore.getState();
  const activeTab = activeTabId
    ? tabs.find((tab) => tab.id === activeTabId)
    : undefined;
  if (!activeTab || activeTab.meta.kind !== "session") {
    return false;
  }
  const sessionId = activeTab.meta.sessionId;
  if (!Number.isFinite(sessionId) || sessionId <= 0) {
    return false;
  }
  requestLocateSession(sessionId, { clearFilters: true });
  if (options?.navigate && options.pathname !== "/chat") {
    options.navigate("/chat");
  }
  return true;
}

// SessionLocateShortcuts —— 常驻挂载于 AppLayout，把 ⇧⌘E（SESSION_LOCATE_ID）
// 接入 ShortcutsProvider，跨路由生效（与 ChatTabsShortcuts 同位）。
export function SessionLocateShortcuts(): null {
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
    return registerAction(SESSION_LOCATE_ID, () => {
      locateActiveSession({
        pathname: pathnameRef.current,
        navigate: navigateRef.current,
      });
    });
  }, [registerAction]);

  return null;
}
