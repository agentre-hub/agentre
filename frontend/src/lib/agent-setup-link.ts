// 「Agent 缺配置」去哪修：一律落到组织架构，并带上落点意图（路由 state）。
//
// 各入口共用这一处（规格 2026-11-05 S2）：不能对话引导弹窗、新会话无处可跑时的
// 「改在哪跑」、新建对话页的 Agent 列表。组织页读意图走 readOrgLinkState，契约因此只写在这里。
import type { NavigateFunction } from "react-router-dom";

/** 组织页记住选中行的键（org/use-org-index-view.ts 读写同一个）。 */
export const ORG_SELECTED_STORAGE_KEY = "agentre.orgTree.selected";

const NEEDS_SETUP_FILTER = "needs-setup";

export type OrgLinkSelection = { kind: "agent" | "department"; id: number };

export type OrgLinkState = {
  orgSelection?: OrgLinkSelection;
  orgFilter?: typeof NEEDS_SETUP_FILTER;
};

/** 直达某个 Agent：组织页挂载前先写选中键，已挂载时靠 state 里的 orgSelection。 */
export function openAgentSetup(navigate: NavigateFunction, agentId: number) {
  const orgSelection: OrgLinkSelection = { kind: "agent", id: agentId };
  localStorage.setItem(ORG_SELECTED_STORAGE_KEY, JSON.stringify(orgSelection));
  navigate("/org", { state: { orgSelection } satisfies OrgLinkState });
}

export function readOrgLinkState(state: unknown): {
  selection: OrgLinkSelection | null;
  needsSetup: boolean;
} {
  const link = (state ?? {}) as OrgLinkState;
  const selection = link.orgSelection;
  return {
    selection: selection?.kind && selection.id > 0 ? selection : null,
    needsSetup: link.orgFilter === NEEDS_SETUP_FILTER,
  };
}
