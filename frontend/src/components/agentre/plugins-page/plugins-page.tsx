/**
 * 桌面端插件页（含市场）：承载共享 `PluginsView` / `MarketView`。
 *
 * - 路由 `/plugins`、`/plugins/:pluginSyncId`、`/plugins?view=market(&item=<id>)` 共用同一实例，
 *   切换插件或市场详情时不卸载重拉；
 * - 订阅 Wails `plugins:changed` 事件，按「最多 1 个在途 + 1 个排队」合并高频刷新，
 *   并按请求序号丢弃过期响应，避免后台抖动把新数据覆盖回旧数据；
 * - 深链（如会话内 `plugin_notice` 的 `openPluginSettings`）指向不存在或已卸载的插件时，
 *   自动回落到 `/plugins` 列表态并展示可关闭提示条。
 */

import * as React from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate, useParams } from "react-router-dom";
import {
  Button,
  PluginsView,
  type PluginsPort,
  type PluginsSelection,
} from "@agentre-hub/agentre-ui";

import {
  parsePluginMarketSelection,
  pluginMarketPath,
  pluginSettingsPath,
  pluginsPath,
} from "@/lib/app-routing";

import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import { createDesktopAppsPort } from "../apps-page/apps-port-desktop";
import { createDesktopPluginsPort } from "./plugins-port-desktop";

const PLUGINS_CHANGED_EVENT = "plugins:changed";

export function PluginsPage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const { pluginSyncId } = useParams<{ pluginSyncId?: string }>();

  const [refreshKey, setRefreshKey] = React.useState(0);
  const [dismissedLocationKey, setDismissedLocationKey] = React.useState<
    string | null
  >(null);
  const [knownPluginIds, setKnownPluginIds] =
    React.useState<ReadonlySet<string> | null>(null);

  const notFoundFromRoute =
    typeof location.state === "object" &&
    location.state !== null &&
    "pluginNotFound" in location.state &&
    Boolean((location.state as { pluginNotFound?: unknown }).pluginNotFound);
  const notFoundNotice =
    notFoundFromRoute && dismissedLocationKey !== location.key;

  const requestedSyncId = pluginSyncId?.trim() || null;
  const marketSelection = parsePluginMarketSelection(location.search);

  const selected: PluginsSelection = requestedSyncId
    ? requestedSyncId
    : marketSelection.isMarket
      ? "market"
      : null;

  const selectedMarketItemId =
    selected === "market" ? marketSelection.itemId : null;

  const handleOpenApp = React.useCallback(
    (appId: string) => {
      if (!appId) return;
      navigate(`/apps/${encodeURIComponent(appId)}`);
    },
    [navigate],
  );

  const basePort = React.useMemo(
    () =>
      createDesktopPluginsPort({
        onOpenApp: handleOpenApp,
        listApps: createDesktopAppsPort({ navigate }).listApps,
      }),
    [handleOpenApp, navigate],
  );

  // 合并高频后台刷新：同时最多 1 个在途 + 1 个排队；并用递增序号拦截晚到的旧响应。
  const refreshInFlightRef = React.useRef(false);
  const refreshQueuedRef = React.useRef(false);
  const listSeqRef = React.useRef(0);
  const unmountedRef = React.useRef(false);

  React.useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
    };
  }, []);

  const triggerRefresh = React.useCallback(() => {
    if (unmountedRef.current) return;
    if (refreshInFlightRef.current) {
      refreshQueuedRef.current = true;
      return;
    }
    refreshInFlightRef.current = true;
    setRefreshKey((k) => k + 1);
  }, []);

  const port = React.useMemo<PluginsPort>(
    () => ({
      ...basePort,
      async listPlugins() {
        const seq = ++listSeqRef.current;
        refreshInFlightRef.current = true;
        try {
          const list = await basePort.listPlugins();
          // 仅采纳最新序号且非即将立刻重刷的快照，避免过期响应误判深链失效。
          if (
            !unmountedRef.current &&
            seq === listSeqRef.current &&
            !refreshQueuedRef.current
          ) {
            setKnownPluginIds(new Set(list.map((item) => item.syncId)));
          }
          return list;
        } finally {
          if (seq === listSeqRef.current) {
            if (!unmountedRef.current && refreshQueuedRef.current) {
              refreshQueuedRef.current = false;
              setRefreshKey((k) => k + 1);
            } else {
              refreshInFlightRef.current = false;
            }
          }
        }
      },
      async addPlugin(input) {
        const created = await basePort.addPlugin(input);
        if (!unmountedRef.current) {
          setKnownPluginIds((prev) => {
            const next = new Set(prev ?? []);
            next.add(created.syncId);
            return next;
          });
        }
        return created;
      },
      async installFromMarket(input) {
        const res = await basePort.installFromMarket(input);
        if (res.syncId && !unmountedRef.current) {
          const createdId = res.syncId;
          setKnownPluginIds((prev) => {
            const next = new Set(prev ?? []);
            next.add(createdId);
            return next;
          });
        }
        return res;
      },
    }),
    [basePort],
  );

  React.useEffect(() => {
    if (
      requestedSyncId &&
      knownPluginIds !== null &&
      !knownPluginIds.has(requestedSyncId)
    ) {
      navigate(pluginsPath, { replace: true, state: { pluginNotFound: true } });
    }
  }, [requestedSyncId, knownPluginIds, navigate]);

  React.useEffect(() => {
    try {
      const off = EventsOn(PLUGINS_CHANGED_EVENT, triggerRefresh);
      return () => {
        if (typeof off === "function") off();
      };
    } catch {
      // 无 Wails runtime（例如脱离外壳的预览或单测）时跳过事件订阅。
      return undefined;
    }
  }, [triggerRefresh]);

  const handleSelect = React.useCallback(
    (next: PluginsSelection) => {
      if (next === "market") {
        navigate(pluginMarketPath());
        return;
      }
      if (next) {
        navigate(pluginSettingsPath(next));
        return;
      }
      navigate(pluginsPath);
    },
    [navigate],
  );

  const handleSelectMarketItem = React.useCallback(
    (itemId: string | null) => {
      navigate(pluginMarketPath(itemId ?? undefined));
    },
    [navigate],
  );

  return (
    <div
      data-testid="plugins-page"
      // 左列落在外框上，内容页只是右边那一块（与自动化、记忆同一种），它在共享视图里。
      className="flex h-full min-h-0 min-w-0 flex-1 flex-col [&>div>main]:content-sheet"
    >
      {notFoundNotice ? (
        <div
          role="alert"
          className="flex shrink-0 items-center justify-between gap-3 bg-status-waiting-bg px-4 py-2 text-xs text-status-waiting-text"
        >
          <span>{t("pluginsPage.notFoundBanner")}</span>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-7 shrink-0 text-xs"
            onClick={() => setDismissedLocationKey(location.key)}
          >
            {t("pluginsPage.dismissNotice")}
          </Button>
        </div>
      ) : null}
      <PluginsView
        port={port}
        selected={selected}
        onSelect={handleSelect}
        initialMarketKind={marketSelection.kind}
        selectedMarketItemId={selectedMarketItemId}
        onSelectMarketItem={handleSelectMarketItem}
        refreshKey={refreshKey}
        onOpenApp={handleOpenApp}
        className="min-h-0 flex-1"
      />
    </div>
  );
}
