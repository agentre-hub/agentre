// 打开新建对话页：入口点名了什么就带上什么，其余按初始选择规则补齐（规格
// 2026-12-23-home-redesign「初始选择」）。名单还没到、或要看项目成员才能定 Agent 时，
// 标签照样先开，由标签宿主补上。
import { loadRecentCombos } from "@agentre-hub/agentre-ui";

import {
  getProjectTreeSnapshot,
  isProjectTreeCacheLoaded,
  projectTreeUnreadable,
} from "@/hooks/use-project-tree";
import {
  needsProjectMembers,
  newConversationAgents,
  newConversationProjects,
  pickNewConversation,
  type NewConversationEntry,
} from "@/lib/new-conversation";

import { useChatAgentsStore } from "./chat-agents-store";
import { useChatTabsStore } from "./chat-tabs-store";

export function openNewConversation(entry: NewConversationEntry = {}): void {
  const recents = loadRecentCombos();
  const agents = newConversationAgents(useChatAgentsStore.getState().agents);
  const ready =
    agents.length > 0 &&
    isProjectTreeCacheLoaded() &&
    !needsProjectMembers(entry, recents, agents);
  const picked = ready
    ? pickNewConversation({
        entry,
        recents,
        agents,
        projects: newConversationProjects(getProjectTreeSnapshot()),
        projectsUnreadable: projectTreeUnreadable(),
      })
    : null;
  useChatTabsStore
    .getState()
    .openNewSession(
      picked?.projectId ?? entry.projectId ?? 0,
      picked?.agentId ?? entry.agentId ?? 0,
      "",
      undefined,
      picked ? undefined : entry,
    );
}
