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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import {
  PluginErrorText,
  extractClaimConflicts,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import { PluginConfirmDetails } from "../plugins/plugin-confirm-details";
import type {
  MarketCatalogItemView,
  PluginClaimConflictView,
  PluginDeviceOption,
  PluginsPort,
} from "../plugins/types";

export interface MarketInstallConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  item: MarketCatalogItemView | null;
  devices: PluginDeviceOption[];
  port: PluginsPort;
  onInstalled?: (result: { syncId?: string; appId?: string }) => void;
}

/**
 * 市场条目安装确认弹窗：
 * - 展示运行命令、所需配置、权限、域名、回调与「未经审核 / 无沙箱 / 使用 agent」说明；
 * - 程序应用及固定设备型插件要求先选择一台在线设备（离线设备不可选，全部离线时阻止安装）。
 */
export function MarketInstallConfirmDialog({
  open,
  onOpenChange,
  item,
  devices,
  port,
  onInstalled,
}: MarketInstallConfirmDialogProps) {
  const { t } = useUiTranslation();
  const [deviceFingerprint, setDeviceFingerprint] = React.useState("");
  const [conflicts, setConflicts] = React.useState<PluginClaimConflictView[]>(
    [],
  );
  const [localConflictOverride, setLocalConflictOverride] =
    React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  const onlineDevices = React.useMemo(
    () => devices.filter((d) => d.online),
    [devices],
  );

  const requiresDevice = React.useMemo(() => {
    if (!item) return false;
    if (item.kind === "app") return item.appKind !== "web";
    return (
      item.placementRequired === "device" ||
      Boolean(item.events && item.events.length > 0) ||
      Boolean(item.callbacks && item.callbacks.length > 0)
    );
  }, [item]);

  React.useEffect(() => {
    if (!open) return;
    setError(null);
    setConflicts(item?.conflicts ?? []);
    setLocalConflictOverride(false);
    setDeviceFingerprint(
      onlineDevices.find((d) => d.isCurrent)?.fingerprint ??
        onlineDevices[0]?.fingerprint ??
        "",
    );
  }, [open, onlineDevices, item]);

  if (!item) return null;

  const canInstall = !busy && (!requiresDevice || deviceFingerprint.length > 0);

  const handleInstall = async () => {
    if (!canInstall) return;
    setBusy(true);
    setError(null);
    try {
      const replaceSyncIds =
        conflicts.length > 0 ? conflicts.map((c) => c.syncId) : undefined;
      const result = await port.installFromMarket({
        item,
        deviceFingerprint: requiresDevice ? deviceFingerprint : undefined,
        ...(replaceSyncIds ? { replaceSyncIds } : {}),
      });
      onInstalled?.(result);
      onOpenChange(false);
    } catch (err) {
      const conflict = extractClaimConflicts(err);
      if (conflict) {
        setConflicts(conflict.conflicts);
        setLocalConflictOverride(Boolean(conflict.localOverride));
      } else {
        setError(extractErrorInfo(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="md" busy={busy}>
      <DialogShellHeader
        title={t("plugins.add.confirmTitle", { name: item.name })}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-4">
          <PluginConfirmDetails
            description={item.description}
            version={item.version}
            publisher={item.publisher}
            official={item.official}
            runsSummary={item.runsSummary}
            runsSubprocess={item.runsSubprocess}
            usesAgents={item.usesAgents}
            needsConfig={
              item.needsConfigSummary ? [item.needsConfigSummary] : undefined
            }
            permissions={item.permissions}
            domains={item.domains}
            callbacks={item.callbacks}
            ui={item.ui}
            conflicts={conflicts}
            localConflictOverride={localConflictOverride}
          />

          {requiresDevice ? (
            <div className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-foreground">
                {t("plugins.confirm.pickDevice")}
              </span>
              {onlineDevices.length === 0 ? (
                <p role="alert" className="text-xs text-destructive-text">
                  {t("plugins.error.noOnlineDevice")}
                </p>
              ) : (
                <Select
                  value={deviceFingerprint}
                  onValueChange={setDeviceFingerprint}
                >
                  <SelectTrigger
                    size="sm"
                    className="h-8 w-full text-xs"
                    aria-label={t("plugins.confirm.pickDevice")}
                  >
                    <SelectValue />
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
                          : `${device.name} (${t("plugins.deviceState.offline")})`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>
          ) : null}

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
          busy={busy}
          disabled={!canInstall}
          onClick={handleInstall}
        >
          {conflicts.length > 0
            ? t("plugins.actions.installAndReplace")
            : t("plugins.actions.install")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
