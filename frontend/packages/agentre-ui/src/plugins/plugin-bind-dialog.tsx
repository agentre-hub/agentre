import * as React from "react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import { Skeleton } from "../ui/skeleton";
import {
  PluginErrorText,
  extractErrorInfo,
  resolvePluginError,
  type ResolvePluginErrorInput,
} from "./error-text";
import type {
  PluginBindStartResult,
  PluginBindStatusResult,
  PluginView,
  PluginsPort,
} from "./types";

const DEFAULT_POLL_ERROR_TIMEOUT_MS = 15_000;

function isTerminalBindError(info: ResolvePluginErrorInput): boolean {
  const resolved = resolvePluginError(info);
  if (
    resolved.code === "bind_expired" ||
    resolved.code === "bind_too_many_attempts"
  ) {
    return true;
  }
  const text = `${info.code ?? ""} ${info.raw ?? ""}`.toLowerCase();
  return (
    text.includes("expired") ||
    text.includes("invalid") ||
    text.includes("too many")
  );
}

function formatBindCode(code: string): string {
  const digits = code.replace(/\s+/g, "");
  if (digits.length === 6) {
    return `${digits.slice(0, 3)} ${digits.slice(3)}`;
  }
  return code;
}

export interface PluginBindDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  plugin: PluginView;
  port: PluginsPort;
  /** 测试可调小轮询间隔，生产默认 2000ms。 */
  pollIntervalMs?: number;
  /** 连续瞬态错误超过该时长后才展示错误页，默认 15000ms。 */
  pollErrorTimeoutMs?: number;
  onBound?: () => void;
}

/**
 * 聊天账号绑定弹窗：生成 6 位一次性验证码，轮询直到对方私聊发给机器人后由用户确认「是我」。
 */
export function PluginBindDialog({
  open,
  onOpenChange,
  plugin,
  port,
  pollIntervalMs = 2000,
  pollErrorTimeoutMs = DEFAULT_POLL_ERROR_TIMEOUT_MS,
  onBound,
}: PluginBindDialogProps) {
  const { t } = useUiTranslation();
  const [loading, setLoading] = React.useState(false);
  const [confirming, setConfirming] = React.useState(false);
  const [startResult, setStartResult] =
    React.useState<PluginBindStartResult | null>(null);
  const [status, setStatus] = React.useState<PluginBindStatusResult | null>(
    null,
  );
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 用 ref 追踪当前未完成的验证码，保证关闭或卸载时在 waiting/claimed 态都能只取消一次。
  const activeBindRef = React.useRef<{
    syncId: string;
    code: string;
    state: PluginBindStatusResult["state"];
    cancelled: boolean;
  } | null>(null);
  const portRef = React.useRef(port);
  const openRef = React.useRef(open);
  const mountedRef = React.useRef(true);

  React.useEffect(() => {
    portRef.current = port;
    openRef.current = open;
  }, [port, open]);

  const cancelActiveBind = React.useCallback(() => {
    const active = activeBindRef.current;
    if (!active || active.cancelled) return;
    if (active.state !== "waiting" && active.state !== "claimed") return;
    active.cancelled = true;
    void portRef.current
      .pollBindStatus(active.syncId, active.code, { cancel: true })
      .catch(() => {});
  }, []);

  const start = React.useCallback(async () => {
    cancelActiveBind();
    setLoading(true);
    setError(null);
    setStatus(null);
    setStartResult(null);
    activeBindRef.current = null;
    try {
      const res = await port.startBind(plugin.syncId);
      if (!mountedRef.current || !openRef.current) {
        void portRef.current
          .pollBindStatus(plugin.syncId, res.code, { cancel: true })
          .catch(() => {});
        return;
      }
      setStartResult(res);
      setStatus({ state: "waiting" });
      activeBindRef.current = {
        syncId: plugin.syncId,
        code: res.code,
        state: "waiting",
        cancelled: false,
      };
    } catch (err) {
      if (!mountedRef.current || !openRef.current) return;
      setError(extractErrorInfo(err));
    } finally {
      if (mountedRef.current) {
        setLoading(false);
      }
    }
  }, [cancelActiveBind, plugin.syncId, port]);

  React.useEffect(() => {
    if (!open) {
      cancelActiveBind();
      activeBindRef.current = null;
      setStartResult(null);
      setStatus(null);
      setError(null);
      return;
    }
    void start();
  }, [cancelActiveBind, open, start]);

  // 组件卸载时取消仍在等待或待确认的验证码。
  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      cancelActiveBind();
    };
  }, [cancelActiveBind]);

  React.useEffect(() => {
    if (!open || !startResult || status?.state !== "waiting" || error) return;
    let active = true;
    let timer: number | undefined;
    let consecutiveFailSince: number | null = null;

    const scheduleNext = () => {
      if (!active) return;
      timer = window.setTimeout(() => {
        void pollOnce();
      }, pollIntervalMs);
    };

    const pollOnce = async () => {
      try {
        const next = await port.pollBindStatus(plugin.syncId, startResult.code);
        if (!active) return;
        consecutiveFailSince = null;
        setStatus(next);
        if (
          activeBindRef.current &&
          activeBindRef.current.code === startResult.code
        ) {
          activeBindRef.current.state = next.state;
        }
        if (next.state === "confirmed") {
          onBound?.();
          onOpenChange(false);
          return;
        }
        if (next.state === "waiting") {
          scheduleNext();
        }
      } catch (err) {
        if (!active) return;
        const info = extractErrorInfo(err);
        const now = Date.now();
        if (consecutiveFailSince === null) {
          consecutiveFailSince = now;
        }
        if (
          isTerminalBindError(info) ||
          now - consecutiveFailSince >= pollErrorTimeoutMs
        ) {
          setError(info);
          return;
        }
        scheduleNext();
      }
    };

    scheduleNext();

    return () => {
      active = false;
      if (timer !== undefined) {
        window.clearTimeout(timer);
      }
    };
  }, [
    open,
    startResult,
    status?.state,
    error,
    plugin.syncId,
    port,
    pollIntervalMs,
    pollErrorTimeoutMs,
    onBound,
    onOpenChange,
  ]);

  const handleClose = () => {
    cancelActiveBind();
    onOpenChange(false);
  };

  const handleConfirm = async () => {
    if (!startResult || confirming) return;
    setConfirming(true);
    setError(null);
    try {
      const next = await port.pollBindStatus(plugin.syncId, startResult.code, {
        confirm: true,
      });
      setStatus(next);
      if (
        activeBindRef.current &&
        activeBindRef.current.code === startResult.code
      ) {
        activeBindRef.current.state = next.state;
      }
      if (next.state === "confirmed") {
        onBound?.();
        onOpenChange(false);
      }
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setConfirming(false);
    }
  };

  const botHandle = startResult?.botHandle ?? plugin.manifest.botHandle;

  return (
    <DialogShell
      open={open}
      onOpenChange={(next) => {
        if (!next) handleClose();
        else onOpenChange(true);
      }}
      size="sm"
      busy={confirming}
    >
      <DialogShellHeader
        title={t("plugins.bind.title", { name: plugin.name })}
        onClose={handleClose}
        busy={confirming}
      />
      <DialogShellBody>
        {loading ? (
          <div className="flex flex-col items-center gap-3 py-4">
            <Skeleton className="h-4 w-48" />
            <Skeleton className="h-8 w-32" />
            <Skeleton className="h-3 w-40" />
          </div>
        ) : error ? (
          <div
            role="alert"
            className="flex flex-col gap-3 text-destructive-text"
          >
            <PluginErrorText code={error.code} raw={error.raw} />
            <div>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void start()}
              >
                {t("plugins.bind.regenerate")}
              </Button>
            </div>
          </div>
        ) : status?.state === "claimed" ? (
          <div className="flex flex-col gap-1.5 text-xs" aria-live="polite">
            <p className="text-muted-foreground">
              {t("plugins.bind.claimedPrompt")}
            </p>
            <p className="text-sm font-semibold text-foreground">
              {status.name ?? status.externalId}
              {status.externalId && status.name ? (
                <span className="ml-2 font-mono text-xs font-normal text-muted-foreground">
                  {status.externalId}
                </span>
              ) : null}
            </p>
          </div>
        ) : status?.state === "expired" ? (
          <div className="flex flex-col items-center gap-3 py-2 text-center text-xs">
            <p className="text-muted-foreground">
              {t("plugins.error.bindExpired")}
            </p>
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => void start()}
            >
              {t("plugins.bind.regenerate")}
            </Button>
          </div>
        ) : startResult ? (
          <div
            className="flex flex-col items-center gap-3 py-2 text-center text-xs"
            aria-live="polite"
          >
            <p className="text-foreground">
              {botHandle
                ? t("plugins.bind.sendCodeToBot", { bot: botHandle })
                : t("plugins.bind.sendCodeGeneric", { name: plugin.name })}
            </p>
            <p className="select-text font-mono text-2xl font-semibold tracking-widest text-foreground">
              {formatBindCode(startResult.code)}
            </p>
            <p className="text-muted-foreground">
              {t("plugins.bind.expiryHint")}
            </p>
          </div>
        ) : null}
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={confirming}
          onClick={handleClose}
        >
          {t("common.cancel")}
        </Button>
        {status?.state === "claimed" ? (
          <DialogShellSubmit
            type="button"
            size="sm"
            busy={confirming}
            onClick={handleConfirm}
          >
            {t("plugins.bind.confirmMe")}
          </DialogShellSubmit>
        ) : null}
      </DialogShellFooter>
    </DialogShell>
  );
}
