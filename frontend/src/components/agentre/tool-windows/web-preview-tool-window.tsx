import * as React from "react";

import {
  EMPTY_SESSION_PREVIEW,
  WEB_PREVIEW_LOAD_TIMEOUT_MS,
  WebPreviewWindow,
  type LocalPageFailureKind,
  type LocalPageResolveResult,
  type LocalPagesPort,
} from "@agentre-hub/agentre-ui";
import { openSettings } from "@/stores/settings-dialog-store";
import { useToolWindowLayout } from "@/stores/tool-window-layout-store";

import { ProbeSessionWebPreview } from "../../../../wailsjs/go/app/App";
import { BrowserOpenURL } from "../../../../wailsjs/runtime/runtime";

import { useWebPreviewStore } from "./web-preview-store";

export { WEB_PREVIEW_LOAD_TIMEOUT_MS };

type Props = {
  sessionId: number;
  /** 会话在远端设备上执行。 */
  remote: boolean;
  /** 执行设备名；本机会话为空。 */
  deviceName: string;
  /**
   * 立刻重取会话的进程与端口（端口标签的来源）。「重新加载」一个端口已不再监听的标签
   * 时调用：不等下一次轮询，端口回来时标签随之恢复并重新预检。
   */
  onRefreshPorts?: () => void;
};

function mapProbeReason(reason: string): LocalPageFailureKind {
  switch (reason) {
    case "frameBlocked":
      return "frame_blocked";
    case "certificate":
      return "certificate";
    case "forwardFailed":
      return "forward_failed";
    default:
      return "unreachable";
  }
}

function classifyResolveError(err: unknown): LocalPageFailureKind {
  const msg = err instanceof Error ? err.message : String(err);
  if (/offline|unreachable/i.test(msg)) return "offline";
  return "unreachable";
}

/**
 * Desktop adapter for the shared WebPreviewWindow.
 *
 * Bridges desktop's useWebPreviewStore, ProbeSessionWebPreview (preflight),
 * BrowserOpenURL, and settings dialog into the shared LocalPagesPort contract.
 */
export function WebPreviewToolWindow({
  sessionId,
  remote,
  deviceName,
  onRefreshPorts,
}: Props) {
  const session = useWebPreviewStore(
    (s) => s.bySession[sessionId] ?? EMPTY_SESSION_PREVIEW,
  );
  const maximized = useToolWindowLayout((s) => s.maximized === "webPreview");
  const toggleMaximize = useToolWindowLayout((s) => s.toggleMaximize);

  const port = React.useMemo<LocalPagesPort>(
    () => ({
      async list() {
        return [];
      },
      async resolve(url: string): Promise<LocalPageResolveResult> {
        try {
          const probe = await ProbeSessionWebPreview(sessionId, url);
          if (probe.embeddable) {
            return {
              ok: true,
              url: probe.url,
              forwarded: probe.forwarded,
            };
          }
          return {
            ok: false,
            kind: mapProbeReason(probe.reason),
            openUrl: probe.url,
            forwarded: probe.forwarded,
            forwardFailure: probe.forwardFailure || undefined,
            detail: probe.detail || undefined,
          };
        } catch (err: unknown) {
          return {
            ok: false,
            kind: classifyResolveError(err),
          };
        }
      },
    }),
    [sessionId],
  );

  const actions = useWebPreviewStore.getState;

  return (
    <WebPreviewWindow
      port={port}
      keepAliveId={`web-preview:${sessionId}`}
      remote={remote}
      deviceName={deviceName}
      session={session}
      onActivateTab={(key) => actions().activate(sessionId, key)}
      onCloseTab={(key) => actions().closeTab(sessionId, key)}
      onNavigate={(key, url) => actions().navigate(sessionId, key, url)}
      onBack={(key) => actions().back(sessionId, key)}
      onReload={(key) => actions().reload(sessionId, key)}
      onRefreshPorts={onRefreshPorts}
      onOpenExternal={BrowserOpenURL}
      openExternalVariant="browser"
      onOpenForwardSettings={() => openSettings("remote-devices")}
      maximized={maximized}
      onToggleMaximize={() => toggleMaximize("webPreview")}
    />
  );
}
