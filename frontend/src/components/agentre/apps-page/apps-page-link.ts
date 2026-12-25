import type { AppDetailTab } from "@agentre-hub/agentre-ui";

/** 打开某个应用时随路由带来的 `location.state`：先停在哪个页签。 */
export type AppsPageLinkState = { appTab: AppDetailTab };

const TABS: readonly AppDetailTab[] = ["view", "settings", "output"];

export function readAppTab(state: unknown): AppDetailTab | undefined {
  const tab = (state as Partial<AppsPageLinkState> | null)?.appTab;
  return TABS.find((known) => known === tab);
}
