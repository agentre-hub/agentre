import type { AGRCTL_ASYNC_KIND } from "@agentre-hub/agentre-ui";

// 后台任务的两类来源:CLI 的 local_bash / local_agent,以及异步 agrctl send 起的
// 子会话(agrctl_async)。后者归在「子代理」一节,停止走子会话而不是 CLI task。
export type BackgroundTaskKind =
  | "local_bash"
  | "local_agent"
  | typeof AGRCTL_ASYNC_KIND;
export type BackgroundTaskStatus =
  | "running"
  | "completed"
  | "failed"
  | "canceled"
  | "unknown"; // 进程已不在、结果无从得知:算已结束

// isSubagentKind 判定一行是否按「子代理」渲染(类型 / 模型 / 步数,不标 CLI task id)。
export function isSubagentKind(kind: BackgroundTaskKind): boolean {
  return kind !== "local_bash";
}

export interface BackgroundTask {
  toolUseId: string;
  taskId?: string; // 真实 CLI task_id(不可读串,如 b3875slp0)— 直接展示
  kind: BackgroundTaskKind;
  description: string;
  status: BackgroundTaskStatus;
  startedAt?: number; // epoch ms (containing message createtime) — base for live elapsed
  durationMs?: number; // frozen duration for completed/failed bash tasks
  summary?: string; // completion/exit-code text, dynamic
  // 发起这个任务的那条消息;只有已落库的消息才有,用来把对话滚到那张卡片。
  messageId?: number;
  // 以下三项只有子代理(含异步 agrctl 卡)才有。
  subagentType?: string; // 派遣时指定的子代理类型,如 Explore
  model?: string; // 实际跑的模型;首帧还没到时是派遣时的入参别名
  toolUses?: number; // 已走的步数
  // 异步 agrctl 卡托管的那条子会话:停止时停的是它。
  childSessionId?: number;
}

// 会话留下的一个存活进程(本机或远程执行设备上)。
export interface SessionProcess {
  pid: number;
  command: string; // 完整命令行,动态值
  ports: number[]; // 监听中的 TCP 端口,可能为空
  startedAt: number; // epoch ms — 实时运行时长的基准
  cwd?: string;
}
