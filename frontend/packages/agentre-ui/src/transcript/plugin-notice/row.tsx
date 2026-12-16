import * as React from "react";
import { TriangleAlert } from "lucide-react";

import { useUiTranslation } from "../../i18n";
import { Button } from "../../ui/button";
import type { TranscriptBlockPluginNotice } from "../dto";
import { useOptionalPortIfProvided } from "../ports-context";

type Translate = ReturnType<typeof useUiTranslation>["t"];

function stateReasonCopy(state: string, t: Translate): string {
  switch (state) {
    case "needs_config":
      return t("pluginNotice.state.needsConfig");
    case "needs_login":
      return t("pluginNotice.state.needsLogin");
    case "missing_runtime":
      return t("pluginNotice.state.missingRuntime");
    case "failed":
      return t("pluginNotice.state.failed");
    case "stopped":
      return t("pluginNotice.state.stopped");
    case "offline":
    case "device_offline":
      return t("pluginNotice.state.offline");
    default:
      return t("pluginNotice.state.unknown");
  }
}

function stateActionCopy(state: string, t: Translate): string {
  switch (state) {
    case "needs_config":
      return t("pluginNotice.action.configure");
    case "needs_login":
      return t("pluginNotice.action.login");
    default:
      return t("pluginNotice.action.settings");
  }
}

export interface PluginNoticeRowProps {
  notice: TranscriptBlockPluginNotice;
}

/**
 * 会话开始时某个已授权插件不可用的行内提示：一行写明插件与原因，给出设置入口，
 * 原始错误折叠在「查看原文」之后。
 */
export function PluginNoticeRow({ notice }: PluginNoticeRowProps) {
  const { t } = useUiTranslation();
  const openPluginSettings = useOptionalPortIfProvided("openPluginSettings");
  const [showRaw, setShowRaw] = React.useState(false);

  const reason = stateReasonCopy(notice.state, t);
  const rawReason = notice.reason?.trim() ?? "";

  return (
    <div
      data-testid="plugin-notice-row"
      data-selectable-text="true"
      className="flex w-full max-w-measure flex-col gap-1.5 text-aux text-muted-foreground"
    >
      <div role="status" className="flex flex-wrap items-center gap-2">
        <TriangleAlert
          className="size-3.5 shrink-0 text-status-waiting"
          aria-hidden="true"
        />
        <span>
          {t("pluginNotice.line", {
            plugin: notice.pluginName,
            reason,
          })}
        </span>
        {openPluginSettings && notice.pluginSyncId ? (
          <Button
            type="button"
            variant="link"
            size="xs"
            className="h-auto p-0 text-aux"
            onClick={() => openPluginSettings(notice.pluginSyncId)}
          >
            {stateActionCopy(notice.state, t)}
          </Button>
        ) : null}
        {rawReason ? (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            aria-expanded={showRaw}
            className="h-auto px-1.5 py-0 text-2xs text-muted-foreground"
            onClick={() => setShowRaw((prev) => !prev)}
          >
            {showRaw ? t("pluginNotice.hideRaw") : t("pluginNotice.showRaw")}
          </Button>
        ) : null}
      </div>

      {showRaw && rawReason ? (
        <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-sm bg-muted/40 px-2.5 py-1.5 font-mono text-2xs text-muted-foreground">
          {rawReason}
        </pre>
      ) : null}
    </div>
  );
}
