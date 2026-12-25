import * as React from "react";
import { ExternalLink, KeyRound, Terminal } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import { Input } from "../ui/input";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import { StatusMark, type StatusMarkState } from "../ui/status-mark";
import { Switch } from "../ui/switch";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import { formatPermissionList, isDeviceStarting } from "./format";
import { PluginUISummaryList } from "./plugin-ui-summary";
import {
  isUIOnlyPlugin,
  requiresDevicePlacement,
  type PluginDeviceOption,
  type PluginDeviceStateView,
  type PluginPlacementMode,
  type PluginView,
  type PluginsPort,
} from "./types";

function isSafeHttpUrl(url?: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function statusMarkForDevice(
  device: PluginDeviceStateView,
  pluginEnabled: boolean,
  noAccess: boolean,
): StatusMarkState {
  if (!device.online || device.state === "offline") return "offline";
  if (!pluginEnabled) return "stopped";
  switch (device.state) {
    case "ready":
      return noAccess ? "unknown" : "done";
    case "needs_config":
    case "needs_login":
      return "unknown";
    case "missing_runtime":
    case "failed":
      return "failed";
    case "stopped":
      return isDeviceStarting(device) ? "running" : "queued";
  }
}

export interface PluginSetupTabProps {
  plugin: PluginView;
  devices: PluginDeviceOption[];
  port: PluginsPort;
  onPluginChanged: (updated: PluginView, announcement?: string) => void;
  onReload: () => void;
  onOpenSecrets: (options?: {
    deviceFingerprint?: string;
    fieldKey?: string;
  }) => void;
  onOpenLog: (device: { fingerprint: string; name: string }) => void;
  /** 没有任何 Agent 能用这个插件时给：设备状态改写这件事，点它打开「授权」。 */
  onOpenGrants?: () => void;
}

export function PluginSetupTab({
  plugin,
  devices,
  port,
  onPluginChanged,
  onReload,
  onOpenSecrets,
  onOpenLog,
  onOpenGrants,
}: PluginSetupTabProps) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const uiOnly = isUIOnlyPlugin(plugin);
  const deviceMandatory = requiresDevicePlacement(plugin.manifest);
  const configFields = React.useMemo(
    () => plugin.manifest.config ?? [],
    [plugin.manifest.config],
  );
  const nonSecretFields = React.useMemo(
    () => configFields.filter((f) => !f.secret),
    [configFields],
  );

  const fieldTitleByKey = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const field of configFields) {
      if (field.title) map.set(field.key, field.title);
    }
    return map;
  }, [configFields]);

  const [configDraft, setConfigDraft] = React.useState<Record<string, string>>(
    () => {
      const init: Record<string, string> = {};
      for (const field of nonSecretFields) {
        init[field.key] = plugin.config[field.key] ?? field.default ?? "";
      }
      return init;
    },
  );
  const [savingConfig, setSavingConfig] = React.useState(false);
  const [actionBusyDevice, setActionBusyDevice] = React.useState<string | null>(
    null,
  );
  const [sectionError, setSectionError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  // 记录当前插件上用户手动编辑过的字段，后台刷新时只同步未编辑过的字段。
  const touchedFieldsRef = React.useRef<Set<string>>(new Set());
  const prevSyncIdRef = React.useRef<string>(plugin.syncId);

  React.useEffect(() => {
    if (prevSyncIdRef.current !== plugin.syncId) {
      prevSyncIdRef.current = plugin.syncId;
      touchedFieldsRef.current = new Set();
      const next: Record<string, string> = {};
      for (const field of nonSecretFields) {
        next[field.key] = plugin.config[field.key] ?? field.default ?? "";
      }
      setConfigDraft(next);
      setSectionError(null);
      return;
    }

    setConfigDraft((prev) => {
      let changed = false;
      const next: Record<string, string> = { ...prev };
      for (const field of nonSecretFields) {
        if (touchedFieldsRef.current.has(field.key)) continue;
        const serverVal = plugin.config[field.key] ?? field.default ?? "";
        if (next[field.key] !== serverVal) {
          next[field.key] = serverVal;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [plugin.syncId, plugin.config, nonSecretFields]);

  const updateDraftField = (key: string, value: string) => {
    touchedFieldsRef.current.add(key);
    setConfigDraft((prev) => ({
      ...prev,
      [key]: value,
    }));
  };

  const configDirty = React.useMemo(
    () =>
      nonSecretFields.some(
        (field) =>
          (configDraft[field.key] ?? "") !==
          (plugin.config[field.key] ?? field.default ?? ""),
      ),
    [configDraft, nonSecretFields, plugin.config],
  );

  const visibleDevices = React.useMemo(() => {
    if (
      plugin.placement.mode === "device" &&
      plugin.placement.deviceFingerprint
    ) {
      const pinned = plugin.devices.find(
        (d) => d.fingerprint === plugin.placement.deviceFingerprint,
      );
      if (pinned) return [pinned];
      const fromAll = devices.find(
        (d) => d.fingerprint === plugin.placement.deviceFingerprint,
      );
      if (fromAll) {
        return [
          {
            fingerprint: fromAll.fingerprint,
            name: fromAll.name,
            kind: fromAll.kind,
            online: fromAll.online,
            state: fromAll.online ? ("stopped" as const) : ("offline" as const),
          },
        ];
      }
    }
    return plugin.devices;
  }, [devices, plugin.devices, plugin.placement]);

  const handlePlacementMode = async (mode: PluginPlacementMode) => {
    if (deviceMandatory && mode === "session") return;
    setSectionError(null);
    const fallbackDevice =
      plugin.placement.deviceFingerprint ||
      devices.find((d) => d.online && d.isCurrent)?.fingerprint ||
      devices.find((d) => d.online)?.fingerprint ||
      devices[0]?.fingerprint;
    try {
      const updated = await port.patchPlugin(plugin.syncId, {
        placement:
          mode === "device"
            ? { mode: "device", deviceFingerprint: fallbackDevice }
            : { mode: "session" },
      });
      onPluginChanged(updated, t("plugins.announcements.placementUpdated"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    }
  };

  const handlePlacementDevice = async (deviceFingerprint: string) => {
    setSectionError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, {
        placement: { mode: "device", deviceFingerprint },
      });
      onPluginChanged(updated, t("plugins.announcements.placementUpdated"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    }
  };

  const handleShowHere = async () => {
    setSectionError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, { enabled: true });
      onPluginChanged(
        updated,
        t("plugins.announcements.shownHere", { name: plugin.name }),
      );
      onReload();
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    }
  };

  const handleSaveConfig = async (event: React.FormEvent) => {
    event.preventDefault();
    if (savingConfig || !configDirty) return;
    setSavingConfig(true);
    setSectionError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, {
        config: { ...configDraft },
      });
      touchedFieldsRef.current.clear();
      onPluginChanged(updated, t("plugins.announcements.configSaved"));
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setSavingConfig(false);
    }
  };

  const handleDeviceAction = async (
    fingerprint: string,
    action: () => Promise<unknown>,
  ) => {
    setActionBusyDevice(fingerprint);
    setSectionError(null);
    try {
      await action();
      onReload();
    } catch (err) {
      setSectionError(extractErrorInfo(err));
    } finally {
      setActionBusyDevice(null);
    }
  };

  const originText = React.useMemo(() => {
    const src = plugin.source;
    if (src.type === "directory") {
      return src.path
        ? `${t("plugins.localOnly")} · ${src.path}`
        : t("plugins.localOnly");
    }
    if (src.url) {
      const suffix = [src.ref, src.commit?.slice(0, 7), src.path]
        .filter(Boolean)
        .join(" · ");
      return suffix ? `${src.url} (${suffix})` : src.url;
    }
    if (src.sourceName) return src.sourceName;
    return src.type;
  }, [plugin.source, t]);

  const pinnedDeviceOption = devices.find(
    (d) => d.fingerprint === plugin.placement.deviceFingerprint,
  );

  const readyText = (account?: string) =>
    onOpenGrants ? (
      <>
        {account ? `${account} · ` : null}
        <button
          type="button"
          onClick={onOpenGrants}
          className={cn(
            "cursor-pointer rounded text-left text-primary-text hover:underline focus-visible:focus-outline",
            touch && TOUCH_HIT_AREA,
          )}
        >
          {t("plugins.grants.nobody")}
        </button>
      </>
    ) : (
      account || t("plugins.deviceState.ready")
    );

  return (
    <div className="flex flex-col gap-6">
      {sectionError ? (
        <div
          role="alert"
          className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText code={sectionError.code} raw={sectionError.raw} />
        </div>
      ) : null}

      {plugin.manifest.ui ? (
        <section className="flex flex-col gap-2">
          <div className="flex h-7 items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {t("plugins.setup.uiHeading")}
            </h2>
          </div>
          <div className="rounded-lg bg-field-fill p-3.5 text-xs">
            <PluginUISummaryList
              key={plugin.syncId}
              ui={plugin.manifest.ui}
              variant="setup"
              shownByOthers={plugin.enabled ? plugin.shownByOthers : undefined}
              onShowHere={handleShowHere}
            />
          </div>
        </section>
      ) : null}

      {!plugin.localOnly && !uiOnly ? (
        <section className="flex flex-col gap-2">
          <div className="flex h-7 items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {t("plugins.setup.placementHeading")}
            </h2>
          </div>
          <div className="flex flex-col gap-3 rounded-lg bg-field-fill p-3.5 text-xs">
            {!deviceMandatory ? (
              <SegmentedControl
                value={plugin.placement.mode}
                onValueChange={(v) =>
                  void handlePlacementMode(v as PluginPlacementMode)
                }
                aria-label={t("plugins.setup.placementHeading")}
              >
                <SegmentedControlItem value="session">
                  {t("plugins.setup.followSession")}
                </SegmentedControlItem>
                <SegmentedControlItem value="device">
                  {t("plugins.setup.pinToDevice")}
                </SegmentedControlItem>
              </SegmentedControl>
            ) : null}

            {deviceMandatory || plugin.placement.mode === "device" ? (
              <div className="flex flex-wrap items-center gap-3">
                <Select
                  value={plugin.placement.deviceFingerprint ?? ""}
                  onValueChange={(v) => void handlePlacementDevice(v)}
                >
                  <SelectTrigger
                    size="sm"
                    className="h-8 w-56 text-xs"
                    aria-label={t("plugins.confirm.pickDevice")}
                  >
                    <SelectValue
                      placeholder={t("plugins.confirm.pickDevice")}
                    />
                  </SelectTrigger>
                  <SelectContent>
                    {devices.map((device) => (
                      <SelectItem
                        key={device.fingerprint}
                        value={device.fingerprint}
                      >
                        {device.online
                          ? device.name
                          : `${device.name} (${t("plugins.deviceState.offline")})`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                {pinnedDeviceOption && !pinnedDeviceOption.online ? (
                  <span className="text-2xs text-muted-foreground">
                    {t("plugins.setup.pinnedOfflineNotice", {
                      device: pinnedDeviceOption.name,
                    })}
                  </span>
                ) : null}
              </div>
            ) : null}
          </div>
        </section>
      ) : null}

      {!uiOnly ? (
        <section className="flex flex-col gap-2">
          <div className="flex h-7 items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {t("plugins.setup.devicesHeading")}
            </h2>
          </div>
          <div className="flex flex-col rounded-lg bg-field-fill p-1">
            {visibleDevices.length === 0 ? (
              <p className="px-2.5 py-3 text-xs text-muted-foreground">
                {t("plugins.setup.noDevices")}
              </p>
            ) : (
              visibleDevices.map((device) => {
                const effectiveState = !device.online
                  ? "offline"
                  : device.state;
                const busy = actionBusyDevice === device.fingerprint;
                const missingItems =
                  device.missingConfig?.filter(Boolean) ?? [];
                const missingTitles = missingItems.map(
                  (key) => fieldTitleByKey.get(key) ?? key,
                );

                return (
                  <div
                    key={device.fingerprint}
                    className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2.5 gap-y-1.5 px-2.5 py-2.5 sm:min-h-11 sm:grid-cols-[9rem_minmax(0,1fr)_auto] sm:py-2"
                  >
                    <div className="col-start-1 row-start-1 flex min-w-0 items-center gap-2">
                      <StatusMark
                        state={statusMarkForDevice(
                          device,
                          plugin.enabled,
                          Boolean(onOpenGrants),
                        )}
                      />
                      <span className="break-words text-xs font-medium text-foreground sm:truncate">
                        {device.name}
                      </span>
                    </div>
                    <div className="col-span-2 row-start-2 min-w-0 text-xs text-muted-foreground sm:col-span-1 sm:col-start-2 sm:row-start-1">
                      {device.needsUpgrade ? (
                        <span>{t("plugins.error.deviceNeedsUpgrade")}</span>
                      ) : !plugin.enabled && effectiveState !== "offline" ? (
                        <span>{t("plugins.deviceState.stopped")}</span>
                      ) : effectiveState === "ready" ? (
                        device.reason || device.reasonCode ? (
                          <div className="flex flex-col gap-0.5">
                            <span>
                              {readyText(device.account)}
                              {device.version ? ` · v${device.version}` : ""}
                            </span>
                            <PluginErrorText
                              code={device.reasonCode ?? "download_failed"}
                              missingCommand={device.missingCommand}
                              raw={device.reason}
                              inline
                            />
                          </div>
                        ) : (
                          <span>{readyText(device.account)}</span>
                        )
                      ) : effectiveState === "offline" ? (
                        <span>{t("plugins.deviceState.offline")}</span>
                      ) : effectiveState === "stopped" ? (
                        <span>
                          {isDeviceStarting(device)
                            ? t("plugins.deviceState.starting")
                            : t("plugins.deviceState.notRunning")}
                        </span>
                      ) : effectiveState === "needs_config" ? (
                        <PluginErrorText
                          code="needs_config"
                          missingConfig={missingTitles}
                          raw={device.reason}
                          inline
                        />
                      ) : effectiveState === "needs_login" ? (
                        <PluginErrorText
                          code={device.reasonCode ?? "needs_login"}
                          raw={device.reason}
                          inline
                        />
                      ) : effectiveState === "missing_runtime" ? (
                        <PluginErrorText
                          code="missing_runtime"
                          missingCommand={device.missingCommand}
                          raw={device.reason}
                          inline
                        />
                      ) : (
                        <PluginErrorText
                          code={device.reasonCode ?? "connect_failed"}
                          raw={device.reason}
                          inline
                        />
                      )}
                    </div>

                    <div className="col-start-2 row-start-1 flex shrink-0 items-center justify-end gap-1.5 sm:col-start-3">
                      {device.online && !device.needsUpgrade ? (
                        <>
                          {effectiveState === "needs_config" ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 text-xs"
                              disabled={busy}
                              onClick={() => {
                                const secretKeys = new Set(
                                  configFields
                                    .filter((f) => f.secret)
                                    .map((f) => f.key),
                                );
                                const missingSecret =
                                  secretKeys.size > 0 &&
                                  (missingItems.length === 0 ||
                                    missingItems.some((k) =>
                                      secretKeys.has(k),
                                    ));
                                if (missingSecret) {
                                  onOpenSecrets({
                                    deviceFingerprint: device.fingerprint,
                                    fieldKey: missingItems.find((k) =>
                                      secretKeys.has(k),
                                    ),
                                  });
                                } else {
                                  const firstNonSecret =
                                    missingItems.find(
                                      (k) => !secretKeys.has(k),
                                    ) ?? nonSecretFields[0]?.key;
                                  if (firstNonSecret) {
                                    document
                                      .getElementById(
                                        `plugin-cfg-${firstNonSecret}`,
                                      )
                                      ?.focus();
                                  }
                                }
                              }}
                            >
                              {t("plugins.actions.fill")}
                            </Button>
                          ) : effectiveState === "needs_login" ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 text-xs"
                              disabled={busy}
                              onClick={() =>
                                void handleDeviceAction(
                                  device.fingerprint,
                                  () =>
                                    port.startOAuth(
                                      plugin.syncId,
                                      device.fingerprint,
                                    ),
                                )
                              }
                            >
                              {t("plugins.actions.signIn")}
                            </Button>
                          ) : effectiveState === "missing_runtime" ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 text-xs"
                              disabled={busy}
                              onClick={() =>
                                void handleDeviceAction(
                                  device.fingerprint,
                                  () =>
                                    port.retryDevice(
                                      plugin.syncId,
                                      device.fingerprint,
                                    ),
                                )
                              }
                            >
                              {t("plugins.actions.recheck")}
                            </Button>
                          ) : effectiveState === "failed" ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 text-xs"
                              disabled={busy}
                              onClick={() =>
                                void handleDeviceAction(
                                  device.fingerprint,
                                  () =>
                                    port.retryDevice(
                                      plugin.syncId,
                                      device.fingerprint,
                                    ),
                                )
                              }
                            >
                              {t("plugins.actions.retry")}
                            </Button>
                          ) : effectiveState === "ready" &&
                            (device.reason || device.reasonCode) ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              className="h-7 text-xs"
                              disabled={busy}
                              onClick={() =>
                                void handleDeviceAction(
                                  device.fingerprint,
                                  () =>
                                    port.retryDevice(
                                      plugin.syncId,
                                      device.fingerprint,
                                    ),
                                )
                              }
                            >
                              {t("plugins.actions.retry")}
                            </Button>
                          ) : effectiveState === "ready" &&
                            plugin.manifest.oauth &&
                            port.logoutOAuth ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              className="h-7 text-xs text-muted-foreground"
                              disabled={busy}
                              onClick={() =>
                                void handleDeviceAction(
                                  device.fingerprint,
                                  () =>
                                    port.logoutOAuth!(
                                      plugin.syncId,
                                      device.fingerprint,
                                    ),
                                )
                              }
                            >
                              {t("plugins.actions.signOut")}
                            </Button>
                          ) : null}

                          <Button
                            type="button"
                            size="icon"
                            variant="ghost"
                            className="size-7 text-muted-foreground"
                            aria-label={t("plugins.log.openForDevice", {
                              device: device.name,
                            })}
                            onClick={() =>
                              onOpenLog({
                                fingerprint: device.fingerprint,
                                name: device.name,
                              })
                            }
                          >
                            <Terminal className="size-3.5" aria-hidden="true" />
                          </Button>
                        </>
                      ) : null}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </section>
      ) : null}

      {configFields.length > 0 ? (
        <section className="flex flex-col gap-2">
          <div className="flex h-7 items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {t("plugins.setup.configHeading")}
            </h2>
          </div>
          <form
            onSubmit={handleSaveConfig}
            className="flex flex-col gap-3 rounded-lg bg-field-fill p-3.5"
          >
            {configFields.map((field) => {
              if (field.secret) {
                const storedDevices = plugin.devices
                  .filter((d) => (d.secretsSet ?? []).includes(field.key))
                  .map((d) => d.name);
                const allTargetDevicesHaveSecret =
                  visibleDevices.length > 0 &&
                  visibleDevices.every((d) =>
                    (d.secretsSet ?? []).includes(field.key),
                  );

                return (
                  <div
                    key={field.key}
                    className="grid grid-cols-1 items-center gap-2 sm:grid-cols-[10rem_minmax(0,1fr)] sm:gap-3"
                  >
                    <div>
                      <div className="text-xs font-medium text-foreground">
                        {field.title}
                        {field.required ? (
                          <span className="ml-1 text-destructive-text">*</span>
                        ) : null}
                      </div>
                      {field.description ? (
                        <div className="text-2xs text-muted-foreground">
                          {field.description}
                        </div>
                      ) : null}
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                      <span className="flex min-w-0 flex-[1_1_6rem] items-center gap-2">
                        <KeyRound
                          className="size-3.5 shrink-0"
                          aria-hidden="true"
                        />
                        <span className="min-w-0 break-words">
                          {storedDevices.length > 0
                            ? t("plugins.secrets.savedOnDevices", {
                                devices: storedDevices.join(", "),
                              })
                            : t("plugins.secrets.notSet")}
                        </span>
                      </span>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        className="h-7 shrink-0 text-xs"
                        onClick={() => onOpenSecrets({ fieldKey: field.key })}
                      >
                        {allTargetDevicesHaveSecret
                          ? t("plugins.actions.replace")
                          : t("plugins.actions.fill")}
                      </Button>
                    </div>
                  </div>
                );
              }

              const value = configDraft[field.key] ?? "";
              return (
                <div
                  key={field.key}
                  className="grid grid-cols-1 items-center gap-2 sm:grid-cols-[10rem_1fr] sm:gap-3"
                >
                  <div>
                    <label
                      htmlFor={`plugin-cfg-${field.key}`}
                      className="text-xs font-medium text-foreground"
                    >
                      {field.title}
                      {field.required ? (
                        <span className="ml-1 text-destructive-text">*</span>
                      ) : null}
                    </label>
                    {field.description ? (
                      <div className="text-2xs text-muted-foreground">
                        {field.description}
                      </div>
                    ) : null}
                  </div>
                  <div>
                    {field.type === "boolean" ? (
                      <Switch
                        id={`plugin-cfg-${field.key}`}
                        aria-label={field.title}
                        checked={value === "true"}
                        onCheckedChange={(checked) =>
                          updateDraftField(
                            field.key,
                            checked ? "true" : "false",
                          )
                        }
                      />
                    ) : field.type === "select" &&
                      field.options &&
                      field.options.length > 0 ? (
                      <Select
                        value={value}
                        onValueChange={(next) =>
                          updateDraftField(field.key, next)
                        }
                      >
                        <SelectTrigger
                          id={`plugin-cfg-${field.key}`}
                          size="sm"
                          className="h-8 w-full text-xs"
                          aria-label={field.title}
                        >
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          {field.options.map((opt) => (
                            <SelectItem key={opt} value={opt}>
                              {opt}
                            </SelectItem>
                          ))}
                        </SelectContent>
                      </Select>
                    ) : (
                      <Input
                        id={`plugin-cfg-${field.key}`}
                        type={field.type === "number" ? "number" : "text"}
                        value={value}
                        onChange={(e) =>
                          updateDraftField(field.key, e.target.value)
                        }
                        className="h-8 text-xs"
                        aria-label={field.title}
                      />
                    )}
                  </div>
                </div>
              );
            })}

            {nonSecretFields.length > 0 ? (
              <div className="flex justify-end pt-1">
                <Button
                  type="submit"
                  size="sm"
                  disabled={!configDirty || savingConfig}
                >
                  {savingConfig
                    ? t("common.saving")
                    : t("plugins.setup.saveConfig")}
                </Button>
              </div>
            ) : null}
          </form>
        </section>
      ) : null}

      <section className="flex flex-col gap-2">
        <h2 className="text-xs font-semibold text-foreground">
          {t("plugins.setup.originHeading")}
        </h2>
        <div className="flex flex-col gap-2 rounded-lg bg-field-fill p-3.5 text-xs">
          <p className="select-text break-all font-mono text-2xs text-muted-foreground">
            {originText}
          </p>
          {plugin.manifest.permissions &&
          plugin.manifest.permissions.length > 0 ? (
            <p className="text-2xs text-muted-foreground">
              {t("plugins.confirm.permissions")}:{" "}
              {formatPermissionList(plugin.manifest.permissions, t)}
            </p>
          ) : null}
          {plugin.manifest.domains && plugin.manifest.domains.length > 0 ? (
            <p className="break-all font-mono text-2xs text-muted-foreground">
              {t("plugins.confirm.domains")}:{" "}
              {plugin.manifest.domains.join(", ")}
            </p>
          ) : null}
          {plugin.manifest.homepage &&
          isSafeHttpUrl(plugin.manifest.homepage) ? (
            <div>
              <button
                type="button"
                onClick={() => {
                  if (port.openExternalUrl) {
                    port.openExternalUrl(plugin.manifest.homepage!);
                  } else {
                    window.open(
                      plugin.manifest.homepage!,
                      "_blank",
                      "noopener,noreferrer",
                    );
                  }
                }}
                className={cn(
                  "inline-flex cursor-pointer items-center gap-1 rounded text-2xs text-primary-text hover:underline focus-visible:focus-outline",
                  touch && "min-h-11",
                )}
              >
                {t("market.homepage")}
                <ExternalLink className="size-3" aria-hidden="true" />
              </button>
            </div>
          ) : null}
        </div>
      </section>
    </div>
  );
}
