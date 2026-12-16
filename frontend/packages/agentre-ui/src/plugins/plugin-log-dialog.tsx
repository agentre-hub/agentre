import * as React from "react";
import { Copy, RotateCw } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
} from "../ui/dialog-shell";
import { Skeleton } from "../ui/skeleton";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import type { PluginsPort } from "./types";

export interface PluginLogDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  syncId: string;
  pluginName: string;
  deviceFingerprint: string;
  deviceName: string;
  port: PluginsPort;
}

/**
 * 插件进程最近 1 MB 错误输出查看弹窗：支持刷新、复制及离线/失败态重试。
 */
export function PluginLogDialog({
  open,
  onOpenChange,
  syncId,
  pluginName,
  deviceFingerprint,
  deviceName,
  port,
}: PluginLogDialogProps) {
  const { t } = useUiTranslation();
  const [loading, setLoading] = React.useState(false);
  const [text, setText] = React.useState("");
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  const load = React.useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const result = await port.getDeviceLog(syncId, deviceFingerprint);
      setText(result);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setLoading(false);
    }
  }, [deviceFingerprint, port, syncId]);

  React.useEffect(() => {
    if (!open) return;
    void load();
  }, [open, load]);

  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="lg">
      <DialogShellHeader
        title={`${pluginName} · ${deviceName}`}
        subtitle={t("plugins.log.subtitle")}
        onClose={() => onOpenChange(false)}
        actions={
          <div className="flex items-center gap-1">
            {text ? (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="size-7"
                aria-label={t("plugins.log.copy")}
                onClick={() =>
                  void copyTextWithToast(text, {
                    successTitle: t("plugins.log.copied"),
                  })
                }
              >
                <Copy className="size-3.5" aria-hidden="true" />
              </Button>
            ) : null}
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="size-7"
              disabled={loading}
              aria-label={t("plugins.actions.refresh")}
              onClick={() => void load()}
            >
              <RotateCw className="size-3.5" aria-hidden="true" />
            </Button>
          </div>
        }
      />
      <DialogShellBody>
        {loading ? (
          <div className="flex flex-col gap-2">
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="h-4 w-full" />
            <Skeleton className="h-4 w-2/3" />
          </div>
        ) : error ? (
          <div
            role="alert"
            className="flex flex-col gap-3 text-destructive-text"
          >
            <PluginErrorText code={error.code} raw={error.raw} />
            <div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void load()}
              >
                {t("plugins.actions.retry")}
              </Button>
            </div>
          </div>
        ) : text.trim().length === 0 ? (
          <p className="py-10 text-center text-xs text-muted-foreground">
            {t("plugins.log.empty")}
          </p>
        ) : (
          <pre className="select-text max-h-[60vh] overflow-auto whitespace-pre-wrap break-all rounded-lg bg-field-fill p-3.5 font-mono text-2xs leading-relaxed text-foreground">
            {text}
          </pre>
        )}
      </DialogShellBody>
      <DialogShellFooter>
        <Button type="button" size="sm" onClick={() => onOpenChange(false)}>
          {t("common.close")}
        </Button>
      </DialogShellFooter>
    </DialogShell>
  );
}
