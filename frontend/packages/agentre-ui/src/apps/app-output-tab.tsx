import * as React from "react";
import { Copy, RotateCw } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { copyTextWithToast } from "../lib/clipboard-toast";
import { Button } from "../ui/button";
import { Skeleton } from "../ui/skeleton";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { AppView, AppsPort } from "./types";

export interface AppOutputTabProps {
  app: AppView;
  port: Pick<AppsPort, "getAppLog">;
  /** 页签切回可见时在后台静默刷新并保留旧输出。 */
  active?: boolean;
}

/**
 * 「输出」页签：展示程序应用最近 1 MB 输出，支持刷新与复制。
 * 首次加载显示骨架屏；切回可见或手动刷新时保留已有内容，且用序号忽略过期响应。
 */
export function AppOutputTab({ app, port, active = true }: AppOutputTabProps) {
  const { t } = useUiTranslation();
  const deviceOnline = app.deviceOnline !== false;

  const [loading, setLoading] = React.useState(true);
  const [refreshing, setRefreshing] = React.useState(false);
  const [text, setText] = React.useState("");
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  const hasLoadedRef = React.useRef(false);
  const seqRef = React.useRef(0);

  const load = React.useCallback(async () => {
    const seq = ++seqRef.current;
    const isInitial = !hasLoadedRef.current;
    if (isInitial) {
      setLoading(true);
    } else {
      setRefreshing(true);
    }
    setError(null);
    try {
      const result = await port.getAppLog(app.id);
      if (seq !== seqRef.current) return;
      hasLoadedRef.current = true;
      setText(result);
    } catch (err) {
      if (seq !== seqRef.current) return;
      setError(extractErrorInfo(err));
    } finally {
      if (seq === seqRef.current) {
        setLoading(false);
        setRefreshing(false);
      }
    }
  }, [app.id, port]);

  React.useEffect(() => {
    if (!active) return;
    if (!deviceOnline && !hasLoadedRef.current) {
      setLoading(false);
      return;
    }
    if (deviceOnline) {
      void load();
    }
  }, [active, deviceOnline, load]);

  return (
    <section className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-xs font-semibold text-foreground">
          {t("apps.output.heading")}
        </h2>
        <div className="flex items-center gap-1.5">
          {text ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 text-xs"
              onClick={() =>
                void copyTextWithToast(text, {
                  successTitle: t("apps.output.copied"),
                })
              }
            >
              <Copy className="size-3.5" aria-hidden="true" />
              {t("apps.output.copy")}
            </Button>
          ) : null}
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="h-7 text-xs"
            disabled={!deviceOnline || loading || refreshing}
            onClick={() => void load()}
          >
            <RotateCw className="size-3.5" aria-hidden="true" />
            {t("apps.actions.refresh")}
          </Button>
        </div>
      </div>

      {!deviceOnline ? (
        <p className="rounded-lg bg-field-fill px-3.5 py-2.5 text-xs text-muted-foreground">
          {t("apps.output.offlineNotice")}
        </p>
      ) : null}

      {error ? (
        <div
          role="alert"
          className="flex flex-wrap items-center justify-between gap-2 rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText code={error.code} raw={error.raw} subject="app" />
          {deviceOnline ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              className="h-7 shrink-0 text-xs"
              onClick={() => void load()}
            >
              {t("apps.actions.retry")}
            </Button>
          ) : null}
        </div>
      ) : null}

      {loading ? (
        <div
          aria-busy="true"
          className="flex flex-col gap-2 rounded-lg bg-field-fill p-3.5"
        >
          <Skeleton className="h-4 w-3/4" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-2/3" />
        </div>
      ) : text.trim().length === 0 ? (
        <p className="rounded-lg bg-field-fill px-4 py-10 text-center text-xs text-muted-foreground">
          {t("apps.output.empty")}
        </p>
      ) : (
        <pre className="select-text max-h-[60vh] overflow-auto whitespace-pre-wrap break-all rounded-lg bg-field-fill p-3.5 font-mono text-2xs leading-relaxed text-foreground">
          {text}
        </pre>
      )}
    </section>
  );
}
