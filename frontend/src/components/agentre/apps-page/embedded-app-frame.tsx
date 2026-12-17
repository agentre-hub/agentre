import * as React from "react";
import { ExternalLink, RotateCw } from "lucide-react";
import { useTranslation } from "react-i18next";

import {
  Button,
  Skeleton,
  decodeProgramAppId,
  type AppView,
} from "@agentre-hub/agentre-ui";

import { localizeAppError } from "@/lib/app-page-errors";
import { OpenApp } from "../../../../wailsjs/go/app/App";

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
  | { status: "ready"; url: string; nonce: number }
  | { status: "error"; message: string };

/**
 * 程序应用在桌面端「界面」页签里的内嵌承载：
 * 向后端 `OpenApp` 申请本机端口或远端端口转发的回环地址，再用独立源 iframe 挂载。
 */
export function EmbeddedAppFrame({
  app,
  onOpenExternal,
}: EmbeddedAppFrameProps) {
  const { t } = useTranslation();
  const [reloadNonce, setReloadNonce] = React.useState(0);
  const [state, setState] = React.useState<FrameState>({ status: "loading" });
  const seqRef = React.useRef(0);

  React.useEffect(() => {
    const seq = ++seqRef.current;
    setState({ status: "loading" });

    const decoded = decodeProgramAppId(app.id);
    const rawId = decoded?.rawAppId ?? app.id;
    const deviceFingerprint =
      decoded?.deviceFingerprint ?? app.deviceFingerprint ?? "";

    void OpenApp(rawId, deviceFingerprint)
      .then((res) => {
        if (seq !== seqRef.current) return;
        const url = res?.url?.trim() ?? "";
        if (!url || !isAllowedAppFrameUrl(url)) {
          setState({
            status: "error",
            message: t("appsPage.frame.invalidUrl"),
          });
          return;
        }
        setState({ status: "ready", url, nonce: reloadNonce });
      })
      .catch((err) => {
        if (seq !== seqRef.current) return;
        setState({ status: "error", message: localizeAppError(err) });
      });
  }, [app.id, app.deviceFingerprint, reloadNonce, t]);

  const handleReload = () => {
    setReloadNonce((n) => n + 1);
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
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 px-6 py-14 text-center text-xs">
        <p
          role="alert"
          className="max-w-md leading-relaxed text-destructive-text"
        >
          {state.message}
        </p>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={handleReload}
        >
          <RotateCw className="size-3.5" aria-hidden="true" />
          {t("appsPage.frame.retry")}
        </Button>
      </div>
    );
  }

  return (
    <div className="flex min-h-0 w-full flex-1 flex-col">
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
          onClick={() => onOpenExternal(state.url)}
        >
          <ExternalLink className="size-3.5" aria-hidden="true" />
          {t("appsPage.frame.openInBrowser")}
        </Button>
      </div>
      <iframe
        key={`${state.url}:${state.nonce}`}
        title={app.name}
        src={state.url}
        sandbox={PROGRAM_APP_IFRAME_SANDBOX}
        style={{ backgroundColor: "Canvas", colorScheme: "light" }}
        className="min-h-0 w-full flex-1 border-0"
      />
    </div>
  );
}
