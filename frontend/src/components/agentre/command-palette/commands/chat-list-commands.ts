import type { TFunction } from "i18next";
import {
  Bot,
  CheckCheck,
  Clock,
  FolderTree,
  ListFilter,
  Loader2,
  Monitor,
  type LucideIcon,
} from "lucide-react";

import type { IndexAxis } from "@/lib/session-axis";
import {
  useSessionIndexFilterStore,
  type StatusFilter,
} from "@/stores/session-index-filter-store";
import { useSidebarAxisStore } from "@/stores/sidebar-axis-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import type { CommandEntry, CommandGroup, CommandRunContext } from "./types";

export type ChatListGroupInput = {
  t: TFunction;
  statusFilter: StatusFilter;
  axis: IndexAxis;
};

type FilterOption = {
  key: string;
  value: StatusFilter;
  labelKey: string;
  icon: LucideIcon;
};

type AxisOption = {
  key: string;
  value: IndexAxis;
  labelKey: string;
  icon: LucideIcon;
  shortcutId?: string;
};

const FILTER_OPTIONS: readonly FilterOption[] = [
  {
    key: "cmd-filter-unread",
    value: "unread",
    labelKey: "commandPalette.commands.items.filterUnread",
    icon: CheckCheck,
  },
  {
    key: "cmd-filter-running",
    value: "running",
    labelKey: "commandPalette.commands.items.filterRunning",
    icon: Loader2,
  },
  {
    key: "cmd-filter-all",
    value: null,
    labelKey: "commandPalette.commands.items.filterAll",
    icon: ListFilter,
  },
];

const AXIS_OPTIONS: readonly AxisOption[] = [
  {
    key: "cmd-axis-project",
    value: "project",
    labelKey: "commandPalette.commands.items.groupByProject",
    icon: FolderTree,
    shortcutId: "nav.projects",
  },
  {
    key: "cmd-axis-agent",
    value: "agent",
    labelKey: "commandPalette.commands.items.groupByAgent",
    icon: Bot,
  },
  {
    key: "cmd-axis-time",
    value: "time",
    labelKey: "commandPalette.commands.items.groupByTime",
    icon: Clock,
  },
  {
    key: "cmd-axis-machine",
    value: "machine",
    labelKey: "commandPalette.commands.items.groupByMachine",
    icon: Monitor,
  },
];

function revealChatList(ctx: CommandRunContext): void {
  if (ctx.pathname !== "/chat") {
    ctx.navigate("/chat");
  }
  const layout = useToolWindowLayout.getState();
  if (layout.sessionListCollapsed) {
    layout.toggleSessionList();
  }
}

/**
 * 构建「对话列表」分组：状态筛选与分组方式。
 * 已生效的状态筛选或分组轴不列出；在其它页面执行时先切回 /chat 并按需展开收起的列表再生效。
 */
export function buildChatListGroup({
  t,
  statusFilter,
  axis,
}: ChatListGroupInput): CommandGroup {
  const items: CommandEntry[] = [];

  for (const opt of FILTER_OPTIONS) {
    if (opt.value === statusFilter) continue;
    items.push({
      key: opt.key,
      label: t(opt.labelKey),
      icon: opt.icon,
      run: (ctx) => {
        ctx.close();
        revealChatList(ctx);
        // 必须在 navigate("/chat") 之后写入，避免离开 /chat 时的微任务重置把新筛选覆盖。
        useSessionIndexFilterStore.getState().setStatusFilter(opt.value);
      },
    });
  }

  for (const opt of AXIS_OPTIONS) {
    if (opt.value === axis) continue;
    items.push({
      key: opt.key,
      label: t(opt.labelKey),
      icon: opt.icon,
      shortcutId: opt.shortcutId,
      run: (ctx) => {
        ctx.close();
        revealChatList(ctx);
        useSidebarAxisStore.getState().setAxis(opt.value);
      },
    });
  }

  return {
    id: "chat-list",
    heading: t("commandPalette.commands.groups.chatList"),
    items,
  };
}
