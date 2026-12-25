import * as React from "react";
import { ExternalLink, RotateCw } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Button } from "../ui/button";
import { Spinner } from "../ui/spinner";

const DEFAULT_TIMEOUT_MS = 15_000;

/** 加载超过这么久才给出「在新标签页打开」，免得正常加载时按钮闪一下。 */
const SLOW_MS = 3000;

const DEFAULT_SANDBOX =
  "allow-scripts allow-same-origin allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox allow-downloads";

export type EmbeddedPageProps = {
  /** 内嵌框的标题，读屏靠它知道是什么页面、在哪台设备上。 */
  title: string;
  /** 缺省放行脚本、表单、弹窗、下载与页面自己的源。顶层导航写了也不给。 */
  sandbox?: string;
  /** 页面声明并经宿主同意的浏览器权限（iframe 的 allow）；缺省一项都不给。 */
  allow?: string;
  /** 这么久没触发 load 就算没加载出来。 */
  timeoutMs?: number;
  /** 在 Agentre 之外打开这个地址；不给就没有这个按钮。 */
  onOpenExternal?: (url: string) => void;
  /** 打开按钮的文案；缺省「在新标签页打开」。 */
  openExternalLabel?: string;
} & (
  | { /** 只接受 http(s) 地址。 */ url: string; html?: undefined }
  | { /** 整页 HTML（srcdoc）。 */ html: string; url?: undefined }
);

/**
 * 把一个页面放进界面：加载、超时与打不开的样子都在这里。换地址就是重新加载。
 * 加载中页面照常可见可操作——load 要等所有资源，慢的页面早就能用了。
 */
export function EmbeddedPage(props: EmbeddedPageProps) {
  const [attempt, setAttempt] = React.useState(0);
  return (
    <Page
      key={`${attempt}|${props.url ?? props.html}`}
      {...props}
      onRetry={() => setAttempt((n) => n + 1)}
    />
  );
}

function Page({
  url,
  html,
  title,
  sandbox = DEFAULT_SANDBOX,
  allow,
  timeoutMs = DEFAULT_TIMEOUT_MS,
  onOpenExternal,
  openExternalLabel,
  onRetry,
}: EmbeddedPageProps & { onRetry: () => void }) {
  const { t } = useUiTranslation();
  const valid = url === undefined || isHttpUrl(url);
  const [status, setStatus] = React.useState<
    "loading" | "slow" | "loaded" | "failed"
  >("loading");

  const waiting = valid && (status === "loading" || status === "slow");
  React.useEffect(() => {
    if (!waiting) return;
    const slow = setTimeout(
      () => setStatus((s) => (s === "loading" ? "slow" : s)),
      SLOW_MS,
    );
    // 连接被拒时 WKWebView 既不触发 load 也不触发 error，只能靠计时。
    const timeout = setTimeout(() => setStatus("failed"), timeoutMs);
    return () => {
      clearTimeout(slow);
      clearTimeout(timeout);
    };
  }, [waiting, timeoutMs]);

  const openButton =
    onOpenExternal && url !== undefined && valid ? (
      <Button
        type="button"
        size="sm"
        variant="outline"
        className="pointer-events-auto"
        onClick={() => onOpenExternal(url)}
      >
        <ExternalLink aria-hidden="true" />
        {openExternalLabel ?? t("embeddedPage.openExternal")}
      </Button>
    ) : null;

  if (!valid || status === "failed") {
    return (
      <div className="flex min-h-0 flex-1 flex-col items-center gap-3 px-4 py-6 text-center text-xs text-muted-foreground">
        <p role="alert">
          {valid ? t("embeddedPage.noLoad") : t("embeddedPage.invalid")}
        </p>
        {valid ? (
          <div className="flex flex-wrap justify-center gap-2">
            <Button type="button" size="sm" variant="outline" onClick={onRetry}>
              <RotateCw aria-hidden="true" />
              {t("embeddedPage.retry")}
            </Button>
            {openButton}
          </div>
        ) : null}
      </div>
    );
  }

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <iframe
        title={title}
        src={url}
        srcDoc={html}
        sandbox={allowedSandbox(sandbox, html !== undefined)}
        allow={allow}
        onLoad={() => setStatus("loaded")}
        // 被嵌页面没设背景色时按浏览器默认画布色显示（系统色，不是主题 token）。
        style={{ backgroundColor: "Canvas", colorScheme: "light" }}
        className="min-h-0 w-full flex-1 border-0"
      />
      {waiting ? (
        <div className="pointer-events-none absolute inset-x-0 top-0 flex flex-col items-center gap-3 px-4 py-6">
          <p
            role="status"
            className="flex items-center gap-2 rounded-md bg-popover px-2 py-1 text-xs text-muted-foreground shadow-md"
          >
            <Spinner
              role="presentation"
              aria-label={undefined}
              aria-hidden="true"
              className="size-3"
            />
            {t("embeddedPage.loading")}
          </p>
          {status === "slow" ? openButton : null}
        </div>
      ) : null}
    </div>
  );
}

/**
 * 顶层导航永远不给：页面会把整个 Agentre 换掉。srcdoc 的源就是宿主自己的源，给了
 * allow-same-origin 页面就能读写 Agentre。
 */
function allowedSandbox(sandbox: string, inline: boolean): string {
  return sandbox
    .split(/\s+/)
    .filter(
      (token) =>
        !token.startsWith("allow-top-navigation") &&
        !(inline && token === "allow-same-origin"),
    )
    .join(" ");
}

function isHttpUrl(raw: string): boolean {
  try {
    return ["http:", "https:"].includes(new URL(raw).protocol);
  } catch {
    return false;
  }
}
