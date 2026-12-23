import { describe, expect, it } from "vitest";

import {
  buildFrameHtml,
  buildInnerCsp,
  SANDBOX_ATTRIBUTES,
  validateAllowedDomains,
} from "./frame-html";
import { buildThemeStyle, SANDBOX_THEME_TOKENS } from "./theme";

describe("validateAllowedDomains", () => {
  it("accepts only bare https origins and ignores everything else", () => {
    const allowed = validateAllowedDomains([
      "https://api.example.com",
      "https://api.example.com:8443",
      "https://api.example.com", // duplicate
      "HTTPS://API.EXAMPLE.ORG",
      "http://insecure.example.com",
      "https://example.com/path",
      "https://example.com/",
      "https://*.example.com",
      "https://user:pass@example.com",
      "https://example.com?q=1",
      "https://example.com#frag",
      "javascript:alert(1)",
      "not a url",
      "",
    ]);

    expect(allowed).toEqual([
      "https://api.example.com",
      "https://api.example.com:8443",
      "https://api.example.org",
    ]);
  });
});

describe("theme CSS variable allowlist", () => {
  it("passes only allowlisted CSS variables and rejects unsafe values", () => {
    const style = buildThemeStyle({
      colorScheme: "dark",
      vars: {
        foreground: "oklch(0.95 0 0)",
        primary: "oklch(0.6 0.1 240)",
        // 越权变量与注入值均应被忽略
        ...({
          "secret-token": "leaked",
          background: "oklch(0.1 0 0)",
          "agent-1": "red; position:fixed",
          "agent-4": "url(https://evil.example/a.png)",
        } as Record<string, string>),
      },
    });

    expect(style).toContain("color-scheme:dark");
    expect(style).toContain("--foreground:oklch(0.95 0 0)");
    expect(style).toContain("--primary:oklch(0.6 0.1 240)");
    expect(style).not.toContain("--secret-token");
    expect(style).not.toContain("--background");
    expect(style).not.toContain("--agent-1");
    expect(style).not.toContain("--agent-4");
    expect(SANDBOX_THEME_TOKENS).toHaveLength(13);
  });
});

describe("buildFrameHtml two-layer isolation and CSP", () => {
  it("produces an outer sandboxed iframe wrapping an inner sandboxed iframe with strict CSP in both", () => {
    const built = buildFrameHtml("<p>hello</p><script>window.x=1</script>", {
      theme: {
        colorScheme: "light",
        vars: { foreground: "oklch(0.2 0 0)", primary: "oklch(0.5 0.1 240)" },
      },
      title: "Plugin Widget",
    });

    expect(SANDBOX_ATTRIBUTES).toBe("allow-scripts allow-forms");

    expect(built.outerCsp).toContain("default-src 'none'");
    expect(built.outerCsp).toContain("script-src 'unsafe-inline'");
    expect(built.outerCsp).toContain("style-src 'unsafe-inline'");
    expect(built.outerCsp).toContain("img-src data: blob:");
    expect(built.outerCsp).toContain("font-src data:");
    expect(built.outerCsp).toContain("connect-src 'none'");
    expect(built.outerCsp).toContain("form-action 'none'");
    expect(built.outerCsp).toContain("frame-src about:");
    expect(built.outerCsp).not.toContain("https:");

    expect(built.innerCsp).toContain("default-src 'none'");
    expect(built.innerCsp).toContain("script-src 'unsafe-inline'");
    expect(built.innerCsp).toContain("style-src 'unsafe-inline'");
    expect(built.innerCsp).toContain("img-src data: blob:");
    expect(built.innerCsp).toContain("font-src data:");
    expect(built.innerCsp).toContain("connect-src 'none'");
    expect(built.innerCsp).toContain("form-action 'none'");
    expect(built.innerCsp).toContain("frame-src 'none'");

    expect(built.outerHtml).toContain(
      `http-equiv="Content-Security-Policy" content="${built.outerCsp}"`,
    );
    expect(built.outerHtml).toContain('sandbox="allow-scripts allow-forms"');
    expect(built.outerHtml).toContain('referrerpolicy="no-referrer"');
    expect(built.outerHtml).toContain('title="Plugin Widget"');
    expect(built.outerHtml).toContain('srcdoc="');

    expect(built.innerHtml).toContain(
      `http-equiv="Content-Security-Policy" content="${built.innerCsp}"`,
    );
    expect(built.innerHtml).toContain("prefers-reduced-motion: reduce");
    expect(built.innerHtml).toContain(
      "<p>hello</p><script>window.x=1</script>",
    );
    expect(built.innerHtml).toContain("Object.freeze");
    // 宿主消息通过外层 frame.contentWindow.postMessage 真实派发，不再使用合成 MessageEvent 或 MessageChannel
    expect(built.innerHtml).not.toContain("MessageChannel");
    expect(built.innerHtml).not.toContain("new MessageEvent");
    // 内层桥接脚本不主动发送 ui/initialize，避免在页面监听器挂载前触发工具推送
    expect(built.innerHtml).not.toContain("ui/initialize");
    expect(built.outerHtml).toContain("frame.contentWindow.postMessage");
    expect(built.outerHtml).toContain("navigator.userActivation");
    expect(built.outerHtml).toContain("User activation required");
  });

  it("adds only validated bare https domains to connect/img/script/style/font-src in inner CSP", () => {
    const built = buildFrameHtml("<p>plugin</p>", {
      domains: [
        "https://api.example.com",
        "http://bad.example.com",
        "https://bad.example.com/sub",
      ],
    });

    expect(built.allowedDomains).toEqual(["https://api.example.com"]);
    expect(built.innerCsp).toContain("connect-src https://api.example.com");
    expect(built.innerCsp).toContain(
      "img-src data: blob: https://api.example.com",
    );
    expect(built.innerCsp).toContain(
      "script-src 'unsafe-inline' https://api.example.com",
    );
    expect(built.innerCsp).toContain(
      "style-src 'unsafe-inline' https://api.example.com",
    );
    expect(built.innerCsp).toContain("font-src data: https://api.example.com");
    expect(built.innerCsp).not.toContain("bad.example.com");

    // 内层还受外层策略约束：外层放行同一批域名，且仍只能装 srcdoc
    expect(built.outerCsp).toContain("connect-src https://api.example.com;");
    expect(built.outerCsp).toContain("frame-src about:");
    expect(built.outerCsp).not.toContain("bad.example.com");
    expect(buildInnerCsp()).toContain("connect-src 'none'");
  });

  it("escapes HTML attribute characters safely in outer srcdoc attribute", () => {
    const built = buildFrameHtml('<div data-x="1&2">ok</div>');
    expect(built.outerHtml).toContain(
      "&lt;div data-x=&quot;1&amp;2&quot;&gt;ok&lt;/div&gt;",
    );
    expect(built.innerHtml).toContain('<div data-x="1&2">ok</div>');
  });

  it("clamps inner iframe height to MAX_SANDBOX_FRAME_HEIGHT in outer relay script", () => {
    const built = buildFrameHtml("<p>tall</p>");
    expect(built.outerHtml).toMatch(
      /Math\.min\(\s*12000,\s*Math\.max\(\s*40,\s*Math\.ceil\(msg\.params\.height\)\)/,
    );
  });
});
