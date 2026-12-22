import * as React from "react";

import type { PluginNameSource } from "../ports";
import { TranscriptPortsContext } from "../ports-context";
import { displayName } from "./tier";

const NO_NAMES: ReadonlyMap<string, string> = new Map();
const NO_SOURCE: PluginNameSource = {
  getSnapshot: () => NO_NAMES,
  subscribe: () => () => {},
};

/** 插件键 → 显示名;宿主没接或还没取到时是空表。 */
export function usePluginNames(): ReadonlyMap<string, string> {
  const source =
    React.useContext(TranscriptPortsContext)?.pluginNames ?? NO_SOURCE;
  return React.useSyncExternalStore(source.subscribe, source.getSnapshot);
}

/** 审批与通用工具卡上的工具名:只改写插件工具,其余照运行时给的写。 */
export function useToolDisplayName(toolName: string): string {
  const names = usePluginNames();
  return /^(?:mcp__)?plugin-/.test(toolName)
    ? displayName(toolName, names)
    : toolName;
}
