import { beforeEach, describe, expect, it, vi } from "vitest";

const tree = vi.hoisted(() => ({ current: [] as unknown[], loaded: true }));
vi.mock("@/hooks/use-project-tree", () => ({
  getProjectTreeSnapshot: () => tree.current,
  isProjectTreeCacheLoaded: () => tree.loaded,
  projectTreeUnreadable: () => false,
}));

import { recordRecentCombo } from "@agentre-hub/agentre-ui";

import { useChatAgentsStore } from "../chat-agents-store";
import { useChatTabsStore } from "../chat-tabs-store";
import { openNewConversation } from "../open-new-conversation";

function seedAgents(
  agents: Array<{ id: number; chattable?: boolean }>,
  loading = false,
) {
  useChatAgentsStore.setState({
    agents: agents.map((a) => ({
      name: `A${a.id}`,
      chattable: true,
      ...a,
    })) as never,
    loading,
    error: null,
  });
}

function opened() {
  const { tabs, activeTabId } = useChatTabsStore.getState();
  return tabs.find((t) => t.id === activeTabId)?.meta;
}

describe("openNewConversation", () => {
  beforeEach(() => {
    localStorage.clear();
    useChatTabsStore.setState({ tabs: [], activeTabId: null });
    tree.loaded = true;
    tree.current = [
      {
        project: { id: 1, name: "web" },
        children: [{ project: { id: 2, name: "api" }, children: [] }],
      },
    ];
    seedAgents([{ id: 5 }, { id: 6 }]);
  });

  it("Given this device last sent with agent 6 in project 2, When nothing is named, Then that pair is used", () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    openNewConversation();
    expect(opened()).toMatchObject({ kind: "new", agentId: 6, projectId: 2 });
  });

  it("Given no history, When nothing is named, Then the first chattable agent opens without a project", () => {
    seedAgents([{ id: 5, chattable: false }, { id: 6 }]);
    openNewConversation();
    expect(opened()).toMatchObject({ agentId: 6, projectId: 0 });
  });

  it("Given the recorded project was deleted, When nothing is named, Then the next rule applies", () => {
    recordRecentCombo({ agentId: "6", projectId: "99" });
    openNewConversation();
    expect(opened()).toMatchObject({ agentId: 5, projectId: 0 });
  });

  it("Given only a project is named, When it opens, Then the project is kept and the agent follows the recent one", () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    openNewConversation({ projectId: 1 });
    expect(opened()).toMatchObject({ agentId: 6, projectId: 1 });
  });

  it("Given no project is named on purpose, When it opens, Then the recent project is not applied", () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    openNewConversation({ projectId: 0 });
    expect(opened()).toMatchObject({ agentId: 6, projectId: 0 });
  });

  it("Given only an agent is named, When it opens, Then the agent is kept and the last used project is filled in", () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    openNewConversation({ agentId: 6 });
    expect(opened()).toMatchObject({ agentId: 6, projectId: 2 });
    openNewConversation({ agentId: 5 });
    expect(opened()).toMatchObject({ agentId: 5, projectId: 2 });
  });

  it("Given a project and a last-used agent that is gone, When it opens, Then the agent is left for the page to pick from the members", () => {
    recordRecentCombo({ agentId: "6", projectId: "2" });
    recordRecentCombo({ agentId: "99", projectId: "2" });
    openNewConversation({ projectId: 1 });
    expect(opened()).toMatchObject({ agentId: 0, projectId: 1 });
  });

  it("Given the agent list has not loaded, When it opens, Then the tab still opens with what is known", () => {
    seedAgents([], true);
    openNewConversation({ projectId: 1 });
    expect(opened()).toMatchObject({ kind: "new", agentId: 0, projectId: 1 });
  });
});
