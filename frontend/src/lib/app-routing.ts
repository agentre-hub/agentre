// 应用外壳的路由词汇:页面路径的取值域、导航项配置、以及在 localStorage 里
// 记住/恢复「上次在哪一页」。
//
// 纯函数与常量,不认识任何组件 —— AppLayout 与 App 都从这一份读。

import type { IconifyIcon } from "@iconify/types";
import appsIcon from "@iconify-icons/tabler/apps";
import boltIcon from "@iconify-icons/tabler/bolt";
import brainIcon from "@iconify-icons/tabler/brain";
import buildingCommunityIcon from "@iconify-icons/tabler/building-community";
import gitPullRequestIcon from "@iconify-icons/tabler/git-pull-request";
import layoutKanbanIcon from "@iconify-icons/tabler/layout-kanban";
import messageCircleIcon from "@iconify-icons/tabler/message-circle";
import puzzleIcon from "@iconify-icons/tabler/puzzle";
import settingsIcon from "@iconify-icons/tabler/settings";

import {
  decodeProgramAppId,
  encodeProgramAppId,
  type MarketItemKind,
  type MemoryOwnerKind,
  type MemoryOwnerRef,
} from "@agentre-hub/agentre-ui";

import { getBrowserStorage } from "./platform";

/** 记忆页：侧栏在自动化之后（spec 2026-11-11「记忆页」）。 */
const memoryPath = "/memory";

/** 历史路由重命名后的重定向映射（读取持久化路径时一并迁移）。 */
const LEGACY_PATH_REDIRECTS: Readonly<Record<string, string>> = {
  "/hooks": "/automations",
};

/** 应用页根路径；单个应用详情路由为 `/apps/<id>`。 */
export const appsPath = "/apps";

/** 跳转到指定应用详情页的路由路径（传入 deviceFingerprint 时自动编码为跨设备组合键）。 */
export function appDetailPath(
  appId: string,
  deviceFingerprint?: string,
): string {
  const id = appId.trim();
  if (!id) return appsPath;
  const fp = deviceFingerprint?.trim();
  const routeId =
    fp && !decodeProgramAppId(id) ? encodeProgramAppId(fp, id) : id;
  return `${appsPath}/${encodeURIComponent(routeId)}`;
}

/** 插件页根路径；单个插件设置路由为 `/plugins/<syncId>`。 */
export const pluginsPath = "/plugins";

/** 跳转到指定插件设置页的路由路径（供没接上提示条等入口复用）。 */
export function pluginSettingsPath(pluginSyncId: string): string {
  return pluginSyncId
    ? `${pluginsPath}/${encodeURIComponent(pluginSyncId)}`
    : pluginsPath;
}

const PLUGIN_MARKET_VIEW_PARAM = "view";
const PLUGIN_MARKET_VIEW_VALUE = "market";
const PLUGIN_MARKET_ITEM_PARAM = "item";
const PLUGIN_MARKET_KIND_PARAM = "kind";

/** 从应用页打开市场：先停在「应用」分类。 */
export const appMarketPath = `${pluginsPath}?${PLUGIN_MARKET_VIEW_PARAM}=${PLUGIN_MARKET_VIEW_VALUE}&${PLUGIN_MARKET_KIND_PARAM}=app`;

/** 插件市场（及可选市场详情项）的路由路径。 */
export function pluginMarketPath(itemId?: string): string {
  const params = new URLSearchParams({
    [PLUGIN_MARKET_VIEW_PARAM]: PLUGIN_MARKET_VIEW_VALUE,
  });
  const trimmed = itemId?.trim();
  if (trimmed) {
    params.set(PLUGIN_MARKET_ITEM_PARAM, trimmed);
  }
  return `${pluginsPath}?${params.toString()}`;
}

/** 读回插件市场路由里的选中状态（入参是 location.search）。 */
export function parsePluginMarketSelection(search: string): {
  isMarket: boolean;
  itemId: string | null;
  kind?: MarketItemKind;
} {
  const params = new URLSearchParams(search);
  const isMarket =
    params.get(PLUGIN_MARKET_VIEW_PARAM) === PLUGIN_MARKET_VIEW_VALUE;
  const itemId = isMarket
    ? params.get(PLUGIN_MARKET_ITEM_PARAM)?.trim() || null
    : null;
  const kind = params.get(PLUGIN_MARKET_KIND_PARAM);
  return isMarket && (kind === "app" || kind === "plugin")
    ? { isMarket, itemId, kind }
    : { isMarket, itemId };
}

export type NavItem = {
  icon: IconifyIcon;
  labelKey: string;
  path?: string;
};

export const navItems: NavItem[] = [
  {
    path: "/chat",
    labelKey: "nav.chat",
    icon: messageCircleIcon,
  },
  {
    path: "/issues",
    labelKey: "nav.issues",
    icon: layoutKanbanIcon,
  },
  {
    path: "/reviews",
    labelKey: "nav.reviews",
    icon: gitPullRequestIcon,
  },
  {
    path: "/org",
    labelKey: "nav.org",
    icon: buildingCommunityIcon,
  },
  {
    path: "/automations",
    labelKey: "nav.automations",
    icon: boltIcon,
  },
  {
    path: memoryPath,
    labelKey: "memoryPage.nav",
    icon: brainIcon,
  },
  {
    path: pluginsPath,
    labelKey: "nav.plugins",
    icon: puzzleIcon,
  },
  {
    path: appsPath,
    labelKey: "appsPage.nav",
    icon: appsIcon,
  },
];

// 设置不是页面：齿轮打开浮在当前页面上的设置对话框（stores/settings-dialog-store），
// 所以它没有 path，也就不进 getKnownPaths / lastPath / 面包屑。
export const settingsNavItem: NavItem = {
  labelKey: "nav.settings",
  icon: settingsIcon,
};

export const pageBreadcrumbKeys: Record<string, string> = {
  "/chat": "nav.chat",
  "/automations": "nav.automations",
  "/issues": "nav.issues",
  "/reviews": "nav.reviews",
  "/org": "nav.org",
  [memoryPath]: "memoryPage.nav",
  [pluginsPath]: "nav.plugins",
  [appsPath]: "appsPage.nav",
};

/** 解析页面路径对应的顶栏面包屑文案键（支持 `/reviews/:id`、`/plugins/<syncId>` 等子路由）。 */
export function getPageBreadcrumbKey(pathname: string): string | undefined {
  if (pathname in pageBreadcrumbKeys) {
    return pageBreadcrumbKeys[pathname];
  }
  for (const [path, key] of Object.entries(pageBreadcrumbKeys)) {
    if (pathname.startsWith(`${path}/`)) {
      return key;
    }
  }
  return undefined;
}

export const lastPathStorageKey = "agentre.lastPath";

export const defaultPath = "/chat";

export function getKnownPaths(): Set<string> {
  const paths = new Set<string>();
  for (const item of navItems) {
    if (item.path) {
      paths.add(item.path);
    }
  }
  return paths;
}

export function isKnownPath(path: string | null): path is string {
  return typeof path === "string" && getKnownPaths().has(path);
}

export function readStoredLastPath(): string | null {
  const storage = getBrowserStorage();

  if (typeof storage?.getItem !== "function") {
    return null;
  }

  try {
    const value = storage.getItem(lastPathStorageKey);
    const resolved = value ? (LEGACY_PATH_REDIRECTS[value] ?? value) : null;

    return isKnownPath(resolved) ? resolved : null;
  } catch {
    return null;
  }
}

export function writeStoredLastPath(path: string) {
  const storage = getBrowserStorage();

  if (typeof storage?.setItem !== "function" || !isKnownPath(path)) {
    return;
  }

  try {
    storage.setItem(lastPathStorageKey, path);
  } catch {
    // Some embedded previews may block localStorage.
  }
}

export function getInitialPath(): string {
  return readStoredLastPath() ?? defaultPath;
}

export function isNavItemActive(
  pathname: string,
  itemPath: string | undefined,
) {
  if (!itemPath) {
    return false;
  }

  return pathname === itemPath || pathname.startsWith(`${itemPath}/`);
}

// ── 记忆页的选中项 ──────────────────────────────────────────────────────
//
// 记忆页右侧显示什么由 query 决定，不放组件状态：左列点一下与别处的深链
// （agent / 部门 / 项目页上的「记忆 N 条」）走同一条路，前进后退也还在原处。
//
//   /memory?owner=global            全局
//   /memory?owner=<kind>:<id>       kind ∈ department | agent | project，id > 0
//   /memory?view=recent             最近变更
//
// 没有参数或参数不合法时落到全局。

export type MemorySelection =
  | { view: "owner"; owner: MemoryOwnerRef }
  | { view: "recent" };

const MEMORY_OWNER_KINDS: readonly MemoryOwnerKind[] = [
  "department",
  "agent",
  "project",
];

const GLOBAL_SELECTION: MemorySelection = {
  view: "owner",
  owner: { kind: "global", id: 0 },
};

/** 选中某个归属的记忆页链接。 */
export function memoryOwnerPath(owner: MemoryOwnerRef): string {
  return owner.kind === "global"
    ? `${memoryPath}?owner=global`
    : `${memoryPath}?owner=${owner.kind}:${owner.id}`;
}

/** 记忆页「最近变更」的链接。 */
export function memoryRecentPath(): string {
  return `${memoryPath}?view=recent`;
}

/** 读回 `memoryOwnerPath` / `memoryRecentPath` 写下的选中项（入参是 location.search）。 */
export function parseMemorySelection(search: string): MemorySelection {
  const params = new URLSearchParams(search);
  if (params.get("view") === "recent") return { view: "recent" };
  const raw = params.get("owner");
  if (!raw || raw === "global") return GLOBAL_SELECTION;
  const match = /^([a-z]+):(\d+)$/.exec(raw);
  if (!match) return GLOBAL_SELECTION;
  const kind = match[1] as MemoryOwnerKind;
  const id = Number(match[2]);
  if (!MEMORY_OWNER_KINDS.includes(kind) || !(id > 0)) return GLOBAL_SELECTION;
  return { view: "owner", owner: { kind, id } };
}
