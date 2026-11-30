// 供应商「谁能连到」（规格决策 14）：任何设备（默认）/ 只有这些设备。本地端点
// （localhost 的 Ollama、内网中转）只在特定机器上可达，派发与供应商测试都遵守它。
// 数据与写入走 providerReach 端口；端口缺席时整块不渲染。
import * as React from "react";
import { Plus, Server, X } from "lucide-react";

import { useUiTranslation as useTranslation } from "../../i18n";
import { Button } from "../../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../../ui/dropdown-menu";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../../ui/segmented-control";
import {
  DeviceLabel,
  deviceLabels,
  deviceLabelText,
  type DeviceLabelParts,
} from "../../device/device-label";
import type {
  EngineID,
  ProviderReachMode,
  ProviderReachView,
  ReachDeviceView,
} from "../ports";
import { useEngineSettingsPorts } from "../ports-context";

export function ProviderReach({ providerId }: { providerId: EngineID }) {
  const ports = useEngineSettingsPorts();
  const reachPorts = ports.providerReach;
  const { t } = useTranslation();
  const [saved, setSaved] = React.useState<ProviderReachView | null>(null);
  // 草稿态的模式：切到「只有这些设备」但还没选设备时，只存在于界面（至少要有一台才写）。
  const [draftMode, setDraftMode] = React.useState<ProviderReachMode | null>(
    null,
  );
  const [devices, setDevices] = React.useState<ReachDeviceView[]>([]);
  // 读不到已保存的值时不画控件（画「任何设备」就是在编造一个结论）；写失败时控件回到
  // 已保存的值，原因贴在下面。
  const [error, setError] = React.useState<"load" | "save" | null>(null);
  const [busy, setBusy] = React.useState(false);

  React.useEffect(() => {
    if (!reachPorts) return;
    let cancelled = false;
    setSaved(null);
    setDraftMode(null);
    setError(null);
    reachPorts.get(providerId).then(
      (view) => {
        if (!cancelled) setSaved(view);
      },
      () => {
        if (!cancelled) setError("load");
      },
    );
    reachPorts.devices().then(
      (rows) => {
        if (!cancelled) setDevices(rows ?? []);
      },
      () => {
        if (!cancelled) setDevices([]);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [reachPorts, providerId]);

  if (!reachPorts) return null;

  // 读失败：没有可信的已保存值，整块只留原因。
  if (error === "load")
    return (
      <div
        role="group"
        aria-label={t("llmProviders.reach.label")}
        className="px-3 pb-3 sm:px-4"
      >
        <p role="alert" className="text-2xs text-destructive-text">
          {t("llmProviders.reach.loadFailed")}
        </p>
      </div>
    );

  const mode: ProviderReachMode = draftMode ?? saved?.mode ?? "any";
  const selected = mode === "devices" ? (saved?.devices ?? []) : [];
  // 已保存的值一台设备都不含（设置坏了也是这样）：现在没有设备能用它，说清楚并留着控件改。
  const reachesNothing =
    draftMode === null &&
    saved?.mode === "devices" &&
    saved.devices.length === 0;
  const labels = deviceLabels(devices, (device) => ({
    fingerprint: device.fingerprint,
    name: device.name,
    kind: device.kind,
  }));
  const partsOf = (fingerprint: string): DeviceLabelParts => {
    const device = devices.find((row) => row.fingerprint === fingerprint);
    return device
      ? labels(device)
      : {
          name: t("llmProviders.reach.unknownDevice"),
          kind: "",
          fingerprint: "",
        };
  };
  const nameOf = (fingerprint: string) =>
    deviceLabelText(partsOf(fingerprint), t);
  const addable = devices.filter(
    (device) => !selected.includes(device.fingerprint),
  );

  async function save(next: ProviderReachView) {
    if (!reachPorts || busy) return;
    setBusy(true);
    setError(null);
    try {
      const result = await reachPorts.set(providerId, next);
      setSaved(result);
      setDraftMode(null);
    } catch {
      // 写失败：界面回到已保存的值，原因贴在控件下面。
      setDraftMode(null);
      setError("save");
    } finally {
      setBusy(false);
    }
  }

  function changeMode(next: string) {
    if (next === mode) return;
    if (next === "any") {
      void save({ mode: "any", devices: [] });
      return;
    }
    // 切到「只有这些设备」：一台都没选之前不写。
    setDraftMode("devices");
  }

  const canRemove = selected.length > 1;

  return (
    <div
      role="group"
      aria-label={t("llmProviders.reach.label")}
      className="flex flex-col gap-1.5 px-3 pb-3 sm:px-4"
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono text-2xs text-muted-foreground">
          {t("llmProviders.reach.label")}
        </span>
        <SegmentedControl
          value={mode}
          onValueChange={changeMode}
          className="w-fit"
        >
          <SegmentedControlItem value="any" disabled={busy}>
            {t("llmProviders.reach.any")}
          </SegmentedControlItem>
          <SegmentedControlItem value="devices" disabled={busy}>
            {t("llmProviders.reach.devices")}
          </SegmentedControlItem>
        </SegmentedControl>
        {mode === "devices" ? (
          <>
            {selected.map((fingerprint) => (
              <span
                key={fingerprint}
                className="inline-flex min-w-0 max-w-full items-center gap-1 rounded-md bg-primary-soft px-2 py-1 font-mono text-2xs text-primary-text"
              >
                <Server className="size-3" aria-hidden="true" />
                <DeviceLabel parts={partsOf(fingerprint)} />
                {canRemove ? (
                  <button
                    type="button"
                    aria-label={t("llmProviders.reach.remove", {
                      name: nameOf(fingerprint),
                    })}
                    disabled={busy}
                    className="cursor-pointer rounded-sm opacity-70 transition-opacity hover:opacity-100 focus-visible:focus-outline"
                    onClick={() =>
                      void save({
                        mode: "devices",
                        devices: selected.filter((fp) => fp !== fingerprint),
                      })
                    }
                  >
                    <X className="size-3" aria-hidden="true" />
                  </button>
                ) : null}
              </span>
            ))}
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="xs"
                  disabled={busy || addable.length === 0}
                  aria-label={t("llmProviders.reach.add")}
                  className="gap-1 font-mono text-2xs text-muted-foreground"
                >
                  <Plus className="size-3" aria-hidden="true" />
                  {t("llmProviders.reach.addShort")}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="min-w-[160px]">
                {addable.map((device) => (
                  <DropdownMenuItem
                    key={device.fingerprint}
                    onSelect={() =>
                      void save({
                        mode: "devices",
                        devices: [...selected, device.fingerprint],
                      })
                    }
                  >
                    {deviceLabelText(labels(device), t)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        ) : null}
      </div>
      {reachesNothing ? (
        <p role="alert" className="text-2xs text-destructive-text">
          {t("llmProviders.reach.noDevice")}
        </p>
      ) : null}
      {error === "save" ? (
        <p role="alert" className="text-2xs text-destructive-text">
          {t("llmProviders.reach.saveFailed")}
        </p>
      ) : null}
    </div>
  );
}
