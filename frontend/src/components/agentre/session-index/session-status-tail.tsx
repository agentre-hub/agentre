import {
  StatusMark,
  cn,
  statusConfig,
  type AttentionReason,
} from "@agentre-hub/agentre-ui";

import type { AgentSession } from "../agent-list";

/**
 * 侧栏之外的会话行（命令面板、「查看全部会话」）行尾的状态标记，直接画侧栏那份投影
 * （`indexRowFromMeta`）：运行中、出错是图标，其余是「为什么需要你」。没有理由时不画
 * —— 投影此时给的是相对时间，这些行另有地方写时间。
 */
export function SessionStatusTail({
  row,
  reason,
}: {
  row: Pick<AgentSession, "status" | "trailingLabel" | "trailingMark">;
  reason: AttentionReason | null;
}) {
  if (row.trailingMark) return <StatusMark state={row.trailingMark} />;
  if (reason === null || !row.trailingLabel) return null;
  return (
    <span
      className={cn(
        "shrink-0 font-mono text-2xs",
        statusConfig[row.status].textClassName,
      )}
    >
      {row.trailingLabel}
    </span>
  );
}
