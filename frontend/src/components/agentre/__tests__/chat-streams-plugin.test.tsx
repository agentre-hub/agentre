import { act, render } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const listeners = new Map<string, (data: unknown) => void>();

vi.mock("../../../../wailsjs/runtime/runtime", () => ({
  EventsOn: vi.fn((name: string, cb: (data: unknown) => void) => {
    listeners.set(name, cb);
    return () => {
      if (listeners.get(name) === cb) listeners.delete(name);
    };
  }),
  EventsOff: vi.fn(),
}));

import { ChatStreamsHost } from "../chat-streams-host";
import { useChatStreamsStore } from "@/stores/chat-streams-store";

describe("ChatStreamsHost plugin live events", () => {
  beforeEach(() => {
    listeners.clear();
    useChatStreamsStore.setState({ streams: new Map() });
  });

  it("Given a live stream, When plugin tool_approval, plugin_page, and plugin_notice events arrive, Then all plugin metadata and blocks are preserved in liveBlocks", () => {
    render(<ChatStreamsHost />);
    act(() => {
      useChatStreamsStore.getState().openStream({
        name: "chat:event:10:20",
        sessionId: 10,
        assistantMessageId: 20,
        streamStartedAt: Date.now(),
      });
    });

    const emit = listeners.get("chat:event:10:20");
    expect(emit).toBeDefined();

    emit!({
      kind: "plugin_notice",
      pluginNotice: {
        pluginSyncId: "plg-gh",
        pluginName: "GitHub",
        state: "needs_config",
        reason: "缺少令牌",
      },
    });

    emit!({
      kind: "tool_approval",
      toolKey: "plugin",
      requestId: "req-p1",
      toolName: "create_issue",
      toolInput: { title: "Bug" },
      status: "pending",
      pluginSyncId: "plg-gh",
      pluginName: "GitHub",
      pluginIcon: "🐙",
      offers: ["once", "session", "always", "deny"],
    });

    emit!({
      kind: "tool_approval",
      toolKey: "plugin",
      requestId: "req-p1",
      toolName: "create_issue",
      status: "approved",
      decision: "always",
      answeredBy: "desktop",
    });

    emit!({
      kind: "plugin_page",
      pluginPage: {
        pluginSyncId: "plg-db",
        pluginName: "Database",
        tool: "query",
        callId: "call-9",
        html: "<table></table>",
        resultJson: { rows: 1 },
        domains: ["https://db.example.com"],
      },
    });

    const stream = useChatStreamsStore.getState().streams.get(10)?.get(20);
    expect(stream?.liveBlocks).toEqual([
      expect.objectContaining({
        type: "plugin_notice",
        pluginNotice: expect.objectContaining({
          pluginSyncId: "plg-gh",
          pluginName: "GitHub",
          state: "needs_config",
        }),
      }),
      expect.objectContaining({
        type: "tool_approval",
        toolApproval: expect.objectContaining({
          requestId: "req-p1",
          pluginSyncId: "plg-gh",
          pluginName: "GitHub",
          pluginIcon: "🐙",
          offers: ["once", "session", "always", "deny"],
          status: "approved",
          decision: "always",
          answeredBy: "desktop",
        }),
      }),
      expect.objectContaining({
        type: "plugin_page",
        pluginPage: expect.objectContaining({
          pluginSyncId: "plg-db",
          callId: "call-9",
          html: "<table></table>",
        }),
      }),
    ]);
  });
});
