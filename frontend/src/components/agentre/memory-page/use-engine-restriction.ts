import * as React from "react";

import { MemoryEngineRestriction } from "../../../../wailsjs/go/app/App";
import type { memory_svc } from "../../../../wailsjs/go/models";

/**
 * agent 生效的引擎配置不带记忆或只能读摘要时的说明。这是页面上的附注信息：读取失败
 * 就当没有，不弹错、不挡住记忆本身。答案记着是哪个 agent 的，换 agent 后不再显示。
 */
export function useEngineRestriction(
  agentId: number | null,
): memory_svc.EngineRestriction | null {
  const [answer, setAnswer] = React.useState<{
    agentId: number;
    restriction: memory_svc.EngineRestriction | null;
  } | null>(null);
  React.useEffect(() => {
    if (agentId === null) return;
    let cancelled = false;
    const settle = (restriction: memory_svc.EngineRestriction | null) => {
      if (!cancelled) setAnswer({ agentId, restriction });
    };
    MemoryEngineRestriction(agentId).then(
      (restriction) => settle(restriction ?? null),
      () => settle(null),
    );
    return () => {
      cancelled = true;
    };
  }, [agentId]);
  return answer?.agentId === agentId ? answer.restriction : null;
}
