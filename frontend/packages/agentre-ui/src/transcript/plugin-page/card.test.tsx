import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { EventPluginPage, EventToolUseStart } from "../../event-kinds.gen";
import type { TranscriptBlockPluginPage } from "../dto";
import { reduceFrames } from "../frames";
import type { TranscriptPorts } from "../ports";
import { TranscriptPortsProvider } from "../ports-context";
import {
  TranscriptRenderContext,
  TranscriptRowView,
} from "../transcript-row-view";
import { buildTranscriptRows } from "../transcript-rows";
import { PluginPageCard, normalizePluginPageToolResult } from "./card";

function dispatchFrom(source: unknown, data: unknown) {
  window.dispatchEvent(
    new MessageEvent("message", {
      data,
      origin: "null",
      source: source as MessageEventSource | null,
    }),
  );
}

function makePorts(overrides: Partial<TranscriptPorts> = {}): TranscriptPorts {
  return {
    answerToolPermission: vi.fn(async () => {}),
    answerUserQuestion: vi.fn(async () => {}),
    answerToolApproval: vi.fn(async () => {}),
    resolveExecApproval: vi.fn(async () => ({ status: "resolved" })),
    resolvePlanAction: vi.fn(async () => ({})),
    ...overrides,
  };
}

const samplePage: TranscriptBlockPluginPage = {
  pluginSyncId: "plg-linear",
  pluginName: "Linear",
  pluginIcon: "📋",
  tool: "list_issues",
  callId: "call-1",
  html: "<div id='app'>Sprint 24</div>",
  resultJson: {
    content: [{ type: "text", text: "2 issues remaining" }],
    structuredContent: { count: 2 },
  },
  domains: ["https://api.linear.app"],
};

describe("PluginPageCard", () => {
  it("Given a plugin_page block, When rendered, Then it shows plugin icon + name header and SandboxFrame with allowed domains", () => {
    const { container } = render(
      <TranscriptPortsProvider ports={makePorts()}>
        <PluginPageCard page={samplePage} sessionId={11} />
      </TranscriptPortsProvider>,
    );

    expect(screen.getByText("📋")).toBeDefined();
    expect(screen.getByText("Linear")).toBeDefined();

    const iframe = container.querySelector("iframe")!;
    expect(iframe).not.toBeNull();
    expect(iframe.getAttribute("srcdoc")).toContain("https://api.linear.app");
  });

  it("Given an MCP Apps page handshake, When initialized, Then host responds to ui/initialize and pushes tool-input and tool-result from resultJson", async () => {
    const callPluginPage = vi.fn(async () => ({
      resultJson: { content: [{ type: "text", text: "refreshed" }] },
    }));
    const fillComposer = vi.fn();
    const openExternalURL = vi.fn();

    const { container } = render(
      <TranscriptPortsProvider
        ports={makePorts({ callPluginPage, fillComposer, openExternalURL })}
      >
        <PluginPageCard
          page={samplePage}
          toolInput={{ sprint: 24 }}
          sessionId={11}
        />
      </TranscriptPortsProvider>,
    );

    const iframe = container.querySelector("iframe")!;
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    // 1. ui/initialize
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 1,
      method: "ui/initialize",
      params: { protocolVersion: "2026-01-26" },
    });

    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 1,
        result: expect.objectContaining({
          protocolVersion: "2026-01-26",
          hostCapabilities: expect.objectContaining({
            serverTools: {},
            openLinks: {},
            message: { text: {} },
          }),
          hostContext: expect.objectContaining({
            displayMode: "inline",
          }),
        }),
      }),
      "*",
    );

    // 2. ui/notifications/initialized → pushes tool-input & tool-result
    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      method: "ui/notifications/initialized",
      params: {},
    });

    expect(postMessage.mock.calls.map((c) => c[0])).toEqual([
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-input",
        params: { arguments: { sprint: 24 } },
      },
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-result",
        params: {
          content: [{ type: "text", text: "2 issues remaining" }],
          structuredContent: { count: 2 },
        },
      },
    ]);

    // 3. tools/call routes to callPluginPage port
    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 2,
      method: "tools/call",
      params: { name: "get_issue", arguments: { id: "LIN-42" } },
    });

    await waitFor(() => {
      expect(callPluginPage).toHaveBeenCalledWith({
        sessionId: 11,
        pluginSyncId: "plg-linear",
        callId: "call-1",
        tool: "get_issue",
        arguments: { id: "LIN-42" },
      });
      expect(postMessage).toHaveBeenCalledWith(
        {
          jsonrpc: "2.0",
          id: 2,
          result: { content: [{ type: "text", text: "refreshed" }] },
        },
        "*",
      );
    });

    // 4. tools/call error is returned to the page
    callPluginPage.mockRejectedValueOnce(new Error("device offline"));
    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 3,
      method: "tools/call",
      params: { name: "get_issue", arguments: { id: "LIN-99" } },
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 3,
          error: expect.objectContaining({
            message: "device offline",
          }),
        }),
        "*",
      );
    });

    // 5. ui/message fills composer with source=pluginName (never sends)
    fireEvent.pointerDown(iframe);
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 4,
      method: "ui/message",
      params: {
        role: "user",
        content: [{ type: "text", text: "Focus on LIN-42" }],
      },
    });

    await waitFor(() => {
      expect(fillComposer).toHaveBeenCalledWith({
        text: "Focus on LIN-42",
        source: "Linear",
      });
    });

    // 6. ui/open-link opens confirmation dialog before calling openExternalURL
    const user = userEvent.setup();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 5,
      method: "ui/open-link",
      params: { url: "https://linear.app/issue/LIN-42" },
    });

    expect(openExternalURL).not.toHaveBeenCalled();
    expect(
      await screen.findByText("https://linear.app/issue/LIN-42"),
    ).toBeDefined();
    await user.click(screen.getByRole("button", { name: "Open link" }));
    await waitFor(() => {
      expect(openExternalURL).toHaveBeenCalledWith(
        "https://linear.app/issue/LIN-42",
        { sessionId: 11 },
      );
    });

    // 7. size-changed adjusts iframe height
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 380 },
    });
    await waitFor(() => {
      expect(iframe.style.height).toBe("380px");
    });
  });

  it("Given callPluginPage port is omitted, When page invokes tools/call, Then page stays visible and returns an unavailable error", async () => {
    const { container } = render(
      <TranscriptPortsProvider ports={makePorts()}>
        <PluginPageCard page={samplePage} sessionId={11} />
      </TranscriptPortsProvider>,
    );

    const iframe = container.querySelector("iframe")!;
    expect(iframe).not.toBeNull();
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 10,
      method: "tools/call",
      params: { name: "get_issue", arguments: {} },
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 10,
          error: expect.objectContaining({ code: -32601 }),
        }),
        "*",
      );
    });
  });

  it("Given missing callPluginPage port or readOnly mode, When rendered, Then page stays visible and tools/call returns an unavailable error", async () => {
    const callPluginPage = vi.fn();
    const { container } = render(
      <TranscriptPortsProvider ports={makePorts({ callPluginPage })}>
        <PluginPageCard page={samplePage} sessionId={11} readOnly />
      </TranscriptPortsProvider>,
    );

    const iframe = container.querySelector("iframe")!;
    expect(iframe).not.toBeNull();
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 9,
      method: "tools/call",
      params: { name: "get_issue", arguments: {} },
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 9,
          error: expect.objectContaining({ code: -32601 }),
        }),
        "*",
      );
    });
    expect(callPluginPage).not.toHaveBeenCalled();
  });

  it("Given html exceeding 1 MiB, When rendered, Then SandboxFrame is not mounted and text result is displayed", () => {
    const oversized: TranscriptBlockPluginPage = {
      ...samplePage,
      html: "a".repeat(1024 * 1024 + 10),
    };
    const { container } = render(
      <TranscriptPortsProvider ports={makePorts()}>
        <PluginPageCard page={oversized} sessionId={11} />
      </TranscriptPortsProvider>,
    );

    expect(container.querySelector("iframe")).toBeNull();
    expect(screen.getByText(/2 issues remaining/)).toBeDefined();
  });

  it("Given a wire plugin_page frame preceded by a matching tool_use, When reduced and rendered through TranscriptRowView, Then PluginPageCard mounts with paired toolInput", () => {
    const messages = reduceFrames(
      [
        {
          seq: 1,
          event: {
            kind: EventToolUseStart,
            id: "call-1",
            name: "list_issues",
            input: { team: "ENG" },
          },
        },
        {
          seq: 2,
          event: {
            kind: EventPluginPage,
            pluginSyncId: "plg-linear",
            pluginName: "Linear",
            tool: "list_issues",
            callId: "call-1",
            html: "<p>Sprint board</p>",
            resultJson: { total: 5 },
            domains: ["https://api.linear.app"],
          },
        },
      ],
      11,
    );

    const { rows } = buildTranscriptRows({
      displayMessages: messages,
      autonomousIds: new Set(),
    });
    const pageRow = rows.find((r) => r.item.type === "plugin_page");
    expect(pageRow).toBeDefined();

    render(
      <TranscriptPortsProvider ports={makePorts()}>
        <TranscriptRenderContext.Provider
          value={{ agentName: "A", agentAvatar: <span />, sessionId: 11 }}
        >
          <TranscriptRowView
            row={pageRow!}
            liveTail=""
            liveBlocks={undefined}
            liveRetry={null}
            showIndicator={false}
            compacting={false}
            reconnecting={false}
          />
        </TranscriptRenderContext.Provider>
      </TranscriptPortsProvider>,
    );

    expect(screen.getByTestId("plugin-page-card")).toBeDefined();
    expect(screen.getByText("Linear")).toBeDefined();
  });

  it("Given a plugin tool result carrying _meta, When normalized or forwarded to the page, Then _meta is preserved intact", async () => {
    const meta = {
      ui: { resourceUri: "ui://db/table" },
      pagination: { cursor: "next-2", hasMore: true },
    };

    expect(
      normalizePluginPageToolResult({
        content: [{ type: "text", text: "10 rows" }],
        structuredContent: { rows: [1, 2] },
        _meta: meta,
      }),
    ).toEqual({
      content: [{ type: "text", text: "10 rows" }],
      structuredContent: { rows: [1, 2] },
      _meta: meta,
    });

    expect(
      normalizePluginPageToolResult({
        rows: [1, 2],
        _meta: meta,
      }),
    ).toEqual({
      content: [
        { type: "text", text: JSON.stringify({ rows: [1, 2], _meta: meta }) },
      ],
      structuredContent: { rows: [1, 2], _meta: meta },
      _meta: meta,
    });

    const callPluginPage = vi.fn(async () => ({
      resultJson: {
        content: [{ type: "text", text: "page 2" }],
        _meta: { pagination: { cursor: "next-3" } },
      },
    }));

    const pageWithMeta: TranscriptBlockPluginPage = {
      ...samplePage,
      resultJson: {
        content: [{ type: "text", text: "page 1" }],
        _meta: meta,
      },
    };

    const { container } = render(
      <TranscriptPortsProvider ports={makePorts({ callPluginPage })}>
        <PluginPageCard page={pageWithMeta} sessionId={11} />
      </TranscriptPortsProvider>,
    );

    const iframe = container.querySelector("iframe")!;
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      method: "ui/notifications/initialized",
      params: {},
    });

    expect(postMessage).toHaveBeenCalledWith(
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-result",
        params: {
          content: [{ type: "text", text: "page 1" }],
          _meta: meta,
        },
      },
      "*",
    );

    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 77,
      method: "tools/call",
      params: { name: "next_page", arguments: { cursor: "next-2" } },
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        {
          jsonrpc: "2.0",
          id: 77,
          result: {
            content: [{ type: "text", text: "page 2" }],
            _meta: { pagination: { cursor: "next-3" } },
          },
        },
        "*",
      );
    });
  });
});
