import { act, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useChatActions } from "./use-chat-actions";

const send = vi.hoisted(() => vi.fn());
vi.mock("../../../../wailsjs/go/app/App", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  SendChatMessage: send,
}));

describe("useChatActions · newSessionCwd", () => {
  it("Given a seeded working directory for a new conversation, When sending, Then only the new-session request carries cwd", async () => {
    send.mockReset();
    send.mockResolvedValue({ sessionId: 51 });
    const { result } = renderHook(() =>
      useChatActions({
        sessionId: 0,
        session: null,
        newSessionCwd: "/Users/me/apps/budget-tool",
        messages: [],
        setMessages: vi.fn(),
        reloadSession: vi.fn(),
        openStream: vi.fn(),
        followTranscriptBottom: vi.fn(),
        composerRef: { current: null },
        setSendInFlight: vi.fn(),
        setNotice: vi.fn(),
        streaming: false,
        activeBackendType: "claudecode",
        canSteer: true,
        isModeSwitchable: false,
        permissionModeValue: "",
        supportsImageInput: true,
        supportsCompactRPC: true,
        newSessionTarget: null,
        execDevice: "",
        engineProfileId: 0,
        providerKey: "",
        modelKey: "",
        cliModelMode: "",
        cliModel: "",
        reasoningEffort: "",
        recordDraftTarget: vi.fn(),
        editing: false,
        confirmEdit: vi.fn(),
      }),
    );

    await act(async () => {
      await result.current.doSend(0, 7, { text: "update the chart" });
    });
    expect(send.mock.calls[0][0]).toMatchObject({
      cwd: "/Users/me/apps/budget-tool",
    });

    await act(async () => {
      await result.current.doSend(51, 7, { text: "follow up" });
    });
    expect(send.mock.calls[1][0].cwd).toBeUndefined();
  });

  it("Given an agentred app seed with cwd and execDevice, When sending a new conversation, Then SendChatMessage carries both cwd and execDevice", async () => {
    send.mockReset();
    send.mockResolvedValue({ sessionId: 52 });
    const { result } = renderHook(() =>
      useChatActions({
        sessionId: 0,
        session: null,
        newSessionCwd: "/srv/apps/status-panel",
        messages: [],
        setMessages: vi.fn(),
        reloadSession: vi.fn(),
        openStream: vi.fn(),
        followTranscriptBottom: vi.fn(),
        composerRef: { current: null },
        setSendInFlight: vi.fn(),
        setNotice: vi.fn(),
        streaming: false,
        activeBackendType: "claudecode",
        canSteer: true,
        isModeSwitchable: false,
        permissionModeValue: "",
        supportsImageInput: true,
        supportsCompactRPC: true,
        newSessionTarget: {
          kind: "daemon",
          deviceId: "sha256:agentred-1",
          deviceName: "Dev Box",
        },
        execDevice: "sha256:agentred-1",
        engineProfileId: 0,
        providerKey: "",
        modelKey: "",
        cliModelMode: "",
        cliModel: "",
        reasoningEffort: "",
        recordDraftTarget: vi.fn(),
        editing: false,
        confirmEdit: vi.fn(),
      }),
    );

    await act(async () => {
      await result.current.doSend(0, 7, { text: "fix remote app" });
    });
    expect(send.mock.calls[0][0]).toMatchObject({
      cwd: "/srv/apps/status-panel",
      execDevice: "sha256:agentred-1",
    });
  });
});
