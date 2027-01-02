import * as React from "react";
import {
  ArrowLeft,
  MoreHorizontal,
  Play,
  RotateCw,
  Share2,
  ShieldAlert,
  Sparkles,
  Square,
  Terminal,
  Trash2,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { PageHeaderAction, usePageHeaderSlot } from "../ui/page-header-slot";
import {
  SegmentedControl,
  SegmentedControlItem,
} from "../ui/segmented-control";
import { StatusMark, type StatusMarkState } from "../ui/status-mark";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import { PluginIcon } from "../plugins/plugin-icon";
import { AgentAccessDialog } from "./agent-access-dialog";
import { AppOutputTab } from "./app-output-tab";
import { AppSecretDialog } from "./app-secret-dialog";
import { AppSettingsTab } from "./app-settings-tab";
import { DeleteAppDialog } from "./delete-app-dialog";
import { ShareDialog } from "./share-dialog";
import {
  effectiveAppStatus,
  isCrashLoopStopped,
  isMarketManagedApp,
  isShareExpired,
  type AppAgentOption,
  type AppControlAction,
  type AppEffectiveStatus,
  type AppView,
  type AppsPort,
} from "./types";
import { ContentShownContext } from "../tool-window/keep-alive/frame-slots";
import { ViewActionsSlotContext } from "./view-actions-slot";
import { WebAppPage } from "./web-app-page";

export type AppDetailTab = "view" | "settings" | "output";

export function statusMarkForApp(status: AppEffectiveStatus): StatusMarkState {
  switch (status) {
    case "running":
      return "done";
    case "starting":
      return "running";
    case "stopped":
      return "stopped";
    case "failed":
      return "failed";
    case "offline":
      return "offline";
  }
}

export function statusLabelForApp(
  app: AppView,
  t: (key: string, opts?: Record<string, unknown>) => string,
): string {
  const status = effectiveAppStatus(app);
  if (status === "failed" && isCrashLoopStopped(app)) {
    return t("apps.status.crashLoopStopped");
  }
  switch (status) {
    case "running":
      return t("apps.status.running");
    case "starting":
      return t("apps.status.starting");
    case "stopped":
      return t("apps.status.stopped");
    case "failed":
      return t("apps.status.failed");
    case "offline":
      return t("apps.status.offline");
  }
}

export interface AppDetailProps {
  app: AppView;
  agents: AppAgentOption[];
  port: AppsPort;
  renderApp?: (app: AppView) => React.ReactNode;
  initialTab?: AppDetailTab;
  refreshKey?: number;
  onBack: () => void;
  onAppChanged: (updated: AppView, announcement?: string) => void;
  onReload: () => void;
  onDeleted: () => void;
}

/**
 * 应用详情面板：
 * - 顶栏：返回 / 图标 / 状态 / 分享 / 更多菜单（窄屏下分享与更多留在标题同一行）；
 * - 程序应用三页签：界面（运行中全宽全高承载宿主 renderApp；未运行时居中列展示原因与操作）、设置、输出；
 * - 内嵌页面的操作（重新加载、外部打开）放在页签那一行右侧，不另占一行；
 * - 页签首次访问懒挂载、切走后通过 `hidden` 保活不丢草稿与内嵌状态；
 * - 网页应用使用共享 SandboxFrame 满宽满高渲染，无程序专属设置与进程输出。
 */
export function AppDetail({
  app,
  agents,
  port,
  renderApp,
  initialTab = "view",
  refreshKey = 0,
  onBack,
  onAppChanged,
  onReload,
  onDeleted,
}: AppDetailProps) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const status = effectiveAppStatus(app);
  const deviceOnline = app.kind === "web" || app.deviceOnline !== false;
  const isProgram = app.kind === "program";
  const crashLoop = isCrashLoopStopped(app);

  const resolvedInitialTab: AppDetailTab = isProgram ? initialTab : "view";
  const [tab, setTab] = React.useState<AppDetailTab>(resolvedInitialTab);
  const [visitedTabs, setVisitedTabs] = React.useState<Set<AppDetailTab>>(
    () => new Set([resolvedInitialTab]),
  );
  const [controlling, setControlling] = React.useState(false);
  const [headerError, setHeaderError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  const [viewActions, setViewActions] = React.useState<HTMLElement | null>(
    null,
  );
  const [shareOpen, setShareOpen] = React.useState(false);
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const [agentAccessOpen, setAgentAccessOpen] = React.useState(false);
  const [secretState, setSecretState] = React.useState<{
    open: boolean;
    fieldKey?: string;
  }>({ open: false });

  const selectTab = React.useCallback((next: AppDetailTab) => {
    setTab(next);
    setVisitedTabs((prev) => {
      if (prev.has(next)) return prev;
      const copy = new Set(prev);
      copy.add(next);
      return copy;
    });
  }, []);

  const effectiveTab: AppDetailTab = isProgram ? tab : "view";

  const fieldTitleByKey = React.useMemo(() => {
    const map = new Map<string, string>();
    for (const field of app.configFields ?? []) {
      if (field.title) map.set(field.key, field.title);
    }
    return map;
  }, [app.configFields]);

  const missingKeys = React.useMemo(
    () => (app.missingConfig ?? []).filter(Boolean),
    [app.missingConfig],
  );

  const missingTitles = React.useMemo(
    () => missingKeys.map((key) => fieldTitleByKey.get(key) ?? key),
    [missingKeys, fieldTitleByKey],
  );

  const hasMissingConfig = isProgram && missingKeys.length > 0;

  const handleGoToConfig = () => {
    selectTab("settings");
    const firstKey = missingKeys[0];
    if (!firstKey) return;
    const firstField = (app.configFields ?? []).find((f) => f.key === firstKey);
    if (firstField?.secret) {
      setSecretState({ open: true, fieldKey: firstKey });
    }
  };

  const handleControl = async (action: AppControlAction) => {
    if (controlling || !deviceOnline) return;
    setControlling(true);
    setHeaderError(null);
    try {
      const updated = await port.controlApp(app.id, action);
      const announcement =
        action === "stop"
          ? t("apps.announcements.stopped", { name: app.name })
          : action === "restart" || action === "retry"
            ? t("apps.announcements.restarted", { name: app.name })
            : t("apps.announcements.started", { name: app.name });
      onAppChanged(updated, announcement);
    } catch (err) {
      setHeaderError(extractErrorInfo(err));
    } finally {
      setControlling(false);
    }
  };

  const shareExpired = isShareExpired(app.share);
  const shareActive = Boolean(app.share?.enabled) && !shareExpired;
  const shareButtonLabel = shareExpired
    ? t("apps.actions.shareExpired")
    : shareActive
      ? t("apps.actions.shared")
      : t("apps.actions.share");

  const canEditWithAgent =
    isProgram && !isMarketManagedApp(app) && Boolean(port.editWithAgent);
  const showPendingBanner =
    isProgram &&
    Boolean(app.agentAccess?.pending) &&
    !app.agentAccess?.deviceUnauthenticated;

  const moreMenu = (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        {headerSlot ? (
          <PageHeaderAction aria-label={t("apps.actions.more")}>
            <MoreHorizontal aria-hidden="true" />
          </PageHeaderAction>
        ) : (
          <Button
            type="button"
            size="icon"
            variant="ghost"
            className="size-8"
            aria-label={t("apps.actions.more")}
          >
            <MoreHorizontal className="size-4" aria-hidden="true" />
          </Button>
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {isProgram && status === "stopped" ? (
          <DropdownMenuItem
            disabled={!deviceOnline || controlling}
            onSelect={() => void handleControl("start")}
          >
            <Play className="size-3.5" aria-hidden="true" />
            {t("apps.actions.start")}
          </DropdownMenuItem>
        ) : null}
        {isProgram && (status === "running" || status === "failed") ? (
          <DropdownMenuItem
            disabled={!deviceOnline || controlling}
            onSelect={() => void handleControl("restart")}
          >
            <RotateCw className="size-3.5" aria-hidden="true" />
            {t("apps.actions.restart")}
          </DropdownMenuItem>
        ) : null}
        {isProgram && (status === "running" || status === "starting") ? (
          <DropdownMenuItem
            disabled={!deviceOnline || controlling}
            onSelect={() => void handleControl("stop")}
          >
            <Square className="size-3.5" aria-hidden="true" />
            {t("apps.actions.stop")}
          </DropdownMenuItem>
        ) : null}
        {canEditWithAgent ? (
          <DropdownMenuItem
            disabled={!deviceOnline}
            onSelect={() => port.editWithAgent?.(app)}
          >
            <Sparkles className="size-3.5" aria-hidden="true" />
            {t("apps.actions.editWithAgent")}
          </DropdownMenuItem>
        ) : null}
        <DropdownMenuItem
          disabled={!deviceOnline}
          className="text-destructive-text focus:text-destructive-text"
          onSelect={() => setDeleteOpen(true)}
        >
          <Trash2 className="size-3.5" aria-hidden="true" />
          {t("apps.actions.delete")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-sheet">
      {headerSlot?.({ title: app.name, onBack, actions: moreMenu })}
      <div className="flex w-full shrink-0 flex-col gap-3 px-4 pt-4 pb-3 sm:px-6">
        <div
          data-slot="app-detail-header"
          className="flex items-start justify-between gap-2 sm:gap-3"
        >
          <div className="flex min-w-0 flex-1 items-start gap-2.5 sm:gap-3">
            {headerSlot ? null : (
              <Button
                type="button"
                size="icon"
                variant="ghost"
                className="size-8 shrink-0"
                aria-label={t("apps.backToList")}
                onClick={onBack}
              >
                <ArrowLeft className="size-4" aria-hidden="true" />
              </Button>
            )}

            <PluginIcon
              name={app.name}
              seed={app.id}
              icon={app.icon}
              size="md"
            />

            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                {headerSlot ? null : (
                  <h1 className="break-words text-sm font-semibold text-foreground">
                    {app.name}
                  </h1>
                )}
                {app.version ? (
                  <span className="font-mono text-2xs text-muted-foreground">
                    v{app.version}
                  </span>
                ) : null}
              </div>

              <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-2xs text-muted-foreground">
                {isProgram ? (
                  <>
                    <span className="inline-flex items-center gap-1.5">
                      <StatusMark state={statusMarkForApp(status)} />
                      <span>{statusLabelForApp(app, t)}</span>
                    </span>
                    <span aria-hidden="true">·</span>
                    <span className="break-words">
                      {app.deviceName ?? t("apps.kind.program")}
                    </span>
                  </>
                ) : (
                  <span>{t("apps.kind.web")}</span>
                )}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1 sm:gap-2">
            {app.shareable !== false ? (
              <Button
                type="button"
                size="sm"
                variant={shareActive || shareExpired ? "outline" : "default"}
                className="h-8 px-2 text-xs sm:px-3"
                aria-label={shareButtonLabel}
                onClick={() => setShareOpen(true)}
              >
                <Share2 className="size-3.5" aria-hidden="true" />
                <span className="hidden sm:inline">{shareButtonLabel}</span>
              </Button>
            ) : null}

            {headerSlot ? null : moreMenu}
          </div>
        </div>

        {headerError ? (
          <div
            role="alert"
            className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
          >
            <PluginErrorText
              code={headerError.code}
              raw={headerError.raw}
              subject="app"
            />
          </div>
        ) : null}

        {showPendingBanner ? (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-status-waiting-bg px-3.5 py-2.5 text-xs text-foreground">
            <div className="flex items-center gap-2">
              <ShieldAlert
                className="size-4 shrink-0 text-status-waiting"
                aria-hidden="true"
              />
              <span>{t("apps.settings.pendingRequest")}</span>
            </div>
            <Button
              type="button"
              size="sm"
              className="h-7 shrink-0 text-xs"
              disabled={!deviceOnline}
              onClick={() => setAgentAccessOpen(true)}
            >
              {t("apps.actions.reviewRequest")}
            </Button>
          </div>
        ) : null}

        {isProgram ? (
          <div className="flex items-center justify-between gap-2">
            <SegmentedControl
              value={effectiveTab}
              onValueChange={(next) => selectTab(next as AppDetailTab)}
              aria-label={t("apps.detailTabsLabel")}
            >
              <SegmentedControlItem value="view" aria-controls="app-panel-view">
                {t("apps.tabs.view")}
              </SegmentedControlItem>
              <SegmentedControlItem
                value="settings"
                aria-controls="app-panel-settings"
              >
                {t("apps.tabs.settings")}
              </SegmentedControlItem>
              <SegmentedControlItem
                value="output"
                aria-controls="app-panel-output"
              >
                {t("apps.tabs.output")}
              </SegmentedControlItem>
            </SegmentedControl>
            <div
              ref={setViewActions}
              hidden={effectiveTab !== "view"}
              className={cn(
                "items-center gap-1",
                effectiveTab === "view" ? "flex" : "hidden",
              )}
            />
          </div>
        ) : null}
      </div>

      <div className="flex min-h-0 flex-1 flex-col">
        {!isProgram || visitedTabs.has("view") ? (
          <div
            id="app-panel-view"
            role={isProgram ? "tabpanel" : undefined}
            hidden={effectiveTab !== "view"}
            className={cn(
              effectiveTab === "view"
                ? "flex min-h-0 min-w-0 flex-1 flex-col"
                : "hidden",
            )}
          >
            {!isProgram ? (
              <div
                data-slot="app-live-stage"
                className="flex min-h-0 w-full flex-1 flex-col overflow-y-auto px-4 pb-4 sm:px-6"
              >
                <WebAppPage
                  app={app}
                  onMessage={(text) =>
                    port.fillComposerFromApp?.({
                      appId: app.id,
                      appName: app.name,
                      text,
                    })
                  }
                  openExternalUrl={port.openExternalUrl}
                />
              </div>
            ) : status === "running" && renderApp ? (
              <div
                data-slot="app-live-stage"
                className="flex min-h-0 w-full flex-1 flex-col overflow-hidden"
              >
                <ContentShownContext.Provider value={effectiveTab === "view"}>
                  <ViewActionsSlotContext.Provider value={viewActions}>
                    {renderApp(app)}
                  </ViewActionsSlotContext.Provider>
                </ContentShownContext.Provider>
              </div>
            ) : (
              <div className="min-h-0 flex-1 overflow-y-auto">
                <div className="mx-auto flex w-full max-w-[920px] flex-col gap-5 px-4 py-5 sm:px-6">
                  {status === "offline" ? (
                    <div className="flex flex-col items-center gap-3 rounded-lg bg-field-fill px-4 py-16 text-center text-xs">
                      <StatusMark state="offline" />
                      <p className="max-w-md leading-relaxed text-muted-foreground">
                        {t("apps.view.offline", {
                          device: app.deviceName ?? t("apps.kind.program"),
                        })}
                      </p>
                    </div>
                  ) : status === "running" ? (
                    <div className="rounded-lg bg-field-fill px-4 py-16 text-center text-xs text-muted-foreground">
                      {t("apps.view.runningFallback")}
                    </div>
                  ) : (
                    <div className="flex flex-col items-center gap-4 rounded-lg bg-field-fill px-4 py-14 text-center text-xs">
                      <StatusMark state={statusMarkForApp(status)} />
                      <div className="flex max-w-md flex-col items-center gap-2">
                        {status === "starting" ? (
                          <p className="text-muted-foreground">
                            {t("apps.view.starting")}
                          </p>
                        ) : app.reason || app.reasonCode || crashLoop ? (
                          <PluginErrorText
                            code={
                              app.reasonCode ??
                              (crashLoop ? "crash_loop" : undefined)
                            }
                            raw={app.reason}
                            missingConfig={missingTitles}
                            subject="app"
                          />
                        ) : (
                          <p className="text-muted-foreground">
                            {t("apps.view.notRunning")}
                          </p>
                        )}

                        {missingTitles.length > 0 &&
                        app.reasonCode !== "needs_config" ? (
                          <p className="text-2xs text-status-waiting">
                            {t("plugins.error.needsConfigNamed", {
                              items: missingTitles.join(", "),
                            })}
                          </p>
                        ) : null}
                      </div>

                      <div className="flex flex-wrap items-center justify-center gap-2">
                        {status === "starting" ? (
                          <Button type="button" size="sm" disabled>
                            {t("apps.actions.starting")}
                          </Button>
                        ) : (
                          <>
                            {hasMissingConfig ? (
                              <Button
                                type="button"
                                size="sm"
                                onClick={handleGoToConfig}
                              >
                                {t("apps.actions.goToConfig")}
                              </Button>
                            ) : null}
                            <Button
                              type="button"
                              size="sm"
                              variant={hasMissingConfig ? "outline" : "default"}
                              disabled={controlling}
                              onClick={() =>
                                void handleControl(
                                  status === "failed" ? "restart" : "start",
                                )
                              }
                            >
                              {status === "failed" ? (
                                <RotateCw
                                  className="size-3.5"
                                  aria-hidden="true"
                                />
                              ) : (
                                <Play className="size-3.5" aria-hidden="true" />
                              )}
                              {status === "failed"
                                ? t("apps.actions.restart")
                                : t("apps.actions.start")}
                            </Button>
                          </>
                        )}
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() => selectTab("output")}
                        >
                          <Terminal className="size-3.5" aria-hidden="true" />
                          {t("apps.actions.viewOutput")}
                        </Button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        ) : null}

        {isProgram && visitedTabs.has("settings") ? (
          <div
            id="app-panel-settings"
            role="tabpanel"
            hidden={effectiveTab !== "settings"}
            className={cn(
              effectiveTab === "settings"
                ? "min-h-0 min-w-0 flex-1 overflow-y-auto"
                : "hidden",
            )}
          >
            <div className="mx-auto flex w-full max-w-[920px] flex-col gap-5 px-4 py-5 sm:px-6">
              <AppSettingsTab
                app={app}
                agents={agents}
                port={port}
                active={effectiveTab === "settings"}
                refreshKey={refreshKey}
                onAppChanged={onAppChanged}
                onOpenSecrets={(fieldKey) =>
                  setSecretState({ open: true, fieldKey })
                }
                onOpenAgentAccess={() => setAgentAccessOpen(true)}
              />
            </div>
          </div>
        ) : null}

        {isProgram && visitedTabs.has("output") ? (
          <div
            id="app-panel-output"
            role="tabpanel"
            hidden={effectiveTab !== "output"}
            className={cn(
              effectiveTab === "output"
                ? "min-h-0 min-w-0 flex-1 overflow-y-auto"
                : "hidden",
            )}
          >
            <div className="mx-auto flex w-full max-w-[920px] flex-col gap-5 px-4 py-5 sm:px-6">
              <AppOutputTab
                app={app}
                port={port}
                active={effectiveTab === "output"}
              />
            </div>
          </div>
        ) : null}
      </div>

      <ShareDialog
        open={shareOpen && app.shareable !== false}
        onOpenChange={setShareOpen}
        app={app}
        port={port}
        onShareChanged={(nextShare, announcement) => {
          onAppChanged({ ...app, share: nextShare }, announcement);
        }}
      />

      <DeleteAppDialog
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        app={app}
        port={port}
        onDeleted={onDeleted}
      />

      <AgentAccessDialog
        open={agentAccessOpen}
        onOpenChange={setAgentAccessOpen}
        appId={app.id}
        appName={app.name}
        agents={agents}
        initialAgentSyncIds={app.agentAccess?.agentSyncIds}
        onAnswer={async (input) => {
          const updated = await port.answerAgentAccess(app.id, input);
          onAppChanged(updated, t("apps.announcements.agentAccessUpdated"));
        }}
      />

      <AppSecretDialog
        open={secretState.open}
        onOpenChange={(open) => setSecretState((prev) => ({ ...prev, open }))}
        app={app}
        port={port}
        focusFieldKey={secretState.fieldKey}
        onSaved={() => {
          onAppChanged(app, t("apps.announcements.secretsSaved"));
          onReload();
        }}
      />
    </div>
  );
}
