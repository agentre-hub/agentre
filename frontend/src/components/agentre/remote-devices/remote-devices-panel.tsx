import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ArrowRight, CircleCheck, Plus, TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Alert,
  AlertDescription,
  AlertTitle,
  Badge,
  Button,
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogShellSubmit,
  DialogTitle,
  Input,
  Spinner,
} from "@agentre-hub/agentre-ui";
import { classifyAppError, type AppError } from "@/lib/app-error";

import { useDeviceFocusStore } from "../settings/device-focus";

import { AgentredOnboarding } from "./agentred-onboarding";
import { composeDeviceEntries } from "./device-entries";
import { DeviceList } from "./device-list";
import { hostOf } from "./format";
import { LoginDialog } from "./login-dialog";
import { RemovedDevices } from "./removed-devices";
import { FailureCallout } from "../failure-toast";
import { TLSTrustDialog } from "./tls-trust-dialog";
import { useLatestAgentredVersion } from "./use-latest-agentred-version";
import { useDevicePage } from "./use-device-page";
import {
  useRemoteDevices,
  type DeviceRowModel,
  type DeviceView,
} from "./use-remote-devices";
import { useServerLogin } from "./use-server-login";
import {
  syncVersionMismatchText,
  type SyncVersionMismatch,
} from "../sync/version-mismatch";

// 规格「界面与交互 › 登录」: entry point for the standard device-authorization
// flow, and the signed-in identity + sign-out affordance once connected. The
// remote devices panel is the natural host — it already renders the signedOut
// marker and claim guidance that this flow closes the loop on.
function AccountStatus({
  loading,
  loggedIn,
  serverOffline,
  syncVersionMismatch,
  serverURL,
  onSignIn,
  onSignOut,
}: {
  loading: boolean;
  loggedIn: boolean;
  serverOffline: boolean;
  syncVersionMismatch: SyncVersionMismatch | null;
  serverURL: string;
  onSignIn: () => void;
  onSignOut: () => void;
}) {
  const { t } = useTranslation();

  if (loading) return null;

  if (!loggedIn) {
    return (
      <Button variant="outline" onClick={onSignIn}>
        {t("remoteDevices.login.signIn")}
      </Button>
    );
  }

  return (
    <div className="flex flex-col items-end gap-1">
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <span>
          {t("remoteDevices.login.status.signedIn", {
            server: hostOf(serverURL),
          })}
        </span>
        {/* 服务端够不着:登录还在,后端在退避重试。说清是服务端的事,别让用户去重登。
            版本不一致不是断网,此时只展示两端版本,不摆「连不上」。 */}
        {serverOffline && !syncVersionMismatch && (
          <Badge
            variant="outline"
            className="text-status-waiting-text"
            title={t("remoteDevices.login.status.serverOfflineHint")}
          >
            {t("remoteDevices.login.status.serverOffline")}
          </Badge>
        )}
        <Button variant="ghost" size="sm" onClick={onSignOut}>
          {t("remoteDevices.login.actions.signOut")}
        </Button>
      </div>
      {syncVersionMismatch ? (
        <p className="max-w-md text-right text-xs leading-relaxed text-status-waiting-text">
          {syncVersionMismatchText(syncVersionMismatch, t)}
        </p>
      ) : null}
    </div>
  );
}

/**
 * 确认类弹窗的一次写入（B4）：进行中确认键为进行态、窗关不掉；成功才关窗；失败留窗，
 * 在窗里说事实。`run` 返回是否成功，成功后的关窗由调用方做。
 */
function useDialogWrite() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<AppError | null>(null);
  const run = async (write: () => Promise<void>): Promise<boolean> => {
    if (busy) return false;
    setError(null);
    setBusy(true);
    try {
      await write();
      return true;
    } catch (e) {
      setError(classifyAppError(e));
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, error, run, clearError: () => setError(null) };
}

export type RemoteDevicesPanelProps = {
  onOpenEngineProfiles?: () => void;
};

export function RemoteDevicesPanel({
  onOpenEngineProfiles = () => {},
}: RemoteDevicesPanelProps) {
  const { t } = useTranslation();
  const {
    devices,
    removedDevices,
    accountDevices,
    loadState,
    add,
    remove,
    restore,
    updateTLS,
    rename,
    refresh,
    reload,
  } = useRemoteDevices();
  const serverLogin = useServerLogin();
  // 「最新版是哪一个」只有一个来源:桌面端自己那套更新检查(见 hook 注释)。
  const latestVersion = useLatestAgentredVersion();
  const [now, setNow] = useState(() => Date.now());
  const [guideRequested, setGuideRequested] = useState(false);
  const [showBackendGuide, setShowBackendGuide] = useState(false);
  const [loginOpen, setLoginOpen] = useState(false);
  // 改 TLS / 删配对都作用在 LAN 配对行上,这两个对话框拿的就是那一行。
  const [editTLSFor, setEditTLSFor] = useState<DeviceView | null>(null);
  const [removeFor, setRemoveFor] = useState<DeviceView | null>(null);
  const [renameFor, setRenameFor] = useState<{
    id: number;
    draft: string;
  } | null>(null);
  // 解除配对没能连上那台 agentred 时,记下它的名字,在页上说清它那边还留着配对。
  const [stillPairedName, setStillPairedName] = useState<string | null>(null);
  const removeWrite = useDialogWrite();
  const renameWrite = useDialogWrite();
  const openRemove = (device: DeviceView) => {
    removeWrite.clearError();
    setRemoveFor(device);
  };
  const closeRemove = () => {
    if (!removeWrite.busy) setRemoveFor(null);
  };
  const openRename = (id: number, draft: string) => {
    renameWrite.clearError();
    setRenameFor({ id, draft });
  };
  const closeRename = () => {
    if (!renameWrite.busy) setRenameFor(null);
  };
  const confirmRemove = async () => {
    if (!removeFor) return;
    const { id, name } = removeFor;
    const removed = await removeWrite.run(async () => {
      const { agentredStillPaired } = await remove(id);
      setStillPairedName(agentredStillPaired ? name : null);
    });
    if (removed) setRemoveFor(null);
  };
  const confirmRename = async () => {
    if (!renameFor) return;
    const { id } = renameFor;
    const name = renameFor.draft.trim();
    if (!name) return;
    if (await renameWrite.run(() => rename(id, name))) setRenameFor(null);
  };

  useEffect(() => {
    const t = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(t);
  }, []);

  // 设备页的另一半：账号设备顺序、本机优先开关、各设备上报的情况。配对或收编出新设备
  // 时（行集合变了）顺序与情况跟着重读——新配对的设备追加在顺序末尾。
  const page = useDevicePage();
  const { reload: reloadPage } = page;
  const rowKeys = devices.map((d) => d.key).join(",");
  useEffect(() => {
    if (loadState === "ready") void reloadPage();
  }, [rowKeys, loadState, reloadPage]);

  const entries = useMemo(
    () =>
      composeDeviceEntries({
        prefs: page.prefs,
        rows: devices,
        account: { known: true, devices: accountDevices ?? [] },
        facts: page.facts,
      }),
    [page.prefs, page.facts, devices, accountDevices],
  );

  const [expanded, setExpanded] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const setRowExpanded = useCallback((fingerprint: string, open: boolean) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (open) next.add(fingerprint);
      else next.delete(fingerprint);
      return next;
    });
  }, []);

  // 引擎配置编辑框「各设备上」点了一台：展开它并滚进视野。请求只取一次，等那台设备
  // 出现在列表里再取（配对行与顺序是分头到的）。
  const rowNodes = useRef(new Map<string, HTMLElement>());
  const registerRow = useCallback(
    (fingerprint: string, node: HTMLElement | null) => {
      if (!fingerprint) return;
      if (node) rowNodes.current.set(fingerprint, node);
      else rowNodes.current.delete(fingerprint);
    },
    [],
  );
  const focusRequest = useDeviceFocusStore((s) => s.fingerprint);
  useEffect(() => {
    if (!focusRequest || loadState !== "ready") return;
    if (!entries.some((e) => e.fingerprint === focusRequest)) return;
    const fingerprint = useDeviceFocusStore.getState().consume();
    if (!fingerprint) return;
    setRowExpanded(fingerprint, true);
    rowNodes.current.get(fingerprint)?.scrollIntoView?.({ block: "nearest" });
  }, [focusRequest, loadState, entries, setRowExpanded]);

  const onlineCount = devices.filter((d) => d.online).length;
  // 账号设备清单里的桌面端（R19）：不参与 LAN 配对行合并，单独作为可展开行。
  const desktopDevices = (accountDevices ?? []).filter(
    (d) => d.kind === "desktop",
  );
  // 决策 1:整页一行都没有时引导就是这一页(且无处可退,不给收起);只要页面上还有
  // 一行设备,它就默认收起,由页头那唯一一个入口召唤 —— 引导不自作主张展开。
  // 加载中/加载失败在下面提前返回,两种情况都到不了这里。
  //
  // 「有没有设备」要按整页算:账号清单里的桌面端(含本机自己那一行)也是实打实的
  // 一行。此前只数 LAN 配对行,于是登录后一屏桌面端行摆在那儿、引导却钉死在它们
  // 上面还收不起来。
  const hasDeviceRow = devices.length > 0 || desktopDevices.length > 0;
  const guideOpen = !hasDeviceRow || guideRequested;
  const reloadInBackground = () => {
    void reload().catch(() => {});
  };
  // 作用在 LAN 配对行上的那组动作；账号独有的行没有配对行，这组动作无处落脚。
  const actionsFor = (d: DeviceRowModel) => {
    // 用 const 接住,窄化才进得了下面那几个闭包。
    const lan = d.lan;
    if (!lan) return undefined;
    // 「刷新直连」与「TLS 信任」作用在**直连地址**上,不是在配对行上:账号
    // 收编来的行(IsRelayOnly)有配对行、url 却是空的,给了这两个动作等于让
    // 用户去刷新一条不存在的直连 —— 点下去只会拿到一个无意义的失败。
    const hasLanAddress = !!lan.url;
    return {
      onRefresh: hasLanAddress ? () => void refresh(lan.id) : undefined,
      onRename: () => openRename(lan.id, lan.name),
      onEditTLS: hasLanAddress ? () => setEditTLSFor(lan) : undefined,
      onRemove: () => openRemove(lan),
    };
  };

  if (loadState === "loading") {
    return (
      <div className="flex min-h-48 items-center justify-center">
        <Spinner
          className="size-5"
          aria-label={t("remoteDevices.load.loading")}
        />
      </div>
    );
  }

  if (loadState === "error") {
    return (
      <div
        role="alert"
        className="flex flex-col items-start gap-3 rounded-lg bg-destructive-soft p-4"
      >
        <div className="flex flex-col gap-1">
          <p className="font-medium text-destructive-text">
            {t("remoteDevices.load.errorTitle")}
          </p>
          <p className="text-sm text-muted-foreground">
            {t("remoteDevices.load.errorDescription")}
          </p>
        </div>
        <Button variant="outline" onClick={reloadInBackground}>
          {t("common.retry")}
        </Button>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      {/* 登录信息与添加按钮整组占右侧一行；标题那组窄到 16rem 还放不下，整组才换到下一行、
          仍靠右。按内容区宽度而不是窗口宽度，所以不用断点。 */}
      <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <div className="flex min-w-0 flex-1 basis-64 flex-col gap-1">
          <h1 className="text-2xl font-semibold">
            {t("remoteDevices.panel.title")}
          </h1>
          <p className="text-sm text-muted-foreground">
            {t("remoteDevices.panel.description")}
          </p>
          {devices.length > 0 ? (
            <p className="text-xs text-muted-foreground">
              {t("remoteDevices.panel.stats", {
                paired: devices.length,
                online: onlineCount,
              })}
            </p>
          ) : null}
        </div>
        <div className="ml-auto flex max-w-full flex-wrap items-center justify-end gap-2">
          <AccountStatus
            loading={serverLogin.loading}
            loggedIn={serverLogin.loggedIn}
            serverOffline={serverLogin.serverOffline}
            syncVersionMismatch={serverLogin.syncVersionMismatch}
            serverURL={serverLogin.state?.ServerURL ?? ""}
            onSignIn={() => setLoginOpen(true)}
            onSignOut={() => {
              // logout() 如实抛出 ServerLogout 的失败,而它已经在自己的 finally
              // 里把登录状态重读过了 —— 失败时账号仍是登录态,头部照实继续显示
              // 「已登录」。这里只负责让设备列表也跟着重读,并且不留下一个
              // unhandled rejection(过去 .then 链上没有任何 catch)。
              void serverLogin
                .logout()
                .catch(() => {})
                .finally(reloadInBackground);
            }}
          />
          {/* 引导开着时不渲染:这个按钮的唯一职责就是打开引导。 */}
          {guideOpen ? null : (
            <Button onClick={() => setGuideRequested(true)}>
              <Plus data-icon="inline-start" aria-hidden="true" />
              {t("remoteDevices.actions.addAgentred")}
            </Button>
          )}
        </div>
      </header>

      {guideOpen ? (
        <AgentredOnboarding
          onDismiss={hasDeviceRow ? () => setGuideRequested(false) : undefined}
          onSubmit={async (request) => {
            await add(request);
            setGuideRequested(false);
            // 决策 7:每一台配对成功都衔接到引擎配置,不只有第一台。
            setShowBackendGuide(true);
          }}
        />
      ) : null}

      {showBackendGuide ? (
        <Alert className="bg-primary-soft">
          <CircleCheck aria-hidden="true" />
          <AlertTitle>
            {t("remoteDevices.onboarding.complete.title")}
          </AlertTitle>
          <AlertDescription className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
            <span>{t("remoteDevices.onboarding.complete.description")}</span>
            <Button type="button" size="sm" onClick={onOpenEngineProfiles}>
              {t("remoteDevices.onboarding.complete.action")}
              <ArrowRight data-icon="inline-end" aria-hidden="true" />
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      {stillPairedName !== null ? (
        <Alert>
          <TriangleAlert aria-hidden="true" />
          <AlertDescription className="flex flex-col items-start justify-between gap-3 sm:flex-row sm:items-center">
            <span>
              {t("remoteDevices.actions.removeAgentredStillPaired", {
                name: stillPairedName,
              })}
            </span>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setStillPairedName(null)}
            >
              {t("common.close")}
            </Button>
          </AlertDescription>
        </Alert>
      ) : null}

      <DeviceList
        entries={entries}
        page={page}
        now={now}
        latestVersion={latestVersion}
        actionsFor={actionsFor}
        expanded={expanded}
        onExpandedChange={setRowExpanded}
        registerRow={registerRow}
      />

      <RemovedDevices devices={removedDevices} onRestore={restore} />

      <Dialog
        open={removeFor !== null}
        onOpenChange={(open) => {
          if (!open) closeRemove();
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>
              {t("remoteDevices.actions.removePairing")}
            </DialogTitle>
          </DialogHeader>
          <DialogBody className="flex flex-col gap-3">
            <p className="text-sm text-muted-foreground">
              {t(
                removeFor?.revokesOnRemove
                  ? "remoteDevices.actions.removeConfirm"
                  : "remoteDevices.actions.removeConfirmLocalOnly",
                { name: removeFor?.name ?? "" },
              )}
            </p>
            {removeWrite.error ? (
              <FailureCallout
                title={t("remoteDevices.actions.removeFailed")}
                err={removeWrite.error}
              />
            ) : null}
          </DialogBody>
          <DialogFooter>
            <Button
              variant="outline"
              size="sm"
              disabled={removeWrite.busy}
              onClick={closeRemove}
            >
              {t("common.cancel")}
            </Button>
            <DialogShellSubmit
              size="sm"
              variant="destructive"
              busy={removeWrite.busy}
              onClick={() => void confirmRemove()}
            >
              {t("remoteDevices.actions.removePairing")}
            </DialogShellSubmit>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog
        open={renameFor !== null}
        onOpenChange={(open) => {
          if (!open) closeRename();
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("remoteDevices.actions.rename")}</DialogTitle>
          </DialogHeader>
          <DialogBody className="flex flex-col gap-3">
            <form
              id="rename-device-form"
              onSubmit={(e) => {
                e.preventDefault();
                void confirmRename();
              }}
            >
              <Input
                autoFocus
                value={renameFor?.draft ?? ""}
                readOnly={renameWrite.busy}
                onChange={(e) =>
                  setRenameFor((prev) =>
                    prev ? { ...prev, draft: e.target.value } : prev,
                  )
                }
                placeholder={t("remoteDevices.actions.renamePrompt")}
                aria-label={t("remoteDevices.actions.renamePrompt")}
              />
            </form>
            {renameWrite.error ? (
              <FailureCallout
                title={t("remoteDevices.actions.renameFailed")}
                err={renameWrite.error}
              />
            ) : null}
          </DialogBody>
          <DialogFooter>
            <Button
              variant="outline"
              size="sm"
              disabled={renameWrite.busy}
              onClick={closeRename}
            >
              {t("common.cancel")}
            </Button>
            <DialogShellSubmit
              type="submit"
              form="rename-device-form"
              size="sm"
              busy={renameWrite.busy}
              disabled={!renameFor || renameFor.draft.trim().length === 0}
            >
              {t("common.save")}
            </DialogShellSubmit>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <TLSTrustDialog
        open={editTLSFor !== null}
        initialMode={editTLSFor?.tlsMode ?? "default"}
        initialPEM={editTLSFor?.tlsCertPEM ?? ""}
        onClose={() => setEditTLSFor(null)}
        onApply={async (mode, pem) => {
          if (editTLSFor) {
            await updateTLS(editTLSFor.id, mode, pem);
          }
          setEditTLSFor(null);
        }}
      />

      <LoginDialog
        open={loginOpen}
        initialUrl={serverLogin.state?.ServerURL ?? ""}
        onClose={() => setLoginOpen(false)}
        onLoggedIn={() => {
          // Login completed inside the dialog — pull the fresh identity and
          // re-merge the device list so signedOut markers / relay chips
          // reflect the newly-claimed account without waiting for a window
          // focus event.
          void serverLogin.refresh();
          reloadInBackground();
        }}
        checkURL={serverLogin.checkURL}
        startLogin={serverLogin.startLogin}
        pollLoginToken={serverLogin.pollLoginToken}
        cancelLogin={serverLogin.cancelLogin}
      />
    </div>
  );
}
