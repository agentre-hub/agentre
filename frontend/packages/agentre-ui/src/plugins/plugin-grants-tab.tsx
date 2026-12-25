import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { AgentAvatar } from "../ui/agent-avatar";
import { Checkbox } from "../ui/checkbox";
import { Switch } from "../ui/switch";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import {
  buildAgentGrantTogglePatch,
  buildAutoGrantTogglePatch,
  isPluginGrantedToAgent,
  type PluginAgentOption,
  type PluginView,
  type PluginsPort,
} from "./types";

export interface PluginGrantsTabProps {
  plugin: PluginView;
  agents: PluginAgentOption[];
  port: PluginsPort;
  onPluginChanged: (updated: PluginView, announcement?: string) => void;
}

/**
 * 「授权」页签：勾选可使用此插件的 agent；不支持插件的后端禁用勾选并明确标出原因。
 */
export function PluginGrantsTab({
  plugin,
  agents,
  port,
  onPluginChanged,
}: PluginGrantsTabProps) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  const autoGrantSwitchId = React.useId();

  const toggleAutoGrant = async (nextAutoGrant: boolean) => {
    if (busy) return;
    setBusy(true);
    setError(null);
    const patch = buildAutoGrantTogglePatch(
      plugin,
      nextAutoGrant,
      agents.map((a) => a.syncId),
    );
    try {
      const updated = await port.patchPlugin(plugin.syncId, patch);
      onPluginChanged(updated, t("plugins.announcements.grantsUpdated"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  const toggleAgent = async (agentSyncId: string, checked: boolean) => {
    if (busy) return;
    setBusy(true);
    setError(null);
    const patch = buildAgentGrantTogglePatch(plugin, agentSyncId, checked);
    try {
      const updated = await port.patchPlugin(plugin.syncId, patch);
      onPluginChanged(updated, t("plugins.announcements.grantsUpdated"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="flex flex-col gap-3">
      <div className="flex items-start justify-between gap-3 rounded-lg bg-field-fill px-3 py-2.5">
        <div className="min-w-0 flex-1">
          <label
            htmlFor={autoGrantSwitchId}
            className="block cursor-pointer text-xs font-medium text-foreground"
          >
            {t("plugins.grants.autoGrant")}
          </label>
          <p className="mt-0.5 text-3xs text-muted-foreground">
            {t("plugins.grants.autoGrantDescription")}
          </p>
        </div>
        <Switch
          id={autoGrantSwitchId}
          disabled={busy}
          checked={Boolean(plugin.autoGrant)}
          onCheckedChange={(checked) => void toggleAutoGrant(checked)}
        />
      </div>

      <h2 className="text-xs font-semibold text-foreground">
        {t("plugins.grants.heading")}
      </h2>

      {error ? (
        <div
          role="alert"
          className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText code={error.code} raw={error.raw} />
        </div>
      ) : null}

      {agents.length === 0 ? (
        <p className="rounded-lg bg-field-fill px-4 py-8 text-center text-xs text-muted-foreground">
          {t("plugins.grants.empty")}
        </p>
      ) : (
        <div className="grid grid-cols-1 gap-1 rounded-lg bg-field-fill p-1 sm:grid-cols-2">
          {agents.map((agent) => {
            const checked = isPluginGrantedToAgent(plugin, agent.syncId);
            return (
              <label
                key={agent.syncId}
                className={cn(
                  "flex min-h-11 items-center gap-2.5 rounded-md px-2.5 py-1.5",
                  agent.backendSupported
                    ? "cursor-pointer hover:bg-field-fill-hover"
                    : "cursor-not-allowed opacity-70",
                )}
              >
                <Checkbox
                  disabled={!agent.backendSupported || busy}
                  checked={agent.backendSupported && checked}
                  onCheckedChange={(v) =>
                    void toggleAgent(agent.syncId, v === true)
                  }
                />
                <AgentAvatar
                  size="sm"
                  name={agent.name}
                  color={agent.avatarColor}
                  avatarDataUrl={agent.avatarDataUrl}
                  iconKey={agent.iconKey}
                  className="size-6"
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-xs text-foreground">
                    {agent.name}
                  </span>
                  {!agent.backendSupported ? (
                    <span className="block truncate text-3xs text-muted-foreground">
                      {t("plugins.grants.unsupportedBackend")}
                    </span>
                  ) : null}
                </span>
              </label>
            );
          })}
        </div>
      )}
    </section>
  );
}
