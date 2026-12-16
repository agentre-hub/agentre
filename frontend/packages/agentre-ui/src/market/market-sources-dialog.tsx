import * as React from "react";
import { BadgeCheck, Trash2 } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import { Input } from "../ui/input";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { MarketSourceView, PluginsPort } from "../plugins/types";

export interface MarketSourcesDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  sources: MarketSourceView[];
  port: PluginsPort;
  onChanged?: () => void;
}

/**
 * 市场来源管理弹窗：官方来源不可删除；支持添加 git 仓库或以 `.json` 结尾的 HTTPS 索引并删除自定义来源。
 */
export function MarketSourcesDialog({
  open,
  onOpenChange,
  sources,
  port,
  onChanged,
}: MarketSourcesDialogProps) {
  const { t } = useUiTranslation();
  const [url, setUrl] = React.useState("");
  const [name, setName] = React.useState("");
  const [ref, setRef] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [removingId, setRemovingId] = React.useState<string | null>(null);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  React.useEffect(() => {
    if (!open) return;
    setUrl("");
    setName("");
    setRef("");
    setError(null);
  }, [open]);

  const handleAdd = async (event: React.FormEvent) => {
    event.preventDefault();
    const trimmedUrl = url.trim();
    if (!trimmedUrl || busy) return;
    setBusy(true);
    setError(null);
    try {
      await port.addSource({
        name: name.trim() || undefined,
        url: trimmedUrl,
        ref: ref.trim() || undefined,
      });
      setUrl("");
      setName("");
      setRef("");
      onChanged?.();
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  const handleRemove = async (syncId: string) => {
    if (removingId) return;
    setRemovingId(syncId);
    setError(null);
    try {
      await port.removeSource(syncId);
      onChanged?.();
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setRemovingId(null);
    }
  };

  return (
    <DialogShell
      open={open}
      onOpenChange={onOpenChange}
      size="md"
      busy={busy || removingId !== null}
      onSubmit={handleAdd}
    >
      <DialogShellHeader
        title={t("market.sources.title")}
        onClose={() => onOpenChange(false)}
        busy={busy || removingId !== null}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-5 text-xs">
          <div className="flex flex-col gap-1.5">
            <span className="font-medium text-foreground">
              {t("market.sources.configured")}
            </span>
            <div className="flex flex-col gap-1 rounded-lg bg-field-fill p-1.5">
              {sources.map((source) => (
                <div
                  key={source.syncId}
                  className="flex min-h-10 items-center gap-2.5 rounded-md px-2.5 py-1.5"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 font-medium text-foreground">
                      <span className="truncate">{source.name}</span>
                      {source.official ? (
                        <Badge variant="secondary" className="gap-1 text-3xs">
                          <BadgeCheck
                            className="size-3 text-primary-text"
                            aria-hidden="true"
                          />
                          {t("market.official")}
                        </Badge>
                      ) : (
                        <Badge variant="outline" className="text-3xs">
                          {t("market.unreviewed")}
                        </Badge>
                      )}
                    </div>
                    <div className="truncate font-mono text-2xs text-muted-foreground">
                      {source.url}
                      {source.ref ? ` · ${source.ref}` : ""}
                    </div>
                    {source.error || source.errorCode ? (
                      <div className="mt-1 text-destructive-text">
                        <PluginErrorText
                          code={source.errorCode}
                          raw={source.error}
                        />
                      </div>
                    ) : null}
                  </div>
                  {!source.official ? (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-7 shrink-0 text-xs text-muted-foreground hover:text-destructive-text"
                      disabled={removingId === source.syncId}
                      aria-label={t("market.sources.removeNamed", {
                        name: source.name,
                      })}
                      onClick={() => void handleRemove(source.syncId)}
                    >
                      <Trash2 className="size-3.5" aria-hidden="true" />
                      {t("market.sources.remove")}
                    </Button>
                  ) : null}
                </div>
              ))}
            </div>
          </div>

          <div className="flex flex-col gap-3">
            <span className="font-medium text-foreground">
              {t("market.sources.addHeading")}
            </span>
            <label className="flex flex-col gap-1.5">
              <span className="font-medium text-foreground">
                {t("market.sources.urlLabel")}
              </span>
              <Input
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                placeholder="https://github.com/owner/repo"
                className="h-8 font-mono text-xs"
              />
            </label>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="flex flex-col gap-1.5">
                <span className="font-medium text-foreground">
                  {t("market.sources.nameLabel")}
                  <span className="font-normal text-muted-foreground">
                    {" · "}
                    {t("plugins.add.optional")}
                  </span>
                </span>
                <Input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={t("market.sources.namePlaceholder")}
                  className="h-8 text-xs"
                />
              </label>
              <label className="flex flex-col gap-1.5">
                <span className="font-medium text-foreground">
                  {t("plugins.add.ref")}
                  <span className="font-normal text-muted-foreground">
                    {" · "}
                    {t("plugins.add.optional")}
                  </span>
                </span>
                <Input
                  value={ref}
                  onChange={(e) => setRef(e.target.value)}
                  placeholder="main"
                  className="h-8 font-mono text-xs"
                />
              </label>
            </div>
            <p className="text-2xs text-muted-foreground">
              {t("market.sources.hint")}
            </p>
          </div>

          {error ? (
            <div role="alert" className="text-destructive-text">
              <PluginErrorText code={error.code} raw={error.raw} />
            </div>
          ) : null}
        </div>
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => onOpenChange(false)}
        >
          {t("common.close")}
        </Button>
        <DialogShellSubmit
          type="submit"
          size="sm"
          busy={busy}
          disabled={url.trim().length === 0}
        >
          {t("market.sources.addButton")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
