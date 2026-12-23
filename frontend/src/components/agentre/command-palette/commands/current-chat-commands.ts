import type { TFunction } from "i18next";
import { Copy, Crosshair, Pencil, Pin, PinOff, RefreshCw } from "lucide-react";

import type { ActiveChatActionsEntry } from "@/stores/active-chat-actions-store";
import { useChatTabsStore, type ChatTab } from "@/stores/chat-tabs-store";

import { locateActiveSession } from "../../session-index/session-locate-shortcuts";
import { SESSION_LOCATE_ID } from "../../shortcuts/registry";
import type { CommandEntry, CommandGroup } from "./types";

export type CurrentChatGroupInput = {
  t: TFunction;
  activeTab: ChatTab | undefined;
  activeTitle: string;
  chatActions: ActiveChatActionsEntry | undefined;
};

/**
 * 构建「当前对话 · <标题>」分组。
 *
 * - 没有打开的标签时返回 null（不渲染分组标题）。
 * - 定位 / 重命名 / 重新生成标题 / 复制启动命令仅在当前标签为本机已保存对话时出现；
 *   后三项由 ChatPanel 桥接，沿用对话头部菜单的可用条件与在途禁用态。
 * - 置顶 / 取消置顶只要有打开的标签即出现。
 * - 删除对话按规格不进命令面板，避免误触。
 */
export function buildCurrentChatGroup({
  t,
  activeTab,
  activeTitle,
  chatActions,
}: CurrentChatGroupInput): CommandGroup | null {
  if (!activeTab) return null;

  const items: CommandEntry[] = [];
  const isLocalSession =
    activeTab.meta.kind === "session" && activeTab.meta.sessionId > 0;

  if (isLocalSession) {
    items.push({
      key: "cmd-locate-in-list",
      label: t("commandPalette.commands.items.locateInList"),
      icon: Crosshair,
      shortcutId: SESSION_LOCATE_ID,
      run: (ctx) => {
        ctx.close();
        locateActiveSession({
          pathname: ctx.pathname,
          navigate: ctx.navigate,
        });
      },
    });

    if (chatActions) {
      items.push({
        key: "cmd-rename",
        label: t("commandPalette.commands.items.rename"),
        icon: Pencil,
        run: (ctx) => {
          ctx.close({ suppressAutoFocus: true });
          if (ctx.pathname !== "/chat") {
            ctx.navigate("/chat");
          }
          chatActions.rename();
        },
      });

      if (chatActions.canGenerateTitle) {
        items.push({
          key: "cmd-regenerate-title",
          label: t("commandPalette.commands.items.regenerateTitle"),
          icon: RefreshCw,
          disabled: chatActions.titleRegenerating,
          run: (ctx) => {
            if (chatActions.titleRegenerating) return;
            ctx.close();
            if (ctx.pathname !== "/chat") {
              ctx.navigate("/chat");
            }
            chatActions.regenerateTitle();
          },
        });
      }

      if (chatActions.canCopyLaunchCommand) {
        items.push({
          key: "cmd-copy-launch-command",
          label: t("commandPalette.commands.items.copyLaunchCommand"),
          icon: Copy,
          run: (ctx) => {
            ctx.close();
            chatActions.copyLaunchCommand();
          },
        });
      }
    }
  }

  const tabId = activeTab.id;
  items.push({
    key: "cmd-pin-tab",
    label: activeTab.isPinned
      ? t("commandPalette.commands.items.unpinTab")
      : t("commandPalette.commands.items.pinTab"),
    icon: activeTab.isPinned ? PinOff : Pin,
    run: (ctx) => {
      ctx.close();
      useChatTabsStore.getState().togglePin(tabId);
    },
  });

  return {
    id: "current-chat",
    heading: t("commandPalette.commands.groups.currentChat", {
      title: activeTitle,
    }),
    items,
  };
}
