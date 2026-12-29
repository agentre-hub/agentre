import * as React from "react";
import { Plus, Puzzle, Store } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { MarketView } from "../market/market-view";
import { Button } from "../ui/button";
import { SearchInput } from "../ui/search-input";
import { Skeleton } from "../ui/skeleton";
import { StatusMark, type StatusMarkState } from "../ui/status-mark";
import { LoadFailure } from "../ui/load-failure";
import { PageHeaderAction, usePageHeaderSlot } from "../ui/page-header-slot";
import { useTouch } from "../ui/touch";
import { AddPluginDialog } from "./add-plugin-dialog";
import {
  PluginErrorText,
  extractErrorInfo,
  usePluginLoadFailure,
  type ResolvePluginErrorInput,
} from "./error-text";
import { isDeviceStarting } from "./format";
import { PluginDetail } from "./plugin-detail";
import { PluginIcon } from "./plugin-icon";
import {
  isUIOnlyPlugin,
  lacksAgentAccess,
  type MarketItemKind,
  type PluginAgentOption,
  type PluginDeviceOption,
  type PluginView,
  type PluginsPort,
  type PluginsSelection,
} from "./types";

export interface PluginsViewProps {
  port: PluginsPort;
  /** 受控选中项：`"market"` 为市场，syncId 为对应插件，`null` 为未选中（窄屏显示列表）。 */
  selected: PluginsSelection;
  onSelect: (selected: PluginsSelection) => void;
  /** 打开市场时先停在哪一类；省略为全部。 */
  initialMarketKind?: MarketItemKind;
  selectedMarketItemId?: string | null;
  onSelectMarketItem?: (id: string | null) => void;
  /** 外部数据变更时递增可触发刷新。 */
  refreshKey?: number;
  onOpenApp?: (appId: string) => void;
  className?: string;
}

function summarizePluginRow(
  plugin: PluginView,
  agents: PluginAgentOption[],
  t: (key: string, opts?: Record<string, unknown>) => string,
): { subtitle: string; mark?: StatusMarkState } {
  if (!plugin.enabled) {
    return { subtitle: t("plugins.deviceState.stopped"), mark: "stopped" };
  }
  if (isUIOnlyPlugin(plugin)) {
    if (plugin.manifest.ui && !plugin.manifest.ui.supported) {
      return {
        subtitle: t("plugins.ui.needsUpgradeShort"),
        mark: "unknown",
      };
    }
    if (plugin.updateAvailable) {
      return { subtitle: t("market.updateAvailable") };
    }
    if (plugin.localOnly) {
      return { subtitle: t("plugins.localOnly") };
    }
    return { subtitle: t("plugins.deviceState.ready") };
  }
  const onlineDevices = plugin.devices.filter((d) => d.online);
  if (plugin.devices.length > 0 && onlineDevices.length === 0) {
    return { subtitle: t("plugins.deviceState.offline"), mark: "offline" };
  }
  const attention = onlineDevices.find(
    (d) =>
      d.state === "needs_config" ||
      d.state === "needs_login" ||
      d.state === "missing_runtime" ||
      d.state === "failed",
  );
  if (attention) {
    switch (attention.state) {
      case "needs_config":
        return {
          subtitle: t("plugins.deviceState.needsConfig"),
          mark: "unknown",
        };
      case "needs_login":
        return {
          subtitle: t("plugins.deviceState.needsLogin"),
          mark: "unknown",
        };
      case "missing_runtime":
        return {
          subtitle: t("plugins.deviceState.missingRuntime"),
          mark: "failed",
        };
      case "failed":
        return { subtitle: t("plugins.deviceState.failed"), mark: "failed" };
      default:
        break;
    }
  }
  if (
    onlineDevices.some((d) => d.state === "ready") &&
    lacksAgentAccess(plugin, agents)
  ) {
    return { subtitle: t("plugins.grants.nobody"), mark: "unknown" };
  }
  if (plugin.updateAvailable) {
    return { subtitle: t("market.updateAvailable") };
  }
  if (plugin.localOnly) {
    return { subtitle: t("plugins.localOnly") };
  }
  if (
    onlineDevices.length > 0 &&
    !onlineDevices.some((d) => d.state === "ready")
  ) {
    if (onlineDevices.some((d) => isDeviceStarting(d))) {
      return { subtitle: t("plugins.deviceState.starting") };
    }
    if (onlineDevices.some((d) => d.state === "stopped")) {
      return { subtitle: t("plugins.deviceState.notRunning") };
    }
  }
  return { subtitle: t("plugins.deviceState.ready") };
}

/**
 * 共享「插件」页主视图：
 * - 左侧（外框 `bg-chrome`）：标题、添加按钮、搜索框、「市场」置顶入口与插件列表；
 * - 右侧（内容页 `bg-sheet`）：市场视图或插件四页签详情，覆盖加载 / 空 / 失败 / 离线态；
 * - 窄屏（< 768px）：单列切换列表与详情，详情顶部带返回按钮。
 */
export function PluginsView({
  port,
  selected,
  onSelect,
  initialMarketKind,
  selectedMarketItemId,
  onSelectMarketItem,
  refreshKey = 0,
  onOpenApp,
  className,
}: PluginsViewProps) {
  const { t } = useUiTranslation();

  const [loading, setLoading] = React.useState(true);
  const [plugins, setPlugins] = React.useState<PluginView[]>([]);
  const [devices, setDevices] = React.useState<PluginDeviceOption[]>([]);
  const [agents, setAgents] = React.useState<PluginAgentOption[]>([]);
  const [loadError, setLoadError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [refreshError, setRefreshError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [query, setQuery] = React.useState("");
  const [addOpen, setAddOpen] = React.useState(false);
  const [announcement, setAnnouncement] = React.useState("");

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
        port.listPlugins(),
        port.listDevices(),
        port.listAgents(),
      ]);
      if (seq !== loadSeqRef.current) return;
      hasLoadedRef.current = true;
      setPlugins(list);
      setDevices(devs);
      setAgents(ags);
      setLoadError(null);
      setRefreshError(null);
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      const info = extractErrorInfo(err);
      if (hasLoadedRef.current) {
        setRefreshError(info);
      } else {
        setLoadError(info);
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

  const filteredPlugins = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return plugins;
    return plugins.filter((p) => {
      const hay = `${p.name} ${p.key} ${p.description ?? ""}`.toLowerCase();
      return hay.includes(q);
    });
  }, [plugins, query]);

  const selectedPlugin = React.useMemo(
    () =>
      selected && selected !== "market"
        ? (plugins.find((p) => p.syncId === selected) ?? null)
        : null,
    [plugins, selected],
  );

  const handlePluginChanged = React.useCallback(
    (updated: PluginView, message?: string) => {
      setPlugins((prev) =>
        prev.map((p) => (p.syncId === updated.syncId ? updated : p)),
      );
      if (message) setAnnouncement(message);
    },
    [],
  );

  const handleAccountRetried = React.useCallback(
    (previousSyncId: string, updated: PluginView) => {
      // 账号里已有同一个插件时，这台设备上的那一份会并进去，改用账号里的标识。
      setPlugins((prev) =>
        prev.map((p) => (p.syncId === previousSyncId ? updated : p)),
      );
      if (updated.syncId !== previousSyncId) onSelect(updated.syncId);
      if (!updated.deviceOnlyReason) {
        setAnnouncement(
          t("plugins.announcements.joinedAccount", { name: updated.name }),
        );
      }
      void loadAll();
    },
    [loadAll, onSelect, t],
  );

  const handleAdded = React.useCallback(
    (created: PluginView) => {
      setPlugins((prev) => {
        const exists = prev.some((p) => p.syncId === created.syncId);
        return exists
          ? prev.map((p) => (p.syncId === created.syncId ? created : p))
          : [created, ...prev];
      });
      setAnnouncement(
        t("plugins.announcements.installed", { name: created.name }),
      );
      onSelect(created.syncId);
      void loadAll();
    },
    [loadAll, onSelect, t],
  );

  const handleUninstalled = React.useCallback(
    (syncId: string, name: string) => {
      const nextSelected =
        plugins.find((p) => p.syncId !== syncId)?.syncId ?? null;
      setPlugins((prev) => prev.filter((p) => p.syncId !== syncId));
      onSelect(nextSelected);
      setAnnouncement(t("plugins.announcements.uninstalled", { name }));
    },
    [onSelect, plugins, t],
  );

  const showingDetail = selected !== null;
  const loadFailure = usePluginLoadFailure(loadError);
  const headerSlot = usePageHeaderSlot();
  const touch = useTouch();
  const addButton = headerSlot ? (
    <PageHeaderAction
      aria-label={t("plugins.add.title")}
      onClick={() => setAddOpen(true)}
    >
      <Plus aria-hidden="true" />
    </PageHeaderAction>
  ) : (
    <Button
      type="button"
      size="icon"
      variant="ghost"
      className="size-6"
      aria-label={t("plugins.add.title")}
      onClick={() => setAddOpen(true)}
    >
      <Plus className="size-3.5" aria-hidden="true" />
    </Button>
  );

  return (
    <div
      className={cn("flex h-full min-h-0 min-w-0 flex-1 bg-chrome", className)}
    >
      <div className="sr-only" role="status" aria-live="polite">
        {announcement}
      </div>

      <aside
        className={cn(
          "flex w-full shrink-0 flex-col bg-chrome md:w-64",
          // 单栏时它就是整页：与页头、其它手机页同一张白底。
          headerSlot && "bg-sheet",
          showingDetail && "max-md:hidden",
        )}
      >
        {headerSlot && !showingDetail
          ? headerSlot({ title: t("plugins.title"), actions: addButton })
          : null}
        <div
          className={cn(
            "flex flex-col gap-2.5",
            headerSlot ? "px-4 pt-2 pb-1" : "p-3.5",
          )}
        >
          {headerSlot ? null : (
            <div className="flex items-center gap-2">
              <span className="text-sm font-semibold text-foreground">
                {t("plugins.title")}
              </span>
              <span className="font-mono text-2xs text-muted-foreground">
                {plugins.length}
              </span>
              <span className="flex-1" />
              {addButton}
            </div>
          )}
          <SearchInput
            value={query}
            onChange={setQuery}
            size={headerSlot ? "md" : "sm"}
            placeholder={t("plugins.searchPlaceholder")}
            aria-label={t("plugins.searchPlaceholder")}
          />
        </div>

        <nav
          aria-label={t("plugins.title")}
          className={cn(
            "flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto",
            // 行自带 10px 内边距，合起来正文落在 16px。
            headerSlot ? "px-1.5 py-1" : "p-2",
          )}
        >
          <button
            type="button"
            onClick={() => onSelect("market")}
            aria-current={selected === "market" ? "true" : undefined}
            className={cn(
              touch && "min-h-11",
              "mb-2 flex h-9 w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 text-left text-xs font-semibold text-foreground transition-colors focus-visible:focus-outline",
              headerSlot && "gap-3 text-sm",
              selected === "market" ? "bg-raised" : "hover:bg-field-fill-hover",
            )}
          >
            <Store
              className={cn(
                "size-4 shrink-0 text-muted-foreground",
                headerSlot && "mx-2 size-5",
              )}
              aria-hidden="true"
            />
            <span className="truncate">{t("market.title")}</span>
          </button>

          {loading ? (
            <div aria-busy="true" className="flex flex-col gap-1.5 px-1">
              {Array.from({ length: 4 }).map((_, idx) => (
                <div
                  key={idx}
                  className="flex items-center gap-2.5 rounded-md px-2 py-2"
                >
                  <Skeleton className="size-6 shrink-0 rounded-md" />
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <Skeleton className="h-3 w-24" />
                    <Skeleton className="h-2.5 w-16" />
                  </div>
                </div>
              ))}
            </div>
          ) : loadError ? (
            // 宽屏两栏时右侧会说，这里只在窄屏单栏时露出。
            showingDetail ? null : (
              <LoadFailure
                title={t("plugins.loadFailed")}
                {...loadFailure}
                onRetry={() => void loadAll()}
                className="md:hidden"
              />
            )
          ) : filteredPlugins.length === 0 ? (
            <p className="px-2.5 py-4 text-xs text-muted-foreground">
              {query.trim()
                ? t("plugins.emptySearch", { query: query.trim() })
                : t("plugins.sidebarEmpty")}
            </p>
          ) : (
            filteredPlugins.map((plugin) => {
              const isSelected = selected === plugin.syncId;
              const summary = summarizePluginRow(plugin, agents, t);
              return (
                <button
                  key={plugin.syncId}
                  type="button"
                  onClick={() => onSelect(plugin.syncId)}
                  aria-current={isSelected ? "true" : undefined}
                  className={cn(
                    "flex w-full cursor-pointer items-center gap-2.5 rounded-md px-2.5 py-2 text-left transition-colors focus-visible:focus-outline",
                    headerSlot && "min-h-14 gap-3",
                    isSelected ? "bg-raised" : "hover:bg-field-fill-hover",
                  )}
                >
                  <PluginIcon
                    name={plugin.name}
                    seed={plugin.key}
                    icon={plugin.icon}
                    size={headerSlot ? "md" : "sm"}
                  />
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span
                      className={cn(
                        "truncate font-semibold",
                        headerSlot ? "text-sm" : "text-xs",
                        plugin.enabled
                          ? "text-foreground"
                          : "text-muted-foreground",
                      )}
                    >
                      {plugin.name}
                    </span>
                    <span
                      className={cn(
                        "truncate text-muted-foreground",
                        headerSlot ? "text-xs" : "text-3xs",
                      )}
                    >
                      {summary.subtitle}
                    </span>
                  </span>
                  {summary.mark ? <StatusMark state={summary.mark} /> : null}
                </button>
              );
            })
          )}
        </nav>
      </aside>

      <main
        className={cn(
          "flex min-h-0 min-w-0 flex-1 flex-col bg-sheet",
          !showingDetail && "max-md:hidden",
        )}
      >
        {/* 插件详情与市场自己带页头；还没有详情可画时也要有名字和返回。 */}
        {headerSlot &&
        showingDetail &&
        selected !== "market" &&
        (loading || loadError || !selectedPlugin)
          ? headerSlot({
              title: t("plugins.title"),
              onBack: () => onSelect(null),
            })
          : null}
        {refreshError && selected !== "market" ? (
          <div
            role="alert"
            className="flex flex-wrap items-center justify-between gap-2 bg-destructive-soft px-4 py-2 text-destructive-text"
          >
            <PluginErrorText
              code={refreshError.code}
              raw={refreshError.raw}
              inline
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 shrink-0 text-xs"
              onClick={() => void loadAll()}
            >
              {t("plugins.actions.retry")}
            </Button>
          </div>
        ) : null}

        {selected === "market" ? (
          <MarketView
            port={port}
            initialKind={initialMarketKind}
            selectedItemId={selectedMarketItemId}
            onSelectItem={onSelectMarketItem}
            refreshKey={refreshKey}
            onBackToList={() => onSelect(null)}
            onOpenPlugin={(syncId) => {
              void loadAll();
              onSelect(syncId);
            }}
            onOpenApp={onOpenApp}
          />
        ) : loading ? (
          <div
            aria-busy="true"
            className="mx-auto flex w-full max-w-[780px] flex-col gap-5 px-6 py-5"
          >
            <div className="flex items-center gap-3">
              <Skeleton className="size-8 rounded-lg" />
              <div className="flex flex-col gap-1.5">
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-3 w-48" />
              </div>
            </div>
            <Skeleton className="h-8 w-64 rounded-md" />
            <Skeleton className="h-32 w-full rounded-lg" />
          </div>
        ) : loadError ? (
          <LoadFailure
            title={t("plugins.loadFailed")}
            {...loadFailure}
            onRetry={() => void loadAll()}
          />
        ) : selectedPlugin ? (
          <PluginDetail
            plugin={selectedPlugin}
            devices={devices}
            agents={agents}
            port={port}
            onBack={() => onSelect(null)}
            onPluginChanged={handlePluginChanged}
            onReload={() => void loadAll()}
            onAccountRetried={(updated) =>
              handleAccountRetried(selectedPlugin.syncId, updated)
            }
            onUninstalled={() =>
              handleUninstalled(selectedPlugin.syncId, selectedPlugin.name)
            }
          />
        ) : plugins.length === 0 ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-4 px-6 py-16 text-center">
            <Puzzle
              className="size-8 text-muted-foreground"
              aria-hidden="true"
            />
            <div className="flex flex-col gap-1">
              <h2 className="text-sm font-semibold text-foreground">
                {t("plugins.empty.title")}
              </h2>
              <p className="text-xs text-muted-foreground">
                {t("plugins.empty.description")}
              </p>
            </div>
            <div className="flex items-center gap-2">
              <Button
                type="button"
                size="sm"
                onClick={() => onSelect("market")}
              >
                {t("plugins.empty.browseMarket")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => setAddOpen(true)}
              >
                {t("plugins.empty.addManually")}
              </Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-16 text-center text-xs text-muted-foreground">
            <p>{t("plugins.selectPrompt")}</p>
            <div className="flex items-center gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => onSelect("market")}
              >
                {t("plugins.empty.browseMarket")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() => setAddOpen(true)}
              >
                {t("plugins.empty.addManually")}
              </Button>
            </div>
          </div>
        )}
      </main>

      <AddPluginDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        devices={devices}
        port={port}
        onAdded={handleAdded}
      />
    </div>
  );
}
