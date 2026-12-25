import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import {
  RecentComboChips,
  type NewConversationAgent,
  type NewConversationProject,
} from "./index";

const AGENTS: NewConversationAgent[] = [
  { id: "a", name: "Alpha", color: "agent-1", available: true },
  { id: "b", name: "Bravo", available: true },
  { id: "u", name: "Unavailable", available: false },
];

const PROJECTS: NewConversationProject[] = [
  { id: "p1", name: "Shop" },
  { id: "p2", name: "Infra" },
];

describe("RecentComboChips", () => {
  it("Given no combos, Then it renders nothing", () => {
    const { container } = render(
      <RecentComboChips
        combos={[]}
        agents={AGENTS}
        projects={PROJECTS}
        selected={{ agentId: "a", projectId: "p1" }}
        onPick={vi.fn()}
        layout="chips"
      />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("Given only unusable combos, Then it renders nothing", () => {
    const { container } = render(
      <RecentComboChips
        combos={[
          { agentId: "u", projectId: "p1" },
          { agentId: "missing", projectId: "p1" },
          { agentId: "a", projectId: "deleted" },
        ]}
        agents={AGENTS}
        projects={PROJECTS}
        selected={{ agentId: "a", projectId: "p1" }}
        onPick={vi.fn()}
        layout="chips"
      />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("Given chips layout, Then it shows up to three usable combos, marks the selected one and picking reports the combo", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <RecentComboChips
        combos={[
          { agentId: "a", projectId: "p1" },
          { agentId: "u", projectId: "p1" },
          { agentId: "b", projectId: "" },
          { agentId: "a", projectId: "p2" },
          { agentId: "b", projectId: "p1" },
        ]}
        agents={AGENTS}
        projects={PROJECTS}
        selected={{ agentId: "b", projectId: "" }}
        onPick={onPick}
        layout="chips"
      />,
    );

    const buttons = screen.getAllByRole("button");
    expect(buttons).toHaveLength(3);
    expect(buttons[0]).toHaveAttribute("aria-pressed", "false");
    expect(buttons[0]).toHaveTextContent("Alpha · Shop");
    expect(buttons[1]).toHaveAttribute("aria-pressed", "true");
    expect(buttons[1]).toHaveTextContent("Bravo · No project");
    expect(buttons[2]).toHaveTextContent("Alpha · Infra");

    await user.click(buttons[2]);
    expect(onPick).toHaveBeenCalledWith({ agentId: "a", projectId: "p2" });
  });

  it("Given rows layout, Then it renders the heading and a full-width row per combo", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <RecentComboChips
        combos={[
          { agentId: "a", projectId: "p1" },
          { agentId: "b", projectId: "" },
        ]}
        agents={AGENTS}
        projects={PROJECTS}
        selected={{ agentId: "a", projectId: "p1" }}
        onPick={onPick}
        layout="rows"
      />,
    );
    expect(screen.getByText("Recently used")).toBeInTheDocument();
    const rows = screen.getAllByRole("button");
    expect(rows[0]).toHaveAttribute("aria-pressed", "true");
    expect(rows[0]).toHaveTextContent("Alpha");
    expect(rows[0]).toHaveTextContent("Shop");
    expect(rows[1]).toHaveTextContent("Bravo");
    expect(rows[1]).toHaveTextContent("No project");
    await user.click(rows[1]);
    expect(onPick).toHaveBeenCalledWith({ agentId: "b", projectId: "" });
  });

  it("Given disabled, Then combos cannot be picked", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <RecentComboChips
        combos={[{ agentId: "a", projectId: "p1" }]}
        agents={AGENTS}
        projects={PROJECTS}
        selected={{ agentId: "a", projectId: "p1" }}
        onPick={onPick}
        layout="chips"
        disabled
      />,
    );
    const button = screen.getByRole("button");
    expect(button).toBeDisabled();
    await user.click(button);
    expect(onPick).not.toHaveBeenCalled();
  });
});
