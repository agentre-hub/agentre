import * as React from "react";
import { FolderOpen } from "lucide-react";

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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { PluginDeviceOption } from "../plugins/types";
import type { AppView, AppsPort } from "./types";

export interface AddDirectoryAppDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  devices: PluginDeviceOption[];
  port: AppsPort;
  onAdded: (app: AppView) => void;
}

/**
 * 登记本地目录为程序应用：支持手动输入路径或通过宿主目录选择器挑选，并选择目标在线设备。
 */
export function AddDirectoryAppDialog({
  open,
  onOpenChange,
  devices,
  port,
  onAdded,
}: AddDirectoryAppDialogProps) {
  const { t } = useUiTranslation();
  const onlineDevices = React.useMemo(
    () => devices.filter((d) => d.online),
    [devices],
  );

  const [dirPath, setDirPath] = React.useState("");
  const [deviceFingerprint, setDeviceFingerprint] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 打开期间后台刷新不清空用户已填写的路径与设备选择。
  const initializedRef = React.useRef(false);
  React.useEffect(() => {
    if (!open) {
      initializedRef.current = false;
      return;
    }
    if (initializedRef.current) return;
    initializedRef.current = true;
    setDirPath("");
    setError(null);
    setDeviceFingerprint(
      onlineDevices.find((d) => d.isCurrent)?.fingerprint ??
        onlineDevices[0]?.fingerprint ??
        "",
    );
  }, [open, onlineDevices]);

  const canSubmit =
    !busy &&
    Boolean(port.registerDirectoryApp) &&
    dirPath.trim().length > 0 &&
    (devices.length === 0 || deviceFingerprint.length > 0);

  const handleBrowse = async () => {
    if (!port.pickDirectory || busy) return;
    try {
      const picked = await port.pickDirectory();
      if (picked) setDirPath(picked);
    } catch (err) {
      setError(extractErrorInfo(err));
    }
  };

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    if (!canSubmit || !port.registerDirectoryApp) return;
    setBusy(true);
    setError(null);
    try {
      const created = await port.registerDirectoryApp({
        path: dirPath.trim(),
        deviceFingerprint: deviceFingerprint || undefined,
      });
      onAdded(created);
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
      busy={busy}
      dirty={dirPath.trim().length > 0}
      onSubmit={handleSubmit}
    >
      <DialogShellHeader
        title={t("apps.add.directoryTitle")}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-4 text-xs">
          <div className="flex flex-col gap-1.5">
            <label
              htmlFor="app-dir-path"
              className="text-xs font-medium text-foreground"
            >
              {t("apps.add.directoryPath")}
            </label>
            <div className="flex items-center gap-2">
              <Input
                id="app-dir-path"
                autoFocus
                disabled={busy}
                value={dirPath}
                onChange={(e) => setDirPath(e.target.value)}
                placeholder={t("apps.add.directoryPlaceholder")}
                aria-label={t("apps.add.directoryPath")}
                className="h-8 font-mono text-xs"
              />
              {port.pickDirectory ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  className="h-8 shrink-0 text-xs"
                  disabled={busy}
                  onClick={() => void handleBrowse()}
                >
                  <FolderOpen className="size-3.5" aria-hidden="true" />
                  {t("apps.add.browse")}
                </Button>
              ) : null}
            </div>
          </div>

          {devices.length > 0 ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-foreground">
                {t("apps.add.device")}
              </span>
              {onlineDevices.length === 0 ? (
                <p className="text-xs text-destructive-text">
                  {t("plugins.error.noOnlineDevice")}
                </p>
              ) : (
                <Select
                  value={deviceFingerprint}
                  disabled={busy}
                  onValueChange={setDeviceFingerprint}
                >
                  <SelectTrigger
                    size="sm"
                    className="h-8 w-full text-xs"
                    aria-label={t("apps.add.device")}
                  >
                    <SelectValue placeholder={t("apps.add.pickDevice")} />
                  </SelectTrigger>
                  <SelectContent>
                    {devices.map((device) => (
                      <SelectItem
                        key={device.fingerprint}
                        value={device.fingerprint}
                        disabled={!device.online}
                      >
                        {device.online
                          ? device.name
                          : `${device.name} (${t("apps.status.offline")})`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>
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
          type="submit"
          size="sm"
          busy={busy}
          disabled={!canSubmit}
        >
          {t("apps.add.submit")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
