import * as React from "react";
import {
  ArrowLeft,
  ExternalLink,
  Maximize2,
  Minimize2,
  RotateCw,
  X,
} from "lucide-react";

import { EmbeddedPage } from "../embedded-page";
import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { KeepAlive } from "../tool-window/keep-alive";
import { useContentVisible } from "../tool-window/keep-alive/frame-slots";
import { ToolWindowTitleBarSlot } from "../tool-window/tool-window-frame";
import { Button } from "../ui/button";
import { Input } from "../ui/input";

import type {
  LocalPageFailureKind,
  LocalPageResolveResult,
  LocalPagesPort,
} from "./ports";
import {
  activatePreview,
  backPreview,
  closePreviewTab,
  currentPreviewUrl,
  EMPTY_SESSION_PREVIEW,
  navigatePreview,
  reloadPreview,
  selectActivePreviewTab,
  syncPreviewPorts,
  type PreviewTab,
  type SessionPreview,
} from "./preview-tabs";

/** How long to wait for the iframe load event before declaring timeout. */
export const WEB_PREVIEW_LOAD_TIMEOUT_MS = 8000;

/** How often to re-list ports while the window is visible and manages its own tabs. */
export const WEB_PREVIEW_LIST_POLL_MS = 5000;

export interface WebPreviewWindowProps {
  port: LocalPagesPort;
  /** Optional KeepAlive key so docking/floating/maximizing does not reload the iframe. */
  keepAliveId?: string;
  /** True when the session runs on a remote execution device. */
  remote?: boolean;
  /** Execution device display name (empty for local sessions). */
  deviceName?: string;
  /** Open a URL outside the embedded frame (new tab or system browser). */
  onOpenExternal?: (url: string) => void;
  /** Copy style for the external-open button ("newTab" default, or "browser" on desktop). */
  openExternalVariant?: "newTab" | "browser";
  /** Custom label for the external-open button (overrides openExternalVariant). */
  openExternalLabel?: string;
  /** Optional desktop callback to open port-forwarding settings on TLS/forward error. */
  onOpenForwardSettings?: () => void;
  /** Optional maximize state and toggle handler (omitted in mobile full-screen). */
  maximized?: boolean;
  onToggleMaximize?: () => void;
  /**
   * Optional controlled tab state (used by desktop wired to useWebPreviewStore).
   * When omitted, the window manages tabs internally using `port.list()`.
   */
  session?: SessionPreview;
  onActivateTab?: (key: string) => void;
  onCloseTab?: (key: string) => void;
  onNavigate?: (key: string, url: string) => void;
  onBack?: (key: string) => void;
  onReload?: (key: string) => void;
  /** Triggered when Reload is clicked on a port that stopped listening. */
  onRefreshPorts?: () => void;
}

const NO_DRAFT = { for: "", text: "" };

function isHttpUrl(raw: string): boolean {
  try {
    const u = new URL(raw);
    return u.protocol === "http:" || u.protocol === "https:";
  } catch {
    return false;
  }
}

function tabLabel(tab: PreviewTab): string {
  if (tab.port !== null) {
    return tab.command ? `:${tab.port} ${tab.command}` : `:${tab.port}`;
  }
  try {
    return new URL(currentPreviewUrl(tab)).host;
  } catch {
    return currentPreviewUrl(tab);
  }
}

function isOfflineError(err: unknown): boolean {
  const kind = (err as { kind?: unknown } | null | undefined)?.kind;
  return kind === "offline";
}

function useResolve(
  port: LocalPagesPort,
  url: string | null,
  requestKey: string,
): LocalPageResolveResult | "loading" | null {
  const portRef = React.useRef(port);
  React.useLayoutEffect(() => {
    portRef.current = port;
  });
  const [settled, setSettled] = React.useState<{
    key: string;
    result: LocalPageResolveResult;
  } | null>(null);

  React.useEffect(() => {
    if (url === null) return;
    let cancelled = false;
    portRef.current.resolve(url).then(
      (result) => {
        if (!cancelled) setSettled({ key: requestKey, result });
      },
      (err: unknown) => {
        if (cancelled) return;
        setSettled({
          key: requestKey,
          result: {
            ok: false,
            kind: isOfflineError(err) ? "offline" : "unreachable",
          },
        });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [url, requestKey]);

  if (url === null) return null;
  return settled?.key === requestKey ? settled.result : "loading";
}

/**
 * Shared web preview tool window (desktop + web console + mobile).
 */
export function WebPreviewWindow(props: WebPreviewWindowProps) {
  if (props.keepAliveId) {
    return (
      <KeepAlive id={props.keepAliveId}>
        <WebPreviewContent {...props} />
      </KeepAlive>
    );
  }
  return <WebPreviewContent {...props} />;
}

function WebPreviewContent({
  port,
  remote = false,
  deviceName = "",
  onOpenExternal,
  openExternalVariant = "newTab",
  openExternalLabel,
  onOpenForwardSettings,
  maximized = false,
  onToggleMaximize,
  session: controlledSession,
  onActivateTab,
  onCloseTab,
  onNavigate,
  onBack,
  onReload,
  onRefreshPorts,
}: WebPreviewWindowProps) {
  const { t } = useUiTranslation();
  const controlled = controlledSession !== undefined;

  const [internalSession, setInternalSession] = React.useState<SessionPreview>(
    EMPTY_SESSION_PREVIEW,
  );
  const [listState, setListState] = React.useState<
    "idle" | "loading" | "ready" | "offline" | "error"
  >(controlled ? "ready" : "loading");
  const [listEpoch, setListEpoch] = React.useState(0);
  const visible = useContentVisible();
  const listing = !controlled && visible;

  // 看得见时先列一次、之后定时重列：之后才启动的服务自动出现标签，停掉的随之标明。重列
  // 失败不动已有标签；上一次还没答完就不再发。
  React.useEffect(() => {
    if (!listing) return;
    let cancelled = false;
    let inFlight = false;
    const load = () => {
      if (inFlight) return;
      inFlight = true;
      port.list().then(
        (entries) => {
          if (cancelled) return;
          inFlight = false;
          setInternalSession((prev) => syncPreviewPorts(prev, entries));
          setListState("ready");
        },
        (err: unknown) => {
          if (cancelled) return;
          inFlight = false;
          setListState(isOfflineError(err) ? "offline" : "error");
        },
      );
    };
    load();
    const timer = setInterval(load, WEB_PREVIEW_LIST_POLL_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [listing, port, listEpoch]);

  const session = controlled ? controlledSession : internalSession;

  const activate = (key: string) => {
    if (controlled) {
      onActivateTab?.(key);
    } else {
      setInternalSession((prev) => activatePreview(prev, key));
    }
  };
  const closeTab = (key: string) => {
    if (controlled) {
      onCloseTab?.(key);
    } else {
      setInternalSession((prev) => closePreviewTab(prev, key));
    }
  };
  const navigate = (key: string, nextUrl: string) => {
    if (controlled) {
      onNavigate?.(key, nextUrl);
    } else {
      setInternalSession((prev) => navigatePreview(prev, key, nextUrl));
    }
  };
  const back = (key: string) => {
    if (controlled) {
      onBack?.(key);
    } else {
      setInternalSession((prev) => backPreview(prev, key));
    }
  };
  const reload = (key: string) => {
    if (controlled) {
      onReload?.(key);
    } else {
      setInternalSession((prev) => reloadPreview(prev, key));
    }
  };
  const refreshPorts = () => {
    if (controlled) {
      onRefreshPorts?.();
    } else {
      setListState("loading");
      setListEpoch((n) => n + 1);
    }
  };

  const tab = selectActivePreviewTab(session);
  const url = tab ? currentPreviewUrl(tab) : null;
  const gone = tab !== null && tab.port !== null && !tab.listening;
  const requestKey = tab ? `${tab.key}|${url}|${tab.reloadSeq}` : "";
  const result = useResolve(port, gone ? null : url, requestKey);

  const [draft, setDraft] = React.useState(NO_DRAFT);
  const [invalid, setInvalid] = React.useState(false);
  const draftKey = tab ? `${tab.key}|${tab.index}|${url}` : "";
  const addressText = draft.for === draftKey ? draft.text : (url ?? "");

  const resolved = result && result !== "loading" ? result : null;
  const openTarget =
    resolved?.ok === true
      ? (resolved.openUrl ?? resolved.url)
      : resolved?.ok === false && resolved.openUrl
        ? resolved.openUrl
        : !remote && url !== null
          ? url
          : null;
  const forwarded = resolved?.forwarded === true;
  const externalLabel =
    openExternalLabel ??
    (openExternalVariant === "browser"
      ? t("webPreview.openInBrowser")
      : t("webPreview.openInNewTab"));

  const openExternal = () => {
    if (openTarget !== null) onOpenExternal?.(openTarget);
  };

  const submit = (e: React.FormEvent) => {
    e.preventDefault();
    if (!tab) return;
    const text = addressText.trim();
    if (!isHttpUrl(text)) {
      setInvalid(true);
      return;
    }
    setInvalid(false);
    setDraft(NO_DRAFT);
    navigate(tab.key, text);
  };

  const forwardFailureDetail = (kind: string): string => {
    switch (kind) {
      case "tls-verification":
        return t("webPreview.forwardFailures.tlsVerification");
      case "no-listener":
        return t("webPreview.forwardFailures.noListener");
      case "name-resolution":
        return t("webPreview.forwardFailures.nameResolution");
      case "device-unreachable":
        return t("webPreview.forwardFailures.deviceUnreachable");
      default:
        return kind;
    }
  };

  const failureMessage = (
    kind: LocalPageFailureKind,
    detail: string,
  ): string => {
    switch (kind) {
      case "offline":
        return t("webPreview.reasons.offline");
      case "not_same_site":
        return t("webPreview.reasons.notSameSite");
      case "port_forward_disabled":
        return t("webPreview.reasons.portForwardDisabled");
      case "frame_blocked":
        return detail
          ? t("webPreview.reasons.frameBlocked", { detail })
          : t("webPreview.reasons.frameBlockedShort");
      case "certificate":
        return detail
          ? t("webPreview.reasons.certificate", { detail })
          : t("webPreview.reasons.certificateShort");
      case "forward_failed":
        return detail
          ? t("webPreview.reasons.forwardFailed", { detail })
          : t("webPreview.reasons.forwardFailedShort");
      default:
        return detail
          ? t("webPreview.reasons.unreachable", { detail })
          : t("webPreview.reasons.unreachableShort");
    }
  };

  const tabs = session.tabs;

  if (!controlled && tabs.length === 0) {
    if (listState === "loading") {
      return (
        <p className="px-4 py-6 text-center text-xs text-muted-foreground">
          {t("webPreview.loading")}
        </p>
      );
    }
    if (listState === "offline" || listState === "error") {
      return (
        <Notice
          message={
            listState === "offline"
              ? t("webPreview.reasons.offline")
              : t("webPreview.reasons.unreachableShort")
          }
        >
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={refreshPorts}
          >
            <RotateCw aria-hidden="true" />
            {t("webPreview.retry")}
          </Button>
        </Notice>
      );
    }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {tabs.length > 0 ? (
        <ToolWindowTitleBarSlot>
          <div
            role="tablist"
            aria-label={t("webPreview.label")}
            className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto px-1"
          >
            {tabs.map((tb) => (
              <div
                key={tb.key}
                className={cn(
                  "flex max-w-48 shrink-0 items-center rounded-md text-xs",
                  tb.key === tab?.key
                    ? "bg-rail-accent text-foreground"
                    : "text-muted-foreground hover:bg-rail-accent",
                )}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={tb.key === tab?.key}
                  title={tabLabel(tb)}
                  onClick={() => activate(tb.key)}
                  className="min-w-0 truncate rounded-md px-2 py-0.5 font-mono outline-none focus-visible:focus-outline-inset"
                >
                  {tabLabel(tb)}
                </button>
                {tb.port === null ? (
                  <button
                    type="button"
                    aria-label={t("webPreview.closeTab")}
                    title={t("webPreview.closeTab")}
                    onClick={() => closeTab(tb.key)}
                    className="mr-1 inline-flex size-4 items-center justify-center rounded outline-none hover:bg-accent focus-visible:focus-outline"
                  >
                    <X className="size-3" aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            ))}
          </div>
        </ToolWindowTitleBarSlot>
      ) : null}

      {tab === null ? (
        <p className="px-4 py-6 text-center text-xs text-muted-foreground">
          {t("webPreview.empty")}
        </p>
      ) : (
        <>
          <form
            onSubmit={submit}
            className="flex shrink-0 items-center gap-1 px-2 pb-1"
          >
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("webPreview.back")}
              title={t("webPreview.back")}
              disabled={tab.index === 0}
              onClick={() => back(tab.key)}
            >
              <ArrowLeft aria-hidden="true" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t("webPreview.refresh")}
              title={t("webPreview.refresh")}
              onClick={() => reload(tab.key)}
            >
              <RotateCw aria-hidden="true" />
            </Button>
            <Input
              value={addressText}
              onChange={(e) => {
                setInvalid(false);
                setDraft({ for: draftKey, text: e.target.value });
              }}
              onBlur={() => {
                setInvalid(false);
                setDraft(NO_DRAFT);
              }}
              aria-label={t("webPreview.address")}
              aria-invalid={invalid}
              spellCheck={false}
              className="h-6 min-w-0 flex-1 font-mono text-xs"
            />
            {onOpenExternal ? (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={externalLabel}
                title={externalLabel}
                disabled={openTarget === null}
                onClick={openExternal}
              >
                <ExternalLink aria-hidden="true" />
              </Button>
            ) : null}
            {onToggleMaximize ? (
              <Button
                type="button"
                variant="ghost"
                size="icon-xs"
                aria-label={
                  maximized ? t("webPreview.restore") : t("webPreview.fill")
                }
                title={
                  maximized ? t("webPreview.restore") : t("webPreview.fill")
                }
                onClick={onToggleMaximize}
              >
                {maximized ? (
                  <Minimize2 aria-hidden="true" />
                ) : (
                  <Maximize2 aria-hidden="true" />
                )}
              </Button>
            ) : null}
          </form>
          {invalid ? (
            <p className="px-3 pb-1 text-2xs text-destructive-text">
              {t("webPreview.invalidUrl")}
            </p>
          ) : null}
          {forwarded && deviceName ? (
            <p className="shrink-0 truncate px-3 pb-1 text-2xs text-muted-foreground">
              <span title={resolved?.ok ? resolved.url : resolved?.openUrl}>
                {t("webPreview.forwarded", { device: deviceName })}
              </span>
            </p>
          ) : null}

          <div className="relative flex min-h-0 flex-1 flex-col">
            {gone ? (
              <Notice message={t("webPreview.portGone")}>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    reload(tab.key);
                    refreshPorts();
                  }}
                >
                  {t("webPreview.reload")}
                </Button>
              </Notice>
            ) : result === "loading" || result === null ? (
              <p className="px-4 py-6 text-center text-xs text-muted-foreground">
                {t("webPreview.loading")}
              </p>
            ) : !result.ok ? (
              <Failure
                message={failureMessage(
                  result.kind,
                  result.forwardFailure
                    ? forwardFailureDetail(result.forwardFailure)
                    : (result.detail ?? ""),
                )}
                externalLabel={externalLabel}
                onOpenExternal={
                  onOpenExternal && openTarget !== null ? openExternal : null
                }
                onRetry={
                  result.kind === "offline" ? () => reload(tab.key) : null
                }
                onOpenForwardSettings={
                  onOpenForwardSettings &&
                  result.forwarded &&
                  (result.kind === "certificate" ||
                    result.kind === "forward_failed")
                    ? onOpenForwardSettings
                    : null
                }
              />
            ) : (
              <EmbeddedPage
                key={requestKey}
                title={tabLabel(tab)}
                url={result.url}
                timeoutMs={WEB_PREVIEW_LOAD_TIMEOUT_MS}
                onOpenExternal={onOpenExternal}
                openExternalLabel={externalLabel}
              />
            )}
          </div>
        </>
      )}
    </div>
  );
}

function Notice({
  message,
  children,
}: {
  message: string;
  children?: React.ReactNode;
}) {
  return (
    <div className="flex flex-col items-center gap-3 px-4 py-6 text-center text-xs text-muted-foreground">
      <p data-selectable-text="true">{message}</p>
      {children}
    </div>
  );
}

function Failure({
  message,
  externalLabel,
  onOpenExternal,
  onRetry = null,
  onOpenForwardSettings = null,
}: {
  message: string;
  externalLabel: string;
  onOpenExternal: (() => void) | null;
  onRetry?: (() => void) | null;
  onOpenForwardSettings?: (() => void) | null;
}) {
  const { t } = useUiTranslation();
  return (
    <Notice message={message}>
      <div className="flex flex-wrap justify-center gap-2">
        {onRetry ? (
          <Button type="button" size="sm" variant="outline" onClick={onRetry}>
            <RotateCw aria-hidden="true" />
            {t("webPreview.retry")}
          </Button>
        ) : null}
        {onOpenExternal ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={onOpenExternal}
          >
            <ExternalLink aria-hidden="true" />
            {externalLabel}
          </Button>
        ) : null}
        {onOpenForwardSettings ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={onOpenForwardSettings}
          >
            {t("webPreview.openForwardSettings")}
          </Button>
        ) : null}
      </div>
    </Notice>
  );
}
