import * as React from "react";

import { EventsOn } from "../../../../wailsjs/runtime/runtime";

const EVENTS = ["config:changed", "sync:applied"] as const;
const PROVIDER_KIND = "llm_provider";

/**
 * 供应商的模型或模型资料变了（后端两种情况都按 `llm_provider` 发出），打开着的会话立刻重读
 * 一次：上下文长度由后端按「后端实测 → 用户填的 → 模型资料」解析，前端不自己推算。
 */
export function useProviderChangeReload(reload: () => unknown): void {
  const latest = React.useRef(reload);
  React.useEffect(() => {
    latest.current = reload;
  });
  React.useEffect(() => {
    const offs = EVENTS.map((name) =>
      EventsOn(name, (kinds?: unknown) => {
        if (Array.isArray(kinds) && kinds.includes(PROVIDER_KIND))
          void latest.current();
      }),
    );
    return () => {
      for (const off of offs) off();
    };
  }, []);
}
