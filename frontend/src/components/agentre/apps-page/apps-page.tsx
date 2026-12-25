import * as React from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate, useParams } from "react-router-dom";

import {
  AppsView,
  Button,
  decodeProgramAppId,
  useUiTranslation,
  type AppView,
  type AppsPort,
} from "@agentre-hub/agentre-ui";

import { appDetailPath, appsPath } from "@/lib/app-routing";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";
import { readAppTab } from "./apps-page-link";
import { createDesktopAppsPort } from "./apps-port-desktop";
import { EmbeddedAppFrame } from "./embedded-app-frame";

// 与 internal/service/app_svc.AppsChangedEvent 同名。
const APPS_CHANGED_EVENT = "apps:changed";

/**
 * 桌面端「应用」页宿主：
 * - 路由 `/apps` 展示应用列表，`/apps/:appId` 展示应用详情；
 * - 订阅 Wails `apps:changed` 并合并高频刷新（最多 1 个在途 + 1 个排队），丢弃过期响应；
 * - 深链指向不存在的应用时回落到列表态并展示共享未找到提示；
 * - 网页应用由共享 AppDetail 内的 SandboxFrame 渲染，程序应用经 EmbeddedAppFrame 挂本机/转发地址。
 */
export function AppsPage() {
  const { t } = useTranslation();
  const { t: uiT } = useUiTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const params = useParams<{ appId?: string }>();
  const [refreshKey, setRefreshKey] = React.useState(0);
  const [dismissedLocationKey, setDismissedLocationKey] = React.useState<
    string | null
  >(null);
  const [knownApps, setKnownApps] = React.useState<readonly AppView[] | null>(
    null,
  );

  const notFoundFromRoute =
    typeof location.state === "object" &&
    location.state !== null &&
    "appNotFound" in location.state &&
    Boolean((location.state as { appNotFound?: unknown }).appNotFound);
  const notFoundNotice =
    notFoundFromRoute && dismissedLocationKey !== location.key;

  const requestedAppId = React.useMemo(() => {
    const raw = params.appId?.trim();
    if (!raw) return null;
    try {
      return decodeURIComponent(raw);
    } catch {
      return raw;
    }
  }, [params.appId]);

  const resolvedSelectedId = React.useMemo(() => {
    if (!requestedAppId) return null;
    if (!knownApps) return requestedAppId;
    if (knownApps.some((a) => a.id === requestedAppId)) return requestedAppId;

    // 市场安装或外部入口带 `<deviceFp>::<rawId>` 指向本机程序应用时，对齐到本机纯 id。
    const dec = decodeProgramAppId(requestedAppId);
    if (dec) {
      const matched = knownApps.find((a) => {
        if (a.kind !== "program") return false;
        const itemRawId = decodeProgramAppId(a.id)?.rawAppId ?? a.id;
        return (
          itemRawId === dec.rawAppId &&
          a.deviceFingerprint === dec.deviceFingerprint
        );
      });
      if (matched) return matched.id;
      return requestedAppId;
    }

    // 仅带原始 rawId 且在当前设备集合中唯一命中某台远端设备时，自动对齐到组合键。
    const rawMatches = knownApps.filter((a) => {
      const itemDec = decodeProgramAppId(a.id);
      return itemDec?.rawAppId === requestedAppId;
    });
    if (rawMatches.length === 1) return rawMatches[0].id;
    return requestedAppId;
  }, [requestedAppId, knownApps]);

  // 合并高频后台刷新（如应用启停/多端同步突发事件）：同时最多 1 个在途 + 1 个排队。
  const refreshInFlightRef = React.useRef(false);
  const refreshQueuedRef = React.useRef(false);
  const unmountedRef = React.useRef(false);
  const listSeqRef = React.useRef(0);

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

  React.useEffect(() => {
    const off = EventsOn(APPS_CHANGED_EVENT, triggerRefresh);
    return () => {
      if (typeof off === "function") off();
    };
  }, [triggerRefresh]);

  const basePort = React.useMemo(
    () => createDesktopAppsPort({ navigate }),
    [navigate],
  );

  // 包一层只追踪列表刷新状态与已知应用集合，供合并刷新、防过期覆盖与深链失效判定使用。
  const port = React.useMemo<AppsPort>(
    () => ({
      ...basePort,
      async listApps() {
        const seq = ++listSeqRef.current;
        refreshInFlightRef.current = true;
        try {
          const list = await basePort.listApps();
          if (!unmountedRef.current && seq === listSeqRef.current) {
            setKnownApps(list);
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
      async registerDirectoryApp(input) {
        const created = await basePort.registerDirectoryApp!(input);
        if (!unmountedRef.current) {
          setKnownApps((prev) =>
            prev
              ? [created, ...prev.filter((item) => item.id !== created.id)]
              : [created],
          );
        }
        return created;
      },
      async deleteApp(id) {
        await basePort.deleteApp(id);
        if (!unmountedRef.current) {
          setKnownApps((prev) =>
            prev ? prev.filter((item) => item.id !== id) : prev,
          );
        }
      },
    }),
    [basePort],
  );

  React.useEffect(() => {
    if (!requestedAppId || knownApps === null) return;
    if (knownApps.some((a) => a.id === resolvedSelectedId)) return;
    navigate(appsPath, { replace: true, state: { appNotFound: true } });
  }, [requestedAppId, resolvedSelectedId, knownApps, navigate]);

  const handleSelect = React.useCallback(
    (appId: string | null) => {
      navigate(appId ? appDetailPath(appId) : appsPath);
    },
    [navigate],
  );

  const renderProgramApp = React.useCallback(
    (app: AppView) => (
      <EmbeddedAppFrame
        app={app}
        onOpenExternal={(url) => port.openExternalUrl?.(url)}
      />
    ),
    [port],
  );

  return (
    <div className="content-sheet flex min-h-0 min-w-0 flex-1 flex-col">
      {notFoundNotice ? (
        <div
          role="alert"
          className="flex shrink-0 items-center justify-between gap-3 bg-status-waiting-bg px-4 py-2 text-xs text-status-waiting-text"
        >
          <span>{uiT("apps.notFound")}</span>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-7 shrink-0 text-xs"
            onClick={() => setDismissedLocationKey(location.key)}
          >
            {t("common.close")}
          </Button>
        </div>
      ) : null}
      <AppsView
        port={port}
        selected={resolvedSelectedId}
        onSelect={handleSelect}
        initialTab={readAppTab(location.state)}
        renderApp={renderProgramApp}
        refreshKey={refreshKey}
      />
    </div>
  );
}
