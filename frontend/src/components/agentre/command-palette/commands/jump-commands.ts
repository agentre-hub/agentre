import type { TFunction } from "i18next";
import { RotateCcw, SkipForward } from "lucide-react";

import { reopenClosedTab } from "@/stores/reopen-closed-tab";
import { openSettings } from "@/stores/settings-dialog-store";

import { jumpToNextPendingSession } from "../../session-index/session-next-pending-shortcuts";
import {
  SESSION_NEXT_PENDING_ID,
  TAB_REOPEN_ID,
} from "../../shortcuts/registry";
import { NAV_ITEMS } from "../sources/navigation-source";
import type { CommandEntry, CommandGroup } from "./types";

export type JumpGroupInput = {
  t: TFunction;
  hasClosedTabs: boolean;
};

/**
 * 构建「跳转」分组：下一个待处理的对话、重新打开刚关闭的标签（有可恢复标签时）、
 * 以及与 ⌘P 共用同一份清单的各页面与设置。
 */
export function buildJumpGroup({
  t,
  hasClosedTabs,
}: JumpGroupInput): CommandGroup {
  const items: CommandEntry[] = [
    {
      key: "cmd-next-pending",
      label: t("commandPalette.commands.items.nextPending"),
      icon: SkipForward,
      shortcutId: SESSION_NEXT_PENDING_ID,
      run: (ctx) => {
        ctx.close();
        jumpToNextPendingSession({
          pathname: ctx.pathname,
          navigate: ctx.navigate,
        });
      },
    },
  ];

  if (hasClosedTabs) {
    items.push({
      key: "cmd-reopen-closed-tab",
      label: t("commandPalette.commands.items.reopenClosedTab"),
      icon: RotateCcw,
      shortcutId: TAB_REOPEN_ID,
      run: (ctx) => {
        ctx.close();
        void reopenClosedTab().then((reopened) => {
          if (reopened && ctx.pathname !== "/chat") {
            ctx.navigate("/chat");
          }
        });
      },
    });
  }

  for (const nav of NAV_ITEMS) {
    items.push({
      key: nav.key,
      label: t(nav.labelKey),
      icon: nav.icon,
      shortcutId: nav.shortcutId,
      run: (ctx) => {
        if (nav.path) {
          ctx.close();
          ctx.navigate(nav.path);
        } else {
          // 设置是浮在当前页面上的对话框，关面板时避免把焦点从设置弹窗抢回触发源。
          ctx.close({ suppressAutoFocus: true });
          openSettings();
        }
      },
    });
  }

  return {
    id: "jump",
    heading: t("commandPalette.commands.groups.jump"),
    items,
  };
}
