import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  MAX_SURFACE_CALL_ARGS_BYTES,
  MAX_SURFACE_MESSAGE_LENGTH,
  MAX_SURFACE_OPEN_CALLS,
  MAX_SURFACE_VALUES_BYTES,
  parseSurfaceMessage,
  SURFACE_ACTIONS,
  SURFACE_PROTOCOL_VERSION,
  type SurfaceCallEnd,
  type SurfaceCallMessage,
} from "./protocol";
import {
  SurfaceFrame,
  type SurfaceCallHandle,
  type SurfaceFrameProps,
} from "./surface-frame";

type Json = Record<string, unknown>;

const labels = {
  collapse: "Back to conversation",
  sent: "Sent",
  sendFailed: "Not sent",
};

const CLAIM = { placement: "tag", name: "poll" } as const;

function baseProps(): SurfaceFrameProps {
  return {
    html: "<p>poll</p>",
    title: "Team poll",
    actions: SURFACE_ACTIONS,
    claim: CLAIM,
    content: "pick one",
    complete: false,
    canSend: true,
    labels,
  };
}

function setup(props: Partial<SurfaceFrameProps> = {}) {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng: "en",
    fallbackLng: "en",
    ns: [AGENTRE_UI_NAMESPACE],
    defaultNS: AGENTRE_UI_NAMESPACE,
    resources: { en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en } },
    interpolation: { escapeValue: false },
  });
  let current = { ...baseProps(), ...props };
  const wrap = () => (
    <I18nextProvider i18n={i18n}>
      <SurfaceFrame {...current} />
    </I18nextProvider>
  );
  const view = render(wrap());
  const iframe = view.container.querySelector("iframe")!;
  const received: Json[] = [];
  const frameWindow = {
    postMessage: (message: Json) => received.push(message),
  };
  Object.defineProperty(iframe, "contentWindow", {
    configurable: true,
    value: frameWindow,
  });
  let nextId = 0;

  const dispatch = (source: unknown, data: unknown) =>
    act(async () => {
      window.dispatchEvent(
        new MessageEvent("message", {
          data,
          source: source as MessageEventSource,
        }),
      );
    });
  const answerTo = (id: unknown) => received.find((m) => m.id === id);

  return {
    iframe,
    received,
    dispatch,
    unmount: view.unmount,
    /** 从插件页面发一条请求；userActivated 由外层填写，这里模拟它的取值。 */
    async request(method: string, params: Json = {}, userActivated = true) {
      const id = `r${++nextId}`;
      await dispatch(frameWindow, {
        jsonrpc: "2.0",
        id,
        method,
        params,
        userActivated,
      });
      return {
        get result() {
          return answerTo(id)?.result as Json | undefined;
        },
        get reason() {
          const error = answerTo(id)?.error as
            | { data?: { reason?: string } }
            | undefined;
          return error?.data?.reason;
        },
        get message() {
          const error = answerTo(id)?.error as { message?: string } | undefined;
          return error?.message;
        },
      };
    },
    notify: (method: string, params: Json = {}) =>
      dispatch(frameWindow, { jsonrpc: "2.0", method, params }),
    ready() {
      return this.request("surface/ready", {
        protocolVersion: SURFACE_PROTOCOL_VERSION,
      });
    },
    states: () =>
      received
        .filter((m) => m.method === "surface/state")
        .map((m) => m.params as Json),
    notes: (method: string) =>
      received.filter((m) => m.method === method).map((m) => m.params),
    update(next: Partial<SurfaceFrameProps>) {
      current = { ...current, ...next };
      view.rerender(wrap());
    },
  };
}

/** 一个可由测试控制的调用句柄。 */
const LIMITS = { maxMessageBytes: 8, windowBytes: 64, windowMessages: 3 };

function fakeCall(
  opened: SurfaceCallHandle["opened"] = Promise.resolve(LIMITS),
) {
  let onMessage: (message: SurfaceCallMessage) => void = () => {};
  let onEnd: (end: SurfaceCallEnd) => void = () => {};
  const handle: SurfaceCallHandle = {
    opened,
    onMessage: (listener) => {
      onMessage = listener;
    },
    onEnd: (listener) => {
      onEnd = listener;
    },
    send: vi.fn(() => Promise.resolve()),
    close: vi.fn(),
  };
  return {
    handle,
    message: (message: SurfaceCallMessage) => act(() => onMessage(message)),
    end: (end: SurfaceCallEnd) => act(() => onEnd(end)),
  };
}

afterEach(() => {
  document.documentElement.classList.remove("dark");
});

describe("SurfaceFrame input to the plugin page", () => {
  it("answers ready with the whole state, then streams only what changed without reloading", async () => {
    const page = setup({
      draft: { choice: "b" },
      config: { unit: "km" },
      canSend: false,
      cannotSendReason: "This conversation is archived",
    });
    const srcdoc = page.iframe.getAttribute("srcdoc");
    page.update({ content: "pick one of" });
    expect(page.received).toEqual([]);

    const ready = await page.ready();
    expect(ready.result).toMatchObject({
      protocolVersion: SURFACE_PROTOCOL_VERSION,
      draft: { choice: "b" },
      state: {
        content: { claim: CLAIM, text: "pick one of", complete: false },
        theme: {
          colorScheme: "light",
          tokens: { foreground: expect.any(String) },
        },
        locale: "en",
        layout: { displayMode: "inline", width: expect.any(Number) },
        interaction: {
          canSend: false,
          reason: "This conversation is archived",
        },
        reply: null,
        config: { unit: "km" },
      },
    });

    page.update({ content: "pick one of these", config: { unit: "km" } });
    page.update({ complete: true, canSend: true, cannotSendReason: undefined });
    page.update({ reply: { values: { choice: "b" } } });
    expect(page.states()).toEqual([
      { content: { claim: CLAIM, text: "pick one of these", complete: false } },
      {
        content: { claim: CLAIM, text: "pick one of these", complete: true },
        interaction: { canSend: true },
      },
      { reply: { values: { choice: "b" } } },
    ]);
    expect(page.iframe.getAttribute("srcdoc")).toBe(srcdoc);
  });

  it("does not echo a saved draft back to the page that is being edited", async () => {
    const page = setup({ onDraft: vi.fn() });
    await page.ready();
    page.update({ draft: { choice: "a" } });
    expect(page.states()).toEqual([]);
  });

  it("follows the host's colour scheme without a reload", async () => {
    const page = setup();
    await page.ready();
    act(() => document.documentElement.classList.add("dark"));
    await waitFor(() =>
      expect(page.states()).toEqual([
        { theme: expect.objectContaining({ colorScheme: "dark" }) },
      ]),
    );
    expect(
      page.notes("ui/notifications/host-context-changed").at(-1),
    ).toMatchObject({ theme: "dark" });
  });

  it("hands over the current colours when the host switched before the page was ready", async () => {
    const page = setup();
    act(() => document.documentElement.classList.add("dark"));
    await waitFor(() => expect(page.iframe.style.colorScheme).toBe("dark"));
    await page.ready();

    expect(
      page.notes("ui/notifications/host-context-changed").at(-1),
    ).toMatchObject({ theme: "dark" });
  });

  it("delivers a declared asset by path, refuses other paths and reports a failed load", async () => {
    const bytes = new TextEncoder().encode("engine").buffer;
    const loadAsset = vi.fn((path: string) =>
      path === "engine.js"
        ? Promise.resolve(bytes)
        : Promise.reject(new Error("offline")),
    );
    const page = setup({ assets: ["engine.js", "extra.js"], loadAsset });
    expect(page.iframe.getAttribute("srcdoc")).toContain("blob:");

    const found = await page.request("surface/asset", { path: "engine.js" });
    expect(found.result).toEqual({ path: "engine.js", data: bytes });
    const failed = await page.request("surface/asset", { path: "extra.js" });
    expect(failed.reason).toBe("asset_unavailable");
    const unknown = await page.request("surface/asset", {
      path: "../secret.js",
    });
    expect(unknown.reason).toBe("unknown_asset");
    expect(loadAsset).toHaveBeenCalledTimes(2);
  });

  it("shows images from any https site only when the plugin declared it", () => {
    const allowed = "img-src data: blob: https:;";
    expect(setup().iframe.getAttribute("srcdoc")).toContain(allowed);
    expect(
      setup({ actions: ["message"] }).iframe.getAttribute("srcdoc"),
    ).not.toContain(allowed);
  });

  it("reports a page that asks for a newer protocol and gives it no content", async () => {
    const onError = vi.fn();
    const onReady = vi.fn();
    const page = setup({ onError, onReady });
    const ready = await page.request("surface/ready", {
      protocolVersion: SURFACE_PROTOCOL_VERSION + 1,
    });
    expect(ready.reason).toBe("unsupported_version");
    expect(onReady).not.toHaveBeenCalled();
    expect(onError).toHaveBeenCalledWith(
      expect.objectContaining({ phase: "init" }),
    );
  });
});

describe("SurfaceFrame requests from the plugin page", () => {
  it("accepts ready, height, error and cannot-recognise reports without any declaration", async () => {
    const onReady = vi.fn();
    const onHeightChange = vi.fn();
    const onError = vi.fn();
    const onUnrecognized = vi.fn();
    const page = setup({
      actions: [],
      initialHeight: 333,
      onReady,
      onHeightChange,
      onError,
      onUnrecognized,
    });
    expect(page.iframe.style.height).toBe("333px");

    await page.ready();
    await page.notify("ui/notifications/size-changed", { height: 420 });
    await page.notify("agentre/error", { message: "boom", phase: "runtime" });
    await page.notify("surface/unrecognized");
    expect(onReady).toHaveBeenCalledTimes(1);
    expect(onHeightChange).toHaveBeenCalledWith(420);
    expect(page.iframe.style.height).toBe("420px");
    expect(onError).toHaveBeenCalledWith({ message: "boom", phase: "runtime" });
    expect(onUnrecognized).toHaveBeenCalledTimes(1);
  });

  it("refuses every undeclared action with an error and calls nothing", async () => {
    const handlers = {
      onSend: vi.fn(),
      onOpenLink: vi.fn(),
      onOpenCall: vi.fn(),
      onDraft: vi.fn(),
    };
    const page = setup({ actions: [], ...handlers });
    await page.ready();
    const attempts: Array<[string, Json]> = [
      ["surface/send", { text: "hi", values: {} }],
      ["ui/open-link", { url: "https://example.com" }],
      ["surface/call-open", { callId: "a", tool: "t" }],
      ["ui/request-display-mode", { mode: "fullscreen" }],
      ["surface/draft", { values: {} }],
    ];
    // remote-images 不是请求，由页面策略放行。
    expect(attempts).toHaveLength(
      SURFACE_ACTIONS.filter((action) => action !== "remote-images").length,
    );
    for (const [method, params] of attempts) {
      const answer = await page.request(method, params);
      expect([method, answer.reason]).toEqual([method, "action_not_declared"]);
    }
    for (const handler of Object.values(handlers)) {
      expect(handler).not.toHaveBeenCalled();
    }
    expect(page.iframe.closest("dialog")!.matches(":modal")).toBe(false);
  });

  it("ignores messages from another window", async () => {
    const onSend = vi.fn();
    const onHeightChange = vi.fn();
    const page = setup({ onSend, onHeightChange });
    const alien = { postMessage: vi.fn() };
    await page.dispatch(alien, {
      jsonrpc: "2.0",
      id: 1,
      method: "surface/send",
      params: { text: "hi", values: {} },
      userActivated: true,
    });
    await page.dispatch(alien, {
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 900 },
    });
    expect(onSend).not.toHaveBeenCalled();
    expect(onHeightChange).not.toHaveBeenCalled();
    expect(alien.postMessage).not.toHaveBeenCalled();
    expect(page.received).toEqual([]);
  });

  it("saves drafts and clears them", async () => {
    const onDraft = vi.fn();
    const page = setup({ onDraft });
    await page.request("surface/draft", { values: { choice: "a" } }, false);
    await page.request("surface/draft", { values: null }, false);
    expect(onDraft.mock.calls).toEqual([[{ choice: "a" }], [null]]);
  });

  it("shows the full address before opening a link and answers a cancelled one", async () => {
    const onOpenLink = vi.fn();
    const page = setup({ onOpenLink });
    const url = "https://example.com/docs?x=1";
    expect((await page.request("ui/open-link", { url }, false)).reason).toBe(
      "user_activation_required",
    );
    expect(
      (await page.request("ui/open-link", { url: "javascript:alert(1)" }))
        .reason,
    ).toBe("invalid_url");

    const first = await page.request("ui/open-link", { url });
    expect(await screen.findByText(url)).toBeInTheDocument();
    const second = await page.request("ui/open-link", {
      url: "https://evil.example",
    });
    expect(second.reason).toBe("link_pending");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(first.reason).toBe("cancelled");
    expect(onOpenLink).not.toHaveBeenCalled();

    const third = await page.request("ui/open-link", { url });
    fireEvent.click(await screen.findByRole("button", { name: "Open link" }));
    await waitFor(() => expect(third.result).toEqual({}));
    expect(onOpenLink).toHaveBeenCalledExactlyOnceWith(url);
  });
});

describe("SurfaceFrame sending", () => {
  const message = { text: "I pick b", values: { choice: "b" } };

  it("sends once per segment: refused while in flight, after success and once frozen", async () => {
    let finish: () => void = () => {};
    const onSend = vi.fn(
      () => new Promise<void>((resolve) => (finish = resolve)),
    );
    const page = setup({ onSend });

    const first = await page.request("surface/send", message);
    const during = await page.request("surface/send", message);
    expect(during.reason).toBe("send_in_progress");
    expect(first.result).toBeUndefined();

    await act(async () => finish());
    expect(first.result).toEqual({});
    expect(screen.getByRole("status")).toHaveTextContent("Sent");
    const after = await page.request("surface/send", message);
    expect(after.reason).toBe("already_sent");

    page.update({ reply: { values: { choice: "b" } } });
    const frozen = await page.request("surface/send", message);
    expect(frozen.reason).toBe("already_sent");
    expect(onSend).toHaveBeenCalledExactlyOnceWith(message);

    // 那条答复被撤回后，这一段重新可以操作
    page.update({ reply: null });
    await page.request("surface/send", message);
    expect(onSend).toHaveBeenCalledTimes(2);
  });

  it("is refused for a segment that was frozen before it was shown", async () => {
    const onSend = vi.fn();
    const page = setup({ onSend, reply: { values: {} } });
    expect((await page.request("surface/send", message)).reason).toBe(
      "already_sent",
    );
    expect(onSend).not.toHaveBeenCalled();
  });

  it("becomes operable again after a failed send and announces the failure", async () => {
    const onSend = vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce(undefined);
    const page = setup({ onSend });
    expect((await page.request("surface/send", message)).reason).toBe(
      "send_failed",
    );
    expect(screen.getByRole("status")).toHaveTextContent("Not sent");
    expect((await page.request("surface/send", message)).result).toEqual({});
    expect(onSend).toHaveBeenCalledTimes(2);
  });

  it("requires the outer layer's activation mark and an available conversation", async () => {
    const onSend = vi.fn();
    const page = setup({ onSend });
    expect((await page.request("surface/send", message, false)).reason).toBe(
      "user_activation_required",
    );
    // 页面写在 params 里的值不算数，缺少标记也不放行
    await page.notify("surface/send", { ...message, userActivated: true });
    page.update({ canSend: false, cannotSendReason: "Device is offline" });
    expect((await page.request("surface/send", message)).reason).toBe(
      "sending_unavailable",
    );
    expect(onSend).not.toHaveBeenCalled();
  });
});

describe("SurfaceFrame plugin calls", () => {
  it("opens a call with the trusted activation flag and carries messages both ways until it ends", async () => {
    const call = fakeCall();
    const onOpenCall = vi.fn((..._args: unknown[]) => call.handle);
    const onOpenCallCountChange = vi.fn();
    const page = setup({ onOpenCall, onOpenCallCountChange });

    const opened = await page.request(
      "surface/call-open",
      { callId: "c1", tool: "watch_build", arguments: { id: 7 } },
      false,
    );
    expect(onOpenCall).toHaveBeenCalledWith(
      "watch_build",
      { id: 7 },
      { userActivated: false },
    );
    expect(opened.result).toEqual({
      callId: "c1",
      ...LIMITS,
    });
    expect(onOpenCallCountChange).toHaveBeenLastCalledWith(1);

    call.message({ type: "text", data: "10%" });
    call.message({ type: "text", data: "20%" });
    expect(page.notes("surface/call-message")).toEqual([
      { callId: "c1", type: "text", data: "10%" },
      { callId: "c1", type: "text", data: "20%" },
    ]);

    const sent = await page.request("surface/call-send", {
      callId: "c1",
      type: "text",
      data: "pause",
    });
    expect(sent.result).toEqual({});
    expect(call.handle.send).toHaveBeenCalledWith({
      type: "text",
      data: "pause",
    });

    await page.request("surface/call-close", { callId: "c1" });
    expect(call.handle.close).toHaveBeenCalledTimes(1);
    call.end({
      ok: false,
      error: { kind: "cancelled", message: "Closed by the page" },
    });
    expect(page.notes("surface/call-end")).toEqual([
      {
        callId: "c1",
        ok: false,
        error: { kind: "cancelled", message: "Closed by the page" },
      },
    ]);
    expect(onOpenCallCountChange).toHaveBeenLastCalledWith(0);

    // 结束以后不再有往来
    call.message({ type: "text", data: "late" });
    expect(page.notes("surface/call-message")).toHaveLength(2);
    expect(
      (
        await page.request("surface/call-send", {
          callId: "c1",
          type: "text",
          data: "x",
        })
      ).reason,
    ).toBe("call_not_open");
  });

  it("answers with the limits the device gave once it has opened the call, and holds the page to them", async () => {
    let open!: (limits: typeof LIMITS) => void;
    const call = fakeCall(new Promise((resolve) => (open = resolve)));
    const page = setup({ onOpenCall: () => call.handle });
    const pending = await page.request("surface/call-open", {
      callId: "c1",
      tool: "t",
    });
    expect(pending.result).toBeUndefined();

    await act(async () => open(LIMITS));
    expect(page.received.map((m) => m.result).filter(Boolean)).toEqual([
      { callId: "c1", ...LIMITS },
    ]);

    const send = (data: string) =>
      page.request("surface/call-send", { callId: "c1", type: "text", data });
    expect((await send("x".repeat(8))).result).toEqual({});
    // 三个字、九个字节
    expect((await send("你好吗")).reason).toBe("call_message_too_large");
    expect(call.handle.send).toHaveBeenCalledTimes(1);
  });

  it("answers a call that never opened without limits, then ends it", async () => {
    const call = fakeCall(Promise.resolve(null));
    const page = setup({ onOpenCall: () => call.handle });
    const opened = await page.request("surface/call-open", {
      callId: "c1",
      tool: "t",
    });
    expect(opened.result).toEqual({ callId: "c1" });
    expect(page.notes("surface/call-end")).toEqual([]);
    call.end({ ok: false, error: { kind: "not_claimed", message: "No" } });
    expect(page.notes("surface/call-end")).toHaveLength(1);
  });

  it("passes on a click as userActivated and a final result as it is", async () => {
    const call = fakeCall();
    const onOpenCall = vi.fn((..._args: unknown[]) => call.handle);
    const page = setup({ onOpenCall });
    await page.request("surface/call-open", { callId: "c1", tool: "restart" });
    expect(onOpenCall).toHaveBeenCalledWith(
      "restart",
      {},
      { userActivated: true },
    );
    call.end({ ok: true, result: { restarted: true } });
    expect(page.notes("surface/call-end")).toEqual([
      { callId: "c1", ok: true, result: { restarted: true } },
    ]);
  });

  it("refuses binary messages, unknown options, duplicate ids and too many calls", async () => {
    const onOpenCall = vi.fn(() => fakeCall().handle);
    const page = setup({ onOpenCall });
    const open = (callId: string, extra: Json = {}) =>
      page.request("surface/call-open", { callId, tool: "t", ...extra });

    expect((await open("c0", { options: { delivery: "latest" } })).reason).toBe(
      "unsupported_option",
    );
    await open("c0");
    expect((await open("c0")).reason).toBe("duplicate_call");
    const binary = await page.request("surface/call-send", {
      callId: "c0",
      type: "binary",
      data: new Uint8Array([1]),
    });
    expect(binary.reason).toBe("binary_unsupported");

    for (let i = 1; i < MAX_SURFACE_OPEN_CALLS; i++) await open(`c${i}`);
    expect((await open("one-more")).reason).toBe("too_many_calls");
    expect(onOpenCall).toHaveBeenCalledTimes(MAX_SURFACE_OPEN_CALLS);
  });

  it("explains a refused call in a sentence for the reader, next to its reason code", async () => {
    const page = setup({ onOpenCall: () => fakeCall().handle });
    const params = { callId: "c1", tool: "t" };
    await page.request("surface/call-open", params);
    expect(await page.request("surface/call-open", params)).toMatchObject({
      reason: "duplicate_call",
      message: "Duplicate call ID",
    });
    expect(
      await page.request("surface/call-open", {
        callId: "c2",
        tool: "t",
        options: { delivery: "latest" },
      }),
    ).toMatchObject({
      reason: "unsupported_option",
      message: "Unsupported call option",
    });

    page.update({ readOnly: true });
    expect(
      await page.request("surface/call-open", { callId: "c3", tool: "t" }),
    ).toMatchObject({
      reason: "session_read_only",
      message: "This conversation is read-only",
    });
  });

  it("closes open calls when the segment goes away or the page starts over", async () => {
    const calls = [fakeCall(), fakeCall()];
    const onOpenCall = vi
      .fn()
      .mockReturnValueOnce(calls[0].handle)
      .mockReturnValueOnce(calls[1].handle);
    const page = setup({ onOpenCall });
    await page.ready();
    await page.request("surface/call-open", { callId: "c1", tool: "t" });
    await page.ready();
    expect(calls[0].handle.close).toHaveBeenCalledWith("ui_closed");

    await page.request("surface/call-open", { callId: "c1", tool: "t" });
    page.unmount();
    expect(calls[1].handle.close).toHaveBeenCalledWith("ui_closed");
  });

  it("passes canceled on user call-close, refuses readOnly transcripts with session_read_only, allows settled surfaces, and emits one end when onOpenCall throws", async () => {
    const readOnlyOpen = vi.fn();
    const roPage = setup({ onOpenCall: readOnlyOpen, readOnly: true });
    await roPage.ready();
    expect(
      (await roPage.request("surface/call-open", { callId: "ro1", tool: "t" }))
        .reason,
    ).toBe("session_read_only");
    expect(readOnlyOpen).not.toHaveBeenCalled();
    roPage.unmount();

    // Settled surface (reply !== null) may still open calls.
    const settledCall = fakeCall();
    const settledOpen = vi.fn(() => settledCall.handle);
    const settledPage = setup({
      onOpenCall: settledOpen,
      reply: { values: { choice: "a" } },
    });
    await settledPage.ready();
    expect(
      (
        await settledPage.request("surface/call-open", {
          callId: "s1",
          tool: "t",
        })
      ).result,
    ).toBeDefined();
    expect(settledOpen).toHaveBeenCalledTimes(1);
    await settledPage.request("surface/call-close", { callId: "s1" });
    expect(settledCall.handle.close).toHaveBeenCalledWith("canceled");
    settledPage.unmount();

    // When the port throws synchronously, the page still gets exactly one end without leaking raw addresses.
    const throwingPage = setup({
      onOpenCall: () => {
        throw new Error("dial tcp 10.0.0.1:7456 boom");
      },
    });
    await throwingPage.ready();
    const opened = await throwingPage.request("surface/call-open", {
      callId: "err1",
      tool: "t",
    });
    expect(opened.result).toBeDefined();
    const ends = throwingPage.notes("surface/call-end");
    expect(ends).toHaveLength(1);
    expect(ends[0]).toMatchObject({
      callId: "err1",
      ok: false,
      error: { kind: "plugin_error" },
    });
    expect(
      (ends[0] as { error: { message: string } }).error.message,
    ).not.toContain("10.0.0.1");
    throwingPage.unmount();
  });
});

describe("SurfaceFrame expand and collapse", () => {
  it("expands in place, tells the page, and returns focus when collapsed", async () => {
    const page = setup();
    await page.ready();
    const dialog = page.iframe.closest("dialog")!;
    page.iframe.focus();

    expect(
      (
        await page.request(
          "ui/request-display-mode",
          { mode: "fullscreen" },
          false,
        )
      ).reason,
    ).toBe("user_activation_required");

    const expanded = await page.request("ui/request-display-mode", {
      mode: "fullscreen",
    });
    expect(expanded.result).toEqual({ mode: "fullscreen" });
    // 同一个 iframe 节点：挪动节点会让它重新加载
    expect(dialog.contains(page.iframe)).toBe(true);
    expect(page.states().at(-1)).toEqual({
      layout: {
        displayMode: "fullscreen",
        width: expect.any(Number),
        height: expect.any(Number),
      },
    });

    const collapse = screen.getByRole("button", {
      name: "Back to conversation",
    });
    collapse.focus();
    fireEvent.click(collapse);
    expect(document.activeElement).toBe(page.iframe);
    expect(
      screen.queryByRole("button", { name: "Back to conversation" }),
    ).toBeNull();
    expect(page.states().at(-1)).toEqual({
      layout: { displayMode: "inline", width: expect.any(Number) },
    });
  });

  it("collapses on Escape and at the page's own request, without a click", async () => {
    const page = setup();
    const dialog = page.iframe.closest("dialog")!;
    const expand = () =>
      page.request("ui/request-display-mode", { mode: "fullscreen" });
    const collapseButton = () =>
      screen.queryByRole("button", { name: "Back to conversation" });

    await expand();
    expect(collapseButton()).not.toBeNull();
    fireEvent(dialog, new Event("cancel", { cancelable: true }));
    expect(collapseButton()).toBeNull();

    await expand();
    const back = await page.request(
      "ui/request-display-mode",
      { mode: "inline" },
      false,
    );
    expect(back.result).toEqual({ mode: "inline" });
    expect(collapseButton()).toBeNull();
  });

  it("gives the frame a title", () => {
    expect(setup().iframe).toHaveAttribute("title", "Team poll");
  });
});

describe("parseSurfaceMessage", () => {
  const parse = (method: string, params: unknown) =>
    parseSurfaceMessage({ jsonrpc: "2.0", id: 1, method, params });
  const big = (bytes: number) => "x".repeat(bytes);

  it.each<[string, string, unknown, string]>([
    ["blank text", "surface/send", { text: "  ", values: {} }, "empty_message"],
    [
      "long text",
      "surface/send",
      { text: big(MAX_SURFACE_MESSAGE_LENGTH + 1), values: {} },
      "message_too_long",
    ],
    ["no values", "surface/send", { text: "hi" }, "invalid_values"],
    [
      "list values",
      "surface/send",
      { text: "hi", values: [] },
      "invalid_values",
    ],
    [
      "large values",
      "surface/send",
      { text: "hi", values: { a: big(MAX_SURFACE_VALUES_BYTES) } },
      "values_too_large",
    ],
    [
      "multi-byte draft",
      "surface/draft",
      { values: { a: "中".repeat(MAX_SURFACE_VALUES_BYTES / 2) } },
      "values_too_large",
    ],
    [
      "non-JSON draft",
      "surface/draft",
      { values: { a: BigInt(1) } },
      "invalid_values",
    ],
    ["asset path", "surface/asset", { path: 1 }, "invalid_path"],
    [
      "call id",
      "surface/call-open",
      { callId: "", tool: "t" },
      "invalid_call_id",
    ],
    [
      "tool name",
      "surface/call-open",
      { callId: "a", tool: " " },
      "invalid_tool_name",
    ],
    [
      "tool arguments",
      "surface/call-open",
      { callId: "a", tool: "t", arguments: [] },
      "invalid_tool_args",
    ],
    [
      "large tool arguments",
      "surface/call-open",
      {
        callId: "a",
        tool: "t",
        arguments: { a: big(MAX_SURFACE_CALL_ARGS_BYTES) },
      },
      "tool_args_too_large",
    ],
    [
      "call message type",
      "surface/call-send",
      { callId: "a", data: "x" },
      "invalid_call_message",
    ],
    [
      "display mode",
      "ui/request-display-mode",
      { mode: "x" },
      "invalid_display_mode",
    ],
    ["protocol version", "surface/ready", {}, "unsupported_version"],
  ])("rejects bad %s", (_name, method, params, reason) => {
    expect(parse(method, params)).toMatchObject({ kind: "rejected", reason });
  });

  it("accepts values at the stated limits and strips anything that is not JSON", () => {
    expect(
      parse("surface/send", {
        text: big(MAX_SURFACE_MESSAGE_LENGTH),
        values: { when: new Date(0), nested: new Map([["a", 1]]) },
      }),
    ).toMatchObject({
      kind: "send",
      values: { when: "1970-01-01T00:00:00.000Z", nested: {} },
    });
    expect(
      parse("surface/call-open", {
        callId: "a",
        tool: "t",
        arguments: { a: big(MAX_SURFACE_CALL_ARGS_BYTES - 20) },
      }),
    ).toMatchObject({ kind: "call-open" });
  });

  it("does not offer the plugin-page methods", () => {
    for (const method of [
      "ui/message",
      "tools/call",
      "ui/initialize",
      "nope",
    ]) {
      expect(parse(method, { name: "t" })).toMatchObject({
        kind: "unknown-method",
      });
    }
    expect(parseSurfaceMessage("hello")).toBeNull();
    expect(parseSurfaceMessage({ method: "surface/ready" })).toBeNull();
  });
});
