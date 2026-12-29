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
import { PluginErrorText } from "../plugins/error-text";
import { PluginConfirmDetails } from "../plugins/plugin-confirm-details";
import type {
  MarketCatalogItemView,
  PluginDeviceOption,
  PluginsPort,
} from "../plugins/types";
import {
  installJobs,
  isActiveInstall,
  useInstallJobs,
  type InstallResult,
} from "./install-jobs";
import { InstallDialogProgress } from "./install-progress";

export interface MarketInstallConfirmDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  item: MarketCatalogItemView | null;
  devices: PluginDeviceOption[];
  port: PluginsPort;
  /** 这个应用已经装着的设备：默认选别的，也不再给它们重装。 */
  installedOn?: readonly string[];
  /** 装好之后点「打开」。 */
  onOpenInstalled?: (result: InstallResult) => void;
}

/**
 * 市场条目安装确认弹窗：
 * - 展示运行命令、所需配置、权限、域名、回调与「未经审核 / 无沙箱 / 使用 agent」说明；
 * - 程序应用及固定设备型插件要求先选择一台在线设备（离线设备不可选，全部离线时阻止安装）；
 * - 确认之后换成进度，随时能关：安装在 `installJobs` 里继续，不随弹窗结束。
 */
export function MarketInstallConfirmDialog({
  open,
  onOpenChange,
  item,
  devices,
  port,
  installedOn,
  onOpenInstalled,
}: MarketInstallConfirmDialogProps) {
  const { t } = useUiTranslation();
  const [deviceFingerprint, setDeviceFingerprint] = React.useState("");
  const [jobId, setJobId] = React.useState<string | null>(null);
  const jobs = useInstallJobs();
  const job = jobs.find((entry) => entry.id === jobId) ?? null;
  // 插件失败后回到确认页：清单可能变了，要重新看过再装。
  const failedPlugin = job?.phase === "failed" && job.item.kind === "plugin";

  const onlineDevices = React.useMemo(
    () => devices.filter((d) => d.online),
    [devices],
  );
  const itemId = item?.id;
  // 调用方每次渲染都给新数组；按内容比，免得把用户刚选的设备重置掉。
  const installedKey = installedOn?.join("|") ?? "";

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
    // 正在装的时候打开，看到的就是它的进度。
    setJobId(
      installJobs
        .getSnapshot()
        .find((entry) => entry.item.id === itemId && isActiveInstall(entry))
        ?.id ?? null,
    );
  }, [open, itemId]);

  React.useEffect(() => {
    if (!open) return;
    const taken = installedKey.split("|");
    const free = onlineDevices.filter((d) => !taken.includes(d.fingerprint));
    setDeviceFingerprint(
      free.find((d) => d.isCurrent)?.fingerprint ?? free[0]?.fingerprint ?? "",
    );
  }, [open, onlineDevices, installedKey]);

  if (!item) return null;

  const canInstall = !requiresDevice || deviceFingerprint.length > 0;

  const handleInstall = () => {
    if (!canInstall) return;
    const device = requiresDevice
      ? devices.find((d) => d.fingerprint === deviceFingerprint)
      : undefined;
    setJobId(
      installJobs.start({
        item,
        deviceFingerprint: device?.fingerprint,
        deviceName: device?.name,
        port,
      }).id,
    );
  };

  const close = () => {
    if (job?.phase === "done") installJobs.dismiss(job.id);
    onOpenChange(false);
  };

  if (job && !failedPlugin) {
    return (
      <DialogShell
        open={open}
        onOpenChange={(next) => {
          if (!next) close();
        }}
        size="sm"
      >
        <InstallDialogProgress
          job={job}
          onClose={close}
          onRetry={() => installJobs.retry(job.id)}
          onOpenInstalled={(result) => {
            close();
            onOpenInstalled?.(result);
          }}
        />
      </DialogShell>
    );
  }

  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="md">
      <DialogShellHeader
        title={t("plugins.add.confirmTitle", { name: item.name })}
        onClose={() => onOpenChange(false)}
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
            takeovers={item.takeovers}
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
                    {devices.map((device) => {
                      const installed =
                        installedOn?.includes(device.fingerprint) ?? false;
                      return (
                        <SelectItem
                          key={device.fingerprint}
                          value={device.fingerprint}
                          disabled={!device.online || installed}
                        >
                          {installed
                            ? t("market.install.alreadyInstalled", {
                                device: device.name,
                              })
                            : device.online
                              ? device.name
                              : `${device.name} (${t("plugins.deviceState.offline")})`}
                        </SelectItem>
                      );
                    })}
                  </SelectContent>
                </Select>
              )}
            </div>
          ) : null}

          {failedPlugin ? (
            <div role="alert" className="text-destructive-text">
              <PluginErrorText code={job.error?.code} raw={job.error?.raw} />
            </div>
          ) : null}
        </div>
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onClick={() => onOpenChange(false)}
        >
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="button"
          size="sm"
          disabled={!canInstall}
          onClick={handleInstall}
        >
          {t("plugins.actions.install")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
