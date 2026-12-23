import type { TFunction } from "i18next";
import { FolderPlus, MessageSquarePlus, UserPlus } from "lucide-react";

import { useNewAgentIntentStore } from "@/stores/new-agent-intent-store";
import { useNewProjectIntentStore } from "@/stores/new-project-intent-store";

import { CMD_NEW_CHAT_ID } from "../../shortcuts/registry";
import type { CommandGroup } from "./types";

export type NewGroupInput = {
  t: TFunction;
};

/**
 * 构建「新建」分组：新建对话（原地切到 new-chat 模式）、新建项目（经一次性意图在 /chat
 * 打开新建项目弹窗，不展开收起的侧栏）、新建 Agent（沿用跳到 /org + intent 的既有路径）。
 */
export function buildNewGroup({ t }: NewGroupInput): CommandGroup {
  return {
    id: "new",
    heading: t("commandPalette.commands.groups.new"),
    items: [
      {
        key: "cmd-new-chat",
        label: t("commandPalette.commands.items.newChat"),
        icon: MessageSquarePlus,
        shortcutId: CMD_NEW_CHAT_ID,
        run: (ctx) => {
          ctx.switchToNewChat();
        },
      },
      {
        key: "cmd-new-project",
        label: t("commandPalette.commands.items.newProject"),
        icon: FolderPlus,
        run: (ctx) => {
          ctx.close({ suppressAutoFocus: true });
          useNewProjectIntentStore.getState().request();
          if (ctx.pathname !== "/chat") {
            ctx.navigate("/chat");
          }
        },
      },
      {
        key: "cmd-new-agent",
        label: t("commandPalette.commands.items.newAgent"),
        icon: UserPlus,
        run: (ctx) => {
          ctx.close({ suppressAutoFocus: true });
          useNewAgentIntentStore.getState().request();
          ctx.navigate("/org");
        },
      },
    ],
  };
}
