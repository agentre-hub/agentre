import * as React from "react";
import { ArrowRight } from "lucide-react";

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
import {
  PluginErrorText,
  extractClaimConflicts,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import { formatPermissionLabel } from "./format";
import { PluginClaimConflictBox } from "./plugin-ui-summary";
import type {
  PluginClaimConflictView,
  PluginUpdateAvailableView,
  PluginUpdateDiffChange,
  PluginView,
  PluginsPort,
} from "./types";

export interface UpdatePluginDiffDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  syncId: string;
  pluginName: string;
  currentVersion: string;
  update: PluginUpdateAvailableView;
  port: PluginsPort;
  onUpdated?: (plugin: PluginView) => void;
}

/**
 * 更新差异确认弹窗：新版本引入权限、工具、命令、地址或回调变更时先列明差异再由用户确认。
 */
export function UpdatePluginDiffDialog({
  open,
  onOpenChange,
  syncId,
  pluginName,
  currentVersion,
  update,
  port,
  onUpdated,
}: UpdatePluginDiffDialogProps) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [conflicts, setConflicts] = React.useState<PluginClaimConflictView[]>(
    [],
  );
  const [localConflictOverride, setLocalConflictOverride] =
    React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  React.useEffect(() => {
    if (open) setError(null);
  }, [open]);

  React.useEffect(() => {
    if (!open) return;
    setConflicts(update.conflicts ?? []);
    setLocalConflictOverride(false);
  }, [open, update.conflicts]);

  const kindLabel = (kind: PluginUpdateDiffChange["kind"]): string => {
    switch (kind) {
      case "permission":
        return t("plugins.update.kind.permission");
      case "tool":
        return t("plugins.update.kind.tool");
      case "command":
        return t("plugins.update.kind.command");
      case "url":
        return t("plugins.update.kind.url");
      case "callback":
        return t("plugins.update.kind.callback");
      case "domain":
        return t("plugins.update.kind.domain");
      case "claim":
        return t("plugins.update.kind.claim");
      case "action":
        return t("plugins.update.kind.action");
    }
  };

  const actionLabel = (action: PluginUpdateDiffChange["action"]): string => {
    switch (action) {
      case "added":
        return t("plugins.update.action.added");
      case "removed":
        return t("plugins.update.action.removed");
      case "changed":
        return t("plugins.update.action.changed");
    }
  };

  const handleConfirm = async () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const updated =
        conflicts.length > 0
          ? await port.updatePlugin(syncId, {
              replaceSyncIds: conflicts.map((c) => c.syncId),
            })
          : await port.updatePlugin(syncId);
      onUpdated?.(updated);
      onOpenChange(false);
    } catch (err) {
      const conflict = extractClaimConflicts(err);
      if (conflict) {
        setConflicts(conflict.conflicts);
        setLocalConflictOverride(Boolean(conflict.localOverride));
      } else {
        setError(extractErrorInfo(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <DialogShell open={open} onOpenChange={onOpenChange} size="md" busy={busy}>
      <DialogShellHeader
        title={t("plugins.update.title", { name: pluginName })}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-4 text-xs">
          <div className="flex items-center gap-2 font-mono text-foreground">
            <span>v{currentVersion}</span>
            <ArrowRight
              className="size-3.5 text-muted-foreground"
              aria-hidden="true"
            />
            <span className="font-semibold text-primary-text">
              v{update.version}
            </span>
            {update.commit ? (
              <span className="text-muted-foreground">
                · {update.commit.slice(0, 7)}
              </span>
            ) : null}
          </div>

          {update.changes.length > 0 ? (
            <div className="flex flex-col gap-1.5">
              <span className="font-medium text-foreground">
                {t("plugins.update.changesHeading")}
              </span>
              <ul className="flex flex-col gap-1 rounded-lg bg-field-fill p-2">
                {update.changes.map((change, idx) => (
                  <li
                    key={`${change.kind}-${change.label}-${idx}`}
                    className="flex items-start gap-2 rounded-md px-2 py-1.5"
                  >
                    <Badge
                      variant={
                        change.action === "removed" ? "secondary" : "outline"
                      }
                      className="shrink-0 text-3xs"
                    >
                      {actionLabel(change.action)} · {kindLabel(change.kind)}
                    </Badge>
                    <div className="min-w-0 flex-1">
                      <div
                        className={
                          change.kind === "permission"
                            ? "break-words text-xs text-foreground"
                            : "break-all font-mono text-xs text-foreground"
                        }
                      >
                        {change.kind === "permission"
                          ? formatPermissionLabel(change.label, t)
                          : change.label}
                      </div>
                      {change.detail ? (
                        <div className="text-2xs text-muted-foreground">
                          {change.detail}
                        </div>
                      ) : null}
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          ) : (
            <p className="text-muted-foreground">
              {t("plugins.update.noRiskChanges")}
            </p>
          )}

          {conflicts.length > 0 ? (
            <PluginClaimConflictBox
              conflicts={conflicts}
              localOverride={localConflictOverride}
            />
          ) : null}

          <p className="text-2xs text-muted-foreground">
            {t("plugins.update.keepPermissionsHint")}
          </p>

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
          {t("common.cancel")}
        </Button>
        <DialogShellSubmit
          type="button"
          size="sm"
          busy={busy}
          onClick={handleConfirm}
        >
          {conflicts.length > 0
            ? t("plugins.update.confirmAndReplace")
            : t("plugins.update.confirm")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
