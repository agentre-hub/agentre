// 新建对话页的选择项与初始选择（规格 2026-12-23-home-redesign「初始选择」）：把桌面端
// 的 Agent 列表与项目树翻成共享包认识的形状，规则本身在共享包的 resolveInitialSelection。
import {
  resolveInitialSelection,
  type NewConversationAgent,
  type NewConversationProject,
  type RecentCombo,
} from "@agentre-hub/agentre-ui";

import type { app } from "../../wailsjs/go/models";

type AgentRow = {
  id: number;
  name: string;
  avatarColor?: string;
  avatarIcon?: string;
  chattable?: boolean;
};

/** `unavailableReason` 由调用方本地化：不能对话只有「没有引擎配置」这一种原因。 */
export function newConversationAgents(
  agents: readonly AgentRow[],
  unavailableReason = "",
): NewConversationAgent[] {
  return agents.map((agent) => {
    const available = agent.chattable !== false;
    return {
      id: String(agent.id),
      name: agent.name,
      color: agent.avatarColor,
      iconKey: agent.avatarIcon,
      available,
      ...(available ? {} : { reason: unavailableReason }),
    };
  });
}

/** 项目树按左侧列表的顺序拍平，depth 决定缩进。 */
export function newConversationProjects(
  nodes: readonly app.ProjectTreeNode[],
  depth = 0,
): NewConversationProject[] {
  return nodes.flatMap((node) => {
    const project = node.project;
    if (!project) return [];
    return [
      {
        id: String(project.id),
        name: project.name,
        color: project.color,
        icon: project.icon,
        depth,
      },
      ...newConversationProjects(node.children ?? [], depth + 1),
    ];
  });
}

/** 项目 id 在共享包里用空串表示「无项目」，桌面端用 0。 */
export const projectKey = (projectId: number): string =>
  projectId > 0 ? String(projectId) : "";

/** 入口点名的 Agent / 项目；不给 = 没点名，projectId: 0 = 点名「无项目」。 */
export type NewConversationEntry = { agentId?: number; projectId?: number };

export function pickNewConversation(input: {
  entry: NewConversationEntry;
  recents: readonly RecentCombo[];
  agents: readonly NewConversationAgent[];
  projects: readonly NewConversationProject[];
  /** 项目树读不出来：不知道有哪些项目，点名的与上次用的照样算数，不当成已删除。 */
  projectsUnreadable?: boolean;
  /** 点名那个项目的成员；还没取到时不给。 */
  memberIds?: readonly string[];
}): { agentId: number; projectId: number } | null {
  const { entry, memberIds } = input;
  const project =
    entry.projectId === undefined ? undefined : projectKey(entry.projectId);
  const projects = input.projectsUnreadable
    ? [project, input.recents[0]?.projectId].flatMap((id) =>
        id ? [{ id, name: "" }] : [],
      )
    : input.projects;
  const selection = resolveInitialSelection({
    entry: {
      agentId: entry.agentId ? String(entry.agentId) : undefined,
      projectId: project,
    },
    recents: input.recents,
    agents: input.agents,
    projects: memberIds
      ? projects.map((p) => (p.id === project ? { ...p, memberIds } : p))
      : projects,
  });
  return (
    selection && {
      agentId: Number(selection.agentId),
      projectId: Number(selection.projectId || 0),
    }
  );
}

/** 只点名了项目、上次用的 Agent 又不能沿用时，要看项目成员才能定 Agent。 */
export function needsProjectMembers(
  entry: NewConversationEntry,
  recents: readonly RecentCombo[],
  agents: readonly NewConversationAgent[],
): boolean {
  if (entry.agentId || !entry.projectId) return false;
  return !agents.some(
    (agent) => agent.id === recents[0]?.agentId && agent.available,
  );
}
