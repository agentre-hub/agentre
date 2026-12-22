import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { ModelTargetPicker } from "./index";
import type { CliModelPickerState } from "./cli-models";

function renderPicker(state: Partial<CliModelPickerState>) {
  const onRefresh = vi.fn();
  render(
    <ModelTargetPicker
      scenario="chat"
      backendType="claudecode"
      selected={null}
      onChange={vi.fn()}
      catalog={[]}
      openOnMount
      cliModels={{ models: [], onChange: vi.fn(), onRefresh, ...state }}
    />,
  );
  return { onRefresh };
}

describe("ModelTargetPicker · CLI 模型读不出来", () => {
  it.each([
    [
      'exec: "claude": executable file not found in $PATH',
      "Claude Code wasn't found on this device.",
    ],
    ["context deadline exceeded", "Claude Code didn't respond in time."],
    [
      "claude: Not logged in · Please run /login",
      "Claude Code isn't signed in, or the sign-in has expired.",
    ],
    ["unexpected frame", "Couldn't read the models from Claude Code."],
  ])(
    "Given the raw error %s, Then the alert states the fact, folds the raw text away and offers Retry",
    async (raw, sentence) => {
      const { onRefresh } = renderPicker({ error: raw });
      const alert = screen.getByRole("alert");
      expect(within(alert).getByText(sentence)).toBeInTheDocument();
      expect(
        within(alert).getByText(raw).closest("details"),
      ).not.toHaveAttribute("open");
      await userEvent.click(
        within(alert).getByRole("button", { name: "Retry" }),
      );
      expect(onRefresh).toHaveBeenCalledOnce();
    },
  );

  // 本机与远端 agentred 的两种原文。
  it.each([
    "CLI model discovery is not supported for this backend yet",
    'CLI model discovery is not supported for backend "hermes"',
  ])(
    "Given the backend cannot list models (%s), Then it says so without offering a retry that cannot help",
    (raw) => {
      renderPicker({ error: raw });
      expect(
        screen.getByText(
          "Claude Code can't list its models. Enter a model ID below.",
        ),
      ).toBeInTheDocument();
      expect(screen.queryByText(raw)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
      expect(
        screen.queryByRole("button", { name: "Refresh CLI models" }),
      ).toBeNull();
      expect(
        screen.getByRole("textbox", { name: "Enter another model ID" }),
      ).toBeInTheDocument();
    },
  );

  it("Given the catalog is simply not readable yet, Then the notice is shown as is, not as a failure to retry", () => {
    renderPicker({ notice: "Save this engine profile first" });
    expect(
      screen.getByText("Save this engine profile first"),
    ).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("Given switching the CLI model failed, Then the note states it and folds the raw text away", () => {
    renderPicker({ switchError: "model opus not found" });
    expect(screen.getByText("Switch did not take effect")).toBeInTheDocument();
    expect(
      screen.getByText("model opus not found").closest("details"),
    ).not.toHaveAttribute("open");
  });
});
