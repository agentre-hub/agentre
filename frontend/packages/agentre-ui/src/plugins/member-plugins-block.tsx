import * as React from "react";
import { ChevronRight } from "lucide-react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { PluginIcon } from "../transcript/plugin-icon";
import { Button } from "../ui/button";
import { Checkbox } from "../ui/checkbox";
import { useTouch } from "../ui/touch";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import {
  buildAgentGrantTogglePatch,
  hasPluginGrantsTab,
  isPluginGrantedToAgent,
  type PluginAgentOption,
  type PluginView,
  type PluginsPort,
} from "./types";

export type MemberPluginsPort = Pick<
  PluginsPort,
  "listPlugins" | "patchPlugin"
> &
  Partial<Pick<PluginsPort, "listAgents">>;

export interface MemberPluginsBlockProps {
  port: MemberPluginsPort;
  agentSyncId: string;
  /**
   * 后端是否支持插件的回退判定；当 `port.listAgents` 返回了该成员时以其结果为准，
   * 否则使用此值（缺省为 true）。
   */
  backendSupported?: boolean;
  refreshKey?: number;
  onOpenPlugin?: (syncId: string) => void;
  className?: string;
}

/**
 * 成员设置里的「插件」勾选列表：与插件页「授权」页签共用 `PluginsPort` 读写同一份 `agentSyncIds`。
 *
 * - `refreshKey` 递增触发的后台刷新就地更新，绝不卸载视图或把已有列表退回加载态；
 * - 连续切换成员或重叠刷新时按序号只采纳最新应答，忽略晚到的旧数据；
 * - 后端不支持插件时标明「这个后端不支持插件」并禁用勾选；
 * - 失败提示复用共享 `PluginErrorText`，统一说明原因与下一步。
 */
export function MemberPluginsBlock({
  port,
  agentSyncId,
  backendSupported = true,
  refreshKey = 0,
  onOpenPlugin,
  className,
}: MemberPluginsBlockProps) {
  const { t } = useUiTranslation();
  const touch = useTouch();
  const [plugins, setPlugins] = React.useState<PluginView[]>([]);
  const [agentOptions, setAgentOptions] = React.useState<PluginAgentOption[]>(
    [],
  );
  const [loading, setLoading] = React.useState(true);
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [writeError, setWriteError] =
    React.useState<ResolvePluginErrorInput | null>(null);
  const [pendingSyncIds, setPendingSyncIds] = React.useState<
    ReadonlySet<string>
  >(() => new Set());

  const loadedRef = React.useRef(false);
  const seqRef = React.useRef(0);
  const inFlightWritesRef = React.useRef(0);
  const prevAgentSyncIdRef = React.useRef(agentSyncId);

  const load = React.useCallback(
    async (background: boolean) => {
      const seq = ++seqRef.current;
      if (!background && !loadedRef.current) {
        setLoading(true);
      }
      try {
        const [list, options] = await Promise.all([
          port.listPlugins(),
          port.listAgents
            ? port.listAgents().catch(() => [] as PluginAgentOption[])
            : Promise.resolve([] as PluginAgentOption[]),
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
    },
    [port],
  );

  React.useEffect(() => {
    const agentChanged = prevAgentSyncIdRef.current !== agentSyncId;
    prevAgentSyncIdRef.current = agentSyncId;
    if (!agentChanged && loadedRef.current && inFlightWritesRef.current > 0) {
      return;
    }
    void load(loadedRef.current && !agentChanged);
  }, [load, agentSyncId, refreshKey]);

  const matchedOption = React.useMemo(
    () =>
      agentSyncId
        ? agentOptions.find((opt) => opt.syncId === agentSyncId)
        : undefined,
    [agentOptions, agentSyncId],
  );
  const effectiveBackendSupported = matchedOption
    ? matchedOption.backendSupported
    : backendSupported;

  // 纯界面插件不需要按成员授权，与插件页「授权」页签保持同一判据。
  const grantablePlugins = React.useMemo(
    () => plugins.filter(hasPluginGrantsTab),
    [plugins],
  );

  const handleToggle = async (plugin: PluginView, next: boolean) => {
    if (
      !agentSyncId ||
      !effectiveBackendSupported ||
      pendingSyncIds.has(plugin.syncId)
    ) {
      return;
    }
    setWriteError(null);
    inFlightWritesRef.current += 1;
    setPendingSyncIds((prev) => new Set(prev).add(plugin.syncId));

    const patch = buildAgentGrantTogglePatch(plugin, agentSyncId, next);

    try {
      const updated = await port.patchPlugin(plugin.syncId, patch);
      setPlugins((prev) =>
        prev.map((item) =>
          item.syncId === plugin.syncId
            ? (updated ?? { ...item, ...patch })
            : item,
        ),
      );
    } catch (error) {
      setWriteError(extractErrorInfo(error));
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
      className={cn("flex min-w-0 flex-col gap-2", className)}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-2xs text-muted-foreground">
          {t("plugins.memberBlock.heading")}
        </span>
      </div>

      {!effectiveBackendSupported ? (
        <p className="rounded-md bg-field-fill px-3 py-2 text-xs text-muted-foreground">
          {t("plugins.memberBlock.unsupportedBackend")}
        </p>
      ) : null}

      {writeError ? (
        <div
          role="alert"
          className="rounded-md bg-destructive-soft px-3 py-2 text-xs text-destructive-text"
        >
          <PluginErrorText code={writeError.code} raw={writeError.raw} />
        </div>
      ) : null}

      {loadFailed ? (
        <div className="flex items-center gap-2 rounded-md bg-field-fill px-3 py-2 text-xs">
          <span className="text-destructive-text">
            {t("plugins.memberBlock.loadFailed")}
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="ml-auto"
            onClick={() => void load(false)}
          >
            {t("plugins.actions.retry")}
          </Button>
        </div>
      ) : !loading && grantablePlugins.length === 0 ? (
        <p className="rounded-md bg-field-fill px-3 py-2 text-xs text-muted-foreground">
          {t("plugins.memberBlock.empty")}
        </p>
      ) : grantablePlugins.length > 0 ? (
        <div className="flex flex-col gap-1 rounded-lg bg-field-fill p-1">
          {grantablePlugins.map((plugin) => {
            const checked = Boolean(
              agentSyncId && isPluginGrantedToAgent(plugin, agentSyncId),
            );
            const disabled =
              !effectiveBackendSupported ||
              !agentSyncId ||
              pendingSyncIds.has(plugin.syncId);
            return (
              <div
                key={plugin.syncId}
                className={cn(
                  "flex min-h-9 items-center gap-1 rounded-md px-2.5 py-1.5 text-xs",
                  disabled ? "opacity-70" : "hover:bg-field-fill-hover",
                )}
              >
                <label
                  className={cn(
                    "flex min-w-0 flex-1 items-center gap-2",
                    disabled ? "cursor-not-allowed" : "cursor-pointer",
                  )}
                >
                  <Checkbox
                    disabled={disabled}
                    checked={effectiveBackendSupported && checked}
                    onCheckedChange={(v) =>
                      void handleToggle(plugin, v === true)
                    }
                  />
                  <PluginIcon icon={plugin.icon} name={plugin.name} size="xs" />
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {plugin.name}
                  </span>
                  {!plugin.enabled ? (
                    <span className="shrink-0 font-mono text-3xs text-muted-foreground">
                      {t("plugins.memberBlock.disabledBadge")}
                    </span>
                  ) : null}
                </label>
                {onOpenPlugin ? (
                  <button
                    type="button"
                    aria-label={t("plugins.memberBlock.openPlugin", {
                      name: plugin.name,
                    })}
                    title={t("plugins.memberBlock.openPlugin", {
                      name: plugin.name,
                    })}
                    onClick={() => onOpenPlugin(plugin.syncId)}
                    className={cn(
                      "inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground focus-visible:focus-outline",
                      touch && "size-11",
                    )}
                  >
                    <ChevronRight className="size-3.5" aria-hidden="true" />
                  </button>
                ) : null}
              </div>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
