import * as React from "react";
import { useTranslation } from "react-i18next";
import {
  Brain,
  GitPullRequest,
  LayoutDashboard,
  LayoutGrid,
  MessageCircle,
  Puzzle,
  Settings,
  Store,
  Users,
  Zap,
  type LucideIcon,
} from "lucide-react";

import i18n from "@/i18n";
import { appsPath, pluginMarketPath, pluginsPath } from "@/lib/app-routing";
import { openSettings } from "@/stores/settings-dialog-store";
import { cn } from "@agentre-hub/agentre-ui";

import { scoreSuggestion as scoreItem } from "@agentre-hub/agentre-ui";
import type { CommandSource, OnSelectCtx } from "../types";

export type NavigationItem = {
  key: string;
  /** 页面路径；没有 path 的那一项（设置）打开的是对话框，不是页面。 */
  path?: string;
  labelKey: string;
  icon: LucideIcon;
};

// 与 lib/app-routing.ts 的 rail 导航项一一对应（labelKey + path 同步）。
const NAV_ITEMS: NavigationItem[] = [
  { key: "nav-chat", path: "/chat", labelKey: "nav.chat", icon: MessageCircle },
  {
    key: "nav-issues",
    path: "/issues",
    labelKey: "nav.issues",
    icon: LayoutDashboard,
  },
  {
    key: "nav-reviews",
    path: "/reviews",
    labelKey: "nav.reviews",
    icon: GitPullRequest,
  },
  { key: "nav-org", path: "/org", labelKey: "nav.org", icon: Users },
  {
    key: "nav-automations",
    path: "/automations",
    labelKey: "nav.automations",
    icon: Zap,
  },
  {
    key: "nav-memory",
    path: "/memory",
    labelKey: "memoryPage.nav",
    icon: Brain,
  },
  {
    key: "nav-plugins",
    path: pluginsPath,
    labelKey: "nav.plugins",
    icon: Puzzle,
  },
  {
    key: "nav-plugin-market",
    path: pluginMarketPath(),
    labelKey: "pluginsPage.commandPalette.market",
    icon: Store,
  },
  {
    key: "nav-apps",
    path: appsPath,
    labelKey: "appsPage.nav",
    icon: LayoutGrid,
  },
  {
    key: "nav-settings",
    labelKey: "nav.settings",
    icon: Settings,
  },
];

function useItems(): { items: NavigationItem[]; loading: boolean } {
  return { items: NAV_ITEMS, loading: false };
}

function getScore(query: string, item: NavigationItem): number {
  return scoreItem({
    query,
    title: i18n.t(item.labelKey),
    subtitle: item.path ?? "",
  });
}

function renderItem(item: NavigationItem): React.ReactNode {
  return <NavigationRow item={item} />;
}

function NavigationRow({ item }: { item: NavigationItem }) {
  const { t } = useTranslation();
  const Icon = item.icon;
  return (
    <div className="flex min-w-0 items-center gap-3">
      <Icon className="size-4 shrink-0 text-primary-text" aria-hidden="true" />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="text-sm text-foreground">{t(item.labelKey)}</span>
        {item.path ? (
          <span className="truncate font-mono text-2xs text-muted-foreground">
            {item.path}
          </span>
        ) : null}
      </div>
      <kbd
        className={cn(
          "rounded-sm bg-button-fill px-1.5 py-0.5 font-mono text-2xs font-medium text-muted-foreground",
          "opacity-0 group-data-[selected=true]/cmditem:opacity-100",
        )}
        aria-hidden="true"
      >
        ↵
      </kbd>
    </div>
  );
}

function onSelect(item: NavigationItem, ctx: OnSelectCtx): void {
  ctx.close();
  if (item.path) {
    ctx.navigate(item.path);
  } else {
    // 设置浮在当前页面上，不离开它。
    openSettings();
  }
}

export const navigationSource: CommandSource<NavigationItem> = {
  id: "navigation",
  heading: i18n.t("commandPalette.nav.heading"),
  modes: ["default"],
  useItems,
  getScore,
  renderItem,
  onSelect,
};
