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
} from "../plugins/error-text";
import { isDirectoryApp, type AppView, type AppsPort } from "./types";

export interface DeleteAppDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  app: AppView;
  port: AppsPort;
  onDeleted?: () => void;
}

/**
 * 删除应用确认弹窗：
 * 托管应用、登记自用户本地目录的应用与网页应用采用不同说明文案，
 * 明确告知本地目录应用不会删除用户目录本身。
 */
export function DeleteAppDialog({
  open,
  onOpenChange,
  app,
  port,
  onDeleted,
}: DeleteAppDialogProps) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  React.useEffect(() => {
    if (open) setError(null);
  }, [open]);

  const directoryApp = isDirectoryApp(app);
  const description =
    app.kind === "web"
      ? t("apps.delete.webDescription")
      : directoryApp
        ? t("apps.delete.directoryDescription")
        : t("apps.delete.managedDescription");

  const handleDelete = async () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await port.deleteApp(app.id);
      onDeleted?.();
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
        title={t("apps.delete.title", { name: app.name })}
        danger
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-3 text-xs">
          <p className="leading-relaxed text-muted-foreground">{description}</p>
          {directoryApp && app.source.directory ? (
            <p className="select-text break-all rounded-md bg-field-fill px-2.5 py-2 font-mono text-2xs text-foreground">
              {app.source.directory}
            </p>
          ) : null}
          {app.kind === "program" && app.share?.enabled ? (
            <p className="text-muted-foreground">
              {t("apps.delete.shareInvalidated")}
            </p>
          ) : null}
          {error ? (
            <div role="alert" className="text-destructive-text">
              <PluginErrorText
                code={error.code}
                raw={error.raw}
                subject="app"
              />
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
          onClick={handleDelete}
        >
          {t("apps.actions.delete")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
