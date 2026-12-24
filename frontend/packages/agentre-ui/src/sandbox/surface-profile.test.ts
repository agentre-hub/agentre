import { describe, expect, it, vi } from "vitest";

import { buildFrameHtml, buildInnerCsp, buildOuterCsp } from "./frame-html";

type Message = Record<string, unknown>;

function lastScript(html: string): string {
  const start = html.lastIndexOf("<script>") + "<script>".length;
  return html.slice(start, html.lastIndexOf("</script>"));
}

/** 在假窗口里真正执行外层中继脚本，返回从内层发消息的入口与两侧收到的内容。 */
function runOuterRelay(outerHtml: string, navigatorStub: object) {
  const toHost = vi.fn();
  const toPage = vi.fn();
  const inner = { postMessage: toPage, focus: vi.fn() };
  const parent = { postMessage: toHost };
  const frame = {
    contentWindow: inner,
    style: {} as Record<string, string>,
  };
  const others = new Map<string, () => void>();
  let listener: (event: { source: unknown; data: unknown }) => void = () => {};
  const windowStub = {
    parent,
    addEventListener: (type: string, fn: typeof listener) => {
      if (type === "message") listener = fn;
      else others.set(type, fn as () => void);
    },
  };
  new Function("window", "document", "navigator", lastScript(outerHtml))(
    windowStub,
    { getElementById: () => frame },
    navigatorStub,
  );
  return {
    toHost,
    toPage,
    inner,
    focusOuter: () => others.get("focus")?.(),
    fromPage: (data: Message) => listener({ source: inner, data }),
    fromElsewhere: (data: Message) => listener({ source: {}, data }),
  };
}

const active = { userActivation: { isActive: true } };
const idle = { userActivation: { isActive: false } };
const unsupported = {};

const send = (id: number, extra: Message = {}): Message => ({
  jsonrpc: "2.0",
  id,
  method: "surface/send",
  params: { text: "hi", values: {} },
  ...extra,
});

describe("surface profile colour scheme", () => {
  const outerRoot = (html: string) => /<html[^>]*>/.exec(html)?.[0];

  it("declares the host's scheme on the outer document, and leaves pages and apps without one", () => {
    const surface = buildFrameHtml("<p>x</p>", {
      theme: "dark",
      surface: { hasAssets: false },
    });
    const page = buildFrameHtml("<p>x</p>", { theme: "dark" });

    expect(outerRoot(surface.outerHtml)).toContain("color-scheme:dark");
    expect(outerRoot(page.outerHtml)).toBe('<html lang="zh-CN">');
  });
});

describe("surface profile CSP", () => {
  it("adds blob: to script-src only when the plugin ships assets, and changes nothing else for page scripts", () => {
    const withAssets = buildFrameHtml("<p>x</p>", {
      surface: { hasAssets: true },
    });
    const withoutAssets = buildFrameHtml("<p>x</p>", {
      surface: { hasAssets: false },
    });
    const page = buildFrameHtml("<p>x</p>");

    expect(withAssets.innerCsp).toContain("script-src 'unsafe-inline' blob:;");
    // worker-src 会回落到 script-src，放行脚本时必须单独关掉
    expect(withAssets.innerCsp).toContain("worker-src 'none'");
    expect(
      withAssets.innerCsp
        .replace(
          "script-src 'unsafe-inline' blob:",
          "script-src 'unsafe-inline'",
        )
        .replace("; worker-src 'none'", ""),
    ).toBe(page.innerCsp);
    expect(withoutAssets.innerCsp).toBe(page.innerCsp);
    expect(withoutAssets.outerCsp).toBe(buildOuterCsp());
    expect(page.outerCsp).toBe(buildOuterCsp());
    expect(page.innerCsp).toBe(buildInnerCsp());
    expect(page.innerCsp).not.toMatch(/script-src[^;]*blob:/);
  });

  it("states every allowance in the outer policy too, because srcdoc frames inherit it, and still lets the outer frame hold nothing but srcdoc", () => {
    const { outerCsp } = buildFrameHtml("", {
      domains: ["https://api.example.com"],
      surface: { hasAssets: true },
    });
    expect(outerCsp).toContain(
      "script-src 'unsafe-inline' blob: https://api.example.com;",
    );
    expect(outerCsp).toContain("connect-src https://api.example.com;");
    expect(outerCsp).toContain("img-src data: blob: https://api.example.com;");
    expect(outerCsp).toContain("worker-src 'none'");
    expect(outerCsp).toContain("frame-src about:;");
    expect(outerCsp).toContain("form-action 'none'");

    // 插件自带页面同样如此；没有声明域名的页面与网页应用仍然全部不放行
    expect(
      buildFrameHtml("", { domains: ["https://api.example.com"] }).outerCsp,
    ).toBe(buildOuterCsp(["https://api.example.com"]));
    expect(buildFrameHtml("").outerCsp).toContain("connect-src 'none'");
  });

  it("lets a page that declared it show images from any https site, and widens nothing else", () => {
    const surface = { hasAssets: true };
    const plain = buildFrameHtml("", { surface });
    const built = buildFrameHtml("", {
      surface: { ...surface, remoteImages: true },
    });
    for (const key of ["outerCsp", "innerCsp"] as const) {
      expect(plain[key]).toContain("img-src data: blob:;");
      expect(built[key]).toBe(
        plain[key].replace(
          "img-src data: blob:;",
          "img-src data: blob: https:;",
        ),
      );
    }
  });

  it("keeps declared domains next to blob:", () => {
    const { innerCsp } = buildFrameHtml("", {
      domains: ["https://api.example.com", "http://bad.example.com"],
      surface: { hasAssets: true },
    });
    expect(innerCsp).toContain(
      "script-src 'unsafe-inline' blob: https://api.example.com;",
    );
    expect(innerCsp).toContain("connect-src https://api.example.com;");
    expect(innerCsp).not.toContain("bad.example.com");
  });
});

describe("surface profile outer relay", () => {
  const { outerHtml } = buildFrameHtml("", { surface: { hasAssets: false } });

  it("forwards a send only while the browser reports a real activation", () => {
    const clicked = runOuterRelay(outerHtml, active);
    clicked.fromPage(send(1));
    expect(clicked.toHost).toHaveBeenCalledWith(
      expect.objectContaining({ method: "surface/send", userActivated: true }),
      "*",
    );

    for (const navigatorStub of [idle, unsupported]) {
      const relay = runOuterRelay(outerHtml, navigatorStub);
      relay.fromPage(send(2));
      relay.fromPage({
        jsonrpc: "2.0",
        id: 3,
        method: "ui/open-link",
        params: { url: "https://example.com" },
      });
      expect(relay.toHost).not.toHaveBeenCalled();
      expect(relay.toPage.mock.calls.map(([msg]) => msg)).toEqual([
        expect.objectContaining({
          id: 2,
          error: expect.objectContaining({
            code: -32000,
            data: { reason: "user_activation_required" },
          }),
        }),
        expect.objectContaining({ id: 3, error: expect.anything() }),
      ]);
    }
  });

  it("overwrites any userActivated value the page supplies with the outer layer's own reading", () => {
    const open: Message = {
      jsonrpc: "2.0",
      id: 1,
      method: "surface/call-open",
      params: { callId: "a", tool: "t" },
    };
    for (const [navigatorStub, expected] of [
      [active, true],
      [idle, false],
      [unsupported, false],
    ] as const) {
      const relay = runOuterRelay(outerHtml, navigatorStub);
      relay.fromPage({ ...open, userActivated: !expected });
      expect(relay.toHost).toHaveBeenCalledWith(
        expect.objectContaining({ userActivated: expected }),
        "*",
      );
    }
  });

  it("hands focus on to the page, so returning focus to the frame reaches the control inside", () => {
    const relay = runOuterRelay(outerHtml, idle);
    vi.useFakeTimers();
    relay.focusOuter();
    vi.runAllTimers();
    expect(relay.inner.focus).toHaveBeenCalledTimes(1);

    const page = runOuterRelay(buildFrameHtml("").outerHtml, idle);
    page.focusOuter();
    vi.runAllTimers();
    vi.useRealTimers();
    expect(page.inner.focus).not.toHaveBeenCalled();
  });

  it("ignores messages that do not come from the inner frame", () => {
    const relay = runOuterRelay(outerHtml, active);
    relay.fromElsewhere(send(1));
    expect(relay.toHost).not.toHaveBeenCalled();
  });
});

describe("page profile stays as it is", () => {
  it("still lets ui/message through when the browser has no userActivation API and adds no fields", () => {
    const { outerHtml } = buildFrameHtml("");
    const message: Message = {
      jsonrpc: "2.0",
      id: 1,
      method: "ui/message",
      params: { content: { type: "text", text: "hi" } },
    };
    const relay = runOuterRelay(outerHtml, unsupported);
    relay.fromPage(message);
    expect(relay.toHost).toHaveBeenCalledWith(message, "*");

    const blocked = runOuterRelay(outerHtml, idle);
    blocked.fromPage(message);
    expect(blocked.toHost).not.toHaveBeenCalled();
  });

  it("exposes window.ui and the automatic ready notification only to page-profile content", () => {
    const page = buildFrameHtml("").innerHtml;
    const surface = buildFrameHtml("", {
      surface: { hasAssets: false },
    }).innerHtml;
    expect(page).toContain('Object.defineProperty(window, "ui"');
    expect(page).toContain("agentre/ready");
    expect(surface).not.toContain('Object.defineProperty(window, "ui"');
    expect(surface).not.toContain("agentre/ready");
    expect(surface).toContain("agentre/error");
  });
});
