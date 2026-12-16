import { renderHook, act } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { TranscriptPorts } from "@agentre-hub/agentre-ui";

vi.mock("../../../../wailsjs/go/app/App", () => ({
  CallPluginPage: vi.fn(),
}));

import { CallPluginPage } from "../../../../wailsjs/go/app/App";
import type { plugin_svc } from "../../../../wailsjs/go/models";
import { useSessionTranscriptPorts } from "./use-session-transcript-ports";

function makeBasePorts(): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval: vi.fn(async () => {}),
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
    openExternalURL: vi.fn(),
    openPluginSettings: vi.fn(),
    loadCardDraft: vi.fn(),
    saveCardDraft: vi.fn(),
    sendCardAnswer: vi.fn(async () => {}),
    fillComposer: vi.fn(),
    callPluginPage: vi.fn(async () => ({ resultJson: {}, isError: false })),
  };
}

describe("useSessionTranscriptPorts", () => {
  beforeEach(() => {
    vi.mocked(CallPluginPage).mockReset();
  });

  it("Given an editable session, When sendCardAnswer and fillComposer are invoked, Then they delegate to the session handlers", async () => {
    const base = makeBasePorts();
    const onSendCardAnswer = vi.fn(async () => {});
    const onFillComposer = vi.fn();

    const { result } = renderHook(() =>
      useSessionTranscriptPorts({
        basePorts: base,
        sessionId: 7,
        conversationId: "conv-7",
        readOnly: false,
        onSendCardAnswer,
        onFillComposer,
      }),
    );

    await result.current.sendCardAnswer?.({
      sessionId: 7,
      digest: "d1",
      index: 0,
      action: "confirm",
      buttonText: "确认",
      values: { tb: 8 },
      text: "存储换算：8 TB",
    });
    expect(onSendCardAnswer).toHaveBeenCalledWith({
      sessionId: 7,
      digest: "d1",
      index: 0,
      action: "confirm",
      buttonText: "确认",
      values: { tb: 8 },
      text: "存储换算：8 TB",
    });

    result.current.fillComposer?.({
      text: "Query result",
      source: "DB",
    });
    expect(onFillComposer).toHaveBeenCalledWith({
      text: "Query result",
      source: "DB",
    });
  });

  it("Given a read-only session, When ports are created, Then sendCardAnswer, fillComposer, and callPluginPage are omitted", () => {
    const base = makeBasePorts();
    const { result } = renderHook(() =>
      useSessionTranscriptPorts({
        basePorts: base,
        sessionId: 7,
        conversationId: "conv-7",
        readOnly: true,
        onSendCardAnswer: vi.fn(async () => {}),
        onFillComposer: vi.fn(),
      }),
    );

    expect(result.current.sendCardAnswer).toBeUndefined();
    expect(result.current.fillComposer).toBeUndefined();
    expect(result.current.callPluginPage).toBeUndefined();
    expect(result.current.openExternalURL).toBe(base.openExternalURL);
    expect(result.current.openPluginSettings).toBe(base.openPluginSettings);
  });

  it("Given an in-flight callPluginPage when the session switches, When the stale response resolves, Then it is ignored instead of returning stale data", async () => {
    let resolveCall!: (value: plugin_svc.CallPluginPageResult) => void;
    vi.mocked(CallPluginPage).mockImplementation(
      () =>
        new Promise<plugin_svc.CallPluginPageResult>((resolve) => {
          resolveCall = resolve;
        }),
    );

    const base = makeBasePorts();
    const { result, rerender } = renderHook(
      ({ sessionId, conversationId }) =>
        useSessionTranscriptPorts({
          basePorts: base,
          sessionId,
          conversationId,
          readOnly: false,
          onSendCardAnswer: vi.fn(async () => {}),
          onFillComposer: vi.fn(),
        }),
      { initialProps: { sessionId: 7, conversationId: "conv-7" } },
    );

    const pending = result.current.callPluginPage!({
      sessionId: 7,
      pluginSyncId: "plg-db",
      callId: "call-1",
      tool: "query",
      arguments: { limit: 10 },
    });

    // 切到另一条会话，旧调用晚到结果应被丢弃。
    rerender({ sessionId: 8, conversationId: "conv-8" });

    act(() => {
      resolveCall({
        resultJson: { content: [{ type: "text", text: "stale" }] },
        isError: false,
      } as unknown as plugin_svc.CallPluginPageResult);
    });

    await expect(pending).rejects.toThrow();
  });
});
