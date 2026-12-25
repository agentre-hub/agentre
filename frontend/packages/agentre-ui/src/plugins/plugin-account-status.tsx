import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  PluginErrorText,
  extractErrorInfo,
  type PluginErrorTranslate,
  type ResolvePluginErrorInput,
} from "./error-text";
import type { PluginView, PluginsPort } from "./types";

function deviceOnlyText(reason: string, t: PluginErrorTranslate): string {
  switch (reason) {
    case "source_refused":
      return t("plugins.deviceOnly.sourceRefused");
    case "source_unavailable":
      return t("plugins.deviceOnly.sourceUnavailable");
    case "source_too_large":
      return t("plugins.deviceOnly.sourceTooLarge");
    case "checksum_mismatch":
    case "preview_stale":
      return t("plugins.deviceOnly.contentChanged");
    case "manifest_invalid":
      return t("plugins.deviceOnly.manifestInvalid");
    case "storage_full":
      return t("plugins.deviceOnly.storageFull");
    default:
      return t("plugins.deviceOnly.other");
  }
}

export interface PluginAccountStatusProps {
  plugin: PluginView;
  port: PluginsPort;
  /** 重试有了结果；`updated.syncId` 可能是账号里那一份的。 */
  onRetried: (updated: PluginView) => void;
}

/** 说明插件为什么没有加入账号；不适用时什么都不显示。 */
export function PluginAccountStatus({
  plugin,
  port,
  onRetried,
}: PluginAccountStatusProps) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );
  const reason = plugin.deviceOnlyReason;
  if (!reason) return null;

  const retry = async () => {
    setBusy(true);
    setError(null);
    try {
      const updated = await port.retryAccountInstall?.(plugin.syncId);
      if (updated) onRetried(updated);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex flex-col gap-1.5 text-xs leading-relaxed text-muted-foreground">
      <div className="flex items-start justify-between gap-3">
        <p className="min-w-0 break-words">{deviceOnlyText(reason, t)}</p>
        {port.retryAccountInstall ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 shrink-0 text-xs"
            disabled={busy}
            onClick={() => void retry()}
          >
            {t("plugins.actions.retry")}
          </Button>
        ) : null}
      </div>
      {error ? (
        <div role="alert" className="text-destructive-text">
          <PluginErrorText code={error.code} raw={error.raw} />
        </div>
      ) : null}
    </div>
  );
}
