import * as React from "react";
import {
  CircleAlert,
  CirclePlay,
  Download,
  ExternalLink,
  KeyRound,
  ServerOff,
  Unplug,
} from "lucide-react";

import { AppOutputTab } from "../apps/app-output-tab";
import {
  APP_PANEL_PERMISSIONS,
  type AppControlAction,
  type AppView,
} from "../apps/types";
import { WebAppPage } from "../apps/web-app-page";
import { useUiTranslation } from "../i18n";
import { installJobs } from "../market/install-jobs";
import { MarketInstallConfirmDialog } from "../market/market-install-confirm-dialog";
import type { MarketCatalogItemView, PluginsPort } from "../plugins/types";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellHeader,
} from "../ui/dialog-shell";

import { AppFrame, OpenExternalButton, errorText } from "./app-frame";
import { PanelNotice, PanelProgress, useSlow } from "./panel-notice";
import {
  appCopies,
  appPanelStatus,
  isFromMarket,
  resolveAppPanelTarget,
  type AppPanelDevice,
  type AppPanelTarget,
} from "./panel-status";
import {
  appPanelKey,
  programAppKey,
  useAppPanelsState,
  type AppPanels,
} from "./store";

export type AppPanelProps = {
  panels: AppPanels;
  /** 见 appPanelKey。 */
  appKey: string;
  /** 看哪台设备上的那一份；网页应用不分设备，为 null。 */
  device: AppPanelDevice | null;
  /** 这份内容的常驻 key，重新加载按它记。 */
  contentKey: string;
  /** 把面板固定到这台设备。 */
  onUseDevice: (fingerprint: string) => void;
  /** 去填写这个应用的设置。 */
  onOpenSettings: (app: AppView) => void;
};

/**
 * 对话右侧的一个应用。它渲染在常驻层里，读不到对话页的 context，要用的都从 props 来；清单
 * 自己订阅，离开画面期间也照常更新。
 */
export function AppPanel(props: AppPanelProps) {
  const { panels, appKey, device } = props;
  React.useEffect(() => panels.watch(), [panels]);
  const apps = useAppPanelsState(panels, (s) => s.apps);
  const copies = React.useMemo(() => appCopies(apps, appKey), [apps, appKey]);
  if (copies.length === 0) return null;
  return device === null ? (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <WebAppPage
        app={copies[0]}
        allow={frameAllow(copies[0])}
        openExternalUrl={panels.port.openExternalUrl}
      />
    </div>
  ) : (
    <ProgramPanel {...props} device={device} copies={copies} />
  );
}

function ProgramPanel({
  panels,
  copies,
  device,
  contentKey,
  onUseDevice,
  onOpenSettings,
}: AppPanelProps & { device: AppPanelDevice; copies: readonly AppView[] }) {
  const { t } = useUiTranslation();
  const { port } = panels;
  const devices = useAppPanelsState(panels, (s) => s.devices);
  const reloadKey = useAppPanelsState(panels, (s) => s.reloads[contentKey]);
  const target = resolveAppPanelTarget(copies, devices, device);
  const status = appPanelStatus(target, port.hosting);

  // 设备只是一时连不上时页面留着，回来接着用；停止、重启之后是另一个进程，要重新打开。
  const [framed, setFramed] = React.useState(false);
  const keepFrame =
    status.kind === "running" || (status.kind === "offline" && framed);
  if (keepFrame !== framed) setFramed(keepFrame);

  const [starting, setStarting] = React.useState(false);
  const [error, setError] = React.useState("");
  const [logOpen, setLogOpen] = React.useState(false);
  const busy = starting || status.kind === "starting";
  const slow = useSlow(busy);

  const control = async (app: AppView, action: AppControlAction) => {
    setStarting(true);
    setError("");
    try {
      await panels.control(app, action);
    } catch (err) {
      setError(errorText(err, t));
    } finally {
      setStarting(false);
    }
  };
  const retry = (
    <Button
      type="button"
      size="sm"
      variant="outline"
      onClick={() => {
        setStarting(false);
        void panels.refresh();
      }}
    >
      {t("apps.actions.retry")}
    </Button>
  );

  const notice = () => {
    switch (status.kind) {
      case "running":
        return null;
      case "forwardingDisabled":
        return (
          <PanelNotice
            icon={Unplug}
            message={
              port.openForwardingSettings
                ? t("appPanels.forwardingDisabled")
                : t("appPanels.forwardingDisabledAskAdmin")
            }
          >
            {port.openForwardingSettings ? (
              <Button
                type="button"
                size="sm"
                onClick={port.openForwardingSettings}
              >
                {t("appPanels.goToSettings")}
              </Button>
            ) : null}
          </PanelNotice>
        );
      case "offline":
        return (
          <PanelNotice
            icon={ServerOff}
            message={t("appPanels.offline", { device: target.name })}
          >
            {retry}
          </PanelNotice>
        );
      case "notInstalled":
        return (
          <NotInstalled
            panels={panels}
            copies={copies}
            target={target}
            onUseDevice={onUseDevice}
          />
        );
      case "crossSite":
        return (
          <PanelNotice icon={ExternalLink} message={t("appPanels.crossSite")}>
            <OpenExternalButton app={status.app} port={port} />
          </PanelNotice>
        );
      case "needsConfig":
        return (
          <PanelNotice icon={KeyRound} message={missingText(status.app, t)}>
            <Button
              type="button"
              size="sm"
              onClick={() => onOpenSettings(status.app)}
            >
              {t("apps.actions.goToConfig")}
            </Button>
          </PanelNotice>
        );
      case "stopped":
        return (
          <PanelNotice
            icon={CirclePlay}
            alert={error !== ""}
            message={error || t("apps.view.notRunning")}
          >
            <Button
              type="button"
              size="sm"
              onClick={() => void control(status.app, "start")}
            >
              {t("apps.actions.start")}
            </Button>
          </PanelNotice>
        );
      case "failed":
        return (
          <PanelNotice
            icon={CircleAlert}
            alert
            message={error || errorText({ code: status.app.reasonCode }, t)}
          >
            <Button
              type="button"
              size="sm"
              onClick={() => void control(status.app, "restart")}
            >
              {t("apps.actions.retry")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => setLogOpen(true)}
            >
              {t("appPanels.viewLog")}
            </Button>
          </PanelNotice>
        );
    }
  };

  return (
    <>
      {busy ? (
        <PanelProgress message={t("appPanels.starting")}>
          {slow ? retry : null}
        </PanelProgress>
      ) : (
        notice()
      )}
      {keepFrame && target.app ? (
        <AppFrame
          variant="panel"
          app={target.app}
          port={port}
          title={`${target.app.name} · ${target.name}`}
          allow={frameAllow(target.app)}
          reloadKey={reloadKey}
          hidden={status.kind !== "running" || busy}
        />
      ) : null}
      {target.app ? (
        <DialogShell open={logOpen} onOpenChange={setLogOpen} size="lg">
          <DialogShellHeader
            title={`${target.app.name} · ${target.name}`}
            onClose={() => setLogOpen(false)}
          />
          <DialogShellBody>
            <AppOutputTab app={target.app} port={port} active={logOpen} />
          </DialogShellBody>
        </DialogShell>
      ) : null}
    </>
  );
}

function NotInstalled({
  panels,
  copies,
  target,
  onUseDevice,
}: {
  panels: AppPanels;
  copies: readonly AppView[];
  target: AppPanelTarget;
  onUseDevice: (fingerprint: string) => void;
}) {
  const { t } = useUiTranslation();
  const { market } = panels.port;
  const [item, setItem] = React.useState<MarketCatalogItemView | null>(null);
  const [error, setError] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const { fingerprint, name } = target;
  const onlyTarget = React.useMemo(
    () => [{ fingerprint, name, online: true }],
    [fingerprint, name],
  );
  React.useEffect(
    () => installJobs.onSettled(() => void panels.refresh()),
    [panels],
  );
  const installed = copies[0];
  const names = { app: installed.name, device: name };

  const findInMarket = async (from: PluginsPort) => {
    setBusy(true);
    setError("");
    try {
      const { items } = await from.getCatalog();
      const same = items.filter(
        (i) =>
          i.kind === "app" &&
          i.appKind !== "web" &&
          programAppKey(i.key) === appPanelKey(installed),
      );
      const url = installed.source.url;
      const found =
        same.find((i) => url && i.sourceSpec.url === url) ?? same[0];
      if (found) setItem(found);
      else setError(t("appPanels.notInMarket", names));
    } catch (err) {
      setError(errorText(err, t));
    } finally {
      setBusy(false);
    }
  };

  return (
    <PanelNotice
      icon={Download}
      alert={error !== ""}
      message={error || t("appPanels.notInstalled", names)}
    >
      {market && isFromMarket(copies) ? (
        <Button
          type="button"
          size="sm"
          disabled={busy}
          onClick={() => void findInMarket(market)}
        >
          {t("plugins.actions.install")}
        </Button>
      ) : (
        <Button
          type="button"
          size="sm"
          onClick={() => onUseDevice(installed.deviceFingerprint ?? "")}
        >
          {t("appPanels.useDevice", { device: installed.deviceName })}
        </Button>
      )}
      {market ? (
        <MarketInstallConfirmDialog
          open={item !== null}
          onOpenChange={(open) => {
            if (!open) setItem(null);
          }}
          item={item}
          devices={onlyTarget}
          port={market}
        />
      ) : null}
    </PanelNotice>
  );
}

function missingText(
  app: AppView,
  t: (key: string, options?: Record<string, unknown>) => string,
): string {
  const items = (app.missingConfig ?? [])
    .filter(Boolean)
    .map((key) => app.configFields?.find((f) => f.key === key)?.title || key);
  return items.length > 0
    ? t("appPanels.needsConfig", {
        items: items.join(t("appPanels.listSeparator")),
      })
    : t("plugins.error.needsConfig");
}

/**
 * 应用声明的浏览器权限拼成 iframe 的 allow。只写权限名：默认只对 iframe 地址那个源有效，页面
 * 跳到别的站点就没有了。清单不是可信来源，词表之外的不放行。
 */
function frameAllow(app: AppView): string | undefined {
  const granted = APP_PANEL_PERMISSIONS.filter((p) =>
    app.panel?.permissions?.includes(p),
  );
  return granted.length > 0 ? granted.join("; ") : undefined;
}
