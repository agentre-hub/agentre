import * as React from "react";
import {
  ArrowLeft,
  BadgeCheck,
  ExternalLink,
  RotateCw,
  TriangleAlert,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import type { AppView } from "../apps/types";
import { cn } from "../lib/utils";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { PageHeaderFrame, usePageHeaderSlot } from "../ui/page-header-slot";
import { useTouch } from "../ui/touch";
import { SearchInput } from "../ui/search-input";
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
import { Skeleton } from "../ui/skeleton";
import { StatusMark } from "../ui/status-mark";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import { formatPermissionList } from "../plugins/format";
import { PluginIcon } from "../plugins/plugin-icon";
import type {
  MarketCatalogItemView,
  MarketCatalogResult,
  MarketItemKind,
  MarketSourceView,
  PluginDeviceOption,
  PluginsPort,
} from "../plugins/types";
import { UpdatePluginDiffDialog } from "../plugins/update-plugin-diff-dialog";
import {
  installJobs,
  isActiveInstall,
  useInstallJobs,
  type InstallJob,
  type InstallResult,
} from "./install-jobs";
import {
  InstallJobSections,
  InstalledDevicesSection,
} from "./install-progress";
import { appUpdateAvailable, installedAppsOf } from "./installed-apps";
import { MarketInstallConfirmDialog } from "./market-install-confirm-dialog";
import { MarketSourcesDialog } from "./market-sources-dialog";

const MANAGE_SOURCES_VALUE = "__manage_sources__";

function isSafeHttpUrl(url?: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

export interface MarketViewProps {
  port: PluginsPort;
  /** 打开时先停在哪一类；省略为全部。 */
  initialKind?: MarketItemKind;
  selectedItemId?: string | null;
  onSelectItem?: (id: string | null) => void;
  /** 外部数据变更（如后台目录刷新完成）时递增可触发静默重拉。 */
  refreshKey?: number;
  /** 窄屏（< 768px）从市场返回插件列表的回调。 */
  onBackToList?: () => void;
  /** 安装或打开已安装插件后的跳转回调。 */
  onOpenPlugin?: (syncId: string) => void;
  /** 安装或打开已安装应用后的跳转回调。 */
  onOpenApp?: (appId: string) => void;
  className?: string;
}

/**
 * 市场浏览与详情视图：
 * - 卡片列表支持类型（全部 / 插件 / 应用）、分类、来源筛选与搜索；
 * - 展示官方标识 / 未经审核标记、已安装 / 可更新态、缓存过期提示与失败重试；
 * - 详情页提供发布者、版本、运行方式、配置要求、权限、工具列表与安装/更新确认流。
 */
export function MarketView({
  port,
  initialKind,
  selectedItemId,
  onSelectItem,
  refreshKey = 0,
  onBackToList,
  onOpenPlugin,
  onOpenApp,
  className,
}: MarketViewProps) {
  const { t } = useUiTranslation();
  const headerSlot = usePageHeaderSlot();
  const touch = useTouch();

  const [internalItemId, setInternalItemId] = React.useState<string | null>(
    null,
  );
  const activeItemId =
    selectedItemId !== undefined ? selectedItemId : internalItemId;
  const setActiveItemId = React.useCallback(
    (id: string | null) => {
      if (onSelectItem) onSelectItem(id);
      else setInternalItemId(id);
    },
    [onSelectItem],
  );

  const [loading, setLoading] = React.useState(true);
  const [refreshing, setRefreshing] = React.useState(false);
  const [catalog, setCatalog] = React.useState<MarketCatalogResult | null>(
    null,
  );
  const [sources, setSources] = React.useState<MarketSourceView[]>([]);
  const [devices, setDevices] = React.useState<PluginDeviceOption[]>([]);
  const [loadError, setLoadError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  const [kindFilter, setKindFilter] = React.useState<"all" | MarketItemKind>(
    initialKind ?? "all",
  );
  const [categoryFilter, setCategoryFilter] = React.useState("all");
  const [sourceFilter, setSourceFilter] = React.useState("all");
  const [query, setQuery] = React.useState("");

  const [sourcesOpen, setSourcesOpen] = React.useState(false);
  const [installItem, setInstallItem] =
    React.useState<MarketCatalogItemView | null>(null);
  const [updateItem, setUpdateItem] =
    React.useState<MarketCatalogItemView | null>(null);

  const jobs = useInstallJobs();
  // null 是还没问到：这时不知道装没装过，不能先画「安装」。
  const [installedApps, setInstalledApps] = React.useState<
    readonly AppView[] | null
  >(null);
  // 刚装完、名单还没重取回来的条目：期间仍按「安装中」画，不闪回「安装」。
  const [settling, setSettling] = React.useState<ReadonlySet<string>>(
    new Set(),
  );

  const hasLoadedRef = React.useRef(false);
  const loadSeqRef = React.useRef(0);
  const appsSeqRef = React.useRef(0);

  const loadInstalledApps = React.useCallback(async () => {
    const seq = ++appsSeqRef.current;
    try {
      const apps = (await port.listInstalledApps?.()) ?? [];
      if (seq === appsSeqRef.current) setInstalledApps(apps);
    } catch {
      if (seq === appsSeqRef.current) setInstalledApps((prev) => prev ?? []);
    }
  }, [port]);

  const load = React.useCallback(
    async (options?: { refresh?: boolean; silent?: boolean }) => {
      const seq = ++loadSeqRef.current;
      const isRefresh = Boolean(options?.refresh);
      const isSilent = Boolean(options?.silent) && hasLoadedRef.current;
      if (isRefresh) setRefreshing(true);
      else if (!isSilent) setLoading(true);
      if (!isSilent) setLoadError(null);
      try {
        const [cat, src, devs] = await Promise.all([
          port.getCatalog({ refresh: isRefresh }),
          port.listSources(),
          port.listDevices(),
        ]);
        if (seq !== loadSeqRef.current) return;
        hasLoadedRef.current = true;
        setCatalog(cat);
        setSources(src);
        setDevices(devs);
        setLoadError(null);
      } catch (err) {
        if (seq !== loadSeqRef.current) return;
        if (!isSilent) {
          setLoadError(extractErrorInfo(err));
        }
      } finally {
        if (seq === loadSeqRef.current) {
          if (!isSilent) setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [port],
  );

  React.useEffect(() => {
    void load({ silent: hasLoadedRef.current });
    void loadInstalledApps();
  }, [load, loadInstalledApps, refreshKey]);

  React.useEffect(
    () =>
      installJobs.onSettled((job) => {
        if (job.phase !== "done") return;
        const id = job.item.id;
        setSettling((prev) => new Set(prev).add(id));
        void Promise.all([load({ silent: true }), loadInstalledApps()]).then(
          () =>
            setSettling((prev) => {
              const next = new Set(prev);
              next.delete(id);
              return next;
            }),
        );
      }),
    [load, loadInstalledApps],
  );

  const items = React.useMemo(() => catalog?.items ?? [], [catalog]);

  const categories = React.useMemo(() => {
    const set = new Set<string>();
    for (const item of items) {
      for (const cat of item.categories) {
        if (cat.trim()) set.add(cat.trim());
      }
    }
    return Array.from(set);
  }, [items]);

  const categoryLabel = (cat: string): string => {
    switch (cat.toLowerCase()) {
      case "dev":
        return t("market.categories.dev");
      case "collab":
        return t("market.categories.collab");
      case "design":
        return t("market.categories.design");
      case "data":
        return t("market.categories.data");
      case "productivity":
        return t("market.categories.productivity");
      default:
        return cat;
    }
  };

  const filteredItems = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return items.filter((item) => {
      if (kindFilter !== "all" && item.kind !== kindFilter) return false;
      if (
        categoryFilter !== "all" &&
        !item.categories.includes(categoryFilter)
      ) {
        return false;
      }
      if (sourceFilter !== "all" && item.sourceSyncId !== sourceFilter) {
        return false;
      }
      if (!q) return true;
      const hay =
        `${item.name} ${item.key} ${item.description} ${item.publisher ?? ""}`.toLowerCase();
      return hay.includes(q);
    });
  }, [items, kindFilter, categoryFilter, sourceFilter, query]);

  const activeItem = React.useMemo(
    () => items.find((item) => item.id === activeItemId) ?? null,
    [items, activeItemId],
  );

  const handleOpenExternal = (url: string) => {
    if (!isSafeHttpUrl(url)) return;
    if (port.openExternalUrl) {
      port.openExternalUrl(url);
      return;
    }
    window.open(url, "_blank", "noopener,noreferrer");
  };

  const openInstalled = (result: InstallResult) => {
    if (result.appId) {
      if (onOpenApp) onOpenApp(result.appId);
      else port.openApp?.(result.appId);
    } else if (result.syncId) {
      onOpenPlugin?.(result.syncId);
    }
  };

  const updateApp = (item: MarketCatalogItemView, app: AppView) => {
    installJobs.start({
      item,
      deviceFingerprint: app.deviceFingerprint,
      deviceName: app.deviceName,
      updating: true,
      port,
    });
  };

  const installingItem = (
    item: MarketCatalogItemView,
  ): InstallJob | true | null =>
    jobs.find((job) => job.item.id === item.id && isActiveInstall(job)) ??
    (settling.has(item.id) ? true : null);

  if (activeItem) {
    const isApp = activeItem.kind === "app";
    const itemApps = installedAppsOf(activeItem, installedApps ?? []);
    const onlyApp = itemApps.length === 1 ? itemApps[0] : null;
    const isInstalled = isApp
      ? itemApps.length > 0
      : Boolean(activeItem.installedSyncId);
    const hasUpdate = isApp
      ? onlyApp !== null && appUpdateAvailable(activeItem, onlyApp)
      : Boolean(activeItem.installedSyncId && activeItem.updateAvailable);
    const itemJobs = jobs.filter((job) => job.item.id === activeItem.id);
    const installing = installingItem(activeItem);
    const showDevices = isApp && activeItem.appKind !== "web";
    // 还在启动的那台由「正在安装到」说，不同时算作装好了。
    const settledApps = itemApps.filter(
      (app) =>
        !itemJobs.some(
          (job) =>
            isActiveInstall(job) &&
            !job.updating &&
            job.deviceFingerprint === app.deviceFingerprint,
        ),
    );
    const installedOn = itemApps.flatMap((app) => app.deviceFingerprint ?? []);

    const headerAction = installing ? (
      <Button
        type="button"
        size="sm"
        variant="outline"
        disabled={installing === true || installing.updating}
        onClick={() => setInstallItem(activeItem)}
      >
        {installing !== true && installing.updating
          ? t("market.install.buttonUpdating")
          : t("market.install.buttonInstalling")}
      </Button>
    ) : isApp && installedApps === null ? (
      <Skeleton className="h-8 w-14 rounded-md" />
    ) : itemApps.length > 1 ? null : hasUpdate ? (
      <Button
        type="button"
        size="sm"
        disabled={onlyApp?.deviceOnline === false}
        onClick={() =>
          onlyApp ? updateApp(activeItem, onlyApp) : setUpdateItem(activeItem)
        }
      >
        {t("market.actions.update")}
      </Button>
    ) : isInstalled ? (
      <Button
        type="button"
        size="sm"
        variant={isApp ? "default" : "outline"}
        onClick={() =>
          openInstalled(
            onlyApp
              ? { appId: onlyApp.id }
              : { syncId: activeItem.installedSyncId },
          )
        }
      >
        {t("market.actions.open")}
      </Button>
    ) : (
      <Button
        type="button"
        size="sm"
        onClick={() => setInstallItem(activeItem)}
      >
        {t("plugins.actions.install")}
      </Button>
    );

    const detail = (
      <div
        className={cn(
          "flex min-h-0 flex-1 flex-col overflow-y-auto bg-sheet",
          className,
        )}
      >
        <div className="mx-auto flex w-full max-w-[780px] flex-col gap-6 px-4 py-5 sm:px-6">
          {headerSlot ? null : (
            <div className="flex items-center gap-2">
              <Button
                type="button"
                size="sm"
                variant="ghost"
                className="h-7 gap-1 px-2 text-xs"
                onClick={() => setActiveItemId(null)}
              >
                <ArrowLeft className="size-3.5" aria-hidden="true" />
                {t("market.backToMarket")}
              </Button>
            </div>
          )}

          <div className="flex flex-wrap items-start gap-4">
            <PluginIcon
              name={activeItem.name}
              seed={activeItem.key}
              icon={activeItem.icon}
              size="lg"
            />
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-2">
                {headerSlot ? null : (
                  <h1 className="text-sm font-semibold text-foreground">
                    {activeItem.name}
                  </h1>
                )}
                <span className="font-mono text-2xs text-muted-foreground">
                  v{activeItem.version}
                </span>
                {activeItem.official ? (
                  <Badge variant="secondary" className="gap-1 text-3xs">
                    <BadgeCheck
                      className="size-3 text-primary-text"
                      aria-hidden="true"
                    />
                    {t("market.official")}
                  </Badge>
                ) : (
                  <Badge variant="outline" className="gap-1 text-3xs">
                    <TriangleAlert
                      className="size-3 text-status-waiting"
                      aria-hidden="true"
                    />
                    {t("market.unreviewed")}
                  </Badge>
                )}
                {activeItem.kind === "app" ? (
                  <Badge variant="secondary" className="text-3xs">
                    {t("market.kind.app")}
                  </Badge>
                ) : null}
              </div>
              <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                {activeItem.description}
              </p>
              {activeItem.homepage && isSafeHttpUrl(activeItem.homepage) ? (
                <button
                  type="button"
                  onClick={() => handleOpenExternal(activeItem.homepage!)}
                  className={cn(
                    "mt-1.5 inline-flex cursor-pointer items-center gap-1 rounded text-2xs text-primary-text hover:underline focus-visible:focus-outline",
                    touch && "min-h-11",
                  )}
                >
                  {t("market.homepage")}
                  <ExternalLink className="size-3" aria-hidden="true" />
                </button>
              ) : null}
            </div>

            <div className="flex shrink-0 items-center gap-2">
              {headerAction}
            </div>
          </div>

          <InstallJobSections
            jobs={itemJobs}
            onRetry={(job) =>
              job.item.kind === "plugin"
                ? setInstallItem(activeItem)
                : installJobs.retry(job.id)
            }
          />

          {showDevices && settledApps.length > 0 ? (
            <InstalledDevicesSection
              item={activeItem}
              apps={settledApps}
              busy={installing !== null}
              onOpen={(app) => openInstalled({ appId: app.id })}
              onUpdate={(app) => updateApp(activeItem, app)}
              onAddDevice={
                devices.some((d) => !installedOn.includes(d.fingerprint))
                  ? () => setInstallItem(activeItem)
                  : undefined
              }
            />
          ) : null}

          <section className="flex flex-col gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {t("market.detail.overview")}
            </h2>
            <dl className="grid grid-cols-[6rem_1fr] gap-x-4 gap-y-2.5 rounded-lg bg-field-fill p-4 text-xs">
              <dt className="text-muted-foreground">
                {t("plugins.confirm.publisher")}
              </dt>
              <dd>{activeItem.publisher ?? activeItem.sourceName}</dd>

              <dt className="text-muted-foreground">{t("market.source")}</dt>
              <dd>{activeItem.sourceName}</dd>

              {activeItem.runsSummary ? (
                <>
                  <dt className="text-muted-foreground">
                    {t("plugins.confirm.runs")}
                  </dt>
                  <dd className="break-all font-mono">
                    {activeItem.runsSummary}
                  </dd>
                </>
              ) : null}

              {activeItem.needsConfigSummary ? (
                <>
                  <dt className="text-muted-foreground">
                    {t("plugins.confirm.needsConfig")}
                  </dt>
                  <dd>{activeItem.needsConfigSummary}</dd>
                </>
              ) : null}

              {activeItem.permissions.length > 0 ? (
                <>
                  <dt className="text-muted-foreground">
                    {t("plugins.confirm.permissions")}
                  </dt>
                  <dd>{formatPermissionList(activeItem.permissions, t)}</dd>
                </>
              ) : null}

              {activeItem.domains && activeItem.domains.length > 0 ? (
                <>
                  <dt className="text-muted-foreground">
                    {t("plugins.confirm.domains")}
                  </dt>
                  <dd className="break-all font-mono">
                    {activeItem.domains.join(", ")}
                  </dd>
                </>
              ) : null}
            </dl>
          </section>

          {activeItem.tools && activeItem.tools.length > 0 ? (
            <section className="flex flex-col gap-2">
              <h2 className="text-xs font-semibold text-foreground">
                {t("market.detail.tools")}{" "}
                <span className="font-normal text-muted-foreground">
                  {activeItem.tools.length}
                </span>
              </h2>
              <div className="flex flex-col rounded-lg bg-field-fill p-1">
                {activeItem.tools.map((tool) => (
                  <div
                    key={tool.name}
                    className="flex min-h-10 items-center justify-between gap-3 px-2.5 py-1.5"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="truncate font-mono text-xs text-foreground">
                        {tool.name}
                      </div>
                      {tool.description ? (
                        <div className="truncate text-2xs text-muted-foreground">
                          {tool.description}
                        </div>
                      ) : null}
                    </div>
                    <span className="shrink-0 text-3xs text-muted-foreground">
                      {tool.readOnly
                        ? t("plugins.tools.readOnly")
                        : t("plugins.tools.modifies")}
                    </span>
                  </div>
                ))}
              </div>
            </section>
          ) : null}
        </div>

        <MarketInstallConfirmDialog
          open={installItem !== null}
          onOpenChange={(open) => {
            if (!open) setInstallItem(null);
          }}
          item={installItem}
          devices={devices}
          port={port}
          installedOn={installedOn}
          onOpenInstalled={openInstalled}
        />

        {updateItem?.installedSyncId && updateItem.updateAvailable ? (
          <UpdatePluginDiffDialog
            open
            onOpenChange={(open) => {
              if (!open) setUpdateItem(null);
            }}
            syncId={updateItem.installedSyncId}
            pluginName={updateItem.name}
            currentVersion={updateItem.installedVersion ?? updateItem.version}
            update={updateItem.updateAvailable}
            port={port}
            onUpdated={(updated) => {
              setUpdateItem(null);
              onOpenPlugin?.(updated.syncId);
              void load();
            }}
          />
        ) : null}
      </div>
    );
    return (
      <PageHeaderFrame
        title={activeItem.name}
        onBack={() => setActiveItemId(null)}
      >
        {detail}
      </PageHeaderFrame>
    );
  }

  const effectiveError: ResolvePluginErrorInput | null =
    loadError ??
    (catalog?.error || catalog?.errorCode
      ? { code: catalog.errorCode, raw: catalog.error }
      : null);

  const list = (
    <div
      className={cn(
        "flex min-h-0 flex-1 flex-col overflow-y-auto bg-sheet",
        className,
      )}
    >
      <div className="mx-auto flex w-full max-w-[920px] flex-col gap-4 px-4 py-5 sm:px-6">
        <div className="flex flex-wrap items-center gap-2">
          {onBackToList && !headerSlot ? (
            <Button
              type="button"
              size="icon"
              variant="ghost"
              className="size-8 md:hidden"
              aria-label={t("plugins.backToList")}
              onClick={onBackToList}
            >
              <ArrowLeft className="size-4" aria-hidden="true" />
            </Button>
          ) : null}

          <SegmentedControl
            value={kindFilter}
            onValueChange={(v) => setKindFilter(v as "all" | MarketItemKind)}
            aria-label={t("market.filterKind")}
          >
            <SegmentedControlItem value="all">
              {t("market.kind.all")}
            </SegmentedControlItem>
            <SegmentedControlItem value="plugin">
              {t("market.kind.plugin")}
            </SegmentedControlItem>
            <SegmentedControlItem value="app">
              {t("market.kind.app")}
            </SegmentedControlItem>
          </SegmentedControl>

          <span className="flex-1" />

          <SearchInput
            value={query}
            onChange={setQuery}
            placeholder={t("market.searchPlaceholder")}
            aria-label={t("market.searchPlaceholder")}
            className="w-full sm:w-52"
          />

          <Select
            value={sourceFilter}
            onValueChange={(v) => {
              if (v === MANAGE_SOURCES_VALUE) {
                setSourcesOpen(true);
                return;
              }
              setSourceFilter(v);
            }}
          >
            <SelectTrigger
              size="sm"
              className="h-8 w-36 shrink-0 text-xs"
              aria-label={t("market.filterSource")}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent align="end">
              <SelectItem value="all">{t("market.allSources")}</SelectItem>
              {sources.map((src) => (
                <SelectItem key={src.syncId} value={src.syncId}>
                  {src.name}
                </SelectItem>
              ))}
              <SelectItem value={MANAGE_SOURCES_VALUE}>
                {t("market.sources.manage")}
              </SelectItem>
            </SelectContent>
          </Select>

          <Button
            type="button"
            size="icon"
            variant="ghost"
            className="size-8 shrink-0"
            disabled={loading || refreshing}
            aria-label={t("plugins.actions.refresh")}
            onClick={() => void load({ refresh: true })}
          >
            <RotateCw
              className={cn(
                "size-3.5",
                refreshing && "animate-spin motion-reduce:animate-none",
              )}
              aria-hidden="true"
            />
          </Button>
        </div>

        {categories.length > 0 ? (
          <div
            className="flex flex-wrap gap-1.5"
            role="group"
            aria-label={t("market.filterCategory")}
          >
            <button
              type="button"
              aria-pressed={categoryFilter === "all"}
              onClick={() => setCategoryFilter("all")}
              className={cn(
                "h-7 cursor-pointer rounded-full px-3 text-xs transition-colors focus-visible:focus-outline",
                touch && "min-h-11",
                categoryFilter === "all"
                  ? "bg-primary-soft text-primary-text"
                  : "bg-field-fill text-foreground hover:bg-field-fill-hover",
              )}
            >
              {t("market.kind.all")}
            </button>
            {categories.map((cat) => (
              <button
                key={cat}
                type="button"
                aria-pressed={categoryFilter === cat}
                onClick={() => setCategoryFilter(cat)}
                className={cn(
                  "h-7 cursor-pointer rounded-full px-3 text-xs transition-colors focus-visible:focus-outline",
                  touch && "min-h-11",
                  categoryFilter === cat
                    ? "bg-primary-soft text-primary-text"
                    : "bg-field-fill text-foreground hover:bg-field-fill-hover",
                )}
              >
                {categoryLabel(cat)}
              </button>
            ))}
          </div>
        ) : null}

        {catalog?.stale ? (
          <div
            role="status"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-field-fill px-3 py-2 text-xs text-muted-foreground"
          >
            <span>{t("market.staleNotice")}</span>
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 text-xs"
              disabled={refreshing}
              onClick={() => void load({ refresh: true })}
            >
              {t("plugins.actions.refresh")}
            </Button>
          </div>
        ) : null}

        {catalog?.offlineOnly ? (
          <div
            role="status"
            className="rounded-lg bg-field-fill px-3 py-2 text-xs text-muted-foreground"
          >
            {t("market.offlineCustomSourceNotice")}
          </div>
        ) : null}

        {loading ? (
          <div
            aria-busy="true"
            className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3"
          >
            {Array.from({ length: 6 }).map((_, idx) => (
              <div
                key={idx}
                className="flex items-center gap-3 rounded-lg bg-field-fill p-3"
              >
                <Skeleton className="size-9 shrink-0 rounded-lg" />
                <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                  <Skeleton className="h-3.5 w-24" />
                  <Skeleton className="h-3 w-40" />
                </div>
              </div>
            ))}
          </div>
        ) : effectiveError && items.length === 0 ? (
          <div
            role="alert"
            className="flex flex-col items-center gap-3 py-16 text-center text-destructive-text"
          >
            <PluginErrorText
              code={effectiveError.code}
              raw={effectiveError.raw}
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void load({ refresh: true })}
            >
              {t("plugins.actions.retry")}
            </Button>
          </div>
        ) : filteredItems.length === 0 ? (
          <div className="flex flex-col items-center gap-2 py-16 text-center text-xs text-muted-foreground">
            <p>
              {query.trim()
                ? t("market.emptySearch", { query: query.trim() })
                : t("market.empty")}
            </p>
            {query.trim() ||
            kindFilter !== "all" ||
            categoryFilter !== "all" ||
            sourceFilter !== "all" ? (
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => {
                  setQuery("");
                  setKindFilter("all");
                  setCategoryFilter("all");
                  setSourceFilter("all");
                }}
              >
                {t("market.clearFilters")}
              </Button>
            ) : null}
          </div>
        ) : (
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 lg:grid-cols-3">
            {filteredItems.map((item) => {
              const itemApps = installedAppsOf(item, installedApps ?? []);
              const hasUpdate =
                item.kind === "app"
                  ? itemApps.some((app) => appUpdateAvailable(item, app))
                  : Boolean(item.installedSyncId && item.updateAvailable);
              const isInstalled =
                itemApps.length > 0 || Boolean(item.installedSyncId);
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setActiveItemId(item.id)}
                  className="flex cursor-pointer items-center gap-3 rounded-lg bg-field-fill p-3 text-left transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
                >
                  <PluginIcon
                    name={item.name}
                    seed={item.key}
                    icon={item.icon}
                    size="md"
                  />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1 text-xs font-semibold text-foreground">
                      <span className="truncate">{item.name}</span>
                      {item.official ? (
                        <BadgeCheck
                          aria-label={t("market.official")}
                          className="size-3 shrink-0 text-primary-text"
                        />
                      ) : (
                        <span className="shrink-0 rounded bg-status-waiting-bg px-1 py-0.5 text-3xs font-normal text-foreground">
                          {t("market.unreviewed")}
                        </span>
                      )}
                      {item.kind === "app" ? (
                        <span className="shrink-0 text-3xs font-normal text-muted-foreground">
                          {t("market.kind.app")}
                        </span>
                      ) : null}
                    </span>
                    <span className="mt-0.5 block truncate text-2xs text-muted-foreground">
                      {item.description}
                    </span>
                  </span>
                  {installingItem(item) ? (
                    <span className="inline-flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground">
                      <StatusMark state="running" />
                      {t("market.install.buttonInstalling")}
                    </span>
                  ) : hasUpdate ? (
                    <span className="shrink-0 text-2xs font-medium text-primary-text">
                      {t("market.updateAvailable")}
                    </span>
                  ) : isInstalled ? (
                    <StatusMark state="done" />
                  ) : null}
                </button>
              );
            })}
          </div>
        )}
      </div>

      <MarketSourcesDialog
        open={sourcesOpen}
        onOpenChange={setSourcesOpen}
        sources={sources}
        port={port}
        onChanged={() => void load({ refresh: true })}
      />
    </div>
  );
  return (
    <PageHeaderFrame title={t("market.title")} onBack={onBackToList}>
      {list}
    </PageHeaderFrame>
  );
}
