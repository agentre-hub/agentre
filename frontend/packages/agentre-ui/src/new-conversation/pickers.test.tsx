import "@testing-library/jest-dom/vitest";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "i18next";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  AgentPickerChip,
  ProjectPickerChip,
  type NewConversationAgent,
  type NewConversationProject,
} from "./index";

const AGENTS: NewConversationAgent[] = [
  { id: "a", name: "Alpha", color: "agent-1", available: true },
  {
    id: "u",
    name: "Unavailable",
    available: false,
    reason: "No engine profile",
  },
  { id: "b", name: "Bravo", color: "agent-2", available: true },
  { id: "c", name: "Charlie", color: "agent-3", available: true },
];

const PROJECTS: NewConversationProject[] = [
  { id: "p1", name: "Shop", color: "agent-1", depth: 2 },
  { id: "p2", name: "Infra", depth: 0 },
];

beforeEach(async () => {
  if (i18n.language !== "en") await i18n.changeLanguage("en");
});

describe("AgentPickerChip", () => {
  it("Given an agent was just picked, When the user is already typing in the editor by the time the list is gone, Then focus stays in the editor", async () => {
    const user = userEvent.setup();
    render(
      <>
        <AgentPickerChip agents={AGENTS} value="a" onPick={vi.fn()} />
        <textarea aria-label="Message" />
      </>,
    );
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    // 列表收起与「还焦点」之间隔着退场动画；人在这段时间里已经点进输入框。
    fireEvent.click(await screen.findByRole("option", { name: /Bravo/ }));
    const editor = screen.getByRole("textbox", { name: "Message" });
    editor.focus();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(editor).toHaveFocus();
  });

  it("Given the list is open, When the user clicks into the editor, Then focus lands and stays there", async () => {
    const user = userEvent.setup();
    render(
      <>
        <AgentPickerChip agents={AGENTS} value="a" onPick={vi.fn()} />
        <textarea aria-label="Message" />
      </>,
    );
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    await screen.findByRole("listbox", { name: "Choose an agent" });
    const editor = screen.getByRole("textbox", { name: "Message" });
    await user.click(editor);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    expect(editor).toHaveFocus();
  });

  it("Given a selected agent, When rendered, Then the chip names it and the popover orders available members first, then other available agents, then unavailable agents with their reasons and a configure button", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    const onConfigure = vi.fn();
    render(
      <AgentPickerChip
        agents={AGENTS}
        value="a"
        onPick={onPick}
        memberIds={["c", "b"]}
        onConfigure={onConfigure}
      />,
    );

    const chip = screen.getByRole("button", { name: "Agent: Alpha" });
    expect(chip).toHaveTextContent("Alpha");
    await user.click(chip);

    const listbox = await screen.findByRole("listbox", {
      name: "Choose an agent",
    });
    expect(screen.getByRole("combobox")).toHaveAttribute(
      "placeholder",
      "Search agents",
    );
    const options = within(listbox).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      expect.stringContaining("Charlie"),
      expect.stringContaining("Bravo"),
      expect.stringContaining("Alpha"),
      expect.stringContaining("Unavailable"),
    ]);

    const unavailable = options[3];
    expect(unavailable).toHaveAttribute("aria-disabled", "true");
    expect(unavailable).toHaveTextContent("No engine profile");
    expect(unavailable).toHaveAttribute("aria-selected", "false");
    await user.click(unavailable);
    expect(onPick).not.toHaveBeenCalled();

    await user.click(
      within(unavailable).getByRole("button", { name: "Configure" }),
    );
    expect(onConfigure).toHaveBeenCalledWith("u");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("Given search text, Then it filters by name and shows no-match copy when nothing matches", async () => {
    const user = userEvent.setup();
    render(<AgentPickerChip agents={AGENTS} value="a" onPick={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    const search = screen.getByRole("combobox");
    await user.type(search, "bra");
    expect(
      within(screen.getByRole("listbox"))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual([expect.stringContaining("Bravo")]);

    await user.clear(search);
    await user.type(search, "zzz");
    expect(screen.getAllByText("No matches")).toHaveLength(1);
    expect(screen.queryByRole("option")).toBeNull();
  });

  it("Given the popover is open, Then arrow keys move through options, Enter picks, Escape closes and focus returns to the chip", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(<AgentPickerChip agents={AGENTS} value="a" onPick={onPick} />);
    const chip = screen.getByRole("button", { name: "Agent: Alpha" });
    await user.click(chip);

    await user.keyboard("{ArrowDown}");
    await user.keyboard("{Enter}");
    expect(onPick).toHaveBeenCalledWith("b");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(document.activeElement).toBe(chip);

    await user.click(chip);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(document.activeElement).toBe(chip);
  });

  it("Given loading, Then skeleton rows are shown; Given failed, Then a retry is offered and no empty-list copy appears", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    const { rerender, container } = render(
      <AgentPickerChip
        agents={[]}
        value="a"
        state="loading"
        onPick={vi.fn()}
      />,
    );
    await user.click(container.querySelector("button")!);
    expect(screen.queryByRole("option")).toBeNull();
    expect(screen.queryByText("No matches")).toBeNull();
    expect(
      container.ownerDocument.querySelectorAll(".animate-pulse").length,
    ).toBeGreaterThan(0);
    expect(screen.getByRole("listbox")).toHaveAttribute("aria-busy", "true");

    rerender(
      <AgentPickerChip
        agents={[]}
        value="a"
        state="failed"
        onRetry={onRetry}
        onPick={vi.fn()}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalled();
    expect(screen.getByText("Couldn't load agents")).toBeInTheDocument();
    expect(screen.queryByText("No matches")).toBeNull();
  });

  it("Given disabled, Then the chip cannot open; Given touch, Then the chip and options reach 44px", async () => {
    const user = userEvent.setup();
    const { rerender, container } = render(
      <AgentPickerChip agents={AGENTS} value="a" disabled onPick={vi.fn()} />,
    );
    const disabled = screen.getByRole("button", { name: "Agent: Alpha" });
    expect(disabled).toBeDisabled();
    await user.click(disabled);
    expect(screen.queryByRole("listbox")).toBeNull();

    rerender(
      <AgentPickerChip agents={AGENTS} value="a" touch onPick={vi.fn()} />,
    );
    const chip = screen.getByRole("button", { name: "Agent: Alpha" });
    expect(chip).toHaveClass("min-h-11");
    await user.click(chip);
    expect(
      screen.getByRole("combobox").closest('[data-slot="search-input"]'),
    ).toHaveClass("min-h-11");
    for (const option of within(
      await screen.findByRole("listbox"),
    ).getAllByRole("option")) {
      expect(option).toHaveClass("min-h-11");
    }
    expect(container).toBeInTheDocument();
  });

  it("Given zh-CN, Then the chip aria-label uses the specified Chinese copy", async () => {
    await i18n.changeLanguage("zh-CN");
    render(<AgentPickerChip agents={[AGENTS[0]]} value="a" onPick={vi.fn()} />);
    expect(
      screen.getByRole("button", { name: "Agent：Alpha" }),
    ).toBeInTheDocument();
  });
});

describe("ProjectPickerChip", () => {
  it("Given projects, When opened, Then no-project is first, project order and depth indentation follow the props", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(<ProjectPickerChip projects={PROJECTS} value="" onPick={onPick} />);
    const chip = screen.getByRole("button", { name: "Project: No project" });
    expect(chip).toHaveTextContent("No project");
    await user.click(chip);

    const listbox = await screen.findByRole("listbox", {
      name: "Choose a project",
    });
    expect(screen.getByRole("combobox")).toHaveAttribute(
      "placeholder",
      "Search projects",
    );
    const options = within(listbox).getAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      expect.stringContaining("No project"),
      expect.stringContaining("Shop"),
      expect.stringContaining("Infra"),
    ]);
    expect(options[1].getAttribute("style")).toContain("padding-left");
    const shopPad = parseFloat(
      (options[1] as HTMLElement).style.paddingLeft || "0",
    );
    const infraPad = parseFloat(
      (options[2] as HTMLElement).style.paddingLeft || "0",
    );
    expect(shopPad).toBeGreaterThan(infraPad);

    await user.click(options[1]);
    expect(onPick).toHaveBeenCalledWith("p1");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("Given a new-project callback, Then the bottom row creates a project; searching filters including the no-project row", async () => {
    const user = userEvent.setup();
    const onCreate = vi.fn();
    render(
      <ProjectPickerChip
        projects={PROJECTS}
        value="p1"
        onPick={vi.fn()}
        onCreate={onCreate}
      />,
    );
    await user.click(screen.getByRole("button", { name: "Project: Shop" }));
    const search = screen.getByRole("combobox");
    await user.type(search, "infra");
    expect(
      within(screen.getByRole("listbox"))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual([expect.stringContaining("Infra")]);

    await user.clear(search);
    await user.type(search, "no project");
    expect(
      within(screen.getByRole("listbox"))
        .getAllByRole("option")
        .map((o) => o.textContent),
    ).toEqual([expect.stringContaining("No project")]);

    await user.clear(search);
    await user.type(search, "zzz");
    expect(screen.getByText("No matches")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "New project" }));
    expect(onCreate).toHaveBeenCalled();
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("Given keyboard navigation, Then arrows and Enter pick, Escape closes and focus returns to the chip", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(<ProjectPickerChip projects={PROJECTS} value="" onPick={onPick} />);
    const chip = screen.getByRole("button", { name: "Project: No project" });
    await user.click(chip);
    await user.keyboard("{ArrowDown}");
    await user.keyboard("{Enter}");
    expect(onPick).toHaveBeenCalledWith("p1");
    expect(document.activeElement).toBe(chip);

    await user.click(chip);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("listbox")).toBeNull();
    expect(document.activeElement).toBe(chip);
  });

  it("Given loading and failed states, Then skeletons or a retry are shown without empty-list copy", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    const { rerender } = render(
      <ProjectPickerChip
        projects={[]}
        value=""
        state="loading"
        onPick={vi.fn()}
      />,
    );
    await user.click(
      screen.getByRole("button", { name: "Project: No project" }),
    );
    expect(screen.queryByRole("option")).toBeNull();
    expect(screen.queryByText("No matches")).toBeNull();
    expect(screen.getByRole("listbox")).toHaveAttribute("aria-busy", "true");

    rerender(
      <ProjectPickerChip
        projects={[]}
        value=""
        state="failed"
        onRetry={onRetry}
        onPick={vi.fn()}
      />,
    );
    expect(screen.getByText("Couldn't load projects")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalled();
    expect(screen.queryByText("No matches")).toBeNull();
  });

  it("Given touch, Then option rows reach 44px", async () => {
    const user = userEvent.setup();
    render(
      <ProjectPickerChip projects={PROJECTS} value="" touch onPick={vi.fn()} />,
    );
    const chip = screen.getByRole("button", { name: "Project: No project" });
    expect(chip).toHaveClass("min-h-11");
    await user.click(chip);
    expect(
      screen.getByRole("combobox").closest('[data-slot="search-input"]'),
    ).toHaveClass("min-h-11");
    for (const option of within(
      await screen.findByRole("listbox"),
    ).getAllByRole("option")) {
      expect(option).toHaveClass("min-h-11");
    }
  });
});

describe("picker keyboard details", () => {
  it("Given an IME is composing, When Enter confirms the word, Then nothing is picked", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(<AgentPickerChip agents={AGENTS} value="a" onPick={onPick} />);
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    const input = await screen.findByRole("combobox");
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    // WebKit 在选词结束后才发这一下回车：isComposing 已是 false，只剩 keyCode 229。
    fireEvent.keyDown(input, { key: "Enter", keyCode: 229 });
    expect(onPick).not.toHaveBeenCalled();
    expect(screen.getByRole("listbox")).toBeInTheDocument();
  });

  it("Given the list is open, When the arrow keys move, Then the focused input names the active option and it is scrolled into view", async () => {
    const user = userEvent.setup();
    const scrolled: string[] = [];
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = function (this: Element) {
      scrolled.push(this.id);
    };
    try {
      render(<AgentPickerChip agents={AGENTS} value="a" onPick={vi.fn()} />);
      await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
      const input = await screen.findByRole("combobox");
      expect(input).toHaveFocus();
      await user.keyboard("{ArrowDown}");
      const active = screen.getByRole("option", { name: /Bravo/ });
      expect(input).toHaveAttribute("aria-activedescendant", active.id);
      expect(input).toHaveAttribute(
        "aria-controls",
        screen.getByRole("listbox").id,
      );
      expect(scrolled).toContain(active.id);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });

  it("Given the chip sits inside a form that listens for keys, When keys are pressed in the popover, Then the form does not hear them", async () => {
    const user = userEvent.setup();
    const onKeyDown = vi.fn();
    render(
      <form onKeyDown={onKeyDown}>
        <AgentPickerChip agents={AGENTS} value="a" onPick={vi.fn()} />
      </form>,
    );
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    await screen.findByRole("combobox");
    onKeyDown.mockClear();
    await user.keyboard("x{ArrowDown}");
    expect(onKeyDown).not.toHaveBeenCalled();
  });
});

describe("presentation=sheet", () => {
  it("Given the agent chip, When tapped, Then the list comes from the bottom without raising the keyboard, and a pick applies and closes it", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <AgentPickerChip
        agents={AGENTS}
        value="a"
        onPick={onPick}
        presentation="sheet"
        touch
      />,
    );
    await user.click(screen.getByRole("button", { name: "Agent: Alpha" }));
    const sheet = await screen.findByRole("dialog", {
      name: "Choose an agent",
    });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(within(sheet).getByRole("combobox")).not.toHaveFocus();
    expect(
      within(sheet).getByRole("option", { name: /Alpha/ }),
    ).toHaveAttribute("aria-selected", "true");
    expect(sheet).toHaveTextContent("No engine profile");

    await user.click(within(sheet).getByRole("option", { name: /Bravo/ }));
    expect(onPick).toHaveBeenCalledWith("b");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("Given the project sheet, When it is dismissed, Then nothing changes", async () => {
    const user = userEvent.setup();
    const onPick = vi.fn();
    render(
      <ProjectPickerChip
        projects={PROJECTS}
        value="p1"
        onPick={onPick}
        presentation="sheet"
        touch
      />,
    );
    await user.click(screen.getByRole("button", { name: "Project: Shop" }));
    await screen.findByRole("dialog", { name: "Choose a project" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(onPick).not.toHaveBeenCalled();
  });

  it("Given the list could not be read, When the sheet opens, Then it says so and offers Retry", async () => {
    const user = userEvent.setup();
    const onRetry = vi.fn();
    render(
      <AgentPickerChip
        agents={[]}
        value=""
        onPick={vi.fn()}
        state="failed"
        onRetry={onRetry}
        presentation="sheet"
        touch
      />,
    );
    await user.click(screen.getByRole("button", { name: "Agent: Agent" }));
    const sheet = await screen.findByRole("dialog");
    expect(sheet).toHaveTextContent("Couldn't load agents");
    await user.click(within(sheet).getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalled();
  });
});
