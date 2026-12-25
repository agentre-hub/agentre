import * as React from "react";
import { ExternalLink, RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import {
  Button,
  Skeleton,
  decodeProgramAppId,
  type AppView,
} from "@agentre-hub/agentre-ui";

import { localizeAppError, parseAppErrorReason } from "@/lib/app-page-errors";
import { OpenApp } from "../../../../wailsjs/go/app/App";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

/**
 * 程序应用在独立的本机回环端口或端口转发地址上运行，与桌面宿主天然跨源；
 * 放行脚本、表单、自身同源存储与弹窗，禁止顶层导航以防止劫持宿主窗口。
 */
export const PROGRAM_APP_IFRAME_SANDBOX =
  "allow-scripts allow-forms allow-same-origin allow-popups";

function isAllowedAppFrameUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw);
    return parsed.protocol === "http:" || parsed.protocol === "https:";
  } catch {
    return false;
  }
}

export interface EmbeddedAppFrameProps {
  app: AppView;
  onOpenExternal: (url: string) => void;
}

type FrameState =
  | { status: "loading" }
  | { status: "ready"; url: string; openId: string; nonce: number }
  | { status: "error"; message: string; openInBrowser: boolean };

// 与 internal/service/app_svc 的 OpenMode* 和 AppEntryOpenedEvent 同名。
const OPEN_MODE_EMBED = "embed";
const OPEN_MODE_BROWSER = "browser";
const APP_ENTRY_OPENED_EVENT = "apps:entry-opened";
// 与 internal/pkg/portforward 的 SessionRequiredMessage 同名：入口的 403 页面发给内嵌它的界面。
const SESSION_REQUIRED_MESSAGE = "agentre:app-session-required";

/** 这么久还没到达本机入口，就当作这台电脑在窗口里打不开它。应用自己加载得慢不算。 */
const ENTRY_TIMEOUT_MS = 10_000;

/**
 * 程序应用在桌面端「界面」页签里的内嵌承载：
 * 向后端 `OpenApp` 取本机入口的地址，再用独立源 iframe 挂载。地址里的票据只能用一次，
 * 重新加载、会话失效、交给系统浏览器都要另取。
 */
export function EmbeddedAppFrame({
  app,
  onOpenExternal,
}: EmbeddedAppFrameProps) {
  const { t } = useTranslation();
  const [reloadNonce, setReloadNonce] = React.useState(0);
  const [state, setState] = React.useState<FrameState>({ status: "loading" });
  // 窗口里显示不出来。iframe 仍留着：迟到的入口到达后直接恢复。
  const [stalled, setStalled] = React.useState(false);
  const seqRef = React.useRef(0);
  const frameRef = React.useRef<HTMLIFrameElement>(null);
  const recoveredAtRef = React.useRef(0);

  const decoded = decodeProgramAppId(app.id);
  const rawId = decoded?.rawAppId ?? app.id;
  const deviceFingerprint =
    decoded?.deviceFingerprint ?? app.deviceFingerprint ?? "";

  React.useEffect(() => {
    const seq = ++seqRef.current;
    setState({ status: "loading" });
    setStalled(false);

    void OpenApp(rawId, deviceFingerprint, OPEN_MODE_EMBED)
      .then((res) => {
        if (seq !== seqRef.current) return;
        const url = res?.url?.trim() ?? "";
        if (!url || !isAllowedAppFrameUrl(url)) {
          setState({
            status: "error",
            message: t("appsPage.frame.invalidUrl"),
            openInBrowser: false,
          });
          return;
        }
        setState({
          status: "ready",
          url,
          openId: res.openId ?? "",
          nonce: reloadNonce,
        });
      })
      .catch((err) => {
        if (seq !== seqRef.current) return;
        const cannotEmbed = parseAppErrorReason(err) === "app_cannot_embed";
        setState({
          status: "error",
          message: cannotEmbed
            ? t("appsPage.frame.embedUnavailable")
            : localizeAppError(err),
          openInBrowser: cannotEmbed,
        });
      });
  }, [rawId, deviceFingerprint, reloadNonce, t]);

  const openId = state.status === "ready" ? state.openId : null;

  React.useEffect(() => {
    if (openId === null) return;
    const timer = window.setTimeout(() => setStalled(true), ENTRY_TIMEOUT_MS);
    const off = EventsOn(
      APP_ENTRY_OPENED_EVENT,
      (payload: { openId?: string } | undefined) => {
        if (payload?.openId !== openId) return;
        window.clearTimeout(timer);
        setStalled(false);
      },
    );
    return () => {
      window.clearTimeout(timer);
      if (typeof off === "function") off();
    };
  }, [openId]);

  const handleReload = React.useCallback(() => {
    setReloadNonce((n) => n + 1);
  }, []);

  React.useEffect(() => {
    const onMessage = (event: MessageEvent<{ type?: unknown } | null>) => {
      if (!event.source || event.source !== frameRef.current?.contentWindow) {
        return;
      }
      if (event.data?.type !== SESSION_REQUIRED_MESSAGE) return;
      const now = Date.now();
      // 刚换过地址又失效：再换也没用，不要来回重载。
      if (now - recoveredAtRef.current < ENTRY_TIMEOUT_MS) {
        setStalled(true);
        return;
      }
      recoveredAtRef.current = now;
      handleReload();
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [handleReload]);

  const openInBrowser = async () => {
    try {
      const res = await OpenApp(rawId, deviceFingerprint, OPEN_MODE_BROWSER);
      const url = res?.url?.trim() ?? "";
      if (!isAllowedAppFrameUrl(url)) {
        toast.error(t("appsPage.frame.invalidUrl"));
        return;
      }
      onOpenExternal(url);
    } catch (err) {
      toast.error(localizeAppError(err));
    }
  };

  if (state.status === "loading") {
    return (
      <div
        role="status"
        aria-label={t("appsPage.frame.loading")}
        className="flex min-h-0 flex-1 flex-col gap-3 p-6"
      >
        <Skeleton className="h-5 w-44" />
        <Skeleton className="min-h-60 flex-1 rounded-lg" />
      </div>
    );
  }

  if (state.status === "error") {
    return (
      <FrameNotice message={state.message}>
        {state.openInBrowser ? (
          <Button type="button" size="sm" onClick={() => void openInBrowser()}>
            <ExternalLink className="size-3.5" aria-hidden="true" />
            {t("appsPage.frame.openInBrowser")}
          </Button>
        ) : (
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={handleReload}
          >
            <RotateCw className="size-3.5" aria-hidden="true" />
            {t("appsPage.frame.retry")}
          </Button>
        )}
      </FrameNotice>
    );
  }

  return (
    <div className="flex min-h-0 w-full flex-1 flex-col">
      {stalled ? (
        <FrameNotice message={t("appsPage.frame.embedUnavailable")}>
          <Button type="button" size="sm" onClick={() => void openInBrowser()}>
            <ExternalLink className="size-3.5" aria-hidden="true" />
            {t("appsPage.frame.openInBrowser")}
          </Button>
        </FrameNotice>
      ) : (
        <div className="flex shrink-0 items-center justify-end gap-1 bg-chrome/40 px-3 py-1">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-7 px-2 text-2xs text-muted-foreground hover:text-foreground"
            onClick={handleReload}
            aria-label={t("appsPage.frame.reload")}
          >
            <RotateCw className="size-3.5" aria-hidden="true" />
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            className="h-7 gap-1 px-2 text-2xs text-muted-foreground hover:text-foreground"
            onClick={() => void openInBrowser()}
          >
            <ExternalLink className="size-3.5" aria-hidden="true" />
            {t("appsPage.frame.openInBrowser")}
          </Button>
        </div>
      )}
      <iframe
        ref={frameRef}
        key={`${state.url}:${state.nonce}`}
        title={app.name}
        src={state.url}
        sandbox={PROGRAM_APP_IFRAME_SANDBOX}
        style={{
          backgroundColor: "Canvas",
          colorScheme: "light",
          display: stalled ? "none" : undefined,
        }}
        className="min-h-0 w-full flex-1 border-0"
      />
    </div>
  );
}

function FrameNotice({
  message,
  children,
}: {
  message: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 py-14 text-center text-xs">
      <p
        role="alert"
        className="max-w-md leading-relaxed text-destructive-text"
      >
        {message}
      </p>
      {children}
    </div>
  );
}
