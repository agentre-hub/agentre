import { describe, expect, it } from "vitest";

import type { RecentCombo } from "./recents";
import {
  resolveInitialSelection,
  visibleRecentCombos,
  type NewConversationAgent,
  type NewConversationProject,
} from "./selection";

const AGENTS: NewConversationAgent[] = [
  { id: "a", name: "Alpha", available: true },
  { id: "b", name: "Bravo", available: true },
  { id: "c", name: "Charlie", available: true },
  { id: "u", name: "Unavailable", available: false, reason: "没有引擎配置" },
];

const PROJECTS: NewConversationProject[] = [
  { id: "p1", name: "Shop", memberIds: ["u", "b", "c"] },
  { id: "p2", name: "Infra", memberIds: ["u", "c"] },
];

describe("resolveInitialSelection", () => {
  it("Given an entry specifying both dimensions, When both exist, Then both are used (even an unavailable agent named by the entry)", () => {
    expect(
      resolveInitialSelection({
        entry: { agentId: "u", projectId: "p2" },
        recents: [],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "u", projectId: "p2" });
  });

  it("Given an entry specifying only an agent, When recents has a newer combo for that agent, Then its still-existing project is used", () => {
    expect(
      resolveInitialSelection({
        entry: { agentId: "b" },
        recents: [
          { agentId: "a", projectId: "p1" },
          { agentId: "b", projectId: "p2" },
          { agentId: "b", projectId: "p1" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "b", projectId: "p2" });
  });

  it("Given a fixed agent whose last recorded project was deleted, Then the project falls back to no project", () => {
    expect(
      resolveInitialSelection({
        entry: { agentId: "b" },
        recents: [
          { agentId: "b", projectId: "gone" },
          { agentId: "b", projectId: "p1" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "b", projectId: "" });
  });

  it("Given an entry specifying only a project, Then it prefers the most recent available agent used with that project", () => {
    expect(
      resolveInitialSelection({
        entry: { projectId: "p1" },
        recents: [
          { agentId: "c", projectId: "p1" },
          { agentId: "b", projectId: "p2" },
          { agentId: "u", projectId: "p1" },
          { agentId: "a", projectId: "p1" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "p1" });
    expect(
      resolveInitialSelection({
        entry: { projectId: "p1" },
        recents: [
          { agentId: "b", projectId: "p2" },
          { agentId: "u", projectId: "p1" },
          { agentId: "a", projectId: "p1" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "a", projectId: "p1" });
  });

  it("Given a fixed project with no usable recent for it, Then it falls through to most recent available agent, then project member, then first available agent", () => {
    expect(
      resolveInitialSelection({
        entry: { projectId: "p2" },
        recents: [
          { agentId: "u", projectId: "p2" },
          { agentId: "a", projectId: "p1" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "a", projectId: "p2" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "p2" },
        recents: [{ agentId: "u", projectId: "p2" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "p2" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "p2" },
        recents: [],
        agents: AGENTS,
        projects: [
          { id: "p2", name: "Infra", memberIds: ["u", "c"] },
          { id: "other", name: "Other", memberIds: ["a"] },
        ],
      }),
    ).toEqual({ agentId: "c", projectId: "p2" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "p2" },
        recents: [],
        agents: AGENTS,
        projects: [{ id: "p2", name: "Infra", memberIds: ["u"] }],
      }),
    ).toEqual({ agentId: "a", projectId: "p2" });
  });

  it("Given a fixed no-project entry, Then it prefers a recent agent used without a project and then any recent available agent", () => {
    expect(
      resolveInitialSelection({
        entry: { projectId: "" },
        recents: [
          { agentId: "c", projectId: "p1" },
          { agentId: "b", projectId: "" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "b", projectId: "" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "" },
        recents: [{ agentId: "c", projectId: "p1" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "" },
        recents: [],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "a", projectId: "" });
  });

  it("Given a deleted entry agent or project, Then that dimension falls through to the next rule", () => {
    expect(
      resolveInitialSelection({
        entry: { agentId: "deleted" },
        recents: [{ agentId: "c", projectId: "p1" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "p1" });

    expect(
      resolveInitialSelection({
        entry: { projectId: "deleted" },
        recents: [{ agentId: "c", projectId: "p1" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "p1" });

    expect(
      resolveInitialSelection({
        entry: { agentId: "b", projectId: "deleted" },
        recents: [
          { agentId: "b", projectId: "p2" },
          { agentId: "b", projectId: "deleted" },
        ],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "b", projectId: "p2" });
  });

  it("Given no entry, When the latest recent combo is valid, Then it is used; when it is unavailable or its project was deleted, it falls back to the first available agent with no project", () => {
    expect(
      resolveInitialSelection({
        recents: [{ agentId: "c", projectId: "p2" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "c", projectId: "p2" });

    expect(
      resolveInitialSelection({
        recents: [{ agentId: "u", projectId: "p1" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "a", projectId: "" });

    expect(
      resolveInitialSelection({
        recents: [{ agentId: "b", projectId: "gone" }],
        agents: AGENTS,
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "a", projectId: "" });

    expect(
      resolveInitialSelection({
        recents: [],
        agents: [AGENTS[3], AGENTS[1]],
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "b", projectId: "" });
  });

  it("Given no available agent, Then it returns null unless the entry names an existing unavailable agent", () => {
    expect(
      resolveInitialSelection({
        recents: [],
        agents: [AGENTS[3]],
        projects: PROJECTS,
      }),
    ).toBeNull();

    expect(
      resolveInitialSelection({
        entry: { projectId: "p1" },
        recents: [],
        agents: [AGENTS[3]],
        projects: PROJECTS,
      }),
    ).toBeNull();

    expect(
      resolveInitialSelection({
        entry: { agentId: "u" },
        recents: [{ agentId: "u", projectId: "p2" }],
        agents: [AGENTS[3]],
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "u", projectId: "p2" });

    expect(
      resolveInitialSelection({
        entry: { agentId: "u" },
        recents: [],
        agents: [AGENTS[3]],
        projects: PROJECTS,
      }),
    ).toEqual({ agentId: "u", projectId: "" });
  });
});

describe("visibleRecentCombos", () => {
  const recents: RecentCombo[] = [
    { agentId: "a", projectId: "p1" },
    { agentId: "u", projectId: "p1" },
    { agentId: "missing", projectId: "p1" },
    { agentId: "b", projectId: "gone" },
    { agentId: "c", projectId: "" },
    { agentId: "b", projectId: "p2" },
    { agentId: "a", projectId: "p2" },
  ];

  it("drops missing/unavailable agents and deleted projects, and keeps at most three by default", () => {
    expect(visibleRecentCombos(recents, AGENTS, PROJECTS)).toEqual([
      { agentId: "a", projectId: "p1" },
      { agentId: "c", projectId: "" },
      { agentId: "b", projectId: "p2" },
    ]);
    expect(visibleRecentCombos(recents, AGENTS, PROJECTS, 1)).toEqual([
      { agentId: "a", projectId: "p1" },
    ]);
    expect(visibleRecentCombos(recents, AGENTS, PROJECTS, 0)).toEqual([]);
    expect(visibleRecentCombos([], AGENTS, PROJECTS)).toEqual([]);
  });
});
