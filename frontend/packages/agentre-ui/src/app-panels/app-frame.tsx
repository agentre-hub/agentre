import * as React from "react";
import { ExternalLink, RotateCw } from "lucide-react";
import { createPortal } from "react-dom";
import { toast } from "sonner";

import { useAppKeyboard } from "../apps/app-keyboard";
import type { AppView } from "../apps/types";
import { ViewActionsSlotContext } from "../apps/view-actions-slot";
import { PageFrame, isHttpUrl } from "../embedded-page/page-frame";
import { useUiTranslation } from "../i18n";
import {
  buildHostContextChangedNotification,
  buildPanelVisibilityNotification,
  isAllowedMessageSource,
  parseFrameMessage,
} from "../sandbox/protocol";
import {
  buildHostStyleVariables,
  buildThemeStyle,
  observeHostTheme,
  readHostTheme,
  type SandboxTheme,
} from "../sandbox/theme";
import { useContentVisible } from "../tool-window/keep-alive/frame-slots";
import { extractErrorInfo, formatPluginErrorText } from "../plugins/error-text";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import { useTouch } from "../ui/touch";

import { PanelNotice, PanelProgress, useSlow } from "./panel-notice";
import { AppAddressError, type AppFramePort } from "./ports";

/** 与界面天然跨源：放行脚本、表单、弹窗与应用自己的源。 */
export const PROGRAM_APP_IFRAME_SANDBOX =
  "allow-scripts allow-forms allow-same-origin allow-popups";

/** 这么久还没到达，就当作这台电脑在界面里打不开它。应用自己加载得慢不算。 */
const ARRIVAL_TIMEOUT_MS = 10_000;

// 与 internal/pkg/portforward 的 SessionRequiredMessage 同名：地址失效时，入口的 403 页面发给
// 内嵌它的界面。
const SESSION_REQUIRED_MESSAGE = "agentre:app-session-required";

type FrameState =
  | { kind: "opening" }
  | {
      kind: "page";
      attempt: number;
      url: string;
      onArrived?: (listener: () => void) => () => void;
    }
  | { kind: "failed"; message: string }
  | { kind: "cannotEmbed" };

export type AppFrameProps = {
  /** 正在运行的程序应用。 */
  app: AppView;
  port: AppFramePort;
  /** 内嵌框的标题。 */
  title: string;
  /** page = 应用页：带重新加载与外部打开；panel = 右侧面板：说明进度，慢了给重试。 */
  variant: "page" | "panel";
  /** iframe 的 allow；缺省一项都不给。 */
  allow?: string;
  /** 变化就重新加载。 */
  reloadKey?: number;
  /** 只藏起来，页面与连接都留着。 */
  hidden?: boolean;
};

/**
 * 运行中的程序应用的页面。地址由宿主现取：重新加载、地址失效、交给外面打开都要另取。
 */
export function AppFrame({
  app,
  port,
  title,
  variant,
  allow,
  reloadKey = 0,
  hidden = false,
}: AppFrameProps) {
  const { t, i18n } = useUiTranslation();
  const [retries, setRetries] = React.useState(0);
  const [state, setState] = React.useState<FrameState>({ kind: "opening" });
  const [arrived, setArrived] = React.useState(false);
  /** 这个地址加载完几次；页面自己跳转、刷新也算。 */
  const [loads, setLoads] = React.useState(0);
  // 界面里显示不出来。iframe 仍留着：迟到的到达会直接恢复。
  const [stalled, setStalled] = React.useState(false);
  const frameRef = React.useRef<HTMLIFrameElement>(null);
  const attemptRef = React.useRef(0);
  const recoveredAtRef = React.useRef(0);
  const latest = React.useRef({ app, port, t });
  React.useLayoutEffect(() => {
    latest.current = { app, port, t };
  });

  // 清单每次刷新都换一份 app 对象：只有换了应用才重新取地址。
  React.useEffect(() => {
    const attempt = ++attemptRef.current;
    const { app, port, t } = latest.current;
    setState({ kind: "opening" });
    setArrived(false);
    setLoads(0);
    setStalled(false);
    port.openApp(app).then(
      (result) => {
        if (attempt !== attemptRef.current) return;
        if (result.kind === "cannot_embed") setState({ kind: "cannotEmbed" });
        else if (!isHttpUrl(result.url)) {
          setState({
            kind: "failed",
            message: errorText(new AppAddressError(), t),
          });
        } else {
          setState({
            kind: "page",
            attempt,
            url: result.url,
            onArrived: result.onArrived,
          });
        }
      },
      (err: unknown) => {
        if (attempt !== attemptRef.current) return;
        setState({ kind: "failed", message: errorText(err, t) });
      },
    );
  }, [app.id, app.deviceFingerprint, reloadKey, retries]);

  const onArrived = state.kind === "page" ? state.onArrived : undefined;
  React.useEffect(() => {
    if (!onArrived) return;
    const timer = setTimeout(() => setStalled(true), ARRIVAL_TIMEOUT_MS);
    const off = onArrived(() => {
      clearTimeout(timer);
      setStalled(false);
      setArrived(true);
    });
    return () => {
      clearTimeout(timer);
      off();
    };
  }, [onArrived]);

  const reload = React.useCallback(() => setRetries((n) => n + 1), []);

  const { areaRef, release, mark } = useAppKeyboard();
  const contentVisible = useContentVisible();
  const visible = contentVisible && !hidden && !stalled;
  const url = state.kind === "page" ? state.url : null;
  const origin = React.useMemo(
    () => (url === null ? undefined : new URL(url).origin),
    [url],
  );
  const locale = i18n.language;
  // 到达之后才发：没到达时框里是浏览器自己的出错页，不是应用。
  const listening = arrived ? loads : 0;
  const post = React.useCallback(
    (message: unknown) => {
      if (origin === undefined) return;
      frameRef.current?.contentWindow?.postMessage(message, origin);
    },
    [origin],
  );
  React.useEffect(() => {
    if (listening === 0) return;
    const send = (theme: SandboxTheme) =>
      post(
        buildHostContextChangedNotification({
          theme: theme.colorScheme,
          locale,
          variables: buildHostStyleVariables(theme),
          agentreCss: buildThemeStyle(theme),
        }),
      );
    send(readHostTheme());
    return observeHostTheme(send);
  }, [listening, locale, post]);
  React.useEffect(() => {
    if (listening > 0) post(buildPanelVisibilityNotification(visible));
  }, [listening, visible, post]);

  React.useEffect(() => {
    if (origin === undefined) return;
    const onMessage = (event: MessageEvent<{ type?: unknown } | null>) => {
      const page = frameRef.current?.contentWindow;
      if (!isAllowedMessageSource(event, page, origin)) return;
      // 应用能说的只有这两句，别的一概不理也不答。
      if (parseFrameMessage(event.data)?.kind === "release-focus") {
        release();
        return;
      }
      if (event.data?.type !== SESSION_REQUIRED_MESSAGE) return;
      const now = Date.now();
      // 刚换过地址又失效：再换也没用，不要来回重载。
      if (now - recoveredAtRef.current < ARRIVAL_TIMEOUT_MS) {
        setStalled(true);
        return;
      }
      recoveredAtRef.current = now;
      reload();
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [origin, release, reload]);

  const slow = useSlow(
    variant === "panel" &&
      !hidden &&
      !stalled &&
      !arrived &&
      (state.kind === "opening" || state.kind === "page"),
    `${reloadKey}|${retries}`,
  );
  const retryButton = (
    <Button type="button" size="sm" variant="outline" onClick={reload}>
      <RotateCw className="size-3.5" aria-hidden="true" />
      {t("apps.actions.retry")}
    </Button>
  );
  const cannotEmbed = (
    <PanelNotice alert message={t("appPanels.cannotEmbed")}>
      <OpenExternalButton app={app} port={port} />
    </PanelNotice>
  );

  if (state.kind === "failed") {
    return hidden ? null : (
      <PanelNotice alert message={state.message}>
        {retryButton}
      </PanelNotice>
    );
  }
  if (state.kind === "cannotEmbed") return hidden ? null : cannotEmbed;
  if (state.kind === "opening") {
    if (hidden) return null;
    if (variant === "page") {
      return (
        <div
          role="status"
          aria-label={t("appPanels.opening")}
          className="flex min-h-0 flex-1 flex-col gap-3 p-6"
        >
          <Skeleton className="h-5 w-44" />
          <Skeleton className="min-h-60 flex-1 rounded-lg" />
        </div>
      );
    }
    return (
      <PanelProgress message={t("appPanels.connecting")}>
        {slow ? retryButton : null}
      </PanelProgress>
    );
  }

  return (
    <div
      ref={areaRef}
      tabIndex={-1}
      style={{ display: hidden ? "none" : undefined }}
      className="relative flex min-h-0 w-full flex-1 flex-col outline-none"
    >
      {mark}
      {stalled ? cannotEmbed : null}
      {variant === "page" && !stalled ? (
        <PageActions app={app} port={port} onReload={reload} />
      ) : null}
      <PageFrame
        key={state.attempt}
        ref={frameRef}
        title={title}
        url={state.url}
        sandbox={PROGRAM_APP_IFRAME_SANDBOX}
        allow={allow}
        onLoad={() => {
          setLoads((n) => n + 1);
          if (!state.onArrived) setArrived(true);
        }}
        hidden={stalled}
      />
      {variant === "panel" && !arrived && !stalled ? (
        <PanelProgress overlay message={t("appPanels.connecting")}>
          {slow ? retryButton : null}
        </PanelProgress>
      ) : null}
    </div>
  );
}

/** 内嵌页面的操作：在应用详情里放到页签那一行右侧，别处自己占一行。 */
function PageActions({
  app,
  port,
  onReload,
}: {
  app: AppView;
  port: AppFramePort;
  onReload: () => void;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const slot = React.useContext(ViewActionsSlotContext);
  const actions = (
    <>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        className={isTouch ? TOUCH_ACTION : QUIET_ACTION}
        onClick={onReload}
        aria-label={t("appPanels.reloadPage")}
      >
        <RotateCw aria-hidden="true" />
      </Button>
      <OpenExternalButton app={app} port={port} quiet />
    </>
  );
  if (slot === undefined) {
    return (
      <div className="flex shrink-0 items-center justify-end gap-1 bg-chrome/40 px-3 py-1">
        {actions}
      </div>
    );
  }
  return slot && createPortal(actions, slot);
}

const QUIET_ACTION =
  "h-7 gap-1 px-2 text-2xs text-muted-foreground hover:text-foreground [&_svg]:size-3.5";
// 44px 命中区、18px 图标；最右一颗往外让，笔画落在正文的右沿上。
const TOUCH_ACTION =
  "size-11 p-0 text-muted-foreground last:-mr-3 [&_svg]:size-4.5";

export function OpenExternalButton({
  app,
  port,
  quiet = false,
}: {
  app: AppView;
  port: AppFramePort;
  quiet?: boolean;
}) {
  const { t } = useUiTranslation();
  const isTouch = useTouch();
  const label =
    port.externalTarget === "browser"
      ? t("appPanels.openInBrowser")
      : t("embeddedPage.openExternal");
  const iconOnly = quiet && isTouch;
  const open = () => {
    port.openExternal(app).catch((err: unknown) => {
      toast.error(errorText(err, t));
    });
  };
  return (
    <Button
      type="button"
      size="sm"
      variant={quiet ? "ghost" : "default"}
      className={iconOnly ? TOUCH_ACTION : quiet ? QUIET_ACTION : undefined}
      aria-label={iconOnly ? label : undefined}
      onClick={open}
    >
      <ExternalLink
        className={quiet ? undefined : "size-3.5"}
        aria-hidden="true"
      />
      {iconOnly ? null : label}
    </Button>
  );
}

/** 出错的原因用我们自己的话说，不显示机器给的原文。 */
export function errorText(
  err: unknown,
  t: (key: string, options?: Record<string, unknown>) => string,
): string {
  if (err instanceof AppAddressError) return t("appPanels.invalidAddress");
  return formatPluginErrorText(extractErrorInfo(err).code ?? "app_failed", t, {
    subject: "app",
  });
}
