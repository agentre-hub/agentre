import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "../ui/dialog";
import { buildFrameHtml, SANDBOX_ATTRIBUTES } from "./frame-html";
import {
  buildHostContextChangedNotification,
  buildJsonRpcError,
  buildJsonRpcResult,
  buildResourceTeardownRequest,
  buildToolInputNotification,
  buildToolResultNotification,
  isAllowedMessageSource,
  MCP_APPS_PROTOCOL_VERSION,
  parseFrameMessage,
  type SandboxErrorEvent,
  type SandboxRpcId,
  type SandboxToolCallRequest,
  type SandboxToolCallResult,
} from "./protocol";
import {
  buildHostStyleVariables,
  buildThemeStyle,
  normalizeSandboxTheme,
  readHostTheme,
  type SandboxColorScheme,
  type SandboxTheme,
} from "./theme";

const DEFAULT_MIN_HEIGHT = 120;

export interface SandboxFrameHandle {
  /** 向隔离框推送 MCP Apps `ui/notifications/tool-input` 通知。 */
  sendToolInput: (args: Record<string, unknown>) => void;
  /** 向隔离框推送 MCP Apps `ui/notifications/tool-result` 通知。 */
  sendToolResult: (result: SandboxToolCallResult) => void;
}

export interface SandboxFrameProps {
  html: string;
  /** 隔离框的无障碍标题。 */
  title: string;
  /** 显式主题；省略时跟随宿主 `document.documentElement` 明暗切换与 CSS 变量。 */
  theme?: SandboxTheme | SandboxColorScheme;
  /** 插件页面声明允许访问的外部 https 源，仅放行裸 https origin。 */
  domains?: readonly string[];
  /** 文档语言，默认随宿主 i18n。 */
  lang?: string;
  /** 初始推送给页面的工具入参。 */
  toolInput?: Record<string, unknown>;
  /** 初始推送给页面的工具结果。 */
  toolResult?: SandboxToolCallResult;
  /** 容器最大高度（像素），超出后在容器内滚动。 */
  maxHeight?: number;
  /** 初始/最小高度（像素），默认 120。 */
  minHeight?: number;
  className?: string;
  onMessage?: (text: string) => void | Promise<void>;
  onOpenLink?: (url: string) => void | Promise<void>;
  onToolCall?: (
    request: SandboxToolCallRequest,
  ) => Promise<SandboxToolCallResult> | SandboxToolCallResult;
  onHeightChange?: (height: number) => void;
  onError?: (error: SandboxErrorEvent) => void;
  onReady?: () => void;
}

interface PendingOpenLink {
  url: string;
  id?: SandboxRpcId;
}

export const SandboxFrame = React.forwardRef<
  SandboxFrameHandle,
  SandboxFrameProps
>(function SandboxFrame(
  {
    html,
    title,
    theme,
    domains,
    lang,
    toolInput,
    toolResult,
    maxHeight,
    minHeight = DEFAULT_MIN_HEIGHT,
    className,
    onMessage,
    onOpenLink,
    onToolCall,
    onHeightChange,
    onError,
    onReady,
  },
  ref,
) {
  const { t, i18n } = useUiTranslation();
  const iframeRef = React.useRef<HTMLIFrameElement | null>(null);
  const hasInteractedRef = React.useRef(false);
  const mountedRef = React.useRef(true);
  const initializedRef = React.useRef(false);
  const teardownSeqRef = React.useRef(0);

  const [height, setHeight] = React.useState<number>(minHeight);
  const [pendingLink, setPendingLink] = React.useState<PendingOpenLink | null>(
    null,
  );

  const effectiveLang = lang ?? i18n.language ?? "zh-CN";

  // 用 ref 持有最新回调与初始数据，避免事件监听器频繁重绑或触发 srcdoc 重载。
  const callbacksRef = React.useRef({
    onMessage,
    onOpenLink,
    onToolCall,
    onHeightChange,
    onError,
    onReady,
    toolInput,
    toolResult,
    theme,
    effectiveLang,
    maxHeight,
  });
  callbacksRef.current = {
    onMessage,
    onOpenLink,
    onToolCall,
    onHeightChange,
    onError,
    onReady,
    toolInput,
    toolResult,
    theme,
    effectiveLang,
    maxHeight,
  };

  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const postToFrame = React.useCallback((payload: unknown) => {
    iframeRef.current?.contentWindow?.postMessage(payload, "*");
  }, []);

  React.useImperativeHandle(
    ref,
    () => ({
      sendToolInput(args) {
        postToFrame(buildToolInputNotification(args));
      },
      sendToolResult(result) {
        postToFrame(buildToolResultNotification(result));
      },
    }),
    [postToFrame],
  );

  const domainsKey = domains?.join("\n") ?? "";

  // 仅在内容、允许域名、语言或标题变化时重建 srcdoc；主题变化走热更新消息不重载。
  const built = React.useMemo(() => {
    const initialTheme = callbacksRef.current.theme
      ? normalizeSandboxTheme(callbacksRef.current.theme)
      : readHostTheme();
    return buildFrameHtml(html, {
      theme: initialTheme,
      domains,
      lang: effectiveLang,
      title,
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps -- domains 用序列化键 domainsKey 做值比较
  }, [html, domainsKey, effectiveLang, title]);

  // srcdoc 变化或卸载前：若视图已完成握手，先发送 ui/resource-teardown 通知其优雅清理。
  React.useEffect(() => {
    const iframe = iframeRef.current;
    initializedRef.current = false;
    hasInteractedRef.current = false;
    return () => {
      if (initializedRef.current) {
        teardownSeqRef.current += 1;
        iframe?.contentWindow?.postMessage(
          buildResourceTeardownRequest(
            `agentre-teardown-${teardownSeqRef.current}`,
          ),
          "*",
        );
        initializedRef.current = false;
      }
    };
  }, [built.outerHtml]);

  const pushTheme = React.useCallback(
    (nextTheme: SandboxTheme) => {
      postToFrame(
        buildHostContextChangedNotification({
          theme: nextTheme.colorScheme,
          variables: buildHostStyleVariables(nextTheme),
          agentreCss: buildThemeStyle(nextTheme),
        }),
      );
    },
    [postToFrame],
  );

  // 显式 theme prop 变化时热更新主题，不重载 iframe。
  const isFirstThemeEffectRef = React.useRef(true);
  React.useEffect(() => {
    if (isFirstThemeEffectRef.current) {
      isFirstThemeEffectRef.current = false;
      return;
    }
    if (theme === undefined) return;
    pushTheme(normalizeSandboxTheme(theme));
  }, [theme, pushTheme]);

  // 未传显式 theme 时，监听宿主 documentElement 明暗类与样式变化实时同步。
  React.useEffect(() => {
    if (theme !== undefined) return;
    if (
      typeof document === "undefined" ||
      typeof MutationObserver === "undefined"
    ) {
      return;
    }
    const root = document.documentElement;
    let lastCss = buildThemeStyle(readHostTheme());

    const observer = new MutationObserver(() => {
      const next = readHostTheme();
      const nextCss = buildThemeStyle(next);
      if (nextCss === lastCss) return;
      lastCss = nextCss;
      pushTheme(next);
    });

    observer.observe(root, {
      attributes: true,
      attributeFilter: ["class", "style", "data-theme"],
    });
    return () => observer.disconnect();
  }, [theme, pushTheme]);

  // 初始化后若 toolInput / toolResult 更新，向页面推送最新通知。
  React.useEffect(() => {
    if (!initializedRef.current || toolInput === undefined) return;
    postToFrame(buildToolInputNotification(toolInput));
  }, [toolInput, postToFrame]);

  React.useEffect(() => {
    if (!initializedRef.current || toolResult === undefined) return;
    postToFrame(buildToolResultNotification(toolResult));
  }, [toolResult, postToFrame]);

  const markUserInteraction = React.useCallback(() => {
    hasInteractedRef.current = true;
  }, []);

  // 点击 iframe 内部时宿主窗口会 blur 且 activeElement 落到 iframe 上，补记交互。
  // 真实瞬态激活校验由外层可信中继脚本通过 navigator.userActivation.isActive 负责，
  // 宿主侧不设时间窗口，避免持续停留在 iframe 内 5 秒后二次点击被误拒。
  React.useEffect(() => {
    const handleWindowBlur = () => {
      if (document.activeElement === iframeRef.current) {
        hasInteractedRef.current = true;
      }
    };
    window.addEventListener("blur", handleWindowBlur);
    return () => window.removeEventListener("blur", handleWindowBlur);
  }, []);

  React.useEffect(() => {
    const hasFrameInteraction = () =>
      document.activeElement === iframeRef.current || hasInteractedRef.current;

    const handleMessage = (event: MessageEvent) => {
      const frameWindow = iframeRef.current?.contentWindow;
      if (!isAllowedMessageSource(event, frameWindow)) return;

      const parsed = parseFrameMessage(event.data);
      if (!parsed) return;

      const cb = callbacksRef.current;

      switch (parsed.kind) {
        case "initialize": {
          const currentTheme = cb.theme
            ? normalizeSandboxTheme(cb.theme)
            : readHostTheme();
          if (parsed.id !== undefined) {
            postToFrame(
              buildJsonRpcResult(parsed.id, {
                protocolVersion: MCP_APPS_PROTOCOL_VERSION,
                hostInfo: { name: "agentre", version: "1.0.0" },
                hostCapabilities: {
                  ...(cb.onOpenLink ? { openLinks: {} } : {}),
                  ...(cb.onToolCall ? { serverTools: {} } : {}),
                  ...(cb.onMessage ? { message: { text: {} } } : {}),
                },
                hostContext: {
                  theme: currentTheme.colorScheme,
                  styles: {
                    variables: buildHostStyleVariables(currentTheme),
                  },
                  displayMode: "inline",
                  availableDisplayModes: ["inline"],
                  locale: cb.effectiveLang,
                  platform: "desktop",
                  ...(cb.maxHeight !== undefined
                    ? { containerDimensions: { maxHeight: cb.maxHeight } }
                    : {}),
                },
              }),
            );
          }
          break;
        }

        case "initialized": {
          initializedRef.current = true;
          if (cb.toolInput !== undefined) {
            postToFrame(buildToolInputNotification(cb.toolInput));
          }
          if (cb.toolResult !== undefined) {
            postToFrame(buildToolResultNotification(cb.toolResult));
          }
          break;
        }

        case "ready":
          cb.onReady?.();
          break;

        case "size-changed":
          if (parsed.height !== undefined) {
            setHeight(Math.max(minHeight, parsed.height));
            cb.onHeightChange?.(parsed.height);
          }
          break;

        case "request-display-mode":
          if (parsed.id !== undefined) {
            postToFrame(buildJsonRpcResult(parsed.id, { mode: "inline" }));
          }
          break;

        case "ping":
          if (parsed.id !== undefined) {
            postToFrame(buildJsonRpcResult(parsed.id, {}));
          }
          break;

        case "message": {
          if (!hasFrameInteraction()) {
            if (parsed.id !== undefined) {
              postToFrame(
                buildJsonRpcError(
                  parsed.id,
                  -32000,
                  "User activation required",
                ),
              );
            }
            return;
          }
          if (!cb.onMessage) {
            if (parsed.id !== undefined) {
              postToFrame(
                buildJsonRpcError(parsed.id, -32601, "Messaging not enabled"),
              );
            }
            return;
          }
          void Promise.resolve(cb.onMessage(parsed.text)).then(
            () => {
              if (mountedRef.current && parsed.id !== undefined) {
                postToFrame(buildJsonRpcResult(parsed.id, {}));
              }
            },
            (err) => {
              if (mountedRef.current && parsed.id !== undefined) {
                postToFrame(
                  buildJsonRpcError(
                    parsed.id,
                    -32000,
                    err instanceof Error ? err.message : String(err),
                  ),
                );
              }
            },
          );
          break;
        }

        case "open-link": {
          if (!hasFrameInteraction()) {
            if (parsed.id !== undefined) {
              postToFrame(
                buildJsonRpcError(
                  parsed.id,
                  -32000,
                  "User activation required",
                ),
              );
            }
            return;
          }
          if (!cb.onOpenLink) {
            if (parsed.id !== undefined) {
              postToFrame(
                buildJsonRpcError(parsed.id, -32601, "Open link not enabled"),
              );
            }
            return;
          }
          setPendingLink({ url: parsed.url, id: parsed.id });
          break;
        }

        case "tools-call": {
          if (!cb.onToolCall) {
            if (parsed.id !== undefined) {
              postToFrame(
                buildJsonRpcError(parsed.id, -32601, "Tool calls not enabled"),
              );
            }
            return;
          }
          void Promise.resolve(
            cb.onToolCall({ name: parsed.name, arguments: parsed.arguments }),
          ).then(
            (result) => {
              if (mountedRef.current && parsed.id !== undefined) {
                const normalizedResult = Array.isArray(result.content)
                  ? result
                  : { content: [], ...result };
                postToFrame(buildJsonRpcResult(parsed.id, normalizedResult));
              }
            },
            (err) => {
              if (mountedRef.current && parsed.id !== undefined) {
                postToFrame(
                  buildJsonRpcError(
                    parsed.id,
                    -32000,
                    err instanceof Error ? err.message : String(err),
                  ),
                );
              }
            },
          );
          break;
        }

        case "error":
          cb.onError?.({ message: parsed.message, phase: parsed.phase });
          break;

        case "unknown-method":
          if (parsed.id !== undefined) {
            postToFrame(
              buildJsonRpcError(
                parsed.id,
                -32601,
                `Method not found: ${parsed.method}`,
              ),
            );
          }
          break;

        case "rejected":
          if (parsed.id !== undefined) {
            postToFrame(buildJsonRpcError(parsed.id, -32602, parsed.reason));
          }
          break;
      }
    };

    window.addEventListener("message", handleMessage);
    return () => window.removeEventListener("message", handleMessage);
  }, [minHeight, postToFrame]);

  const handleCancelOpenLink = React.useCallback(() => {
    setPendingLink((current) => {
      if (current?.id !== undefined) {
        postToFrame(buildJsonRpcError(current.id, -32000, "User cancelled"));
      }
      return null;
    });
  }, [postToFrame]);

  const handleConfirmOpenLink = React.useCallback(() => {
    if (!pendingLink) return;
    const { url, id } = pendingLink;
    setPendingLink(null);
    const handler = callbacksRef.current.onOpenLink;
    if (!handler) return;
    void Promise.resolve(handler(url)).then(
      () => {
        if (mountedRef.current && id !== undefined) {
          postToFrame(buildJsonRpcResult(id, {}));
        }
      },
      (err) => {
        if (mountedRef.current && id !== undefined) {
          postToFrame(
            buildJsonRpcError(
              id,
              -32000,
              err instanceof Error ? err.message : String(err),
            ),
          );
        }
      },
    );
  }, [pendingLink, postToFrame]);

  return (
    <>
      <div
        className={cn("w-full overflow-auto", className)}
        style={
          maxHeight !== undefined ? { maxHeight: `${maxHeight}px` } : undefined
        }
      >
        <iframe
          ref={iframeRef}
          title={title}
          sandbox={SANDBOX_ATTRIBUTES}
          referrerPolicy="no-referrer"
          srcDoc={built.outerHtml}
          onPointerDown={markUserInteraction}
          onMouseDown={markUserInteraction}
          onTouchStart={markUserInteraction}
          onFocus={markUserInteraction}
          className="block w-full border-0 bg-transparent motion-reduce:transition-none"
          style={{ height: `${height}px` }}
        />
      </div>

      <Dialog
        open={pendingLink !== null}
        onOpenChange={(open) => {
          if (!open) handleCancelOpenLink();
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("sandbox.openLinkTitle")}</DialogTitle>
            <DialogDescription>
              {t("sandbox.openLinkDescription")}
            </DialogDescription>
          </DialogHeader>
          <DialogBody>
            <code className="block break-all rounded-md bg-secondary px-3 py-2 text-xs text-foreground select-all">
              {pendingLink?.url}
            </code>
          </DialogBody>
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={handleCancelOpenLink}
            >
              {t("common.cancel")}
            </Button>
            <Button type="button" size="sm" onClick={handleConfirmOpenLink}>
              {t("sandbox.openLinkConfirm")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
});
