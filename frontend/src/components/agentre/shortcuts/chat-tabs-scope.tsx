import * as React from "react";
import { useLocation, useNavigate } from "react-router-dom";

import { useChatTabsStore } from "@/stores/chat-tabs-store";
import { reopenClosedTab } from "@/stores/reopen-closed-tab";

import { cycleTabId } from "../chat-tabs/tab-cycle";
import { useTabsView } from "../chat-tabs/use-tabs-view";
import { TAB_REOPEN_ID } from "./registry";
import { useShortcutsContext } from "./shortcuts-provider";

// ChatTabsShortcuts —— 把 ⌘1..9 绑到 sortedTabs 的第 N 个 Tab，⌘W 关闭当前 Tab，
// Ctrl+Tab / Ctrl+Shift+Tab 循环切换下一个 / 上一个 Tab，⇧⌘T 重新打开刚关闭的 Tab。
// 挂在 <ShortcutsProvider> 内部（AppLayout 里），对所有路由全局生效。
// 通过 setTabsScope 把 switchTo / close / cycle 注入到 ShortcutsProvider 的
// tabsScopeRef 槽位，并通过 registerAction 挂载 TAB_REOPEN_ID。
export function ChatTabsShortcuts(): null {
  const sortedTabs = useTabsView();
  const setActive = useChatTabsStore((s) => s.setActive);
  const closeTab = useChatTabsStore((s) => s.closeTab);
  const activeTabId = useChatTabsStore((s) => s.activeTabId);
  const { setTabsScope, registerAction } = useShortcutsContext();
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
    setTabsScope({
      switchTo: (idx: number) => {
        const target = sortedTabs[idx];
        if (target) setActive(target.id);
      },
      close: () => {
        if (activeTabId) closeTab(activeTabId);
      },
      cycle: (delta: number) => {
        const target = cycleTabId(
          sortedTabs.map((t) => t.id),
          activeTabId,
          delta,
        );
        if (target) setActive(target);
      },
    });
    return () => {
      setTabsScope(null);
    };
  }, [sortedTabs, activeTabId, setActive, closeTab, setTabsScope]);

  React.useEffect(() => {
    let alive = true;
    const unregister = registerAction(TAB_REOPEN_ID, () => {
      void reopenClosedTab().then((reopened) => {
        // 非对话页里标签条被隐藏，成功恢复后切回 /chat 才能看到打开的标签。
        if (alive && reopened && pathnameRef.current !== "/chat") {
          navigateRef.current("/chat");
        }
      });
    });
    return () => {
      alive = false;
      unregister();
    };
  }, [registerAction]);

  return null;
}
