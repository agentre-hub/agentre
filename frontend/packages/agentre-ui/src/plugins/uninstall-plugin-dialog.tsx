import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import { isUIOnlyPlugin, type PluginView, type PluginsPort } from "./types";

export interface UninstallPluginDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  plugin: PluginView;
  port: PluginsPort;
  onUninstalled?: () => void;
}

/**
 * 卸载确认弹窗：采用危险确认形态，明确告知将清除定义、文件与各设备上的密钥。
 */
export function UninstallPluginDialog({
  open,
  onOpenChange,
  plugin,
  port,
  onUninstalled,
}: UninstallPluginDialogProps) {
  const { t } = useUiTranslation();
  const fromDirectory = plugin.source.type === "directory";
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  React.useEffect(() => {
    if (open) setError(null);
  }, [open]);

  const handleUninstall = async () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await port.uninstallPlugin(plugin.syncId);
      onUninstalled?.();
      onOpenChange(false);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <DialogShell
      open={open}
      onOpenChange={onOpenChange}
      size="sm"
      danger
      busy={busy}
    >
      <DialogShellHeader
        title={t("plugins.uninstall.title", { name: plugin.name })}
        danger
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-3 text-xs">
          <p className="leading-relaxed text-muted-foreground">
            {plugin.manifest.ui
              ? fromDirectory
                ? t("plugins.uninstall.uiLocalOnlyDescription")
                : isUIOnlyPlugin(plugin)
                  ? t("plugins.uninstall.uiOnlyDescription")
                  : t("plugins.uninstall.uiDescription")
              : fromDirectory
                ? t("plugins.uninstall.localOnlyDescription")
                : t("plugins.uninstall.description")}
          </p>
          {error ? (
            <div role="alert" className="text-destructive-text">
              <PluginErrorText code={error.code} raw={error.raw} />
            </div>
          ) : null}
        </div>
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => onOpenChange(false)}
        >
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="button"
          size="sm"
          variant="destructive"
          busy={busy}
          onClick={handleUninstall}
        >
          {t("plugins.actions.uninstall")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
