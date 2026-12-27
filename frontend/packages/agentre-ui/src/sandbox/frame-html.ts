/**
 * 两层隔离框的纯 HTML 生成函数，供插件页面、网页应用与界面插件共用。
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
  SURFACE_SEND_METHOD,
  SURFACE_STATE_METHOD,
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
  /** 浏览器权限。策略逐层收紧，内层 iframe 也要写明才拿得到；缺省一项都不给。 */
  allow?: string;
  /**
   * 界面插件档。与默认档的差别：带附带文件时放行 `blob:` 脚本；浏览器不提供点击判断时
   * 一律按没有点击处理；外层给每条消息标上可信的 `userActivated`；不注入 `window.ui`。
   */
  surface?: { hasAssets: boolean; remoteImages?: boolean };
}

export interface SandboxCspOptions {
  /** 放行 `blob:` 脚本，供页面装载由宿主交给它的附带文件。 */
  blobScripts?: boolean;
  /** 放行任意 https 网站的图片。 */
  remoteImages?: boolean;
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

function buildCsp(
  frameSrc: string,
  domains: readonly string[] | undefined,
  { blobScripts = false, remoteImages = false }: SandboxCspOptions,
): string {
  const allowed = validateAllowedDomains(domains);
  const extra = allowed.length > 0 ? ` ${allowed.join(" ")}` : "";
  const connectSrc = allowed.length > 0 ? allowed.join(" ") : "'none'";

  return [
    "default-src 'none'",
    `script-src 'unsafe-inline'${blobScripts ? " blob:" : ""}${extra}`,
    `style-src 'unsafe-inline'${extra}`,
    `img-src data: blob:${remoteImages ? " https:" : extra}`,
    `font-src data:${extra}`,
    `connect-src ${connectSrc}`,
    "form-action 'none'",
    "base-uri 'none'",
    `frame-src ${frameSrc}`,
    // worker-src 缺省时回落到 script-src，不单独关掉就会连带放行 blob: worker。
    ...(blobScripts ? ["worker-src 'none'"] : []),
  ].join("; ");
}

/**
 * srcdoc 会继承上一层的策略，内层实际受两层共同约束：只写在内层的放行不生效，因此外层也要
 * 写明。外层里只有可信中继脚本，且 `frame-src about:` 不变，内层仍不能把自己导航到外部地址。
 */
export function buildOuterCsp(
  domains?: readonly string[],
  options: SandboxCspOptions = {},
): string {
  return buildCsp("about:", domains, options);
}

export function buildInnerCsp(
  domains?: readonly string[],
  options: SandboxCspOptions = {},
): string {
  return buildCsp("'none'", domains, options);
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

/** 纯网页应用用的 `window.ui`；界面插件自带与宿主往来的代码，不注入。 */
const PAGE_UI_API_SCRIPT = `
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
`;

/** 报告高度时的量法：文档元素的 scrollHeight 不小于视口，放大后收起就再也变不矮，界面插件只量 body。 */
const PAGE_CONTENT_HEIGHT =
  "Math.max(body.scrollHeight, docEl.scrollHeight, body.offsetHeight)";
const SURFACE_CONTENT_HEIGHT = "Math.max(body.scrollHeight, body.offsetHeight)";

const PAGE_READY_SCRIPT = `
        send({ jsonrpc: "2.0", method: "agentre/ready", params: {} });`;

/**
 * 放大与收起时页面一侧要做的事：
 * - 显示方式变化后重新报告高度；
 * - 焦点在页面里时宿主收不到 Escape，由这里转告；
 * - 框进出顶层时浏览器会丢掉页面里的焦点（Chromium 与 WebKit 都是），收起后放回原来的控件。
 */
const SURFACE_DISPLAY_SCRIPT = `
  let displayMode = "inline";
  let lastFocused = null;
  let refocus = false;
  const restoreFocus = () => {
    if (!refocus || !document.hasFocus()) return;
    refocus = false;
    const lost =
      !document.activeElement || document.activeElement === document.body;
    if (lost && lastFocused && lastFocused.isConnected) {
      lastFocused.focus({ preventScroll: true });
    }
  };
  document.addEventListener("focusin", (event) => {
    lastFocused = event.target;
  });
  window.addEventListener("focus", restoreFocus);
  window.addEventListener("message", (event) => {
    if (event.source !== window.parent) return;
    const data = event.data;
    if (
      !data ||
      data.method !== "${SURFACE_STATE_METHOD}" ||
      !data.params ||
      !data.params.layout
    ) {
      return;
    }
    const nextMode = data.params.layout.displayMode;
    if (nextMode === displayMode) return;
    displayMode = nextMode;
    refocus = nextMode === "inline";
    restoreFocus();
    lastReportedHeight = 0;
    requestAnimationFrame(reportSize);
  });
  window.addEventListener("keydown", (event) => {
    if (event.key !== "Escape" || event.defaultPrevented) return;
    send({
      jsonrpc: "2.0",
      method: "ui/request-display-mode",
      params: { mode: "inline" },
    });
  });
`;

/**
 * 内层隔离框桥接脚本（不干扰 MCP Apps 自身握手）：
 * 1. 默认档暴露只读的 `window.ui = Object.freeze({ sendMessage, openLink })`，通过标准
 *    `window.parent.postMessage` 发往外层中继；
 * 2. 监听尺寸变化与初始/运行期错误上报，阻止表单向外提交；
 * 3. 接收宿主下发的 `ui/notifications/host-context-changed` 并同步主题变量，不伪造
 *    `ui/initialize`，由使用 MCP Apps SDK 的页面自行完成初始化握手。
 */
const buildInnerBridgeScript = (surface: boolean) =>
  safeInlineScript(`(() => {
  const send = (msg) => {
    try {
      window.parent.postMessage(msg, "*");
    } catch {}
  };

${surface ? "" : PAGE_UI_API_SCRIPT}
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
      ${surface ? SURFACE_CONTENT_HEIGHT : PAGE_CONTENT_HEIGHT},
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
        isReady = true;${surface ? "" : PAGE_READY_SCRIPT}
      }
    }, 0);
  });
${surface ? SURFACE_DISPLAY_SCRIPT : ""}})();`);

const PAGE_BRIDGE_SCRIPT = buildInnerBridgeScript(false);
const SURFACE_BRIDGE_SCRIPT = buildInnerBridgeScript(true);

/**
 * 外层隔离框只包含一个同等级 sandbox 的内层 iframe 与极简消息中继：
 * - 宿主 → 内层：通过真实的 `frame.contentWindow.postMessage` 投递，确保内层
 *   `PostMessageTransport` 看到的 `event.source === window.parent`；
 * - 内层 → 宿主：转发合法 JSON-RPC 2.0 请求、通知与应答，并在外层可信脚本中核对
 *   `navigator.userActivation.isActive`，拦截非用户点击触发的 `ui/message` / `ui/open-link`；
 * - 界面插件档拦截的是 `surface/send` / `ui/open-link`，且每条转发的消息都由外层写上
 *   `userActivated`，覆盖页面自己填的值；
 * - 界面插件档还要转交焦点：宿主只能把焦点还给外层，由外层再交给内层，用户才回到页面里
 *   原来的控件上。在 focus 事件里直接转交会被浏览器随后的处理覆盖，所以推迟到下一个任务；
 * - 界面插件档的外层跟随宿主明暗：iframe 与它里面的文档 `color-scheme` 不同时，浏览器会在
 *   文档下面垫一层不透明底色，宿主背景就透不过来。因此从宿主的 iframe 到内层文档每一层都要
 *   一致，内层 iframe 元素从外层文档继承。
 */
const buildOuterRelayScript = (surface: boolean) =>
  safeInlineScript(`(() => {
  const surface = ${surface};
  const activatedMethods = ${JSON.stringify(
    surface
      ? [SURFACE_SEND_METHOD, "ui/open-link"]
      : ["ui/message", "ui/open-link"],
  )};
  const frame = document.getElementById("agentre-sandbox-inner");

  if (surface) {
    window.addEventListener("focus", () => {
      setTimeout(() => frame.contentWindow.focus(), 0);
    });
  }

  window.addEventListener("message", (event) => {
    if (event.source === window.parent) {
      const change = event.data;
      if (
        surface &&
        change &&
        change.method === "ui/notifications/host-context-changed" &&
        change.params &&
        (change.params.theme === "light" || change.params.theme === "dark")
      ) {
        document.documentElement.style.colorScheme = change.params.theme;
      }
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

    const activation =
      typeof navigator !== "undefined" ? navigator.userActivation : undefined;
    const userActivated = activation ? Boolean(activation.isActive) : !surface;

    if (
      hasMethod &&
      activatedMethods.includes(msg.method) &&
      !userActivated
    ) {
      if (msg.id !== undefined && frame.contentWindow) {
        frame.contentWindow.postMessage(
          {
            jsonrpc: "2.0",
            id: msg.id,
            error: {
              code: -32000,
              message: "User activation required",
              ...(surface
                ? { data: { reason: "user_activation_required" } }
                : {}),
            },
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

    window.parent.postMessage(surface ? { ...msg, userActivated } : msg, "*");
  });
})();`);

const PAGE_RELAY_SCRIPT = buildOuterRelayScript(false);
const SURFACE_RELAY_SCRIPT = buildOuterRelayScript(true);

export function buildFrameHtml(
  html: string,
  options: BuildFrameHtmlOptions = {},
): BuiltFrameHtml {
  const lang = options.lang ?? "zh-CN";
  const title = options.title ?? "Agentre Sandbox";
  const allowedDomains = validateAllowedDomains(options.domains);
  const surface = options.surface;
  const cspOptions = {
    blobScripts: surface?.hasAssets,
    remoteImages: surface?.remoteImages,
  };
  const outerCsp = buildOuterCsp(allowedDomains, cspOptions);
  const innerCsp = buildInnerCsp(allowedDomains, cspOptions);
  const theme = normalizeSandboxTheme(options.theme);
  const themeStyle = buildThemeStyle(theme);
  const outerStyle = surface
    ? ` style="color-scheme:${theme.colorScheme}"`
    : "";

  const allow = options.allow ? ` allow="${escapeAttr(options.allow)}"` : "";

  const innerHtml = [
    "<!doctype html>",
    `<html lang="${escapeAttr(lang)}" style="${escapeAttr(themeStyle)}">`,
    "<head>",
    '<meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${escapeAttr(innerCsp)}">`,
    `<style>${INNER_BASE_CSS}</style>`,
    `<script>${surface ? SURFACE_BRIDGE_SCRIPT : PAGE_BRIDGE_SCRIPT}</script>`,
    "</head>",
    `<body>${html}</body>`,
    "</html>",
  ].join("");

  const outerHtml = [
    "<!doctype html>",
    `<html lang="${escapeAttr(lang)}"${outerStyle}>`,
    "<head>",
    '<meta charset="utf-8">',
    `<meta http-equiv="Content-Security-Policy" content="${escapeAttr(outerCsp)}">`,
    "<style>html,body{margin:0;padding:0;background:transparent;overflow:hidden}iframe{display:block;width:100%;height:60px;border:0;background:transparent}</style>",
    "</head>",
    "<body>",
    `<iframe id="agentre-sandbox-inner" title="${escapeAttr(title)}" sandbox="${SANDBOX_ATTRIBUTES}"${allow} referrerpolicy="no-referrer" srcdoc="${escapeAttr(innerHtml)}"></iframe>`,
    `<script>${surface ? SURFACE_RELAY_SCRIPT : PAGE_RELAY_SCRIPT}</script>`,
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
