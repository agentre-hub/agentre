import * as React from "react";

import { useUiTranslation } from "../i18n";
import { cn } from "../lib/utils";
import { Button } from "../ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../ui/dropdown-menu";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "../ui/select";
import {
  PluginErrorText,
  extractErrorInfo,
  type ResolvePluginErrorInput,
} from "./error-text";
import type {
  PluginToolMode,
  PluginToolView,
  PluginView,
  PluginsPort,
} from "./types";

const TOOL_MODES: PluginToolMode[] = ["allow", "ask", "off"];

function collectVisibleTools(plugin: PluginView): PluginToolView[] {
  const byName = new Map<string, PluginToolView>();
  for (const device of plugin.devices) {
    for (const tool of device.tools ?? []) {
      // 对宿主隐藏的工具（模型不可见）不在工具权限列表中展示。
      if (tool.hidden) continue;
      if (!byName.has(tool.name)) byName.set(tool.name, tool);
    }
  }
  return Array.from(byName.values());
}

export interface PluginToolsTabProps {
  plugin: PluginView;
  port: PluginsPort;
  onPluginChanged: (updated: PluginView, announcement?: string) => void;
}

/**
 * 「工具」页签：按「只读」「会修改内容」分组，每个工具三档（允许 / 每次询问 / 关闭，缺省每次询问），
 * 并支持整组批量修改。
 */
export function PluginToolsTab({
  plugin,
  port,
  onPluginChanged,
}: PluginToolsTabProps) {
  const { t } = useUiTranslation();
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<ResolvePluginErrorInput | null>(
    null,
  );

  const tools = React.useMemo(() => collectVisibleTools(plugin), [plugin]);
  const readOnlyTools = React.useMemo(
    () => tools.filter((tool) => tool.readOnly === true),
    [tools],
  );
  const writeTools = React.useMemo(
    () => tools.filter((tool) => tool.readOnly !== true),
    [tools],
  );

  const modeLabel = (mode: PluginToolMode): string => {
    switch (mode) {
      case "allow":
        return t("plugins.tools.mode.allow");
      case "ask":
        return t("plugins.tools.mode.ask");
      case "off":
        return t("plugins.tools.mode.off");
    }
  };

  const applyModes = async (names: string[], mode: PluginToolMode) => {
    if (names.length === 0 || busy) return;
    setBusy(true);
    setError(null);
    const nextModes: Record<string, PluginToolMode> = { ...plugin.toolModes };
    for (const name of names) {
      nextModes[name] = mode;
    }
    try {
      const updated = await port.patchPlugin(plugin.syncId, {
        toolModes: nextModes,
      });
      onPluginChanged(updated, t("plugins.announcements.toolModesUpdated"));
    } catch (err) {
      setError(extractErrorInfo(err));
    } finally {
      setBusy(false);
    }
  };

  if (tools.length === 0) {
    return (
      <div className="rounded-lg bg-field-fill px-4 py-10 text-center text-xs text-muted-foreground">
        {t("plugins.tools.empty")}
      </div>
    );
  }

  const groups = [
    {
      key: "readonly",
      title: t("plugins.tools.readOnly"),
      items: readOnlyTools,
    },
    { key: "write", title: t("plugins.tools.modifies"), items: writeTools },
  ].filter((g) => g.items.length > 0);

  return (
    <div className="flex flex-col gap-6">
      {error ? (
        <div
          role="alert"
          className="rounded-lg bg-destructive-soft px-3 py-2.5 text-destructive-text"
        >
          <PluginErrorText code={error.code} raw={error.raw} />
        </div>
      ) : null}

      {groups.map((group) => (
        <section key={group.key} className="flex flex-col gap-2">
          <div className="flex h-7 items-center justify-between gap-2">
            <h2 className="text-xs font-semibold text-foreground">
              {group.title}{" "}
              <span className="font-normal text-muted-foreground">
                {group.items.length}
              </span>
            </h2>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  className="h-7 text-xs text-muted-foreground"
                >
                  {t("plugins.tools.setAll")}
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                {TOOL_MODES.map((mode) => (
                  <DropdownMenuItem
                    key={mode}
                    onSelect={() =>
                      void applyModes(
                        group.items.map((item) => item.name),
                        mode,
                      )
                    }
                  >
                    {modeLabel(mode)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <div className="flex flex-col rounded-lg bg-field-fill p-1">
            {group.items.map((tool) => {
              const mode: PluginToolMode = plugin.toolModes[tool.name] ?? "ask";
              return (
                <div
                  key={tool.name}
                  className="flex min-h-11 items-center gap-3 px-2.5 py-1.5"
                >
                  <div
                    className={cn(
                      "min-w-0 flex-1",
                      mode === "off" && "opacity-60",
                    )}
                  >
                    <div className="truncate font-mono text-xs text-foreground">
                      {tool.name}
                    </div>
                    {tool.description ? (
                      <div className="truncate text-2xs text-muted-foreground">
                        {tool.description}
                      </div>
                    ) : null}
                  </div>
                  <Select
                    disabled={busy}
                    value={mode}
                    onValueChange={(next) =>
                      void applyModes([tool.name], next as PluginToolMode)
                    }
                  >
                    <SelectTrigger
                      size="sm"
                      className="h-7 w-32 shrink-0 text-xs"
                      aria-label={t("plugins.tools.modeForTool", {
                        tool: tool.name,
                      })}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent align="end">
                      {TOOL_MODES.map((m) => (
                        <SelectItem key={m} value={m}>
                          {modeLabel(m)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              );
            })}
          </div>
        </section>
      ))}
    </div>
  );
}
