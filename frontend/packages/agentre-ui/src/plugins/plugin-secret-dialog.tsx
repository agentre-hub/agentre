import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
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
} from "./error-text";
import type { PluginDeviceOption, PluginView, PluginsPort } from "./types";

export interface PluginSecretDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  plugin: PluginView;
  devices: PluginDeviceOption[];
  port: PluginsPort;
  /** 若从某一台设备的「填写」按钮进入，默认优先勾选该在线设备。 */
  preferredDeviceFingerprint?: string;
  /** 若从某个密钥项的「填写」按钮进入，可聚焦到该项。 */
  focusFieldKey?: string;
  onSaved?: () => void;
}

/**
 * 密钥填写弹窗：输入框始终为 password 且永不回填，只勾选在线设备发送；
 * 离线设备禁用不可选，避免让用户误以为密钥已落盘。
 */
export function PluginSecretDialog({
  open,
  onOpenChange,
  plugin,
  devices,
  port,
  preferredDeviceFingerprint,
  focusFieldKey,
  onSaved,
}: PluginSecretDialogProps) {
  const { t } = useUiTranslation();
  const secretFields = React.useMemo(
    () => (plugin.manifest.config ?? []).filter((field) => field.secret),
    [plugin.manifest.config],
  );

  // 若固定在一台设备上，只展示那一台目标设备；否则列出全部设备。
  const targetDevices = React.useMemo(() => {
    if (
      plugin.placement.mode === "device" &&
      plugin.placement.deviceFingerprint
    ) {
      const pinned = devices.find(
        (d) => d.fingerprint === plugin.placement.deviceFingerprint,
      );
      if (pinned) return [pinned];
    }
    return devices;
  }, [devices, plugin.placement]);

  const [values, setValues] = React.useState<Record<string, string>>({});
  const [selectedDevices, setSelectedDevices] = React.useState<string[]>([]);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 仅在弹窗打开或切换插件时初始化输入框与默认设备勾选；打开期间后台刷新不清空用户输入或设备选择。
  const initKeyRef = React.useRef<string | null>(null);

  React.useEffect(() => {
    if (!open) {
      initKeyRef.current = null;
      return;
    }
    const initKey = `${plugin.syncId}:${preferredDeviceFingerprint ?? ""}`;
    if (initKeyRef.current === initKey) return;
    initKeyRef.current = initKey;

    setValues({});
    setError(null);
    const onlineDevices = targetDevices.filter((d) => d.online);
    if (
      preferredDeviceFingerprint &&
      onlineDevices.some((d) => d.fingerprint === preferredDeviceFingerprint)
    ) {
      setSelectedDevices([preferredDeviceFingerprint]);
      return;
    }
    const needingSecrets = onlineDevices.filter((d) => {
      const state = plugin.devices.find(
        (pd) => pd.fingerprint === d.fingerprint,
      );
      if (!state) return true;
      return secretFields.some(
        (f) => !(state.secretsSet ?? []).includes(f.key),
      );
    });
    const initial = needingSecrets.length > 0 ? needingSecrets : onlineDevices;
    setSelectedDevices(initial.map((d) => d.fingerprint));
  }, [
    open,
    plugin.syncId,
    preferredDeviceFingerprint,
    plugin.devices,
    secretFields,
    targetDevices,
  ]);

  const enteredSecrets = React.useMemo(() => {
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(values)) {
      if (v.length > 0) out[k] = v;
    }
    return out;
  }, [values]);

  const onlineSelected = selectedDevices.filter((fp) =>
    targetDevices.some((d) => d.fingerprint === fp && d.online),
  );
  const canSubmit =
    Object.keys(enteredSecrets).length > 0 &&
    onlineSelected.length > 0 &&
    !busy;

  const toggleDevice = (fingerprint: string, checked: boolean) => {
    setSelectedDevices((prev) =>
      checked
        ? Array.from(new Set([...prev, fingerprint]))
        : prev.filter((item) => item !== fingerprint),
    );
  };

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!canSubmit) return;
    setBusy(true);
    setError(null);
    try {
      await port.setSecrets(plugin.syncId, {
        secrets: enteredSecrets,
        deviceFingerprints: onlineSelected,
      });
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
        title={`${plugin.name} · ${titleField}`}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-4">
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

          <div className="flex flex-col gap-1">
            <span className="text-xs font-medium text-foreground">
              {t("plugins.secrets.saveToDevices")}
            </span>
            {targetDevices.length === 0 ? (
              <p className="text-xs text-muted-foreground">
                {t("plugins.error.noOnlineDevice")}
              </p>
            ) : (
              targetDevices.map((device) => {
                const state = plugin.devices.find(
                  (d) => d.fingerprint === device.fingerprint,
                );
                const hasAnyStored = secretFields.some((f) =>
                  (state?.secretsSet ?? []).includes(f.key),
                );
                const checked =
                  device.online && selectedDevices.includes(device.fingerprint);

                return (
                  <label
                    key={device.fingerprint}
                    className={cn(
                      "flex min-h-8 items-center gap-2.5 text-xs",
                      device.online
                        ? "cursor-pointer text-foreground"
                        : "cursor-not-allowed text-muted-foreground",
                    )}
                  >
                    <Checkbox
                      disabled={!device.online || busy}
                      checked={checked}
                      onCheckedChange={(next) =>
                        toggleDevice(device.fingerprint, next === true)
                      }
                    />
                    <span className="truncate">{device.name}</span>
                    {!device.online ? (
                      <span className="text-2xs text-muted-foreground">
                        {t("plugins.deviceState.offline")}
                      </span>
                    ) : hasAnyStored ? (
                      <span className="text-2xs text-muted-foreground">
                        {t("plugins.secrets.willReplace")}
                      </span>
                    ) : null}
                  </label>
                );
              })
            )}
          </div>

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
