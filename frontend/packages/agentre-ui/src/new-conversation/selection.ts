import type { RecentCombo } from "./recents";

export type NewConversationAgent = {
  id: string;
  name: string;
  color?: string;
  iconKey?: string;
  available: boolean;
  /** 原因由宿主本地化后递进来。 */
  reason?: string;
};

export type NewConversationProject = {
  id: string;
  name: string;
  color?: string;
  icon?: string;
  depth?: number;
  memberIds?: readonly string[];
};

export type InitialSelectionInput = {
  entry?: { agentId?: string; projectId?: string };
  recents: readonly RecentCombo[];
  agents: readonly NewConversationAgent[];
  projects: readonly NewConversationProject[];
};

function projectExists(
  projectId: string,
  projects: readonly NewConversationProject[],
): boolean {
  return (
    projectId === "" || projects.some((project) => project.id === projectId)
  );
}

function availableAgent(
  agents: readonly NewConversationAgent[],
  agentId: string,
): NewConversationAgent | undefined {
  const agent = agents.find((candidate) => candidate.id === agentId);
  return agent?.available ? agent : undefined;
}

export function resolveInitialSelection(
  input: InitialSelectionInput,
): { agentId: string; projectId: string } | null {
  const { entry, recents, agents, projects } = input;

  const entryAgentId =
    typeof entry?.agentId === "string" && entry.agentId !== ""
      ? entry.agentId
      : undefined;
  const hasEntryProject = entry?.projectId !== undefined;
  const entryProjectId = hasEntryProject ? entry?.projectId : undefined;

  // 入口点名的 Agent 只要还存在就保留（不可用时由页面解释原因）
  const fixedAgent = entryAgentId
    ? agents.find((agent) => agent.id === entryAgentId)
    : undefined;
  const fixedProjectId =
    entryProjectId !== undefined && projectExists(entryProjectId, projects)
      ? entryProjectId
      : undefined;

  if (fixedAgent) {
    if (fixedProjectId !== undefined) {
      return { agentId: fixedAgent.id, projectId: fixedProjectId };
    }
    const matching = recents.find((combo) => combo.agentId === fixedAgent.id);
    const projectId =
      matching && projectExists(matching.projectId, projects)
        ? matching.projectId
        : "";
    return { agentId: fixedAgent.id, projectId };
  }

  if (fixedProjectId !== undefined) {
    // 指定了项目时：最近与该项目的可用 Agent → 最近可用 Agent → 项目成员 → 第一个可用 Agent
    for (const combo of recents) {
      if (combo.projectId !== fixedProjectId) continue;
      const agent = availableAgent(agents, combo.agentId);
      if (agent) return { agentId: agent.id, projectId: fixedProjectId };
    }
    for (const combo of recents) {
      const agent = availableAgent(agents, combo.agentId);
      if (agent) return { agentId: agent.id, projectId: fixedProjectId };
    }
    const project = projects.find(
      (candidate) => candidate.id === fixedProjectId,
    );
    for (const memberId of project?.memberIds ?? []) {
      const agent = availableAgent(agents, memberId);
      if (agent) return { agentId: agent.id, projectId: fixedProjectId };
    }
    const first = agents.find((agent) => agent.available);
    return first ? { agentId: first.id, projectId: fixedProjectId } : null;
  }

  const latest = recents[0];
  if (latest && projectExists(latest.projectId, projects)) {
    const agent = availableAgent(agents, latest.agentId);
    if (agent) return { agentId: agent.id, projectId: latest.projectId };
  }

  const first = agents.find((agent) => agent.available);
  return first ? { agentId: first.id, projectId: "" } : null;
}

export function visibleRecentCombos(
  recents: readonly RecentCombo[],
  agents: readonly NewConversationAgent[],
  projects: readonly NewConversationProject[],
  limit = 3,
): RecentCombo[] {
  if (limit <= 0) return [];
  const out: RecentCombo[] = [];
  for (const combo of recents) {
    if (out.length >= limit) break;
    const agent = agents.find((candidate) => candidate.id === combo.agentId);
    if (!agent?.available) continue;
    if (!projectExists(combo.projectId, projects)) continue;
    out.push(combo);
  }
  return out;
}
