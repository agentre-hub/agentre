import * as React from "react";
import { X } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { buildFrameHtml, SANDBOX_ATTRIBUTES } from "../sandbox/frame-html";
import { OpenLinkConfirmDialog } from "../sandbox/open-link-confirm-dialog";
import {
  buildHostContextChangedNotification,
  buildJsonRpcResult,
  isAllowedMessageSource,
  type SandboxErrorEvent,
  type SandboxRpcId,
} from "../sandbox/protocol";
import {
  buildHostStyleVariables,
  buildThemeStyle,
  observeHostTheme,
  readHostTheme,
  type SandboxTheme,
} from "../sandbox/theme";
import { Button } from "../ui/button";
import type { SurfaceClaim } from "./registry";
import {
  buildSurfaceCallEndNotification,
  buildSurfaceCallMessageNotification,
  buildSurfaceRefusal,
  buildSurfaceStateNotification,
  byteLength,
  diffSurfaceState,
  MAX_SURFACE_OPEN_CALLS,
  parseSurfaceMessage,
  SURFACE_CALL_ERROR_KEYS,
  SURFACE_PROTOCOL_VERSION,
  type ParsedSurfaceMessage,
  type SurfaceAction,
  type SurfaceCallEnd,
  type SurfaceCallMessage,
  type SurfaceRefusal,
  type SurfaceSendRequest,
  type SurfaceState,
  type SurfaceValues,
} from "./protocol";

const DEFAULT_HEIGHT = 120;
const NO_CONFIG: Record<string, unknown> = {};
/** 一次调用的上限：单条消息，以及未确认内容的字节与条数（同时生效）。 */
export interface SurfaceCallLimits {
  maxMessageBytes: number;
  windowBytes: number;
  windowMessages: number;
}

/**
 * 一次插件调用。`opened` 有结果后才登记监听，在那之前到的消息与结束由宿主留着；`close` 之后仍要
 * 以 `onEnd` 收尾。
 */
export interface SurfaceCallHandle {
  /** 处理调用的设备受理后给出上限；没能打开时为 null，原因由 `onEnd` 给出。不会 reject。 */
  opened: Promise<SurfaceCallLimits | null>;
  onMessage: (listener: (message: SurfaceCallMessage) => void) => void;
  onEnd: (listener: (end: SurfaceCallEnd) => void) => void;
  /** 可以接着发下一条时完成；页面据此放慢发送。 */
  send: (message: SurfaceCallMessage) => void | Promise<void>;
  /** 关闭调用；`"ui_closed"` 表示界面卸载、切走或回收，缺省或 `"canceled"` 表示用户取消。 */
  close: (reason?: "canceled" | "ui_closed") => void;
}

/** 页面打开着的一次调用；`limits` 在设备受理之前为空。 */
interface OpenCall {
  handle: SurfaceCallHandle;
  limits: SurfaceCallLimits | null;
}

export interface SurfaceFrameLabels {
  /** 放大时「收起」按钮的名称。 */
  collapse: string;
  /** 发送结果，只给读屏。 */
  sent: string;
  sendFailed: string;
}

/**
 * 一段被接管内容的隔离框。每个实例对应固定的一段内容：换一段时用 `key` 重建，
 * 「已经发送过」跟着实例走。
 */
export interface SurfaceFrameProps {
  /** 插件的入口网页；变化时重新载入。 */
  html: string;
  /** 隔离框的无障碍标题。 */
  title: string;
  /** 清单声明的动作，其余一律拒绝。 */
  actions: readonly SurfaceAction[];
  /** 清单声明并经确认的 https 源。 */
  domains?: readonly string[];
  /** 清单声明的附带文件路径。 */
  assets?: readonly string[];
  loadAsset?: (path: string) => Promise<ArrayBuffer>;
  /** 这段内容由清单里的哪一项接管。 */
  claim: SurfaceClaim;
  content: string;
  complete: boolean;
  canSend: boolean;
  /** 转录只读时不能发起插件调用；与定格（`reply !== null`）独立。 */
  readOnly?: boolean;
  /** 不能发送的真实原因，原样交给页面显示。 */
  cannotSendReason?: string;
  /** 上次未发送的值，只在页面就绪时交给它一次。 */
  draft?: SurfaceValues | null;
  /** 已发送的结果；有值即定格。 */
  reply?: { values: SurfaceValues } | null;
  /** 用户填写的普通配置，不含密钥。 */
  config?: Record<string, unknown>;
  labels: SurfaceFrameLabels;
  /** 页面报告高度之前的高度，恢复显示时传上次的值。 */
  initialHeight?: number;
  className?: string;
  onReady?: () => void;
  onError?: (error: SandboxErrorEvent) => void;
  /** 页面表示这段内容它不能识别。 */
  onUnrecognized?: () => void;
  /** 对话里的高度；放大期间不通知。 */
  onHeightChange?: (height: number) => void;
  onDraft?: (values: SurfaceValues | null) => void;
  onOpenLink?: (url: string) => void | Promise<void>;
  /** 完成表示消息已被接收；失败后页面可以再发。 */
  onSend?: (request: SurfaceSendRequest) => void | Promise<void>;
  onOpenCall?: (
    tool: string,
    args: Record<string, unknown>,
    context: { userActivated: boolean },
  ) => SurfaceCallHandle;
  onOpenCallCountChange?: (count: number) => void;
}

interface PendingLink {
  url: string;
  settle: Responder;
}

interface Responder {
  ok: (result?: unknown) => void;
  refuse: (reason: SurfaceRefusal, message?: string) => void;
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function errorReason(error: unknown): SurfaceRefusal {
  if (
    typeof error === "object" &&
    error !== null &&
    "reason" in error &&
    typeof (error as { reason: unknown }).reason === "string"
  ) {
    return (error as { reason: SurfaceRefusal }).reason;
  }
  return "call_failed";
}

export function SurfaceFrame(props: SurfaceFrameProps) {
  const {
    html,
    title,
    actions,
    domains,
    assets,
    claim: { placement, name },
    content,
    complete,
    canSend,
    cannotSendReason,
    reply = null,
    config = NO_CONFIG,
    labels,
    initialHeight = DEFAULT_HEIGHT,
    className,
  } = props;
  const { i18n, t } = useUiTranslation();
  const locale = i18n.language;

  const dialogRef = React.useRef<HTMLDialogElement | null>(null);
  const viewportRef = React.useRef<HTMLDivElement | null>(null);
  const iframeRef = React.useRef<HTMLIFrameElement | null>(null);

  const [height, setHeight] = React.useState(initialHeight);
  // 放大时对话里要留出原来的高度，否则后面的内容会整体跳动。
  const [expandedFrom, setExpandedFrom] = React.useState<number | null>(null);
  const expanded = expandedFrom !== null;
  const [layout, setLayout] = React.useState<SurfaceState["layout"]>({
    displayMode: "inline",
    width: 0,
  });
  const [theme, setTheme] = React.useState<SandboxTheme>(readHostTheme);
  const [pendingLink, setPendingLink] = React.useState<PendingLink | null>(
    null,
  );
  const [sendResult, setSendResult] = React.useState<"sent" | "failed" | null>(
    null,
  );

  const state = React.useMemo<SurfaceState>(
    () => ({
      content: { claim: { placement, name }, text: content, complete },
      theme: {
        colorScheme: theme.colorScheme,
        tokens: { ...theme.vars } as Record<string, string>,
      },
      locale,
      layout,
      interaction: {
        canSend,
        ...(!canSend && cannotSendReason ? { reason: cannotSendReason } : {}),
      },
      reply,
      config,
    }),
    [
      placement,
      name,
      content,
      complete,
      theme,
      locale,
      layout,
      canSend,
      cannotSendReason,
      reply,
      config,
    ],
  );

  // 监听器只挂一次，从这里读最新的值，流式更新时不反复重绑。
  const latestRef = React.useRef({ props, state, reply, height, expanded });
  React.useLayoutEffect(() => {
    latestRef.current = { props, state, reply, height, expanded };
  });

  /** 页面已知的状态；就绪之前为 null。 */
  const knownStateRef = React.useRef<SurfaceState | null>(null);
  /** 每换一个页面加一，旧页面的请求之后得到的结果不再送出。 */
  const pageRef = React.useRef(0);
  const callsRef = React.useRef(new Map<string, OpenCall>());
  const sendPhaseRef = React.useRef<"idle" | "sending" | "sent">("idle");
  const sendAttemptRef = React.useRef(0);
  const pendingLinkRef = React.useRef<PendingLink | null>(null);

  const post = React.useCallback((message: unknown) => {
    iframeRef.current?.contentWindow?.postMessage(message, "*");
  }, []);

  /** 隔离框的两层据此更新明暗与 CSS 变量，与插件自带页面走同一条消息。 */
  const postTheme = React.useCallback(
    (next: SandboxTheme) =>
      post(
        buildHostContextChangedNotification({
          theme: next.colorScheme,
          variables: buildHostStyleVariables(next),
          agentreCss: buildThemeStyle(next),
        }),
      ),
    [post],
  );

  const domainsKey = domains?.join("\n") ?? "";
  const hasAssets = Boolean(assets?.length);
  const remoteImages = actions.includes("remote-images");
  // 只有页面本身或隔离策略变化才重建；主题、语言与标题的变化不能让用户填到一半的内容丢失。
  const srcDoc = React.useMemo(
    () =>
      buildFrameHtml(html, {
        theme: readHostTheme(),
        domains,
        lang: locale,
        title,
        surface: { hasAssets, remoteImages },
      }).outerHtml,
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 见上；domains 用 domainsKey 做值比较
    [html, domainsKey, hasAssets, remoteImages],
  );

  const notifyCallCount = React.useCallback(() => {
    latestRef.current.props.onOpenCallCountChange?.(callsRef.current.size);
  }, []);

  const startOver = React.useCallback(() => {
    pageRef.current += 1;
    knownStateRef.current = null;
    pendingLinkRef.current = null;
    setPendingLink(null);
    if (callsRef.current.size === 0) return;
    const calls = [...callsRef.current.values()].map(({ handle }) => handle);
    callsRef.current.clear();
    for (const call of calls) call.close("ui_closed");
    notifyCallCount();
  }, [notifyCallCount]);

  React.useEffect(() => startOver, [srcDoc, startOver]);

  React.useEffect(() => {
    const known = knownStateRef.current;
    if (!known) return;
    const patch = diffSurfaceState(known, state);
    if (!patch) return;
    knownStateRef.current = state;
    if (patch.theme) postTheme(theme);
    post(buildSurfaceStateNotification(patch));
  }, [state, theme, post, postTheme]);

  React.useEffect(() => observeHostTheme(setTheme), []);

  // 定格被撤回（例如那条消息被删除）后，这一段重新可以发送。
  const wasFrozenRef = React.useRef(false);
  React.useEffect(() => {
    const frozen = reply !== null;
    if (wasFrozenRef.current && !frozen) {
      sendAttemptRef.current += 1;
      sendPhaseRef.current = "idle";
      setSendResult(null);
    }
    wasFrozenRef.current = frozen;
  }, [reply]);

  const measure = React.useCallback(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    const width = Math.round(viewport.clientWidth);
    const available = Math.round(viewport.clientHeight);
    const isExpanded = latestRef.current.expanded;
    setLayout((current) => {
      const next: SurfaceState["layout"] = isExpanded
        ? { displayMode: "fullscreen", width, height: available }
        : { displayMode: "inline", width };
      return current.displayMode === next.displayMode &&
        current.width === next.width &&
        current.height === next.height
        ? current
        : next;
    });
  }, []);

  React.useLayoutEffect(() => {
    if (typeof ResizeObserver === "undefined" || !viewportRef.current) return;
    const observer = new ResizeObserver(measure);
    observer.observe(viewportRef.current);
    return () => observer.disconnect();
  }, [measure]);

  // 放大只把同一个 <dialog> 换成模态，不挪动 iframe：挪动节点会让页面重新载入。
  // 模态 <dialog> 自带焦点圈定，也不受虚拟列表的 transform 与 overflow 影响。
  React.useLayoutEffect(() => {
    const dialog = dialogRef.current;
    if (expanded && dialog) {
      const opener = document.activeElement;
      const iframe = iframeRef.current;
      dialog.removeAttribute("open");
      dialog.showModal();
      measure();
      return () => {
        dialog.close();
        dialog.setAttribute("open", "");
        const target =
          opener instanceof HTMLElement &&
          opener !== document.body &&
          opener.isConnected
            ? opener
            : iframe;
        target?.focus({ preventScroll: true });
      };
    }
    measure();
  }, [expanded, measure]);

  const collapse = React.useCallback(() => {
    if (expandedFrom === null) return;
    setExpandedFrom(null);
    setHeight(expandedFrom);
  }, [expandedFrom]);

  const handleSend = (request: SurfaceSendRequest, respond: Responder) => {
    const { onSend, canSend: allowed } = latestRef.current.props;
    if (latestRef.current.reply || sendPhaseRef.current === "sent") {
      return respond.refuse("already_sent");
    }
    if (sendPhaseRef.current === "sending") {
      return respond.refuse("send_in_progress");
    }
    if (!allowed || !onSend) {
      return respond.refuse(
        "sending_unavailable",
        latestRef.current.props.cannotSendReason,
      );
    }
    sendPhaseRef.current = "sending";
    setSendResult(null);
    const attempt = ++sendAttemptRef.current;
    const settle = (result: "sent" | "failed") => {
      // 应答之前已经定格又撤回过，这一段重新开放了。
      if (attempt !== sendAttemptRef.current) return;
      sendPhaseRef.current = result === "sent" ? "sent" : "idle";
      setSendResult(result);
    };
    void (async () => onSend(request))().then(
      () => {
        settle("sent");
        respond.ok();
      },
      (error) => {
        settle("failed");
        respond.refuse("send_failed", errorText(error));
      },
    );
  };

  const handleOpenCall = (
    request: Extract<ParsedSurfaceMessage, { kind: "call-open" }>,
    respond: Responder,
  ) => {
    const { callId, tool, arguments: args, userActivated } = request;
    const calls = callsRef.current;
    const { onOpenCall } = latestRef.current.props;
    if (calls.has(callId)) return respond.refuse("duplicate_call");
    if (calls.size >= MAX_SURFACE_OPEN_CALLS) {
      return respond.refuse("too_many_calls");
    }
    if (!onOpenCall) return respond.refuse("call_failed");
    let handle: SurfaceCallHandle;
    try {
      handle = onOpenCall(tool, args, { userActivated });
    } catch {
      respond.ok({ callId });
      post(
        buildSurfaceCallEndNotification(callId, {
          ok: false,
          error: {
            kind: "plugin_error",
            message: t("surface.callError.plugin_error"),
          },
        }),
      );
      return;
    }
    const call: OpenCall = { handle, limits: null };
    const current = () => calls.get(callId) === call;
    calls.set(callId, call);
    notifyCallCount();
    void handle.opened.then((limits) => {
      if (!current()) return;
      call.limits = limits;
      respond.ok({ callId, ...limits });
      handle.onMessage((message) => {
        if (!current()) return;
        post(buildSurfaceCallMessageNotification(callId, message));
      });
      handle.onEnd((end) => {
        if (!current()) return;
        calls.delete(callId);
        post(buildSurfaceCallEndNotification(callId, end));
        notifyCallCount();
      });
    });
  };

  const settleLink = (open: boolean) => {
    const link = pendingLinkRef.current;
    if (!link) return;
    pendingLinkRef.current = null;
    setPendingLink(null);
    const { onOpenLink } = latestRef.current.props;
    if (!open || !onOpenLink) return link.settle.refuse("cancelled");
    void (async () => onOpenLink(link.url))().then(
      () => link.settle.ok(),
      (error) => link.settle.refuse("open_failed", errorText(error)),
    );
  };

  const handleRequest = (
    request: ParsedSurfaceMessage,
    respond: Responder,
  ): void => {
    const current = latestRef.current;
    const declared = (action: SurfaceAction) => {
      if (current.props.actions.includes(action)) return true;
      respond.refuse("action_not_declared");
      return false;
    };
    const activated = () => {
      if (request.userActivated) return true;
      respond.refuse("user_activation_required");
      return false;
    };

    switch (request.kind) {
      case "size-changed": {
        if (request.height === undefined) return;
        setHeight(request.height);
        if (!current.expanded) current.props.onHeightChange?.(request.height);
        return;
      }
      case "error":
        return current.props.onError?.({
          message: request.message,
          phase: request.phase,
        });
      case "unrecognized":
        return current.props.onUnrecognized?.();
      case "ping":
        return respond.ok();

      case "asset": {
        const { assets: declaredAssets, loadAsset } = current.props;
        if (!declaredAssets?.includes(request.path) || !loadAsset) {
          return respond.refuse("unknown_asset");
        }
        const { path } = request;
        void (async () => loadAsset(path))().then(
          (data) => respond.ok({ path, data }),
          (error) => respond.refuse("asset_unavailable", errorText(error)),
        );
        return;
      }

      case "request-display-mode": {
        // 收起总是允许：Escape 由桥接脚本转告，不要求页面声明放大。
        if (request.mode === "inline") {
          collapse();
          return respond.ok({ mode: "inline" });
        }
        if (!declared("expand") || !activated()) return;
        if (request.mode !== "fullscreen") {
          return respond.refuse("invalid_display_mode");
        }
        if (!current.expanded) setExpandedFrom(current.height);
        return respond.ok({ mode: "fullscreen" });
      }

      case "draft":
        if (!declared("draft")) return;
        current.props.onDraft?.(request.values);
        return respond.ok();

      case "open-link":
        if (!declared("open-link") || !activated()) return;
        if (pendingLinkRef.current) return respond.refuse("link_pending");
        // 确认框画在对话页面上，放大的内容会盖住它。
        collapse();
        pendingLinkRef.current = { url: request.url, settle: respond };
        return setPendingLink(pendingLinkRef.current);

      case "send":
        if (!declared("message") || !activated()) return;
        return handleSend(
          { text: request.text, values: request.values },
          respond,
        );

      case "call-open":
        if (!declared("call")) return;
        if (current.props.readOnly) return respond.refuse("session_read_only");
        return handleOpenCall(request, respond);

      case "call-send": {
        const call = callsRef.current.get(request.callId);
        if (!call) return respond.refuse("call_not_open");
        const { message } = request;
        if (
          call.limits &&
          byteLength(message.data) > call.limits.maxMessageBytes
        ) {
          return respond.refuse("call_message_too_large");
        }
        // 在本次消息处理里就调用 send，页面发出的先后顺序才不会乱。
        void (async () => call.handle.send(message))().then(
          () => respond.ok(),
          (error) => respond.refuse(errorReason(error), errorText(error)),
        );
        return;
      }

      case "call-close": {
        const call = callsRef.current.get(request.callId);
        if (!call) return respond.refuse("call_not_open");
        call.handle.close("canceled");
        return respond.ok();
      }

      case "unknown-method":
        return respond.refuse("method_not_found");

      case "rejected":
        if (request.reason === "unsupported_version") {
          current.props.onError?.({ message: request.reason, phase: "init" });
        }
        return respond.refuse(request.reason as SurfaceRefusal);
    }
  };

  /** 插件调用被拒时给读者的说明；没有对应文案的只有原因码。 */
  const callRefusalText = (
    { kind }: ParsedSurfaceMessage,
    reason: SurfaceRefusal,
  ): string | undefined => {
    // 格式就不对的请求认不出是哪一种，但它们的原因码里带文案的都属于插件调用。
    if (!kind.startsWith("call-") && kind !== "rejected") return undefined;
    const key = (SURFACE_CALL_ERROR_KEYS as Partial<Record<string, string>>)[
      reason
    ];
    return key && t(key);
  };

  const respondTo = (
    id: SandboxRpcId | undefined,
    request: ParsedSurfaceMessage,
  ): Responder => {
    const page = pageRef.current;
    const reply = (message: unknown) => {
      if (id !== undefined && pageRef.current === page) post(message);
    };
    return {
      ok: (result = {}) => reply(buildJsonRpcResult(id!, result)),
      refuse: (reason, message) =>
        reply(
          buildSurfaceRefusal(
            id!,
            reason,
            message ?? callRefusalText(request, reason),
          ),
        ),
    };
  };

  const handleMessage = (event: MessageEvent) => {
    if (!isAllowedMessageSource(event, iframeRef.current?.contentWindow)) {
      return;
    }
    const request = parseSurfaceMessage(event.data);
    if (!request) return;
    if (request.kind === "ready") {
      // 页面自己重新载入时也会再次就绪，它之前打开的调用已经没有人接收。
      startOver();
      const { state: current, props: latest } = latestRef.current;
      knownStateRef.current = current;
      // 页面文档里写的是创建时的主题，就绪之前宿主可能已经换过。
      postTheme(theme);
      respondTo(request.id, request).ok({
        protocolVersion: SURFACE_PROTOCOL_VERSION,
        draft: latest.draft ?? null,
        state: current,
      });
      latest.onReady?.();
      return;
    }
    handleRequest(request, respondTo(request.id, request));
  };
  const handleMessageRef = React.useRef(handleMessage);
  React.useLayoutEffect(() => {
    handleMessageRef.current = handleMessage;
  });

  React.useEffect(() => {
    const listener = (event: MessageEvent) => handleMessageRef.current(event);
    window.addEventListener("message", listener);
    return () => window.removeEventListener("message", listener);
  }, []);

  return (
    <div
      className={cn("w-full", className)}
      style={
        expandedFrom !== null ? { height: `${expandedFrom}px` } : undefined
      }
    >
      <dialog
        ref={dialogRef}
        open
        role={expanded ? "dialog" : "presentation"}
        aria-label={expanded ? title : undefined}
        className={cn(
          "m-0 max-w-none border-0 p-0 text-inherit",
          expanded
            ? "flex h-dvh max-h-none w-screen flex-col overscroll-contain bg-background"
            : "static block w-full bg-transparent",
        )}
        onCancel={(event) => {
          event.preventDefault();
          collapse();
        }}
        // 浏览器可以不经 cancel 直接关闭模态框（例如连按两次 Escape）。
        onClose={() => {
          if (!dialogRef.current?.open) collapse();
        }}
      >
        {expanded ? (
          <div className="flex shrink-0 justify-end p-2 pt-[max(0.5rem,env(safe-area-inset-top))]">
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={labels.collapse}
              title={labels.collapse}
              onClick={collapse}
            >
              <X aria-hidden />
            </Button>
          </div>
        ) : null}
        <div
          ref={viewportRef}
          className={cn("w-full", expanded && "min-h-0 flex-1 overflow-auto")}
        >
          <iframe
            ref={iframeRef}
            title={title}
            sandbox={SANDBOX_ATTRIBUTES}
            referrerPolicy="no-referrer"
            srcDoc={srcDoc}
            className="block w-full border-0 bg-transparent"
            // 与框内文档一致，否则浏览器会在它下面垫一层不透明底色。
            style={{ height: `${height}px`, colorScheme: theme.colorScheme }}
          />
        </div>
        <p role="status" className="sr-only">
          {sendResult === "sent"
            ? labels.sent
            : sendResult === "failed"
              ? labels.sendFailed
              : null}
        </p>
      </dialog>
      <OpenLinkConfirmDialog
        url={pendingLink?.url ?? null}
        onCancel={() => settleLink(false)}
        onConfirm={() => settleLink(true)}
      />
    </div>
  );
}
