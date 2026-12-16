import * as React from "react";
import {
  Copy,
  RefreshCw,
  RotateCw,
  ShieldAlert,
  TriangleAlert,
} from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import { Input } from "../ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import {
  isShareExpired,
  requiresShareVisitorAck,
  type AppShareExpiry,
  type AppShareView,
  type AppView,
  type AppsPort,
} from "./types";

const MIN_SHARE_PASSWORD_LENGTH = 6;

function formatShareExpiresAt(expiresAt: number, language: string): string {
  try {
    return new Intl.DateTimeFormat(language, {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(new Date(expiresAt));
  } catch {
    return new Date(expiresAt).toLocaleString();
  }
}

const DEFAULT_SHARE: AppShareView = {
  enabled: false,
  hasPassword: false,
  expiry: "7d",
  openCount: 0,
};

export interface ShareDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  app: AppView;
  port: AppsPort;
  onShareChanged?: (share: AppShareView, announcement?: string) => void;
}

/**
 * 应用分享窗口：
 * - 未登录或服务器未配置应用域名时说明原因并隐藏分享控制项；
 * - 支持密码（≥ 6 位 / 清除）、有效期（1/7/30 天/一直有效）、打开次数、复制链接、
 *   换地址二次确认、关闭分享、网页应用「更新分享内容」；
 * - 未声明区分访客的程序应用明确警示访客能力，且可使用 agent 时要求勾选确认后才能开启。
 */
export function ShareDialog({
  open,
  onOpenChange,
  app,
  port,
  onShareChanged,
}: ShareDialogProps) {
  const { t, i18n } = useUiTranslation();

  const [remoteShare, setRemoteShare] = React.useState<AppShareView | null>(
    null,
  );
  const share = remoteShare ?? app.share ?? DEFAULT_SHARE;

  const [password, setPassword] = React.useState("");
  const [clearPassword, setClearPassword] = React.useState(false);
  const [expiry, setExpiry] = React.useState<AppShareExpiry>(share.expiry);
  const expiryTouchedRef = React.useRef(false);
  const [acknowledged, setAcknowledged] = React.useState(false);
  const [confirmRotate, setConfirmRotate] = React.useState(false);
  const [busyAction, setBusyAction] = React.useState<string | null>(null);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 打开期间后台刷新不清空用户已输入密码、有效期、勾选确认或换地址确认态。
  const initKeyRef = React.useRef<string | null>(null);
  const fetchSeqRef = React.useRef(0);

  React.useEffect(() => {
    if (!open) {
      initKeyRef.current = null;
      expiryTouchedRef.current = false;
      setRemoteShare(null);
      return;
    }
    if (initKeyRef.current === app.id) return;
    initKeyRef.current = app.id;

    const initialShare = app.share ?? DEFAULT_SHARE;
    setRemoteShare(null);
    setPassword("");
    setClearPassword(false);
    setExpiry(initialShare.expiry);
    expiryTouchedRef.current = false;
    setAcknowledged(false);
    setConfirmRotate(false);
    setError(null);

    if (port.getAppShare && !app.share) {
      const seq = ++fetchSeqRef.current;
      void port
        .getAppShare(app.id)
        .then((loaded) => {
          if (seq !== fetchSeqRef.current) return;
          setRemoteShare(loaded);
          if (!expiryTouchedRef.current) {
            setExpiry(loaded.expiry);
          }
        })
        .catch((err) => {
          if (seq !== fetchSeqRef.current) return;
          setError(extractErrorInfo(err));
        });
    }
  }, [open, app.id, app.share, port]);

  // 后台刷新更新了 app.share 时，同步最新的只读信息（如打开次数），未手动改过 expiry 时同步。
  React.useEffect(() => {
    if (!open || !app.share) return;
    setRemoteShare(app.share);
    if (!expiryTouchedRef.current) {
      setExpiry(app.share.expiry);
    }
  }, [open, app.share]);

  const busy = busyAction !== null;
  const expired = isShareExpired(share);
  const requiresAck = requiresShareVisitorAck(app);
  const passwordTooShort =
    !clearPassword &&
    password.length > 0 &&
    password.length < MIN_SHARE_PASSWORD_LENGTH;

  const expiryDirty = expiry !== share.expiry;
  const settingsDirty =
    share.enabled && (expiryDirty || password.length > 0 || clearPassword);

  const canEnable =
    !busy && !passwordTooShort && (!requiresAck || acknowledged);
  const canSaveSettings =
    !busy && !passwordTooShort && (settingsDirty || expired);

  const formattedExpiresAt =
    share.enabled &&
    share.expiry !== "never" &&
    typeof share.expiresAt === "number" &&
    Number.isFinite(share.expiresAt) &&
    share.expiresAt > 0
      ? formatShareExpiresAt(share.expiresAt, i18n.language || "en")
      : null;

  const applyShareUpdate = (next: AppShareView, announcement: string) => {
    setRemoteShare(next);
    setPassword("");
    setClearPassword(false);
    setExpiry(next.expiry);
    expiryTouchedRef.current = false;
    setConfirmRotate(false);
    onShareChanged?.(next, announcement);
  };

  // 换地址或刷新网页副本不提交密码/有效期草稿，保留用户已输入但未保存的内容。
  const applyShareMetadataUpdate = (
    next: AppShareView,
    announcement: string,
  ) => {
    setRemoteShare(next);
    if (!expiryTouchedRef.current) {
      setExpiry(next.expiry);
    }
    setConfirmRotate(false);
    onShareChanged?.(next, announcement);
  };

  const handleEnable = async () => {
    if (!canEnable) return;
    setBusyAction("enable");
    setError(null);
    try {
      const updated = await port.updateAppShare(app.id, {
        enabled: true,
        password: password.length > 0 ? password : undefined,
        expiry,
        visitorRiskAcknowledged: requiresAck ? acknowledged : undefined,
      });
      applyShareUpdate(updated, t("apps.announcements.shareEnabled"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleSaveSettings = async () => {
    if (!canSaveSettings) return;
    setBusyAction("save");
    setError(null);
    try {
      const updated = await port.updateAppShare(app.id, {
        enabled: true,
        password: clearPassword
          ? ""
          : password.length > 0
            ? password
            : undefined,
        expiry,
      });
      applyShareUpdate(updated, t("apps.announcements.shareUpdated"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleDisable = async () => {
    if (busy) return;
    setBusyAction("disable");
    setError(null);
    try {
      const updated = await port.updateAppShare(app.id, { enabled: false });
      applyShareUpdate(updated, t("apps.announcements.shareDisabled"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleRotate = async () => {
    if (busy) return;
    setBusyAction("rotate");
    setError(null);
    try {
      const updated = await port.rotateAppShare(app.id);
      applyShareMetadataUpdate(updated, t("apps.announcements.shareRotated"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusyAction(null);
    }
  };

  const handleRefreshWebContent = async () => {
    if (busy || !port.refreshWebAppShare) return;
    setBusyAction("refresh-content");
    setError(null);
    try {
      const updated = await port.refreshWebAppShare(app.id);
      applyShareMetadataUpdate(
        updated,
        t("apps.announcements.shareContentRefreshed"),
      );
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusyAction(null);
    }
  };

  const unavailableMessage =
    share.unavailableReason === "not_logged_in"
      ? t("apps.share.unavailableNotLoggedIn")
      : share.unavailableReason === "domain_not_configured"
        ? t("apps.share.unavailableDomainNotConfigured")
        : null;

  return (
    <DialogShell
      open={open}
      onOpenChange={onOpenChange}
      size="sm"
      busy={busy}
      dirty={password.length > 0 || clearPassword || expiryDirty}
    >
      <DialogShellHeader
        title={t("apps.share.title", { name: app.name })}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        {unavailableMessage ? (
          <div className="flex items-start gap-2.5 rounded-lg bg-field-fill px-3.5 py-3 text-xs text-muted-foreground">
            <TriangleAlert
              className="mt-0.5 size-4 shrink-0 text-status-waiting"
              aria-hidden="true"
            />
            <p className="leading-relaxed text-foreground">
              {unavailableMessage}
            </p>
          </div>
        ) : (
          <div className="flex flex-col gap-4 text-xs">
            {share.enabled && share.url ? (
              <div className="flex flex-col gap-1.5">
                <label
                  htmlFor="app-share-url"
                  className="text-xs font-medium text-foreground"
                >
                  {t("apps.share.linkLabel")}
                </label>
                <div className="flex items-center gap-2">
                  <Input
                    id="app-share-url"
                    readOnly
                    value={share.url}
                    aria-label={t("apps.share.linkLabel")}
                    className="h-8 font-mono text-xs"
                  />
                  <Button
                    type="button"
                    size="icon"
                    variant="outline"
                    className="size-8 shrink-0"
                    aria-label={t("apps.share.copyLink")}
                    onClick={() =>
                      void copyTextWithToast(share.url!, {
                        successTitle: t("apps.share.copiedLink"),
                      })
                    }
                  >
                    <Copy className="size-3.5" aria-hidden="true" />
                  </Button>
                </div>
              </div>
            ) : null}

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-[5.5rem_1fr] sm:items-center sm:gap-x-3 sm:gap-y-2.5">
              <label
                htmlFor="app-share-password"
                className="text-xs text-muted-foreground"
              >
                {t("apps.share.passwordLabel")}
              </label>
              <div className="flex flex-col gap-1.5">
                <div className="flex items-center gap-2">
                  <Input
                    id="app-share-password"
                    type="password"
                    autoComplete="new-password"
                    disabled={busy || clearPassword}
                    value={password}
                    onChange={(e) => {
                      setClearPassword(false);
                      setPassword(e.target.value);
                    }}
                    placeholder={
                      share.hasPassword
                        ? t("apps.share.passwordSetPlaceholder")
                        : t("apps.share.passwordPlaceholder")
                    }
                    aria-label={t("apps.share.passwordLabel")}
                    aria-invalid={passwordTooShort}
                    className="h-8 text-xs"
                  />
                  {share.enabled && share.hasPassword ? (
                    <Button
                      type="button"
                      size="sm"
                      variant={clearPassword ? "secondary" : "ghost"}
                      className="h-8 shrink-0 text-xs"
                      disabled={busy}
                      onClick={() => {
                        setClearPassword((prev) => !prev);
                        setPassword("");
                      }}
                    >
                      {t("apps.share.clearPassword")}
                    </Button>
                  ) : null}
                </div>
                {passwordTooShort ? (
                  <p className="text-2xs text-destructive-text">
                    {t("apps.share.passwordTooShort")}
                  </p>
                ) : clearPassword ? (
                  <p className="text-2xs text-muted-foreground">
                    {t("apps.share.clearPasswordPending")}
                  </p>
                ) : null}
              </div>

              <span className="text-xs text-muted-foreground">
                {t("apps.share.expiryLabel")}
              </span>
              <div className="flex flex-col gap-1">
                <div className="flex flex-wrap items-center gap-2">
                  <Select
                    value={expiry}
                    disabled={busy}
                    onValueChange={(next) => {
                      expiryTouchedRef.current = true;
                      setExpiry(next as AppShareExpiry);
                    }}
                  >
                    <SelectTrigger
                      size="sm"
                      className="h-8 min-w-0 flex-1 text-xs"
                      aria-label={t("apps.share.expiryLabel")}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="1d">
                        {t("apps.share.expiry.1d")}
                      </SelectItem>
                      <SelectItem value="7d">
                        {t("apps.share.expiry.7d")}
                      </SelectItem>
                      <SelectItem value="30d">
                        {t("apps.share.expiry.30d")}
                      </SelectItem>
                      <SelectItem value="never">
                        {t("apps.share.expiry.never")}
                      </SelectItem>
                    </SelectContent>
                  </Select>
                  {formattedExpiresAt ? (
                    <span
                      data-testid="share-expires-at"
                      className="shrink-0 text-2xs text-muted-foreground"
                    >
                      {t("apps.share.expiresAt", { time: formattedExpiresAt })}
                    </span>
                  ) : null}
                </div>
                {expired ? (
                  <p className="text-2xs text-status-waiting">
                    {t("apps.share.expiredNotice")}
                  </p>
                ) : null}
              </div>

              {share.enabled ? (
                <>
                  <span className="text-xs text-muted-foreground">
                    {t("apps.share.openCount")}
                  </span>
                  <span className="font-mono text-xs text-foreground">
                    {share.openCount}
                  </span>
                </>
              ) : null}
            </div>

            {share.enabled && app.kind === "web" && port.refreshWebAppShare ? (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-field-fill px-3 py-2.5">
                {share.contentOutdated ? (
                  <span className="text-2xs text-status-waiting">
                    {t("apps.share.contentOutdated")}
                  </span>
                ) : (
                  <span className="text-2xs text-muted-foreground">
                    {t("apps.share.webNote")}
                  </span>
                )}
                <Button
                  type="button"
                  size="sm"
                  variant={share.contentOutdated ? "default" : "outline"}
                  className="h-7 shrink-0 text-xs"
                  disabled={busy}
                  onClick={() => void handleRefreshWebContent()}
                >
                  <RefreshCw className="size-3.5" aria-hidden="true" />
                  {t("apps.share.updateContent")}
                </Button>
              </div>
            ) : null}

            {share.enabled ? (
              <div className="flex flex-col gap-2">
                {confirmRotate ? (
                  <div
                    role="alertdialog"
                    aria-label={t("apps.share.rotateConfirmTitle")}
                    className="flex flex-col gap-2.5 rounded-lg bg-destructive-soft px-3 py-2.5"
                  >
                    <p className="text-xs text-destructive-text">
                      {t("apps.share.rotateConfirmTitle")}
                    </p>
                    <div className="flex flex-wrap items-center justify-end gap-2">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-7 text-xs"
                        disabled={busy}
                        onClick={() => setConfirmRotate(false)}
                      >
                        {t("common.cancel")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="destructive"
                        className="h-7 text-xs"
                        disabled={busy}
                        onClick={() => void handleRotate()}
                      >
                        {t("apps.share.rotateConfirmAction")}
                      </Button>
                    </div>
                  </div>
                ) : (
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="h-7 text-xs"
                      disabled={busy}
                      onClick={() => setConfirmRotate(true)}
                    >
                      <RotateCw className="size-3.5" aria-hidden="true" />
                      {t("apps.share.rotateLink")}
                    </Button>
                    {canSaveSettings ? (
                      <Button
                        type="button"
                        size="sm"
                        className="h-7 text-xs"
                        disabled={!canSaveSettings}
                        onClick={() => void handleSaveSettings()}
                      >
                        {busyAction === "save"
                          ? t("common.saving")
                          : expired
                            ? t("apps.share.reopen")
                            : t("apps.share.saveSettings")}
                      </Button>
                    ) : null}
                  </div>
                )}
              </div>
            ) : null}

            {app.kind === "web" ? (
              !share.enabled || !port.refreshWebAppShare ? (
                <p className="leading-relaxed text-muted-foreground">
                  {t("apps.share.webNote")}
                </p>
              ) : null
            ) : (
              <div className="flex flex-col gap-2.5">
                {app.deviceName ? (
                  <p className="leading-relaxed text-muted-foreground">
                    {t("apps.share.programDeviceNote", {
                      device: app.deviceName,
                    })}
                  </p>
                ) : null}

                {app.visitorAware ? (
                  <p className="leading-relaxed text-muted-foreground">
                    {t("apps.share.visitorAwareNote")}
                  </p>
                ) : (
                  <div className="flex flex-col gap-2 rounded-lg bg-status-waiting-bg px-3 py-2.5 text-foreground">
                    <div className="flex items-start gap-2">
                      <ShieldAlert
                        className="mt-0.5 size-4 shrink-0 text-status-waiting"
                        aria-hidden="true"
                      />
                      <div className="flex flex-col gap-1 leading-relaxed">
                        <p>{t("apps.share.visitorFullAccessWarning")}</p>
                        {requiresAck ? (
                          <p className="font-medium">
                            {t("apps.share.visitorAgentWarning")}
                          </p>
                        ) : null}
                      </div>
                    </div>

                    {!share.enabled && requiresAck ? (
                      <label className="flex cursor-pointer items-start gap-2 pt-1 text-xs">
                        <Checkbox
                          disabled={busy}
                          checked={acknowledged}
                          onCheckedChange={(v) => setAcknowledged(v === true)}
                        />
                        <span className="leading-snug">
                          {t("apps.share.visitorRiskAck")}
                        </span>
                      </label>
                    ) : null}
                  </div>
                )}
              </div>
            )}

            {error ? (
              <div role="alert" className="text-destructive-text">
                <PluginErrorText
                  code={error.code}
                  raw={error.raw}
                  subject="app"
                />
              </div>
            ) : null}
          </div>
        )}
      </DialogShellBody>
      <DialogShellFooter>
        {unavailableMessage ? (
          <Button type="button" size="sm" onClick={() => onOpenChange(false)}>
            {t("common.close")}
          </Button>
        ) : share.enabled ? (
          <>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="text-destructive-text hover:text-destructive-text"
              disabled={busy}
              onClick={() => void handleDisable()}
            >
              {t("apps.share.disable")}
            </Button>
            <Button
              type="button"
              size="sm"
              disabled={busy}
              onClick={() => onOpenChange(false)}
            >
              {t("common.close")}
            </Button>
          </>
        ) : (
          <>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => onOpenChange(false)}
            >
              {t("common.cancel")}
            </Button>
            <DialogShellSubmit
              type="button"
              size="sm"
              busy={busyAction === "enable"}
              disabled={!canEnable}
              onClick={() => void handleEnable()}
            >
              {t("apps.share.enable")}
            </DialogShellSubmit>
          </>
        )}
      </DialogShellFooter>
    </DialogShell>
  );
}
