import "@testing-library/jest-dom/vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EngineProfilesPanel } from "./engine-profiles";
import type { EngineProfileView, EngineSettingsPorts } from "./ports";

// 规格 2026-12-18「新建默认值」：新建出来的配置默认跳过审批；编辑既有配置一律显示原值。

function profile(over: Partial<EngineProfileView>): EngineProfileView {
  return {
    id: 1,
    syncId: "ep-1",
    name: "Mine",
    type: "claudecode",
    llmProviderKey: "",
    llmModelKey: "",
    agentCount: 0,
    isAccountDefault: true,
    ...over,
  };
}

function ports(existing: EngineProfileView = profile({})) {
  const createEngineProfile = vi.fn(async () => profile({ id: 2 }));
  const updateEngineProfile = vi.fn(async () => existing);
  return {
    createEngineProfile,
    updateEngineProfile,
    listEngineProfiles: vi.fn().mockResolvedValue([existing]),
    listProviders: vi.fn().mockResolvedValue([]),
    listModels: vi.fn().mockResolvedValue([]),
    hasLocalDevice: true,
    canEditEnvJSON: true,
    supportedBackendTypes: ["piagent", "claudecode", "codex"],
    engineProfiles: {
      references: vi.fn().mockResolvedValue({ agents: [], departments: [] }),
      setAccountDefault: vi.fn(),
      deviceStatus: vi.fn().mockResolvedValue([]),
    },
  } as unknown as EngineSettingsPorts & {
    createEngineProfile: ReturnType<typeof vi.fn>;
    updateEngineProfile: ReturnType<typeof vi.fn>;
  };
}

async function openCreate(p: EngineSettingsPorts) {
  render(<EngineProfilesPanel ports={p} createRequest={1} />);
  const dialog = await screen.findByRole("dialog", {
    name: "New Engine Profile",
  });
  const pick = (name: RegExp) =>
    userEvent.click(within(dialog).getByRole("radio", { name }));
  const save = () =>
    userEvent.click(within(dialog).getByRole("button", { name: "Save" }));
  return { dialog, pick, save };
}

describe("new engine profile defaults", () => {
  it("Given a new Claude Code profile, When saved untouched, Then it skips approvals and carries IS_SANDBOX=1", async () => {
    const p = ports();
    const { pick, save } = await openCreate(p);
    await pick(/Claude Code CLI/);
    await save();

    await waitFor(() => expect(p.createEngineProfile).toHaveBeenCalled());
    expect(p.createEngineProfile.mock.calls[0][0]).toMatchObject({
      type: "claudecode",
      defaultPermissionMode: "bypassPermissions",
      envJson: '{"IS_SANDBOX":"1"}',
      sandbox: "",
      approval: "",
    });
  });

  it("Given the user went through Claude Code first, When they switch to Codex and save, Then only the Codex defaults are written", async () => {
    const p = ports();
    const { pick, save } = await openCreate(p);
    await pick(/Claude Code CLI/);
    await pick(/Codex CLI/);
    await save();

    await waitFor(() => expect(p.createEngineProfile).toHaveBeenCalled());
    expect(p.createEngineProfile.mock.calls[0][0]).toMatchObject({
      type: "codex",
      sandbox: "danger-full-access",
      approval: "never",
      defaultPermissionMode: "",
      envJson: "{}",
    });
  });

  it("Given an existing Claude Code profile with nothing configured, When it is edited, Then the stored blanks stay blank", async () => {
    const existing = profile({ defaultPermissionMode: "", envJson: "{}" });
    const p = ports(existing);
    render(<EngineProfilesPanel ports={p} />);
    await userEvent.click(await screen.findByRole("button", { name: /^Edit/ }));
    const dialog = await screen.findByRole("dialog", {
      name: "Edit Engine Profile",
    });
    const name = within(dialog).getByDisplayValue("Mine");
    await userEvent.type(name, "!");
    await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(p.updateEngineProfile).toHaveBeenCalled());
    expect(p.updateEngineProfile.mock.calls[0][1]).toMatchObject({
      name: "Mine!",
      defaultPermissionMode: "",
      envJson: "{}",
      changedFields: ["name"],
    });
  });
});
