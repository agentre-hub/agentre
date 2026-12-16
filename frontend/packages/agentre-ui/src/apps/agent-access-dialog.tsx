import * as React from "react";

import { useUiTranslation } from "../i18n";
import { AgentAvatar } from "../ui/agent-avatar";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import {
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
} from "../ui/dialog-shell";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "../plugins/error-text";
import type { AppAgentOption } from "./types";

export interface AgentAccessDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  appId: string;
  appName: string;
  agents: AppAgentOption[];
  initialAgentSyncIds?: string[];
  onAnswer: (input: {
    allow: boolean;
    agentSyncIds: string[];
  }) => Promise<void> | void;
}

/**
 * 应用首次请求使用 agent 时的授权弹窗：
 * 说明应用可在后台使用所选 agent 并消耗额度，由用户勾选可用 agent 后允许或拒绝。
 */
export function AgentAccessDialog({
  open,
  onOpenChange,
  appId,
  appName,
  agents,
  initialAgentSyncIds,
  onAnswer,
}: AgentAccessDialogProps) {
  const { t } = useUiTranslation();
  const [selectedIds, setSelectedIds] = React.useState<string[]>([]);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  // 打开期间后台刷新交付新 agents/props 引用时，保留用户已勾选的 agent。
  const initKeyRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (!open) {
      initKeyRef.current = null;
      return;
    }
    if (initKeyRef.current === appId) return;
    initKeyRef.current = appId;
    setSelectedIds(initialAgentSyncIds ? [...initialAgentSyncIds] : []);
    setError(null);
  }, [open, appId, initialAgentSyncIds]);

  const toggleAgent = (syncId: string, checked: boolean) => {
    setSelectedIds((prev) =>
      checked
        ? Array.from(new Set([...prev, syncId]))
        : prev.filter((id) => id !== syncId),
    );
  };

  const handleSubmit = async (allow: boolean) => {
    if (busy) return;
    if (allow && selectedIds.length === 0) return;
    setBusy(true);
    setError(null);
    try {
      await onAnswer({
        allow,
        agentSyncIds: allow ? selectedIds : [],
      });
      onOpenChange(false);
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <DialogShell
      open={open}
      onOpenChange={onOpenChange}
      size="sm"
      busy={busy}
      onSubmit={(e) => {
        e.preventDefault();
        void handleSubmit(true);
      }}
    >
      <DialogShellHeader
        title={t("apps.agentAccess.title", { name: appName })}
        onClose={() => onOpenChange(false)}
        busy={busy}
      />
      <DialogShellBody>
        <div className="flex flex-col gap-3 text-xs">
          <p className="leading-relaxed text-muted-foreground">
            {t("apps.agentAccess.description")}
          </p>

          {agents.length === 0 ? (
            <p className="rounded-lg bg-field-fill px-3 py-6 text-center text-xs text-muted-foreground">
              {t("apps.settings.noAgents")}
            </p>
          ) : (
            <div className="grid grid-cols-1 gap-0.5 rounded-lg bg-field-fill p-1 sm:grid-cols-2">
              {agents.map((agent) => {
                const checked = selectedIds.includes(agent.syncId);
                return (
                  <label
                    key={agent.syncId}
                    className="flex min-h-9 cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-xs text-foreground hover:bg-field-fill-hover"
                  >
                    <Checkbox
                      disabled={busy}
                      checked={checked}
                      onCheckedChange={(v) =>
                        toggleAgent(agent.syncId, v === true)
                      }
                    />
                    <AgentAvatar
                      size="sm"
                      name={agent.name}
                      color={agent.avatarColor}
                      avatarDataUrl={agent.avatarDataUrl}
                      iconKey={agent.iconKey}
                      className="size-5"
                    />
                    <span className="truncate">{agent.name}</span>
                  </label>
                );
              })}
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
      </DialogShellBody>
      <DialogShellFooter>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={busy}
          onClick={() => void handleSubmit(false)}
        >
          {t("apps.agentAccess.deny")}
        </Button>
        <DialogShellSubmit
          type="submit"
          size="sm"
          busy={busy}
          disabled={selectedIds.length === 0}
        >
          {t("apps.agentAccess.allow")}
        </DialogShellSubmit>
      </DialogShellFooter>
    </DialogShell>
  );
}
