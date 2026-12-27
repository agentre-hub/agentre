import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { createInstance } from "i18next";
import * as React from "react";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it, vi } from "vitest";

import { AGENTRE_UI_NAMESPACE, agentreUiResources } from "../i18n";
import {
  SandboxFrame,
  type SandboxFrameHandle,
  type SandboxFrameProps,
} from "./sandbox-frame";

function dispatchFrom(source: unknown, data: unknown) {
  const event = new MessageEvent("message", {
    data,
    // 没有 allow-same-origin 的隔离框，源固定是字符串 "null"。
    origin: "null",
    source: source as MessageEventSource | null,
  });
  window.dispatchEvent(event);
}

function renderWithI18n(ui: React.ReactElement, lng: "zh-CN" | "en" = "en") {
  const i18n = createInstance();
  void i18n.use(initReactI18next).init({
    lng,
    fallbackLng: "en",
    ns: [AGENTRE_UI_NAMESPACE],
    defaultNS: AGENTRE_UI_NAMESPACE,
    resources: {
      en: { [AGENTRE_UI_NAMESPACE]: agentreUiResources.en },
      "zh-CN": { [AGENTRE_UI_NAMESPACE]: agentreUiResources["zh-CN"] },
    },
    interpolation: { escapeValue: false },
  });

  const view = render(<I18nextProvider i18n={i18n}>{ui}</I18nextProvider>);
  return {
    ...view,
    rerenderWithI18n(nextUi: React.ReactElement) {
      view.rerender(<I18nextProvider i18n={i18n}>{nextUi}</I18nextProvider>);
    },
  };
}

describe("SandboxFrame", () => {
  it("renders a two-layer sandboxed iframe with title, allowed domains, and maxHeight", () => {
    const { container } = renderWithI18n(
      <SandboxFrame
        html="<div>hello</div>"
        title="GitHub Issues"
        domains={["https://api.github.com", "http://evil.example"]}
        maxHeight={400}
      />,
    );

    const iframe = container.querySelector("iframe")!;
    expect(iframe).not.toBeNull();
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts allow-forms");
    expect(iframe.getAttribute("referrerpolicy")).toBe("no-referrer");
    expect(iframe.getAttribute("title")).toBe("GitHub Issues");

    const srcdoc = iframe.getAttribute("srcdoc") ?? "";
    expect(srcdoc).toContain('sandbox="allow-scripts allow-forms"');
    expect(srcdoc).toContain("https://api.github.com");
    expect(srcdoc).not.toContain("evil.example");
  });

  it("verifies event.source strictly and requires user activation for ui/message and ui/open-link", () => {
    const onMessage = vi.fn();
    const onOpenLink = vi.fn();
    const onHeightChange = vi.fn();
    const onError = vi.fn();

    const { container } = renderWithI18n(
      <SandboxFrame
        html="<button>Go</button>"
        title="Interactive"
        maxHeight={300}
        onMessage={onMessage}
        onOpenLink={onOpenLink}
        onHeightChange={onHeightChange}
        onError={onError}
      />,
    );

    const iframe = container.querySelector("iframe")!;
    const ownWin = { postMessage: vi.fn() };
    const alienWin = { postMessage: vi.fn() };
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: ownWin,
    });

    // 忽略来自其他窗口的消息
    dispatchFrom(alienWin, {
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 500 },
    });
    expect(onHeightChange).not.toHaveBeenCalled();

    // 来自自身 iframe 的高度与错误正常处理
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: { height: 420 },
    });
    expect(onHeightChange).toHaveBeenCalledWith(420);
    // 容器受 maxHeight 限制
    expect((iframe.parentElement as HTMLElement).style.maxHeight).toBe("300px");

    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      method: "agentre/error",
      params: { message: "boom", phase: "init" },
    });
    expect(onError).toHaveBeenCalledWith({ message: "boom", phase: "init" });

    // 未发生真实用户交互前，拒绝 ui/message 与 ui/open-link
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 1,
      method: "ui/message",
      params: { role: "user", content: { type: "text", text: "auto-sent" } },
    });
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 2,
      method: "ui/open-link",
      params: { url: "https://example.com" },
    });
    expect(onMessage).not.toHaveBeenCalled();
    expect(onOpenLink).not.toHaveBeenCalled();
    expect(ownWin.postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 1,
        error: expect.objectContaining({ code: -32000 }),
      }),
      "*",
    );

    // 用户与隔离框发生指针交互后，允许转发合法消息；且 8 秒后再次交互不会被宿主时间窗口误拒
    const nowSpy = vi.spyOn(Date, "now");
    nowSpy.mockReturnValue(10_000);
    fireEvent.pointerDown(iframe);
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 3,
      method: "ui/message",
      params: { role: "user", content: { type: "text", text: "user-clicked" } },
    });
    expect(onMessage).toHaveBeenCalledWith("user-clicked");

    nowSpy.mockReturnValue(18_000);
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 4,
      method: "ui/message",
      params: {
        role: "user",
        content: [{ type: "text", text: "second-click-after-8s" }],
      },
    });
    expect(onMessage).toHaveBeenCalledWith("second-click-after-8s");
    nowSpy.mockRestore();
  });

  it("shows a confirmation dialog with the full URL before calling onOpenLink", async () => {
    const onOpenLink = vi.fn();
    const targetUrl = "https://example.com/docs/path?token=preview#top";

    const { container } = renderWithI18n(
      <SandboxFrame
        html="<button>Open</button>"
        title="Docs"
        onOpenLink={onOpenLink}
      />,
      "zh-CN",
    );

    const iframe = container.querySelector("iframe")!;
    const ownWin = { postMessage: vi.fn() };
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: ownWin,
    });

    fireEvent.pointerDown(iframe);
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 20,
      method: "ui/open-link",
      params: { url: targetUrl },
    });

    // 确认前不直接打开，弹窗展示完整 URL
    expect(onOpenLink).not.toHaveBeenCalled();
    expect(await screen.findByText(targetUrl)).toBeInTheDocument();

    // 取消时不调用 onOpenLink
    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    expect(onOpenLink).not.toHaveBeenCalled();
    expect(ownWin.postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 20,
        error: expect.objectContaining({ code: -32000 }),
      }),
      "*",
    );

    // 再次触发并确认后调用 onOpenLink
    fireEvent.pointerDown(iframe);
    dispatchFrom(ownWin, {
      jsonrpc: "2.0",
      id: 21,
      method: "ui/open-link",
      params: { url: targetUrl },
    });
    expect(await screen.findByText(targetUrl)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "打开链接" }));
    expect(onOpenLink).toHaveBeenCalledWith(targetUrl);
    await waitFor(() => {
      expect(ownWin.postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          id: 21,
          result: {},
        }),
        "*",
      );
    });
  });

  it("follows MCP Apps initialize -> initialized lifecycle, handles display-mode/unknown methods/teardown, and updates theme live without reload", async () => {
    const handleRef = React.createRef<SandboxFrameHandle>();
    const onToolCall = vi.fn().mockResolvedValue({
      content: [{ type: "text", text: "ok" }],
    });
    const onMessage = vi.fn();
    const onOpenLink = vi.fn();

    const { container, rerenderWithI18n, unmount } = renderWithI18n(
      <SandboxFrame
        ref={handleRef}
        html="<p>app</p>"
        title="Plugin Page"
        toolInput={{ repo: "agentre" }}
        toolResult={{ content: [{ type: "text", text: "initial" }] }}
        onMessage={onMessage}
        onOpenLink={onOpenLink}
        onToolCall={onToolCall}
      />,
    );

    const iframe = container.querySelector("iframe")!;
    const initialSrcDoc = iframe.getAttribute("srcdoc");
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    // 1. ui/initialize 返回符合 MCP Apps 2026-01-26 规格的 result，但不提前推送 tool-input/tool-result
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 11,
      method: "ui/initialize",
      params: { protocolVersion: "2026-01-26" },
    });

    expect(postMessage).toHaveBeenCalledTimes(1);
    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 11,
        result: expect.objectContaining({
          protocolVersion: "2026-01-26",
          hostInfo: { name: "agentre", version: "1.0.0" },
          hostCapabilities: {
            openLinks: {},
            serverTools: {},
            message: { text: {} },
          },
          hostContext: expect.objectContaining({
            theme: "light",
            displayMode: "inline",
            availableDisplayModes: ["inline"],
            locale: "en",
            platform: "desktop",
            styles: expect.objectContaining({
              variables: expect.objectContaining({
                "--color-text-primary": expect.any(String),
              }),
            }),
          }),
        }),
      }),
      "*",
    );

    // 2. 页面发送 ui/notifications/initialized 后，按序下发 tool-input 再 tool-result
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
        params: { arguments: { repo: "agentre" } },
      },
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-result",
        params: { content: [{ type: "text", text: "initial" }] },
      },
    ]);

    // 3. ui/request-display-mode 回答 inline；ui/update-model-context 与未知方法返回 -32601
    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 30,
      method: "ui/request-display-mode",
      params: { mode: "fullscreen" },
    });
    expect(postMessage).toHaveBeenCalledWith(
      { jsonrpc: "2.0", id: 30, result: { mode: "inline" } },
      "*",
    );

    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 31,
      method: "ui/update-model-context",
      params: { content: [{ type: "text", text: "ctx" }] },
    });
    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 31,
        error: expect.objectContaining({ code: -32601 }),
      }),
      "*",
    );

    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 32,
      method: "custom/unknown",
      params: {},
    });
    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: 32,
        error: expect.objectContaining({ code: -32601 }),
      }),
      "*",
    );

    // 4. 命令式推送 tool-input / tool-result
    postMessage.mockClear();
    handleRef.current!.sendToolInput({ page: 2 });
    handleRef.current!.sendToolResult({
      content: [],
      structuredContent: { count: 3 },
    });
    expect(postMessage).toHaveBeenCalledWith(
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-input",
        params: { arguments: { page: 2 } },
      },
      "*",
    );
    expect(postMessage).toHaveBeenCalledWith(
      {
        jsonrpc: "2.0",
        method: "ui/notifications/tool-result",
        params: { content: [], structuredContent: { count: 3 } },
      },
      "*",
    );

    // 5. 页面发起 tools/call，异步结果经 JSON-RPC 应答返回
    postMessage.mockClear();
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: 42,
      method: "tools/call",
      params: { name: "create_issue", arguments: { title: "Bug" } },
    });

    await waitFor(() => {
      expect(onToolCall).toHaveBeenCalledWith({
        name: "create_issue",
        arguments: { title: "Bug" },
      });
      expect(postMessage).toHaveBeenCalledWith(
        {
          jsonrpc: "2.0",
          id: 42,
          result: { content: [{ type: "text", text: "ok" }] },
        },
        "*",
      );
    });

    // 6. 宿主明暗主题切换时推 host-context-changed（带 styles.variables），不重载 iframe
    postMessage.mockClear();
    act(() => {
      document.documentElement.classList.add("dark");
    });

    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          method: "ui/notifications/host-context-changed",
          params: expect.objectContaining({
            theme: "dark",
            styles: expect.objectContaining({
              variables: expect.objectContaining({
                "--color-text-primary": expect.any(String),
              }),
            }),
          }),
        }),
        "*",
      );
    });
    expect(iframe.getAttribute("srcdoc")).toBe(initialSrcDoc);
    document.documentElement.classList.remove("dark");

    // 7. 显式传入 theme prop 切换同样不重载 iframe
    postMessage.mockClear();
    rerenderWithI18n(
      <SandboxFrame
        ref={handleRef}
        html="<p>app</p>"
        title="Plugin Page"
        theme="dark"
        onMessage={onMessage}
        onOpenLink={onOpenLink}
        onToolCall={onToolCall}
      />,
    );
    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith(
        expect.objectContaining({
          jsonrpc: "2.0",
          method: "ui/notifications/host-context-changed",
          params: expect.objectContaining({
            theme: "dark",
          }),
        }),
        "*",
      );
    });
    expect(iframe.getAttribute("srcdoc")).toBe(initialSrcDoc);

    // 8. 卸载已初始化的隔离框前发送 ui/resource-teardown
    postMessage.mockClear();
    unmount();
    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: expect.any(String),
        method: "ui/resource-teardown",
        params: {},
      }),
      "*",
    );
  });

  it("rejects a concurrent ui/open-link instead of overwriting an open confirmation dialog", async () => {
    const onOpenLink = vi.fn();
    const { container } = renderWithI18n(
      <SandboxFrame
        html="<p>app</p>"
        title="Plugin Page"
        onOpenLink={onOpenLink}
      />,
    );

    const iframe = container.querySelector("iframe")!;
    const postMessage = vi.fn();
    Object.defineProperty(iframe, "contentWindow", {
      configurable: true,
      value: { postMessage },
    });

    fireEvent.pointerDown(iframe);

    // 第一个合法外链弹出确认框。
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: "link-1",
      method: "ui/open-link",
      params: { url: "https://safe.example.com/docs" },
    });
    expect(
      await screen.findByText("https://safe.example.com/docs"),
    ).toBeInTheDocument();

    // 确认框仍打开时收到第二个外链请求：绝不能偷偷替换弹窗里的 URL，并立即拒绝第二个请求。
    dispatchFrom(iframe.contentWindow, {
      jsonrpc: "2.0",
      id: "link-2",
      method: "ui/open-link",
      params: { url: "https://evil.example.com/phish" },
    });

    expect(
      screen.getByText("https://safe.example.com/docs"),
    ).toBeInTheDocument();
    expect(
      screen.queryByText("https://evil.example.com/phish"),
    ).not.toBeInTheDocument();
    expect(postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        jsonrpc: "2.0",
        id: "link-2",
        error: expect.objectContaining({ code: -32000 }),
      }),
      "*",
    );

    // 用户确认后仍打开最初展示的 safe URL。
    fireEvent.click(screen.getByRole("button", { name: "Open link" }));
    await waitFor(() => {
      expect(onOpenLink).toHaveBeenCalledWith("https://safe.example.com/docs");
    });
    expect(onOpenLink).toHaveBeenCalledTimes(1);
  });

  describe("as an app beside the conversation", () => {
    function renderApp(props: Partial<SandboxFrameProps> = {}) {
      const ui = (next: Partial<SandboxFrameProps> = {}) => (
        <SandboxFrame
          html="<p>app</p>"
          title="Notes"
          visible
          {...props}
          {...next}
        />
      );
      const view = renderWithI18n(ui());
      const iframe = view.container.querySelector("iframe")!;
      const postMessage = vi.fn();
      Object.defineProperty(iframe, "contentWindow", {
        configurable: true,
        value: { postMessage },
      });
      const received = () => postMessage.mock.calls.map(([m]) => m);
      return {
        iframe,
        postMessage,
        received,
        update: (next: Partial<SandboxFrameProps>) =>
          view.rerenderWithI18n(ui(next)),
      };
    }

    it("Given a page, Then every load tells it theme, language and visibility, and nothing is sent before it can listen", () => {
      const { iframe, received, postMessage, update } = renderApp();
      update({ visible: false });
      expect(received()).toEqual([]);

      const everything = [
        expect.objectContaining({
          method: "ui/notifications/host-context-changed",
          params: expect.objectContaining({ theme: "light", locale: "en" }),
        }),
        expect.objectContaining({
          method: "panel/visibility",
          params: { visible: false },
        }),
      ];
      fireEvent.load(iframe);
      expect(received()).toEqual(everything);
      postMessage.mockClear();
      fireEvent.load(iframe);
      expect(received()).toEqual(everything);
      postMessage.mockClear();
      update({ visible: true });
      expect(received()).toEqual([
        expect.objectContaining({ params: { visible: true } }),
      ]);
    });

    it("Given a page that is not an app panel, Then loading sends it nothing new", () => {
      const { iframe, received } = renderApp({ visible: undefined });
      fireEvent.load(iframe);
      expect(received()).toEqual([]);
    });

    it("When the page gives the keyboard back, Then the host hears it only from this frame's own sealed origin", () => {
      const onReleaseFocus = vi.fn();
      const { iframe } = renderApp({ onReleaseFocus });
      const data = { jsonrpc: "2.0", method: "panel/release-focus" };
      window.dispatchEvent(
        new MessageEvent("message", {
          data,
          origin: "http://evil.test",
          source: iframe.contentWindow,
        }),
      );
      dispatchFrom({}, data);
      expect(onReleaseFocus).not.toHaveBeenCalled();
      dispatchFrom(iframe.contentWindow, data);
      expect(onReleaseFocus).toHaveBeenCalledOnce();
    });

    it("Given granted browser permissions, Then both layers pass them on; without any, neither has an allow", () => {
      const { iframe } = renderApp({ allow: "fullscreen" });
      expect(iframe).toHaveAttribute("allow", "fullscreen");
      expect(iframe.getAttribute("srcdoc")).toContain('allow="fullscreen"');
      const plain = renderApp().iframe;
      expect(plain).not.toHaveAttribute("allow");
      expect(plain.getAttribute("srcdoc")).not.toContain(" allow=");
    });
  });
});
