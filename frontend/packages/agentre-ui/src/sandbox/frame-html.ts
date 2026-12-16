/**
 * 两层隔离框的纯 HTML 生成函数，供插件页面与网页应用共用。
 *
 * 隔离结构由浏览器实测锁定：
 * - 外层 iframe：`sandbox="allow-scripts allow-forms"`，srcdoc 内只有唯一一个同样
 *   sandbox 的内层 iframe 与极简中继脚本；
 * - 两层均带严格 CSP meta：单层 iframe 可经自导航带出数据，两层可以挡住；
 * - 外层中继以真实 `postMessage` 双向转发 MCP Apps JSON-RPC 2.0 消息（保证内层
 *   `event.source === window.parent`），并在外层可信上下文核验 `navigator.userActivation.isActive`；
 * - 生成函数保持纯函数无副作用，浏览器隔离测试可直接复用。
 */

import {
  MAX_SANDBOX_FRAME_HEIGHT,
  MAX_SANDBOX_MESSAGE_LENGTH,
  MIN_SANDBOX_FRAME_HEIGHT,
} from "./protocol";
import {
  buildThemeStyle,
  normalizeSandboxTheme,
  type SandboxColorScheme,
  type SandboxTheme,
} from "./theme";

export const SANDBOX_ATTRIBUTES = "allow-scripts allow-forms";

export interface BuildFrameHtmlOptions {
  theme?: SandboxTheme | SandboxColorScheme;
  /** 插件页面声明允许访问的外部 https 源，仅接受裸 https origin，其余忽略。 */
  domains?: readonly string[];
  /** 文档语言，默认 zh-CN。 */
  lang?: string;
  /** 内层 iframe 的无障碍标题。 */
  title?: string;
}

export interface BuiltFrameHtml {
  outerHtml: string;
  innerHtml: string;
  outerCsp: string;
  innerCsp: string;
  allowedDomains: string[];
}

// 仅接受裸 https origin（无路径、无查询串、无用户信息、无通配符）。
const BARE_HTTPS_ORIGIN = /^https:\/\/[a-z0-9.-]+(?::\d{1,5})?$/i;

export function validateAllowedDomains(domains?: readonly string[]): string[] {
  if (!domains?.length) return [];
  const seen = new Set<string>();
  const result: string[] = [];

  for (const raw of domains) {
    if (typeof raw !== "string") continue;
    const trimmed = raw.trim();
    if (!BARE_HTTPS_ORIGIN.test(trimmed)) continue;
    try {
      const parsed = new URL(trimmed);
      if (parsed.protocol !== "https:") continue;
      if (parsed.username || parsed.password) continue;
      if (parsed.pathname !== "/" || parsed.search || parsed.hash) continue;
      // 要求输入本身就是裸 origin，不包含尾部 `/` 或异常主机名
      if (parsed.origin !== trimmed.toLowerCase()) continue;
      if (!seen.has(parsed.origin)) {
        seen.add(parsed.origin);
        result.push(parsed.origin);
      }
    } catch {
      continue;
    }
  }

  return result;
}

export function buildOuterCsp(): string {
  return [
    "default-src 'none'",
    "script-src 'unsafe-inline'",
    "style-src 'unsafe-inline'",
    "img-src data: blob:",
    "font-src data:",
    "connect-src 'none'",
    "form-action 'none'",
    "base-uri 'none'",
    "frame-src about:",
  ].join("; ");
}

export function buildInnerCsp(domains?: readonly string[]): string {
  const allowed = validateAllowedDomains(domains);
  const extra = allowed.length > 0 ? ` ${allowed.join(" ")}` : "";
  const connectSrc = allowed.length > 0 ? allowed.join(" ") : "'none'";

  return [
    "default-src 'none'",
    `script-src 'unsafe-inline'${extra}`,
    `style-src 'unsafe-inline'${extra}`,
    `img-src data: blob:${extra}`,
    `font-src data:${extra}`,
    `connect-src ${connectSrc}`,
    "form-action 'none'",
    "base-uri 'none'",
    "frame-src 'none'",
  ].join("; ");
}

function escapeAttr(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
}

function safeInlineScript(source: string): string {
  // 防止源码中出现 `</script` 提前闭合外层标签
  return source.replace(/<\/script/gi, "<\\/script");
}

const INNER_BASE_CSS = `
*{box-sizing:border-box}
html,body{margin:0;padding:0;background:transparent;height:auto!important;overflow:hidden}
body{
  font:13px/1.5 -apple-system,BlinkMacSystemFont,"PingFang SC","Segoe UI",sans-serif;
  color:var(--foreground);
  --control:color-mix(in srgb,var(--foreground) 8%,transparent);
  --button-fill:var(--control);
}
:focus-visible{outline:2px solid var(--primary);outline-offset:2px}
@media (prefers-reduced-motion: reduce){
  *,*::before,*::after{
    animation-duration:0.01ms!important;
    animation-iteration-count:1!important;
    transition-duration:0.01ms!important;
    scroll-behavior:auto!important;
  }
}
`.trim();

/**
 * 内层隔离框桥接脚本（服务纯网页应用，不干扰 MCP Apps 自身握手）：
 * 1. 暴露只读的 `window.ui = Object.freeze({ sendMessage, openLink })`，通过标准
 *    `window.parent.postMessage` 发往外层中继；
 * 2. 监听尺寸变化与初始/运行期错误上报，阻止表单向外提交；
 * 3. 接收宿主下发的 `ui/notifications/host-context-changed` 并同步主题变量，不伪造
 *    `ui/initialize`，由使用 MCP Apps SDK 的页面自行完成初始化握手。
 */
const INNER_BRIDGE_SCRIPT = safeInlineScript(`(() => {
  const send = (msg) => {
    try {
      window.parent.postMessage(msg, "*");
    } catch {}
  };

  let nextRpcId = 1;
  const hasUserActivation = () => {
    if (typeof navigator !== "undefined" && navigator.userActivation) {
      return Boolean(navigator.userActivation.isActive);
    }
    return true;
  };

  const uiApi = Object.freeze({
    sendMessage(text) {
      if (!hasUserActivation()) return false;
      const normalized = String(text ?? "");
      if (!normalized.trim()) return false;
      send({
        jsonrpc: "2.0",
        id: "agentre-ui-" + nextRpcId++,
        method: "ui/message",
        params: {
          role: "user",
          content: [
            {
              type: "text",
              text: normalized.slice(0, ${MAX_SANDBOX_MESSAGE_LENGTH}),
            },
          ],
        },
      });
      return true;
    },
    openLink(url) {
      if (!hasUserActivation()) return false;
      const normalized = String(url ?? "").trim();
      if (!/^https?:\\/\\//i.test(normalized)) return false;
      send({
        jsonrpc: "2.0",
        id: "agentre-ui-" + nextRpcId++,
        method: "ui/open-link",
        params: { url: normalized },
      });
      return true;
    },
  });

  Object.defineProperty(window, "ui", {
    value: uiApi,
    writable: false,
    configurable: false,
    enumerable: true,
  });

  // Prevent outbound form navigation while keeping submit events for scripts.
  document.addEventListener("submit", (event) => {
    event.preventDefault();
  });

  let isReady = false;
  let hadInitError = false;
  let lastReportedHeight = 0;
  let lastReportedWidth = 0;

  const reportError = (message) => {
    const phase = isReady ? "runtime" : "init";
    if (!isReady) hadInitError = true;
    send({
      jsonrpc: "2.0",
      method: "agentre/error",
      params: { message: String(message || "Script error"), phase },
    });
  };

  window.addEventListener("error", (event) => {
    reportError(
      event.message || (event.error && event.error.message) || "Script error",
    );
  });
  window.addEventListener("unhandledrejection", (event) => {
    const reason = event.reason;
    reportError(
      reason instanceof Error
        ? reason.message
        : String(reason ?? "Unhandled rejection"),
    );
  });

  const reportSize = () => {
    const body = document.body;
    const docEl = document.documentElement;
    if (!body || !docEl) return;
    const height = Math.ceil(
      Math.max(body.scrollHeight, docEl.scrollHeight, body.offsetHeight),
    );
    const width = Math.ceil(window.innerWidth || docEl.clientWidth || 0);
    if (
      height <= 0 ||
      (height === lastReportedHeight && width === lastReportedWidth)
    ) {
      return;
    }
    lastReportedHeight = height;
    lastReportedWidth = width;
    send({
      jsonrpc: "2.0",
      method: "ui/notifications/size-changed",
      params: width > 0 ? { width, height } : { height },
    });
  };

  window.addEventListener("message", (event) => {
    if (event.source !== window.parent) return;
    const data = event.data;
    if (
      !data ||
      data.jsonrpc !== "2.0" ||
      data.method !== "ui/notifications/host-context-changed" ||
      !data.params
    ) {
      return;
    }
    const params = data.params;
    if (typeof params.agentreCss === "string") {
      document.documentElement.style.cssText = params.agentreCss;
    } else if (params.theme === "light" || params.theme === "dark") {
      document.documentElement.style.colorScheme = params.theme;
    }
    const vars = params.styles && params.styles.variables;
    if (vars && typeof vars === "object") {
      for (const [key, val] of Object.entries(vars)) {
        if (key.startsWith("--") && typeof val === "string") {
          document.documentElement.style.setProperty(key, val);
        }
      }
    }
  });

  document.addEventListener("DOMContentLoaded", () => {
    if (typeof ResizeObserver !== "undefined" && document.body) {
      new ResizeObserver(reportSize).observe(document.body);
    }
    reportSize();
    setTimeout(() => {
      reportSize();
      if (!hadInitError) {
        isReady = true;
        send({ jsonrpc: "2.0", method: "agentre/ready", params: {} });
      }
    }, 0);
  });
})();`);

/**
 * 外层隔离框只包含一个同等级 sandbox 的内层 iframe 与极简消息中继：
 * - 宿主 → 内层：通过真实的 `frame.contentWindow.postMessage` 投递，确保内层
 *   `PostMessageTransport` 看到的 `event.source === window.parent`；
 * - 内层 → 宿主：转发合法 JSON-RPC 2.0 请求、通知与应答，并在外层可信脚本中核对
 *   `navigator.userActivation.isActive`，拦截非用户点击触发的 `ui/message` / `ui/open-link`。
 */
const OUTER_RELAY_SCRIPT = safeInlineScript(`(() => {
  const frame = document.getElementById("agentre-sandbox-inner");

  window.addEventListener("message", (event) => {
    if (event.source === window.parent) {
      if (frame && frame.contentWindow) {
        frame.contentWindow.postMessage(event.data, "*");
      }
      return;
    }
    if (!frame || event.source !== frame.contentWindow) return;

    const msg = event.data;
    if (!msg || msg.jsonrpc !== "2.0") return;

    const hasMethod = typeof msg.method === "string";
    const isResponse =
      msg.id !== undefined && ("result" in msg || "error" in msg);
    if (!hasMethod && !isResponse) return;

    if (
      hasMethod &&
      (msg.method === "ui/message" || msg.method === "ui/open-link") &&
      typeof navigator !== "undefined" &&
      navigator.userActivation &&
      !navigator.userActivation.isActive
    ) {
      if (msg.id !== undefined && frame.contentWindow) {
        frame.contentWindow.postMessage(
          {
            jsonrpc: "2.0",
            id: msg.id,
            error: { code: -32000, message: "User activation required" },
          },
          "*",
        );
      }
      return;
    }

    if (
      hasMethod &&
      msg.method === "ui/notifications/size-changed" &&
      msg.params &&
      typeof msg.params.height === "number" &&
      Number.isFinite(msg.params.height) &&
      msg.params.height >= 0
    ) {
      frame.style.height =
        Math.min(
          ${MAX_SANDBOX_FRAME_HEIGHT},
          Math.max(${MIN_SANDBOX_FRAME_HEIGHT}, Math.ceil(msg.params.height)),
        ) + "px";
    }

    window.parent.postMessage(msg, "*");
  });
})();`);

export function buildFrameHtml(
  html: string,
  options: BuildFrameHtmlOptions = {},
): BuiltFrameHtml {
  const lang = options.lang ?? "zh-CN";
  const title = options.title ?? "Agentre Sandbox";
  const allowedDomains = validateAllowedDomains(options.domains);
  const outerCsp = buildOuterCsp();
  const innerCsp = buildInnerCsp(allowedDomains);
  const themeStyle = buildThemeStyle(normalizeSandboxTheme(options.theme));

  const innerHtml = [
    "<!doctype html>",
    `<html lang="${escapeAttr(lang)}" style="${escapeAttr(themeStyle)}">`,
    "<head>",
    '<meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${escapeAttr(innerCsp)}">`,
    `<style>${INNER_BASE_CSS}</style>`,
    `<script>${INNER_BRIDGE_SCRIPT}</script>`,
    "</head>",
    `<body>${html}</body>`,
    "</html>",
  ].join("");

  const outerHtml = [
    "<!doctype html>",
    `<html lang="${escapeAttr(lang)}">`,
    "<head>",
    '<meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${escapeAttr(outerCsp)}">`,
    "<style>html,body{margin:0;padding:0;background:transparent;overflow:hidden}iframe{display:block;width:100%;height:60px;border:0;background:transparent}</style>",
    "</head>",
    "<body>",
    `<iframe id="agentre-sandbox-inner" title="${escapeAttr(title)}" sandbox="${SANDBOX_ATTRIBUTES}" referrerpolicy="no-referrer" srcdoc="${escapeAttr(innerHtml)}"></iframe>`,
    `<script>${OUTER_RELAY_SCRIPT}</script>`,
    "</body>",
    "</html>",
  ].join("");

  return {
    outerHtml,
    innerHtml,
    outerCsp,
    innerCsp,
    allowedDomains,
  };
}
