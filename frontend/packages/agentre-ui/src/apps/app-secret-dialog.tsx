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
import { Input } from "../ui/input";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { AppView, AppsPort } from "./types";

export interface AppSecretDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  app: AppView;
  port: AppsPort;
  focusFieldKey?: string;
  onSaved?: () => void;
}

/**
 * 应用密钥填写弹窗：输入框恒为 password 且永不回填，仅发送到应用所属在线设备。
 */
export function AppSecretDialog({
  open,
  onOpenChange,
  app,
  port,
  focusFieldKey,
  onSaved,
}: AppSecretDialogProps) {
  const { t } = useUiTranslation();
  const secretFields = React.useMemo(
    () => (app.configFields ?? []).filter((f) => f.secret),
    [app.configFields],
  );

  const [values, setValues] = React.useState<Record<string, string>>({});
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 打开期间后台刷新不清空正在输入的密钥草稿。
  const initKeyRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (!open) {
      initKeyRef.current = null;
      return;
    }
    const key = `${app.id}:${focusFieldKey ?? ""}`;
    if (initKeyRef.current === key) return;
    initKeyRef.current = key;
    setValues({});
    setError(null);
  }, [open, app.id, focusFieldKey]);

  const enteredSecrets = React.useMemo(() => {
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(values)) {
      if (v.length > 0) out[k] = v;
    }
    return out;
  }, [values]);

  const deviceOnline = app.deviceOnline !== false;
  const canSubmit =
    deviceOnline && Object.keys(enteredSecrets).length > 0 && !busy;

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!canSubmit) return;
    setBusy(true);
    setError(null);
    try {
      await port.setAppSecrets(app.id, { secrets: enteredSecrets });
      setValues({});
      onSaved?.();
      onOpenChange(false);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  const titleField =
    secretFields.length === 1
      ? secretFields[0].title
      : t("plugins.secrets.dialogTitleFallback");

  return (
    <DialogShell
      open={open}
      onOpenChange={(next) => {
        if (!next) setValues({});
        onOpenChange(next);
      }}
      size="sm"
      busy={busy}
      dirty={Object.keys(enteredSecrets).length > 0}
      onSubmit={handleSubmit}
    >
      <DialogShellHeader
        title={`${app.name} · ${titleField}`}
        subtitle={
          app.deviceName
            ? t("apps.settings.secretDialogSubtitle", {
                device: app.deviceName,
              })
            : undefined
        }
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-4">
          {!deviceOnline ? (
            <p className="rounded-lg bg-status-waiting-bg px-3 py-2.5 text-xs text-foreground">
              {t("plugins.error.deviceOffline")}
            </p>
          ) : null}

          {secretFields.map((field, index) => (
            <label key={field.key} className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-foreground">
                {field.title}
              </span>
              {field.description ? (
                <span className="text-2xs text-muted-foreground">
                  {field.description}
                </span>
              ) : null}
              <Input
                type="password"
                autoComplete="off"
                disabled={!deviceOnline || busy}
                autoFocus={
                  focusFieldKey ? field.key === focusFieldKey : index === 0
                }
                value={values[field.key] ?? ""}
                onChange={(e) =>
                  setValues((prev) => ({
                    ...prev,
                    [field.key]: e.target.value,
                  }))
                }
                placeholder={t("plugins.secrets.pastePlaceholder")}
                aria-label={field.title}
                className="h-8 text-xs"
              />
            </label>
          ))}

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
          type="submit"
          size="sm"
          busy={busy}
          disabled={!canSubmit}
        >
          {t("common.save")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
