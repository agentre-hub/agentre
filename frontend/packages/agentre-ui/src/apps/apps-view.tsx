import * as React from "react";
import {
  FolderOpen,
  LayoutGrid,
  Play,
  Plus,
  RotateCw,
  Share2,
  ShieldAlert,
  Sparkles,
  Store,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import { PageHeaderAction, usePageHeaderSlot } from "../ui/page-header-slot";
import { SearchInput } from "../ui/search-input";
import { Skeleton } from "../ui/skeleton";
import { StatusMark } from "../ui/status-mark";
import { TOUCH_HIT_AREA, useTouch } from "../ui/touch";
import { LoadFailure } from "../ui/load-failure";
import {
  PluginErrorText,
  extractErrorInfo,
  usePluginLoadFailure,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import { PluginIcon } from "../plugins/plugin-icon";
import type { PluginDeviceOption } from "../plugins/types";
import { installJobs } from "../market/install-jobs";
import {
  InstallingAppCard,
  useInstallingApps,
} from "../market/install-progress";
import { AddDirectoryAppDialog } from "./add-directory-app-dialog";
import { AgentAccessDialog } from "./agent-access-dialog";
import {
  AppDetail,
  statusLabelForApp,
  statusMarkForApp,
  type AppDetailTab,
} from "./app-detail";
import {
  awaitsAgentAccess,
  effectiveAppStatus,
  isShareExpired,
  type AppAgentOption,
  type AppControlAction,
  type AppView,
  type AppsPort,
} from "./types";

export interface AppsViewProps {
  port: AppsPort;
  /** 受控选中应用 id；`null` 显示应用列表。 */
  selected: string | null;
  onSelect: (appId: string | null) => void;
  /** 宿主提供的程序应用「界面」页签渲染器（桌面端内嵌 / 控制台新标签页打开）。 */
  renderApp?: (app: AppView) => React.ReactNode;
  /** 从别处直接打开某个应用时先停在哪个页签；缺省为「界面」。 */
  initialTab?: AppDetailTab;
  /** 外部数据变更时递增可触发后台静默刷新。 */
  refreshKey?: number;
  className?: string;
}

/**
 * 共享「应用」页主视图：
 * - 列表态：标题、搜索、添加入口（市场 / 本地目录 / 让 agent 做一个）、卡片网格与按状态唯一主操作；
 * - 详情态：界面 / 设置 / 输出三页签（网页应用仅界面，使用 SandboxFrame）；
 * - 后台刷新交付新对象引用时不卸载详情、不重置页签/弹窗/草稿、忽略过期重叠响应、失败保留已加载内容。
 */
export function AppsView({
  port,
  selected,
  onSelect,
  renderApp,
  initialTab,
  refreshKey = 0,
  className,
}: AppsViewProps) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const touch = useTouch();

  const [loading, setLoading] = React.useState(true);
  const [apps, setApps] = React.useState<AppView[]>([]);
  const [devices, setDevices] = React.useState<PluginDeviceOption[]>([]);
  const [agents, setAgents] = React.useState<AppAgentOption[]>([]);
  const [loadError, setLoadError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const loadFailure = usePluginLoadFailure(loadError, "app");
  const [refreshError, setRefreshError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [actionError, setActionError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [busyAppId, setBusyAppId] = React.useState<string | null>(null);
  const [query, setQuery] = React.useState("");
  const [addDirOpen, setAddDirOpen] = React.useState(false);
  // 正在处理哪个应用的授权请求；弹窗只由点「处理授权」打开。
  const [accessAppId, setAccessAppId] = React.useState<string | null>(null);
  const [announcement, setAnnouncement] = React.useState("");
  const [pendingTab, setPendingTab] = React.useState<{
    appId: string;
    tab: AppDetailTab;
  } | null>(null);

  // 只在首次加载前展示骨架屏；后续后台刷新保留当前内容，并用序号丢弃过期请求的结果。
  const hasLoadedRef = React.useRef(false);
  const loadSeqRef = React.useRef(0);

  const loadAll = React.useCallback(async () => {
    const seq = ++loadSeqRef.current;
    const isInitial = !hasLoadedRef.current;
    if (isInitial) {
      setLoading(true);
      setLoadError(null);
    }
    try {
      const [list, devs, ags] = await Promise.all([
        port.listApps(),
        port.listDevices(),
        port.listAgents(),
      ]);
      if (seq !== loadSeqRef.current) return;
      hasLoadedRef.current = true;
      setApps(list);
      setDevices(devs);
      setAgents(ags);
      setLoadError(null);
      setRefreshError(null);
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      const info = extractErrorInfo(err);
      if (isInitial) {
        setLoadError(info);
      } else {
        setRefreshError(info);
      }
    } finally {
      if (seq === loadSeqRef.current && isInitial) {
        setLoading(false);
      }
    }
  }, [port]);

  React.useEffect(() => {
    void loadAll();
  }, [loadAll, refreshKey]);

  // 从市场装的应用做完时重取一次；装完之前由占位的卡片说明进度。
  const installing = useInstallingApps(apps);
  React.useEffect(() => installJobs.onSettled(() => void loadAll()), [loadAll]);

  const filteredApps = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return apps;
    return apps.filter(
      (app) =>
        app.name.toLowerCase().includes(q) ||
        (app.description ?? "").toLowerCase().includes(q) ||
        (app.deviceName ?? "").toLowerCase().includes(q),
    );
  }, [apps, query]);

  const selectedApp = React.useMemo(
    () => (selected ? (apps.find((a) => a.id === selected) ?? null) : null),
    [apps, selected],
  );

  const accessApp =
    apps.find((a) => a.id === accessAppId && awaitsAgentAccess(a)) ?? null;

  const handleAppChanged = React.useCallback(
    (updated: AppView, message?: string) => {
      setApps((prev) =>
        prev.map((item) => (item.id === updated.id ? updated : item)),
      );
      if (message) setAnnouncement(message);
    },
    [],
  );

  const handleQuickControl = async (app: AppView, action: AppControlAction) => {
    if (busyAppId) return;
    setBusyAppId(app.id);
    setActionError(null);
    try {
      const updated = await port.controlApp(app.id, action);
      handleAppChanged(
        updated,
        action === "restart"
          ? t("apps.announcements.restarted", { name: app.name })
          : t("apps.announcements.started", { name: app.name }),
      );
    } catch (err) {
      setActionError(extractErrorInfo(err));
    } finally {
      setBusyAppId(null);
    }
  };

  const canAddMarket = Boolean(port.openMarket);
  const canAddDirectory = Boolean(port.registerDirectoryApp);
  const canCreateWithAgent = Boolean(port.createWithAgent);
  const canAddAny = canAddMarket || canAddDirectory || canCreateWithAgent;

  const emptyDescription =
    canAddMarket && canAddDirectory && canCreateWithAgent
      ? t("apps.empty.description")
      : canAddMarket && canCreateWithAgent
        ? t("apps.empty.descriptionMarketAgent")
        : canAddMarket && canAddDirectory
          ? t("apps.empty.descriptionMarketDirectory")
          : canAddDirectory && canCreateWithAgent
            ? t("apps.empty.descriptionDirectoryAgent")
            : canAddMarket
              ? t("apps.empty.descriptionMarket")
              : canAddDirectory
                ? t("apps.empty.descriptionDirectory")
                : canCreateWithAgent
                  ? t("apps.empty.descriptionAgent")
                  : t("apps.empty.descriptionNone");

  const addMenu = canAddAny ? (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        {headerSlot ? (
          <PageHeaderAction aria-label={t("apps.add.button")}>
            <Plus aria-hidden="true" />
          </PageHeaderAction>
        ) : (
          <Button type="button" size="sm" className="h-8 shrink-0 text-xs">
            <Plus className="size-3.5" aria-hidden="true" />
            {t("apps.add.button")}
          </Button>
        )}
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        {port.openMarket ? (
          <DropdownMenuItem onSelect={() => port.openMarket?.()}>
            <Store className="size-3.5" aria-hidden="true" />
            {t("apps.add.fromMarket")}
          </DropdownMenuItem>
        ) : null}
        {canAddDirectory ? (
          <DropdownMenuItem onSelect={() => setAddDirOpen(true)}>
            <FolderOpen className="size-3.5" aria-hidden="true" />
            {t("apps.add.localDirectory")}
          </DropdownMenuItem>
        ) : null}
        {port.createWithAgent ? (
          <DropdownMenuItem onSelect={() => port.createWithAgent?.()}>
            <Sparkles className="size-3.5" aria-hidden="true" />
            {t("apps.add.createWithAgent")}
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  ) : null;

  return (
    <div
      className={cn(
        "flex h-full min-h-0 w-full min-w-0 flex-1 flex-col bg-sheet text-foreground",
        className,
      )}
    >
      <span role="status" aria-live="polite" className="sr-only">
        {announcement}
      </span>

      {/* 详情自己带页头；还没有详情可画时（加载、失败、找不到）也要有名字和返回。 */}
      {headerSlot && (selected === null || loading || loadError || !selectedApp)
        ? headerSlot({
            title: t("apps.title"),
            onBack: selected === null ? undefined : () => onSelect(null),
            actions: selected === null ? addMenu : undefined,
          })
        : null}

      {refreshError ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 bg-destructive-soft px-4 py-2 text-destructive-text"
        >
          <PluginErrorText
            code={refreshError.code}
            raw={refreshError.raw}
            subject="app"
            inline
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 shrink-0 text-xs"
            onClick={() => void loadAll()}
          >
            {t("apps.actions.retry")}
          </Button>
        </div>
      ) : null}

      {selected !== null ? (
        loading ? (
          <div
            aria-busy="true"
            className="mx-auto flex w-full max-w-[920px] flex-col gap-4 px-4 py-6 sm:px-6"
          >
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-lg" />
              <div className="flex flex-col gap-1.5">
                <Skeleton className="h-4 w-36" />
                <Skeleton className="h-3 w-24" />
              </div>
            </div>
            <Skeleton className="h-48 w-full rounded-lg" />
          </div>
        ) : loadError ? (
          <LoadFailure
            title={t("apps.loadFailed")}
            {...loadFailure}
            onRetry={() => void loadAll()}
          />
        ) : selectedApp ? (
          <AppDetail
            key={selectedApp.id}
            app={selectedApp}
            agents={agents}
            port={port}
            renderApp={renderApp}
            initialTab={
              pendingTab?.appId === selectedApp.id ? pendingTab.tab : initialTab
            }
            refreshKey={refreshKey}
            onBack={() => {
              setPendingTab(null);
              onSelect(null);
            }}
            onAppChanged={handleAppChanged}
            onReload={() => void loadAll()}
            onDeleted={() => {
              const removedId = selectedApp.id;
              const removedName = selectedApp.name;
              setApps((prev) => prev.filter((item) => item.id !== removedId));
              setAnnouncement(
                t("apps.announcements.deleted", { name: removedName }),
              );
              setPendingTab(null);
              onSelect(null);
            }}
          />
        ) : (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 px-4 py-16 text-center text-xs">
            <p className="text-muted-foreground">{t("apps.notFound")}</p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => onSelect(null)}
            >
              {t("apps.backToList")}
            </Button>
          </div>
        )
      ) : (
        <div className="min-h-0 flex-1 overflow-y-auto">
          <div className="mx-auto flex w-full max-w-[920px] flex-col gap-3 px-4 pt-2 pb-5 sm:gap-5 sm:px-6 sm:pt-5">
            <header className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              {headerSlot ? null : (
                <div className="flex items-center gap-2">
                  <h1 className="text-sm font-semibold text-foreground">
                    {t("apps.title")}
                  </h1>
                  {!loading && !loadError ? (
                    <span className="font-mono text-2xs text-muted-foreground">
                      {apps.length}
                    </span>
                  ) : null}
                </div>
              )}

              <div
                data-slot="apps-header-controls"
                className="flex min-w-0 items-center gap-2"
              >
                <SearchInput
                  value={query}
                  onChange={setQuery}
                  placeholder={t("apps.searchPlaceholder")}
                  aria-label={t("apps.searchPlaceholder")}
                  className="min-w-0 flex-1 sm:w-56 sm:flex-initial"
                />
                {headerSlot ? null : addMenu}
              </div>
            </header>

            {actionError ? (
              <div
                role="alert"
                className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
              >
                <PluginErrorText
                  code={actionError.code}
                  raw={actionError.raw}
                  subject="app"
                />
              </div>
            ) : null}

            {loading ? (
              <div
                aria-busy="true"
                className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3"
              >
                {Array.from({ length: 6 }).map((_, idx) => (
                  <div
                    key={idx}
                    className="flex flex-col gap-3 rounded-lg bg-field-fill p-3.5"
                  >
                    <div className="flex items-start gap-3">
                      <Skeleton className="size-8 shrink-0 rounded-lg" />
                      <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                        <Skeleton className="h-3.5 w-28" />
                        <Skeleton className="h-3 w-full" />
                      </div>
                    </div>
                    <Skeleton className="h-7 w-full" />
                  </div>
                ))}
              </div>
            ) : loadError ? (
              <LoadFailure
                title={t("apps.loadFailed")}
                {...loadFailure}
                onRetry={() => void loadAll()}
              />
            ) : apps.length === 0 && installing.length === 0 ? (
              <div className="flex flex-col items-center gap-3 rounded-lg bg-field-fill px-6 py-16 text-center">
                <LayoutGrid
                  className="size-8 text-muted-foreground"
                  aria-hidden="true"
                />
                <div className="flex flex-col gap-1">
                  <h2 className="text-sm font-semibold text-foreground">
                    {t("apps.empty.title")}
                  </h2>
                  <p className="max-w-md text-xs text-muted-foreground">
                    {emptyDescription}
                  </p>
                </div>
                {canAddAny ? (
                  <div className="mt-1 flex flex-wrap items-center justify-center gap-2">
                    {port.openMarket ? (
                      <Button
                        type="button"
                        size="sm"
                        onClick={() => port.openMarket?.()}
                      >
                        <Store className="size-3.5" aria-hidden="true" />
                        {t("apps.add.fromMarket")}
                      </Button>
                    ) : null}
                    {canAddDirectory ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => setAddDirOpen(true)}
                      >
                        <FolderOpen className="size-3.5" aria-hidden="true" />
                        {t("apps.add.localDirectory")}
                      </Button>
                    ) : null}
                    {port.createWithAgent ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => port.createWithAgent?.()}
                      >
                        <Sparkles className="size-3.5" aria-hidden="true" />
                        {t("apps.add.createWithAgent")}
                      </Button>
                    ) : null}
                  </div>
                ) : null}
              </div>
            ) : filteredApps.length === 0 && query.trim() ? (
              <p className="py-12 text-center text-xs text-muted-foreground">
                {t("apps.emptySearch", { query: query.trim() })}
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
                {query.trim()
                  ? null
                  : installing.map((job) => (
                      <InstallingAppCard key={job.id} job={job} />
                    ))}
                {filteredApps.map((app) => {
                  const status = effectiveAppStatus(app);
                  const isBusy = busyAppId === app.id;
                  const isWeb = app.kind === "web";
                  const shareActive =
                    app.shareable !== false &&
                    Boolean(app.share?.enabled) &&
                    !isShareExpired(app.share);
                  const hasMissingConfig =
                    !isWeb &&
                    (app.missingConfig?.filter(Boolean).length ?? 0) > 0;
                  const deviceLabel = isWeb
                    ? t("apps.kind.web")
                    : (app.deviceName ?? t("apps.kind.program"));
                  const meta = isWeb ? (
                    <span className="truncate">{deviceLabel}</span>
                  ) : (
                    <>
                      <StatusMark state={statusMarkForApp(status)} />
                      <span className="truncate">{deviceLabel}</span>
                      <span aria-hidden="true">·</span>
                      <span className="shrink-0">
                        {statusLabelForApp(app, t)}
                      </span>
                    </>
                  );

                  return (
                    <div
                      key={app.id}
                      data-slot="app-card"
                      className={cn(
                        "flex rounded-lg bg-field-fill transition-colors hover:bg-field-fill-hover",
                        // 手机上一个应用占一行：名字、状态、主操作并排，授权提示另起一行。
                        touch
                          ? "flex-wrap items-center gap-x-3 gap-y-2.5 p-3"
                          : "flex-col gap-3 p-3.5",
                      )}
                    >
                      <button
                        type="button"
                        className={cn(
                          touch && TOUCH_HIT_AREA,
                          "flex cursor-pointer gap-3 rounded-md text-left focus-visible:focus-outline",
                          touch ? "min-w-0 flex-1 items-center" : "items-start",
                        )}
                        onClick={() => {
                          setPendingTab(null);
                          onSelect(app.id);
                        }}
                      >
                        <PluginIcon
                          name={app.name}
                          seed={app.id}
                          icon={app.icon}
                          size="md"
                        />
                        <span className="min-w-0 flex-1">
                          <span
                            className={cn(
                              "flex items-center gap-1.5 font-semibold text-foreground",
                              touch ? "text-sm" : "flex-wrap text-xs",
                            )}
                          >
                            <span className="truncate">{app.name}</span>
                            {shareActive ? (
                              <Badge
                                variant="secondary"
                                className="px-1.5 py-0 text-3xs font-normal"
                              >
                                <Share2
                                  className="mr-0.5 size-2.5"
                                  aria-hidden="true"
                                />
                                {t("apps.badges.shared")}
                              </Badge>
                            ) : null}
                          </span>
                          {app.description ? (
                            <span className="mt-0.5 line-clamp-2 block text-2xs leading-relaxed text-muted-foreground">
                              {app.description}
                            </span>
                          ) : null}
                          {touch ? (
                            <span className="mt-0.5 flex min-w-0 items-center gap-x-1.5 text-xs text-muted-foreground">
                              {meta}
                            </span>
                          ) : null}
                        </span>
                      </button>

                      {awaitsAgentAccess(app) ? (
                        <div
                          className={cn(
                            "flex items-center justify-between gap-2 rounded-md bg-status-waiting-bg px-2.5 py-1.5 text-2xs text-foreground",
                            touch && "order-last w-full",
                          )}
                        >
                          <span className="flex min-w-0 items-center gap-1.5">
                            <ShieldAlert
                              className="size-3.5 shrink-0 text-status-waiting"
                              aria-hidden="true"
                            />
                            <span>{t("apps.badges.requestsAgent")}</span>
                          </span>
                          <Button
                            type="button"
                            size="sm"
                            className="h-7 shrink-0 text-xs"
                            onClick={() => setAccessAppId(app.id)}
                          >
                            {t("apps.actions.reviewRequest")}
                          </Button>
                        </div>
                      ) : null}

                      <div
                        className={cn(
                          "flex items-center text-2xs text-muted-foreground",
                          touch
                            ? "shrink-0"
                            : "mt-auto flex-wrap justify-between gap-2 pt-1",
                        )}
                      >
                        {touch ? null : (
                          <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5">
                            {meta}
                          </div>
                        )}

                        {status === "offline" ? null : status === "running" ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 shrink-0 text-xs"
                            onClick={() => {
                              setPendingTab(null);
                              onSelect(app.id);
                            }}
                          >
                            {t("apps.actions.open")}
                          </Button>
                        ) : status === "starting" ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 shrink-0 text-xs"
                            disabled
                          >
                            {t("apps.actions.starting")}
                          </Button>
                        ) : hasMissingConfig ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 shrink-0 text-xs"
                            onClick={() => {
                              setPendingTab({
                                appId: app.id,
                                tab: "settings",
                              });
                              onSelect(app.id);
                            }}
                          >
                            {t("apps.actions.goToConfig")}
                          </Button>
                        ) : status === "failed" ? (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 shrink-0 text-xs"
                            disabled={isBusy}
                            onClick={() =>
                              void handleQuickControl(app, "restart")
                            }
                          >
                            <RotateCw className="size-3" aria-hidden="true" />
                            {t("apps.actions.restart")}
                          </Button>
                        ) : (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            className="h-7 shrink-0 text-xs"
                            disabled={isBusy}
                            onClick={() =>
                              void handleQuickControl(app, "start")
                            }
                          >
                            <Play className="size-3" aria-hidden="true" />
                            {t("apps.actions.start")}
                          </Button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      )}

      {accessApp ? (
        <AgentAccessDialog
          open
          onOpenChange={(open) => {
            if (!open) setAccessAppId(null);
          }}
          appId={accessApp.id}
          appName={accessApp.name}
          agents={agents}
          initialAgentSyncIds={accessApp.agentAccess?.agentSyncIds}
          onAnswer={async (input) => {
            const updated = await port.answerAgentAccess(accessApp.id, input);
            handleAppChanged(
              updated,
              t("apps.announcements.agentAccessUpdated"),
            );
          }}
        />
      ) : null}

      {canAddDirectory ? (
        <AddDirectoryAppDialog
          open={addDirOpen}
          onOpenChange={setAddDirOpen}
          devices={devices}
          port={port}
          onAdded={(created) => {
            setApps((prev) => [
              created,
              ...prev.filter((item) => item.id !== created.id),
            ]);
            setAnnouncement(
              t("apps.announcements.registered", { name: created.name }),
            );
            onSelect(created.id);
          }}
        />
      ) : null}
    </div>
  );
}
