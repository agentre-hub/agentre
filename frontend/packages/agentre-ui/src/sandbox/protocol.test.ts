import { describe, expect, it } from "vitest";

import {
  buildHostContextChangedNotification,
  buildPanelVisibilityNotification,
  buildJsonRpcError,
  buildJsonRpcResult,
  buildResourceTeardownRequest,
  buildToolInputNotification,
  buildToolResultNotification,
  isAllowedMessageSource,
  MAX_SANDBOX_MESSAGE_LENGTH,
  MAX_SANDBOX_TOOL_ARGS_BYTES,
  MCP_APPS_PROTOCOL_VERSION,
  parseAllowedLinkUrl,
  parseFrameMessage,
} from "./protocol";

describe("parseAllowedLinkUrl", () => {
  it("accepts http and https URLs and rejects all other schemes or oversized URLs", () => {
    expect(parseAllowedLinkUrl("https://example.com/a?b=1")).toBe(
      "https://example.com/a?b=1",
    );
    expect(parseAllowedLinkUrl("http://localhost:3000/test")).toBe(
      "http://localhost:3000/test",
    );
    expect(parseAllowedLinkUrl("javascript:alert(1)")).toBeNull();
    expect(parseAllowedLinkUrl("data:text/html,<h1>x</h1>")).toBeNull();
    expect(parseAllowedLinkUrl("file:///etc/passwd")).toBeNull();
    expect(parseAllowedLinkUrl("/relative/path")).toBeNull();
    expect(
      parseAllowedLinkUrl("https://example.com/" + "a".repeat(3000)),
    ).toBeNull();
  });
});

describe("parseFrameMessage", () => {
  it("ignores non-JSON-RPC payloads and returns unknown-method for unrecognized methods", () => {
    expect(parseFrameMessage(null)).toBeNull();
    expect(parseFrameMessage("hello")).toBeNull();
    expect(parseFrameMessage({ method: "ui/message" })).toBeNull();
    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 99,
        method: "unknown/method",
        params: {},
      }),
    ).toEqual({ kind: "unknown-method", method: "unknown/method", id: 99 });
    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 100,
        method: "ui/update-model-context",
        params: { content: [{ type: "text", text: "ctx" }] },
      }),
    ).toEqual({
      kind: "unknown-method",
      method: "ui/update-model-context",
      id: 100,
    });
  });

  it("parses valid MCP Apps 2026-01-26 and agentre messages", () => {
    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 1,
        method: "ui/initialize",
        params: { protocolVersion: MCP_APPS_PROTOCOL_VERSION },
      }),
    ).toEqual({ kind: "initialize", id: 1 });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/notifications/initialized",
        params: {},
      }),
    ).toEqual({ kind: "initialized" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 12,
        method: "ui/request-display-mode",
        params: { mode: "fullscreen" },
      }),
    ).toEqual({ kind: "request-display-mode", id: 12, mode: "fullscreen" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 13,
        method: "ping",
      }),
    ).toEqual({ kind: "ping", id: 13 });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/notifications/size-changed",
        params: { width: 480 },
      }),
    ).toEqual({ kind: "size-changed", width: 480 });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "agentre/ready",
        params: {},
      }),
    ).toEqual({ kind: "ready" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/notifications/size-changed",
        params: { height: 320, width: 600 },
      }),
    ).toEqual({ kind: "size-changed", height: 320, width: 600 });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 2,
        method: "ui/message",
        params: {
          role: "user",
          content: { type: "text", text: "apply plan A" },
        },
      }),
    ).toEqual({ kind: "message", id: 2, text: "apply plan A" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: "m-array",
        method: "ui/message",
        params: {
          role: "user",
          content: [
            { type: "text", text: "line 1" },
            { type: "text", text: "line 2" },
          ],
        },
      }),
    ).toEqual({ kind: "message", id: "m-array", text: "line 1\nline 2" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 3,
        method: "ui/open-link",
        params: { url: "https://agentrehub.com/docs" },
      }),
    ).toEqual({ kind: "open-link", id: 3, url: "https://agentrehub.com/docs" });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 4,
        method: "tools/call",
        params: { name: "list_issues", arguments: { state: "open" } },
      }),
    ).toEqual({
      kind: "tools-call",
      id: 4,
      name: "list_issues",
      arguments: { state: "open" },
    });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 5,
        method: "tools/call",
        params: { name: "refresh" },
      }),
    ).toEqual({
      kind: "tools-call",
      id: 5,
      name: "refresh",
      arguments: {},
    });

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "agentre/error",
        params: {
          message: "ReferenceError: x is not defined",
          phase: "runtime",
        },
      }),
    ).toEqual({
      kind: "error",
      message: "ReferenceError: x is not defined",
      phase: "runtime",
    });
  });

  it("rejects oversized messages, invalid links, bad heights, and malformed tools/call", () => {
    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 3,
        method: "ui/message",
        params: {
          role: "user",
          content: {
            type: "text",
            text: "a".repeat(MAX_SANDBOX_MESSAGE_LENGTH + 1),
          },
        },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/message",
        params: { role: "user", content: { type: "text", text: "   " } },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/open-link",
        params: { url: "javascript:alert(1)" },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        method: "ui/notifications/size-changed",
        params: { height: Number.NaN },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 6,
        method: "tools/call",
        params: { name: "" },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 7,
        method: "tools/call",
        params: { name: "ok", arguments: "not-an-object" },
      })?.kind,
    ).toBe("rejected");

    expect(
      parseFrameMessage({
        jsonrpc: "2.0",
        id: 8,
        method: "tools/call",
        params: {
          name: "ok",
          arguments: { big: "x".repeat(MAX_SANDBOX_TOOL_ARGS_BYTES + 10) },
        },
      })?.kind,
    ).toBe("rejected");
  });
});

describe("isAllowedMessageSource", () => {
  it("accepts only the exact frame contentWindow", () => {
    const ownWin = {} as Window;
    const otherWin = {} as Window;
    expect(isAllowedMessageSource({ source: ownWin }, ownWin)).toBe(true);
    expect(isAllowedMessageSource({ source: otherWin }, ownWin)).toBe(false);
    expect(isAllowedMessageSource({ source: null }, ownWin)).toBe(false);
    expect(isAllowedMessageSource({ source: ownWin }, null)).toBe(false);
  });

  it("Given an expected origin, Then the right window on any other origin is refused", () => {
    const ownWin = {} as Window;
    const from = (origin: string) =>
      isAllowedMessageSource(
        { source: ownWin, origin },
        ownWin,
        "http://a.test",
      );
    expect(from("http://a.test")).toBe(true);
    expect(from("http://b.test")).toBe(false);
    expect(from("null")).toBe(false);
  });
});

describe("app panel messages", () => {
  it("tells the page its language and whether it can be seen", () => {
    expect(
      buildHostContextChangedNotification({
        theme: "light",
        locale: "en",
        variables: {},
      }).params,
    ).toEqual({ theme: "light", locale: "en", styles: { variables: {} } });
    expect(buildPanelVisibilityNotification(false)).toEqual({
      jsonrpc: "2.0",
      method: "panel/visibility",
      params: { visible: false },
    });
  });

  it("reads the page giving the keyboard back", () => {
    expect(
      parseFrameMessage({ jsonrpc: "2.0", method: "panel/release-focus" }),
    ).toEqual({ kind: "release-focus" });
  });
});

describe("outgoing MCP Apps message builders", () => {
  it("builds typed JSON-RPC notifications and responses", () => {
    expect(
      buildHostContextChangedNotification({
        theme: "dark",
        variables: { "--color-text-primary": "oklch(0.96 0.003 286)" },
        agentreCss: "color-scheme:dark",
      }),
    ).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/host-context-changed",
      params: {
        theme: "dark",
        styles: {
          variables: { "--color-text-primary": "oklch(0.96 0.003 286)" },
        },
        agentreCss: "color-scheme:dark",
      },
    });

    expect(buildResourceTeardownRequest("teardown-1")).toEqual({
      jsonrpc: "2.0",
      id: "teardown-1",
      method: "ui/resource-teardown",
      params: {},
    });

    expect(buildToolInputNotification({ query: "open" })).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-input",
      params: { arguments: { query: "open" } },
    });

    expect(
      buildToolResultNotification({
        content: [{ type: "text", text: "done" }],
        isError: false,
      }),
    ).toEqual({
      jsonrpc: "2.0",
      method: "ui/notifications/tool-result",
      params: {
        content: [{ type: "text", text: "done" }],
        isError: false,
      },
    });

    expect(buildJsonRpcResult(1, { ok: true })).toEqual({
      jsonrpc: "2.0",
      id: 1,
      result: { ok: true },
    });

    expect(buildJsonRpcError(2, -32000, "Denied")).toEqual({
      jsonrpc: "2.0",
      id: 2,
      error: { code: -32000, message: "Denied" },
    });
  });
});
