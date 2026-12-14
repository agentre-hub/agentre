import * as React from "react";
import { useTranslation } from "react-i18next";

import { Button, Checkbox, PluginIcon, cn } from "@agentre-hub/agentre-ui";

import {
  localizePluginPageError,
  parsePluginErrorReason,
} from "@/lib/plugin-page-errors";

import {
  ListPluginAgents,
  ListPlugins,
  PatchPlugin,
} from "../../../../wailsjs/go/app/App";
import { plugin_svc } from "../../../../wailsjs/go/models";
import { EventsOn } from "../../../../wailsjs/runtime/runtime";

import type { OrgAgent } from "./types";

const PLUGIN_SUPPORTED_RUNTIMES = new Set([
  "claudecode",
  "codex",
  "piagent",
  "acp",
]);

function fallbackBackendSupported(runtimeType: string | undefined): boolean {
  const normalized = (runtimeType ?? "").trim().toLowerCase();
  if (!normalized) return true;
  return PLUGIN_SUPPORTED_RUNTIMES.has(normalized);
}

/**
 * 成员「插件」勾选列表：与插件页「授权」页签读写同一份 `agentSyncIds`。
 *
 * - 后台刷新（`plugins:changed` / `config:changed` / `sync:applied`）就地更新，绝不卸载视图或把已有列表退回加载态；
 * - 连续切换成员或重叠刷新时只采纳最新序号的应答，忽略晚到的旧数据；
 * - 后端不支持插件时标明「这个后端不支持插件」并禁用勾选；
 * - 失败提示统一使用本地化事实与下一步，不透出原始对端串或内部 ID。
 */
export function MemberPluginsBlock({
  agent,
  refreshKey,
}: {
  agent: OrgAgent;
  refreshKey: string;
}) {
  const { t } = useTranslation();
  const [plugins, setPlugins] = React.useState<plugin_svc.PluginView[]>([]);
  const [agentOptions, setAgentOptions] = React.useState<
    plugin_svc.PluginAgentOption[]
  >([]);
  const [loading, setLoading] = React.useState(true);
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [writeError, setWriteError] = React.useState<string | null>(null);
  const [pendingSyncIds, setPendingSyncIds] = React.useState<
    ReadonlySet<string>
  >(() => new Set());

  const loadedRef = React.useRef(false);
  const seqRef = React.useRef(0);
  const inFlightWritesRef = React.useRef(0);

  const load = React.useCallback(async (background: boolean) => {
    const seq = ++seqRef.current;
    if (!background && !loadedRef.current) {
      setLoading(true);
    }
    try {
      const [list, options] = await Promise.all([
        ListPlugins(),
        ListPluginAgents().catch(() => [] as plugin_svc.PluginAgentOption[]),
      ]);
      if (seq !== seqRef.current) return;
      loadedRef.current = true;
      setPlugins(list ?? []);
      setAgentOptions(options ?? []);
      setLoadFailed(false);
      setLoading(false);
    } catch {
      if (seq !== seqRef.current) return;
      // 已经有数据时，后台刷新失败保留当前视图，不把用户正在看的列表顶掉。
      if (loadedRef.current) return;
      setLoadFailed(true);
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load(false);
  }, [load, agent.id, agent.syncId, refreshKey]);

  React.useEffect(() => {
    const refreshInBackground = () => {
      if (inFlightWritesRef.current > 0) return;
      void load(true);
    };
    const offs: Array<() => void> = [];
    for (const eventName of [
      "plugins:changed",
      "config:changed",
      "sync:applied",
    ]) {
      try {
        const off = EventsOn(eventName, refreshInBackground);
        if (typeof off === "function") offs.push(off);
      } catch {
        // 无 Wails runtime（例如脱离外壳的单测环境）时跳过事件订阅。
      }
    }
    return () => {
      for (const off of offs) off();
    };
  }, [load]);

  const agentSyncId = agent.syncId ?? "";
  const matchedOption = React.useMemo(
    () =>
      agentSyncId
        ? agentOptions.find((opt) => opt.syncId === agentSyncId)
        : undefined,
    [agentOptions, agentSyncId],
  );
  const backendSupported = matchedOption
    ? matchedOption.backendSupported
    : fallbackBackendSupported(agent.effectiveEngine?.runtimeType);

  const handleToggle = async (plugin: plugin_svc.PluginView, next: boolean) => {
    if (
      !agentSyncId ||
      !backendSupported ||
      pendingSyncIds.has(plugin.syncId)
    ) {
      return;
    }
    setWriteError(null);
    inFlightWritesRef.current += 1;
    setPendingSyncIds((prev) => new Set(prev).add(plugin.syncId));

    const currentIds = plugin.agentSyncIds ?? [];
    const nextIds = next
      ? Array.from(new Set([...currentIds, agentSyncId]))
      : currentIds.filter((id) => id !== agentSyncId);

    try {
      const updated = await PatchPlugin(
        plugin.syncId,
        plugin_svc.PluginPatchInput.createFrom({ agentSyncIds: nextIds }),
      );
      setPlugins((prev) =>
        prev.map((item) =>
          item.syncId === plugin.syncId
            ? (updated ?? { ...item, agentSyncIds: nextIds })
            : item,
        ),
      );
    } catch (error) {
      const reason = parsePluginErrorReason(error);
      setWriteError(
        reason
          ? localizePluginPageError(error)
          : t("org.agent.plugins.updateFailed"),
      );
    } finally {
      inFlightWritesRef.current -= 1;
      setPendingSyncIds((prev) => {
        const nextSet = new Set(prev);
        nextSet.delete(plugin.syncId);
        return nextSet;
      });
    }
  };

  return (
    <div
      data-slot="agent-section-plugins"
      data-testid="member-plugins-block"
      className="flex min-w-0 flex-col gap-2"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-2xs text-muted-foreground">
          {t("org.agent.plugins.heading")}
        </span>
      </div>

      {!backendSupported ? (
        <p className="rounded-md bg-field-fill px-3 py-2 text-xs text-muted-foreground">
          {t("org.agent.plugins.unsupportedBackend")}
        </p>
      ) : null}

      {writeError ? (
        <p
          role="alert"
          className="rounded-md bg-destructive-soft px-3 py-2 text-xs text-destructive-text"
        >
          {writeError}
        </p>
      ) : null}

      {loadFailed ? (
        <div className="flex items-center gap-2 rounded-md bg-field-fill px-3 py-2 text-xs">
          <span className="text-destructive-text">
            {t("org.agent.plugins.loadFailed")}
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="ml-auto"
            onClick={() => void load(false)}
          >
            {t("common.retry")}
          </Button>
        </div>
      ) : !loading && plugins.length === 0 ? (
        <p className="rounded-md bg-field-fill px-3 py-2 text-xs text-muted-foreground">
          {t("org.agent.plugins.empty")}
        </p>
      ) : plugins.length > 0 ? (
        <div className="flex flex-col gap-1 rounded-lg bg-field-fill p-1">
          {plugins.map((plugin) => {
            const checked = Boolean(
              agentSyncId && (plugin.agentSyncIds ?? []).includes(agentSyncId),
            );
            const disabled =
              !backendSupported ||
              !agentSyncId ||
              pendingSyncIds.has(plugin.syncId);
            return (
              <label
                key={plugin.syncId}
                className={cn(
                  "flex min-h-9 items-center gap-2 rounded-md px-2.5 py-1.5 text-xs",
                  disabled
                    ? "cursor-not-allowed opacity-70"
                    : "cursor-pointer hover:bg-field-fill-hover",
                )}
              >
                <Checkbox
                  disabled={disabled}
                  checked={backendSupported && checked}
                  onCheckedChange={(v) => void handleToggle(plugin, v === true)}
                />
                <PluginIcon icon={plugin.icon} name={plugin.name} size="xs" />
                <span className="min-w-0 flex-1 truncate text-foreground">
                  {plugin.name}
                </span>
                {!plugin.enabled ? (
                  <span className="shrink-0 font-mono text-3xs text-muted-foreground">
                    {t("org.agent.plugins.disabledBadge")}
                  </span>
                ) : null}
              </label>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
