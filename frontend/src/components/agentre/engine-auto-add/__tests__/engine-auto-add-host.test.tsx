import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Toaster, toast } from "sonner";

// 规格 2026-12-18「自动添加 · 桌面端」：启动后账号还没有引擎配置就按本机 CLI 建好；
// 已登录时要等账号历史拉到头，否则会给已有配置的账号再建一套。

const app = vi.hoisted(() => ({
  ListEngineProfiles: vi.fn(),
  CreateEngineProfile: vi.fn(),
  ScanEngineCLIs: vi.fn(),
  SyncStatus: vi.fn(),
  ListChatAgents: vi.fn(),
}));
vi.mock("../../../../../wailsjs/go/app/App", () => app);

import { useChatAgentsStore } from "@/stores/chat-agents-store";
import { useSettingsDialogStore } from "@/stores/settings-dialog-store";
import { SYNC_POLL_MS, EngineAutoAddHost } from "../engine-auto-add-host";
import { useEngineAutoAddStore } from "../engine-auto-add-store";

const found = {
  devices: [
    {
      name: "",
      isLocal: true,
      status: "scanned",
      clis: [{ type: "claudecode", path: "/opt/homebrew/bin/claude" }],
    },
  ],
};

function mount() {
  return render(
    <>
      <Toaster />
      <EngineAutoAddHost />
    </>,
  );
}

beforeEach(() => {
  app.ListEngineProfiles.mockResolvedValue({ items: [] });
  app.CreateEngineProfile.mockImplementation(async (req) => ({
    item: { id: 1, name: req.name, type: req.type, syncId: "s" },
  }));
  app.ScanEngineCLIs.mockResolvedValue(found);
  app.SyncStatus.mockResolvedValue({ enabled: false });
  app.ListChatAgents.mockResolvedValue({ agents: [] });
  useChatAgentsStore.getState().__reset();
  useEngineAutoAddStore.setState({ result: null });
  useSettingsDialogStore.setState({ open: false, page: "appearance" });
});
afterEach(() => {
  toast.dismiss();
  vi.useRealTimers();
  vi.clearAllMocks();
});

describe("EngineAutoAddHost", () => {
  it("Given nobody is signed in and there is no profile, When the app starts, Then the local CLI gets a profile and the toast leads to the page", async () => {
    mount();

    expect(await screen.findByText("Added Claude Code CLI")).toBeVisible();
    expect(app.ScanEngineCLIs).toHaveBeenCalledWith({ localOnly: true });
    expect(app.CreateEngineProfile.mock.calls[0][0]).toMatchObject({
      type: "claudecode",
      defaultPermissionMode: "bypassPermissions",
      envJson: '{"IS_SANDBOX":"1"}',
      // 登录后要靠它认出「没人碰过、可以让位给账号里那份」的配置。
      autoAdded: true,
    });
    expect(useEngineAutoAddStore.getState().result?.added).toEqual([
      "Claude Code CLI",
    ]);

    await userEvent.click(screen.getByRole("button", { name: "View" }));
    expect(useSettingsDialogStore.getState()).toMatchObject({
      open: true,
      page: "engine-profile",
    });
  });

  it("Given an agent had no engine to run on, When the profiles are added, Then the agent list on screen learns it can chat now", async () => {
    // 建好之后再读才读得到账号默认；首页的引导只看这份列表。
    app.ListChatAgents.mockImplementation(async () => ({
      agents: [
        {
          id: 1,
          name: "CEO",
          chattable: app.CreateEngineProfile.mock.calls.length > 0,
          sessions: [],
        },
      ],
    }));
    await useChatAgentsStore.getState().load();
    expect(useChatAgentsStore.getState().agents[0].chattable).toBe(false);

    mount();

    await waitFor(() =>
      expect(useChatAgentsStore.getState().agents[0].chattable).toBe(true),
    );
  });

  it("Given a signed-in account whose history is still arriving, When it has caught up, Then only then is the scan run", async () => {
    vi.useFakeTimers();
    app.SyncStatus.mockResolvedValue({
      enabled: true,
      caughtUp: false,
      lastSuccessAt: 1,
      deferredCount: 0,
    });
    mount();
    await act(() => vi.advanceTimersByTimeAsync(SYNC_POLL_MS * 2));
    expect(app.ScanEngineCLIs).not.toHaveBeenCalled();

    app.SyncStatus.mockResolvedValue({
      enabled: true,
      caughtUp: true,
      deferredCount: 0,
    });
    await act(() => vi.advanceTimersByTimeAsync(SYNC_POLL_MS));
    expect(app.CreateEngineProfile).toHaveBeenCalledTimes(1);
  });

  it("Given some pulled rows could not be applied yet, When caught up, Then it keeps waiting", async () => {
    vi.useFakeTimers();
    app.SyncStatus.mockResolvedValue({
      enabled: true,
      caughtUp: true,
      deferredCount: 2,
    });
    mount();
    await act(() => vi.advanceTimersByTimeAsync(SYNC_POLL_MS * 2));
    expect(app.ScanEngineCLIs).not.toHaveBeenCalled();
  });

  it("Given a profile already exists, When the app starts, Then the sync state is not even polled", async () => {
    vi.useFakeTimers();
    app.ListEngineProfiles.mockResolvedValue({
      items: [{ id: 1, name: "Mine", type: "codex" }],
    });
    mount();
    await act(() => vi.advanceTimersByTimeAsync(SYNC_POLL_MS * 3));
    expect(app.SyncStatus).not.toHaveBeenCalled();
    expect(app.ScanEngineCLIs).not.toHaveBeenCalled();
  });

  it("Given no CLI is installed, When the app starts, Then nothing is shown", async () => {
    app.ScanEngineCLIs.mockResolvedValue({
      devices: [{ ...found.devices[0], clis: [] }],
    });
    mount();
    await waitFor(() => expect(app.ScanEngineCLIs).toHaveBeenCalled());
    await act(async () => {});
    expect(screen.queryByText(/^Added/)).toBeNull();
    expect(useEngineAutoAddStore.getState().result).toBeNull();
  });
});
