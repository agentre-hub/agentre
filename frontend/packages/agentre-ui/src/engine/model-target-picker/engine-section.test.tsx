import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ModelTargetPicker } from "../../index";
import type { PickerEngineSection } from "../../index";

// 新会话的模型胶囊弹层顶部「引擎配置」一节（规格 2026-11-25「会话」）：默认是成员生效的那
// 份，可为本会话换一份；第一轮发出后锁定，只读显示钉住的那份。

const OPTIONS: PickerEngineSection["options"] = [
  { id: "1", name: "Standard", runtime: "claudecode", detail: "Anthropic" },
  { id: "2", name: "Review", runtime: "codex", detail: "CLI sign-in" },
];

function renderPicker(section: PickerEngineSection) {
  return render(
    <ModelTargetPicker
      scenario="chat"
      aria-label="LLM Provider"
      backendType="claudecode"
      selected={null}
      onChange={vi.fn()}
      catalog={[]}
      engineSection={section}
    />,
  );
}

afterEach(() => {
  window.localStorage.clear();
});

describe("ModelTargetPicker engine section", () => {
  it("Given a draft session, When the popover opens, Then the engine section lists every profile with the member default marked and picking one hands its id to the host", async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    renderPicker({
      options: OPTIONS,
      selectedId: "1",
      memberDefaultId: "1",
      onSelect,
    });

    await user.click(screen.getByRole("button", { name: "LLM Provider" }));
    const group = await screen.findByRole("radiogroup", {
      name: "Engine profile",
    });
    const radios = within(group).getAllByRole("radio");
    expect(radios).toHaveLength(2);
    expect(radios[0]).toHaveAttribute("aria-checked", "true");
    expect(radios[0]).toHaveTextContent("Member default");
    expect(radios[1]).toHaveTextContent("Review");
    expect(radios[1]).not.toHaveTextContent("Member default");

    await user.click(radios[1]);
    expect(onSelect).toHaveBeenCalledWith("2");
  });

  it("Given the first turn has been sent, When the popover opens, Then only the pinned profile is shown, read-only, with the lock hint", async () => {
    const user = userEvent.setup();
    renderPicker({ options: OPTIONS, selectedId: "2", locked: true });

    await user.click(screen.getByRole("button", { name: "LLM Provider" }));
    const section = await screen.findByTestId("picker-engine-section");
    expect(within(section).queryByRole("radio")).toBeNull();
    expect(section).toHaveTextContent("Review");
    expect(section).not.toHaveTextContent("Standard");
    expect(section).toHaveTextContent("Fixed after the first turn");
  });

  it("Given no engine section, When the popover opens, Then nothing about engine profiles is drawn", async () => {
    const user = userEvent.setup();
    render(
      <ModelTargetPicker
        scenario="chat"
        aria-label="LLM Provider"
        backendType="claudecode"
        selected={null}
        onChange={vi.fn()}
        catalog={[]}
      />,
    );
    await user.click(screen.getByRole("button", { name: "LLM Provider" }));
    await screen.findByPlaceholderText("Search providers or models…");
    expect(screen.queryByTestId("picker-engine-section")).toBeNull();
  });
});
