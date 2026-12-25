import { renderHook, act } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  SurfaceRegistry,
  type SurfaceCallHandle,
  type SurfaceReply,
  type TranscriptPorts,
} from "@agentre-hub/agentre-ui";

vi.mock("../../../../wailsjs/go/app/App", () => ({
  CallPluginPage: vi.fn(),
}));

import { CallPluginPage } from "../../../../wailsjs/go/app/App";
import type { plugin_svc } from "../../../../wailsjs/go/models";
import { useSessionTranscriptPorts } from "./use-session-transcript-ports";

const reply: SurfaceReply = {
  message: 0,
  surface: "tag:quiz",
  index: 0,
  digest: "d1",
  values: { tb: 8 },
  text: "8 TB",
};

function makeBasePorts(): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval: vi.fn(async () => {}),
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
    openExternalURL: vi.fn(),
    openPluginSettings: vi.fn(),
    surfaceReplies: { send: vi.fn(async () => {}) },
    fillComposer: vi.fn(),
    callPluginPage: vi.fn(async () => ({ resultJson: {}, isError: false })),
  };
}

describe("useSessionTranscriptPorts", () => {
  beforeEach(() => {
    vi.mocked(CallPluginPage).mockReset();
  });

  it("Given a session that accepts messages, When a surface sends or fills the composer, Then the session handlers take it", async () => {
    const onSendSurfaceReply = vi.fn(async () => {});
    const onFillComposer = vi.fn();
    const { result } = renderHook(() =>
      useSessionTranscriptPorts({
        basePorts: makeBasePorts(),
        sessionId: 7,
        conversationId: "conv-7",
        onSendSurfaceReply,
        onFillComposer,
      }),
    );

    await result.current.surfaceReplies?.send({ sessionId: 7, reply });
    result.current.fillComposer?.({ text: "Query result", source: "DB" });

    expect(result.current.surfaceReplies?.unavailableReason).toBeUndefined();
    expect(onSendSurfaceReply).toHaveBeenCalledWith({ sessionId: 7, reply });
    expect(onFillComposer).toHaveBeenCalledWith({
      text: "Query result",
      source: "DB",
    });
  });

  it("Given a session that cannot be written, When ports are created, Then sending states the reason and rejects, and the other write ports are gone", async () => {
    const base = makeBasePorts();
    const onSendSurfaceReply = vi.fn(async () => {});
    const { result } = renderHook(() =>
      useSessionTranscriptPorts({
        basePorts: base,
        sessionId: 7,
        conversationId: "conv-7",
        readOnlyReason: "这台设备不在线",
        onSendSurfaceReply,
        onFillComposer: vi.fn(),
      }),
    );

    expect(result.current.surfaceReplies?.unavailableReason).toBe(
      "这台设备不在线",
    );
    await expect(
      result.current.surfaceReplies?.send({ sessionId: 7, reply }),
    ).rejects.toThrow("这台设备不在线");
    expect(onSendSurfaceReply).not.toHaveBeenCalled();
    expect(result.current.fillComposer).toBeUndefined();
    expect(result.current.callPluginPage).toBeUndefined();
    expect(result.current.openExternalURL).toBe(base.openExternalURL);
    expect(result.current.openPluginSettings).toBe(base.openPluginSettings);
  });

  it("Given only sending is unavailable, When ports are created, Then the other write ports stay", async () => {
    const { result } = renderHook(() =>
      useSessionTranscriptPorts({
        basePorts: makeBasePorts(),
        sessionId: 7,
        conversationId: "conv-7",
        cannotSendReason: "等本轮结束",
        onSendSurfaceReply: vi.fn(async () => {}),
        onFillComposer: vi.fn(),
      }),
    );

    expect(result.current.surfaceReplies?.unavailableReason).toBe("等本轮结束");
    await expect(
      result.current.surfaceReplies?.send({ sessionId: 7, reply }),
    ).rejects.toThrow("等本轮结束");
    expect(result.current.callPluginPage).toBeDefined();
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
          onSendSurfaceReply: vi.fn(async () => {}),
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

  it("Given an open surface call on a session, When the session switches or unmounts, Then the active call is closed with ui_closed", () => {
    const close = vi.fn();
    const openCall = vi.fn(
      (): SurfaceCallHandle => ({
        opened: Promise.resolve(null),
        onMessage: () => {},
        onEnd: () => {},
        send: () => {},
        close,
      }),
    );
    const base: TranscriptPorts = {
      ...makeBasePorts(),
      surfaces: {
        registry: {
          getSnapshot: () => SurfaceRegistry.empty(),
          subscribe: () => () => {},
        },
        loadFile: vi.fn(),
        openCall,
      },
    };
    const { result, rerender, unmount } = renderHook(
      ({ sessionId, conversationId }) =>
        useSessionTranscriptPorts({
          basePorts: base,
          sessionId,
          conversationId,
          onSendSurfaceReply: vi.fn(async () => {}),
          onFillComposer: vi.fn(),
        }),
      { initialProps: { sessionId: 7, conversationId: "conv-7" } },
    );

    const handle = result.current.surfaces!.openCall!({
      sessionId: 7,
      plugin: {
        pluginKey: "quill",
        version: "1.0.0",
        entryHash: "h",
        ref: { actions: ["call"], domains: [], assets: {}, config: {} },
      },
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "1:tag:quill:0:a",
      },
      tool: "watch",
      arguments: {},
      userActivated: false,
    });
    handle.onEnd(() => {});

    // Session switch cancels active calls with ui_closed.
    rerender({ sessionId: 8, conversationId: "conv-8" });
    expect(close).toHaveBeenCalledWith("ui_closed");

    // Unmount also cancels active calls with ui_closed.
    close.mockClear();
    const handle2 = result.current.surfaces!.openCall!({
      sessionId: 8,
      plugin: {
        pluginKey: "quill",
        version: "1.0.0",
        entryHash: "h",
        ref: { actions: ["call"], domains: [], assets: {}, config: {} },
      },
      surface: {
        placement: "tag",
        name: "quill",
        contentId: "2:tag:quill:0:b",
      },
      tool: "watch",
      arguments: {},
      userActivated: false,
    });
    handle2.onEnd(() => {});
    unmount();
    expect(close).toHaveBeenCalledWith("ui_closed");
  });
});
