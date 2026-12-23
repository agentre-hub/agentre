import * as React from "react";
import { ArrowLeft, MoreHorizontal, Terminal, Trash2 } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { Switch } from "../ui/switch";
import { PageHeaderFrame, usePageHeaderSlot } from "../ui/page-header-slot";
import {
  PluginErrorText,
  extractClaimConflicts,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import { PluginAccountStatus } from "./plugin-account-status";
import { PluginBindDialog } from "./plugin-bind-dialog";
import { PluginGrantsTab } from "./plugin-grants-tab";
import { PluginIcon } from "./plugin-icon";
import { PluginLinkTab } from "./plugin-link-tab";
import { PluginLogDialog } from "./plugin-log-dialog";
import { PluginSecretDialog } from "./plugin-secret-dialog";
import { PluginSetupTab } from "./plugin-setup-tab";
import { PluginToolsTab } from "./plugin-tools-tab";
import { PluginClaimConflictBox } from "./plugin-ui-summary";
import { UninstallPluginDialog } from "./uninstall-plugin-dialog";
import { UpdatePluginDiffDialog } from "./update-plugin-diff-dialog";
import {
  hasPluginGrantsTab,
  hasPluginLinkTab,
  hasPluginToolsTab,
  isUIOnlyPlugin,
  lacksAgentAccess,
  type PluginAgentOption,
  type PluginClaimConflictView,
  type PluginDeviceOption,
  type PluginView,
  type PluginsPort,
} from "./types";

type DetailTab = "setup" | "link" | "tools" | "grants";

export interface PluginDetailProps {
  plugin: PluginView;
  devices: PluginDeviceOption[];
  agents: PluginAgentOption[];
  port: PluginsPort;
  onBack: () => void;
  onPluginChanged: (updated: PluginView, announcement?: string) => void;
  onReload: () => void;
  onUninstalled: () => void;
  /** 重试加入账号有了结果；`updated.syncId` 可能与现在的不同。 */
  onAccountRetried: (updated: PluginView) => void;
}

/**
 * 插件详情面板：顶栏（窄屏返回 / 启停 / 更新 / 更多菜单）+ 四页签（设置 / 通知与回复 / 工具 / 授权）。
 */
export function PluginDetail({
  plugin,
  devices,
  agents,
  port,
  onBack,
  onPluginChanged,
  onReload,
  onUninstalled,
  onAccountRetried,
}: PluginDetailProps) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const uiOnly = isUIOnlyPlugin(plugin);
  const showLinkTab = hasPluginLinkTab(plugin);
  const showToolsTab = hasPluginToolsTab(plugin);
  const showGrantsTab = hasPluginGrantsTab(plugin);
  const showTabBar = showLinkTab || showToolsTab || showGrantsTab;
  const noAccess = lacksAgentAccess(plugin, agents);
  const [tab, setTab] = React.useState<DetailTab>("setup");
  const tabListRef = React.useRef<HTMLDivElement>(null);
  const [toggling, setToggling] = React.useState(false);
  const [headerError, setHeaderError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [enableConflict, setEnableConflict] = React.useState<{
    conflicts: PluginClaimConflictView[];
    localOverride?: boolean;
  } | null>(null);
  const [confirmingReplace, setConfirmingReplace] = React.useState(false);
  const [replaceError, setReplaceError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  const [secretState, setSecretState] = React.useState<{
    open: boolean;
    deviceFingerprint?: string;
    fieldKey?: string;
  }>({ open: false });
  const [logDevice, setLogDevice] = React.useState<{
    fingerprint: string;
    name: string;
  } | null>(null);
  const [bindOpen, setBindOpen] = React.useState(false);
  const [updateOpen, setUpdateOpen] = React.useState(false);
  const [uninstallOpen, setUninstallOpen] = React.useState(false);

  // 切换插件时回到「设置」，保证装好之后打开即停留在「设置」，也不会停留在不存在的页签。
  React.useEffect(() => {
    setTab("setup");
    setHeaderError(null);
    setEnableConflict(null);
    setReplaceError(null);
  }, [plugin.syncId]);

  const effectiveTab: DetailTab =
    (tab === "link" && !showLinkTab) ||
    (tab === "tools" && !showToolsTab) ||
    (tab === "grants" && !showGrantsTab)
      ? "setup"
      : tab;

  const openGrants = () => {
    setTab("grants");
    // 被点的那个入口随「设置」页签一起卸载，焦点要落到新页签上。
    tabListRef.current
      ?.querySelector<HTMLElement>('[data-value="grants"]')
      ?.focus();
  };

  const firstOnlineDevice = React.useMemo(
    () => plugin.devices.find((d) => d.online) ?? devices.find((d) => d.online),
    [devices, plugin.devices],
  );

  const handleToggleEnabled = async (enabled: boolean) => {
    if (toggling) return;
    setToggling(true);
    setHeaderError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, { enabled });
      onPluginChanged(
        updated,
        enabled
          ? t("plugins.announcements.enabled", { name: plugin.name })
          : t("plugins.announcements.disabled", { name: plugin.name }),
      );
    } catch (err) {
      const conflict = enabled ? extractClaimConflicts(err) : null;
      if (conflict) {
        setEnableConflict(conflict);
        setReplaceError(null);
      } else {
        setHeaderError(extractErrorInfo(err));
      }
    } finally {
      setToggling(false);
    }
  };

  const handleConfirmEnableReplace = async () => {
    if (!enableConflict || confirmingReplace) return;
    setConfirmingReplace(true);
    setReplaceError(null);
    try {
      const updated = await port.patchPlugin(plugin.syncId, {
        enabled: true,
        replaceSyncIds: enableConflict.conflicts.map((c) => c.syncId),
      });
      setEnableConflict(null);
      onPluginChanged(
        updated,
        t("plugins.announcements.enabled", { name: plugin.name }),
      );
      onReload();
    } catch (err) {
      const nextConflict = extractClaimConflicts(err);
      if (nextConflict) {
        setEnableConflict(nextConflict);
      } else {
        setReplaceError(extractErrorInfo(err));
      }
    } finally {
      setConfirmingReplace(false);
    }
  };

  const moreMenu = (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          size="icon"
          variant="ghost"
          className="size-7"
          aria-label={t("plugins.actions.more")}
        >
          <MoreHorizontal className="size-4" aria-hidden="true" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {!uiOnly && firstOnlineDevice ? (
          <DropdownMenuItem
            onSelect={() =>
              setLogDevice({
                fingerprint: firstOnlineDevice.fingerprint,
                name: firstOnlineDevice.name,
              })
            }
          >
            <Terminal className="size-3.5" aria-hidden="true" />
            {t("plugins.log.view")}
          </DropdownMenuItem>
        ) : null}
        <DropdownMenuItem
          className="text-destructive-text focus:text-destructive-text"
          onSelect={() => setUninstallOpen(true)}
        >
          <Trash2 className="size-3.5" aria-hidden="true" />
          {t("plugins.actions.uninstall")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  const page = (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto bg-sheet">
      <div className="mx-auto flex w-full max-w-[780px] flex-col gap-5 px-4 py-5 sm:px-6">
        <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
          <div className="flex min-w-0 flex-1 items-start gap-3">
            {headerSlot ? null : (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="size-8 shrink-0 md:hidden"
                aria-label={t("plugins.backToList")}
                onClick={onBack}
              >
                <ArrowLeft className="size-4" aria-hidden="true" />
              </Button>
            )}

            <PluginIcon
              name={plugin.name}
              seed={plugin.key}
              icon={plugin.icon}
              size="md"
            />

            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                {headerSlot ? null : (
                  <h1 className="break-words text-sm font-semibold text-foreground">
                    {plugin.name}
                  </h1>
                )}
                <span className="font-mono text-2xs text-muted-foreground">
                  v{plugin.version}
                </span>
                {plugin.localOnly ? (
                  <Badge variant="secondary" className="text-3xs">
                    {t("plugins.localOnly")}
                  </Badge>
                ) : null}
                {!plugin.enabled ? (
                  <Badge variant="outline" className="text-3xs">
                    {t("plugins.deviceState.stopped")}
                  </Badge>
                ) : null}
              </div>
              {plugin.description ? (
                <p className="mt-0.5 break-words text-xs text-muted-foreground">
                  {plugin.description}
                </p>
              ) : null}
            </div>
          </div>

          <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 sm:justify-start">
            {plugin.updateAvailable ? (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="h-7 text-xs"
                onClick={() => setUpdateOpen(true)}
              >
                {t("plugins.actions.updateTo", {
                  version: plugin.updateAvailable.version,
                })}
              </Button>
            ) : null}

            <Switch
              disabled={toggling}
              checked={plugin.enabled}
              aria-label={t("plugins.actions.enablePlugin", {
                name: plugin.name,
              })}
              onCheckedChange={(checked) => void handleToggleEnabled(checked)}
            />

            {headerSlot ? null : moreMenu}
          </div>
        </div>

        <PluginAccountStatus
          key={plugin.syncId}
          plugin={plugin}
          port={port}
          onRetried={onAccountRetried}
        />

        {headerError ? (
          <div
            role="alert"
            className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
          >
            <PluginErrorText code={headerError.code} raw={headerError.raw} />
          </div>
        ) : null}

        {showTabBar ? (
          <SegmentedControl
            ref={tabListRef}
            value={effectiveTab}
            onValueChange={(next) => setTab(next as DetailTab)}
            aria-label={t("plugins.detailTabsLabel")}
          >
            <SegmentedControlItem
              value="setup"
              aria-controls="plugin-panel-setup"
            >
              {t("plugins.tabs.setup")}
            </SegmentedControlItem>
            {showLinkTab ? (
              <SegmentedControlItem
                value="link"
                aria-controls="plugin-panel-link"
              >
                {t("plugins.tabs.link")}
              </SegmentedControlItem>
            ) : null}
            {showToolsTab ? (
              <SegmentedControlItem
                value="tools"
                aria-controls="plugin-panel-tools"
              >
                {t("plugins.tabs.tools")}
              </SegmentedControlItem>
            ) : null}
            {showGrantsTab ? (
              <SegmentedControlItem
                value="grants"
                aria-controls="plugin-panel-grants"
              >
                {t("plugins.tabs.grants")}
                {noAccess ? (
                  <span
                    role="img"
                    aria-label={t("plugins.grants.nobody")}
                    title={t("plugins.grants.nobody")}
                    className="size-1.5 shrink-0 rounded-full bg-status-waiting"
                  />
                ) : null}
              </SegmentedControlItem>
            ) : null}
          </SegmentedControl>
        ) : null}

        <div
          id={`plugin-panel-${effectiveTab}`}
          role="tabpanel"
          className="min-w-0"
        >
          {effectiveTab === "setup" ? (
            <PluginSetupTab
              plugin={plugin}
              devices={devices}
              port={port}
              onPluginChanged={onPluginChanged}
              onReload={onReload}
              onOpenSecrets={(opts) =>
                setSecretState({
                  open: true,
                  deviceFingerprint: opts?.deviceFingerprint,
                  fieldKey: opts?.fieldKey,
                })
              }
              onOpenLog={(dev) => setLogDevice(dev)}
              onOpenGrants={noAccess ? openGrants : undefined}
            />
          ) : effectiveTab === "link" ? (
            <PluginLinkTab
              plugin={plugin}
              agents={agents}
              port={port}
              onPluginChanged={onPluginChanged}
              onReload={onReload}
              onOpenBind={() => setBindOpen(true)}
            />
          ) : effectiveTab === "tools" ? (
            <PluginToolsTab
              plugin={plugin}
              port={port}
              onPluginChanged={onPluginChanged}
            />
          ) : (
            <PluginGrantsTab
              plugin={plugin}
              agents={agents}
              port={port}
              onPluginChanged={onPluginChanged}
            />
          )}
        </div>
      </div>

      <PluginSecretDialog
        open={secretState.open}
        onOpenChange={(open) => setSecretState((prev) => ({ ...prev, open }))}
        plugin={plugin}
        devices={devices}
        port={port}
        preferredDeviceFingerprint={secretState.deviceFingerprint}
        focusFieldKey={secretState.fieldKey}
        onSaved={() => {
          onReload();
        }}
      />

      {logDevice ? (
        <PluginLogDialog
          open
          onOpenChange={(open) => {
            if (!open) setLogDevice(null);
          }}
          syncId={plugin.syncId}
          pluginName={plugin.name}
          deviceFingerprint={logDevice.fingerprint}
          deviceName={logDevice.name}
          port={port}
        />
      ) : null}

      <PluginBindDialog
        open={bindOpen}
        onOpenChange={setBindOpen}
        plugin={plugin}
        port={port}
        onBound={() => {
          onReload();
        }}
      />

      {plugin.updateAvailable ? (
        <UpdatePluginDiffDialog
          open={updateOpen}
          onOpenChange={setUpdateOpen}
          syncId={plugin.syncId}
          pluginName={plugin.name}
          currentVersion={plugin.version}
          update={plugin.updateAvailable}
          port={port}
          onUpdated={(updated) => {
            onPluginChanged(
              updated,
              t("plugins.announcements.updated", {
                name: plugin.name,
                version: updated.version,
              }),
            );
          }}
        />
      ) : null}

      <UninstallPluginDialog
        open={uninstallOpen}
        onOpenChange={setUninstallOpen}
        plugin={plugin}
        port={port}
        onUninstalled={onUninstalled}
      />

      {enableConflict ? (
        <DialogShell
          open
          onOpenChange={(open) => {
            if (!open && !confirmingReplace) {
              setEnableConflict(null);
              setReplaceError(null);
            }
          }}
          size="sm"
          busy={confirmingReplace}
        >
          <DialogShellHeader
            title={t("plugins.conflict.enableTitle", { name: plugin.name })}
            onClose={() => setEnableConflict(null)}
            busy={confirmingReplace}
          />
          <DialogShellBody>
            <div className="flex flex-col gap-3">
              <PluginClaimConflictBox
                conflicts={enableConflict.conflicts}
                localOverride={enableConflict.localOverride}
              />
              {replaceError ? (
                <div role="alert" className="text-destructive-text">
                  <PluginErrorText
                    code={replaceError.code}
                    raw={replaceError.raw}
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
              disabled={confirmingReplace}
              onClick={() => setEnableConflict(null)}
            >
              {t("common.cancel")}
            </Button>
            <DialogShellSubmit
              type="button"
              size="sm"
              busy={confirmingReplace}
              onClick={() => void handleConfirmEnableReplace()}
            >
              {t("plugins.actions.enableAndReplace")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </DialogShell>
      ) : null}
    </div>
  );
  return (
    <PageHeaderFrame title={plugin.name} onBack={onBack} actions={moreMenu}>
      {page}
    </PageHeaderFrame>
  );
}
