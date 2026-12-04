// agrctl.ts — 「这条 shell 调用是被 agrctl send 升级成的子代理卡」的唯一判据。
// 带不带 --wait 都会升级;异步卡的 kind 不同,停止走子会话(见 isAsyncAgrctl)。
//
// 升级发生在服务端(把父轮里开着的那条 shell 调用原地挂上 agrctl 来源的 overlay)，
// 工具名与入参都还是 shell 的，canonical 也可能缺(live)或是命令类(未覆盖)。所以卡片类型
// 不能只看 canonical.kind，要认 overlay 的来源。
import type { TranscriptBlock } from "../dto";

export const AGRCTL_ORIGIN = "agrctl";

// 不带 --wait 的 send 起的子会话:卡片状态归注入方(跟子会话),没有可被 CLI 翻掉的
// local_bash 语义。值由 Go 侧 agentruntime.SubagentKindAgrctlAsync 固定。
export const AGRCTL_ASYNC_KIND = "agrctl_async";

export function isAgrctlSpawn(block: {
  subagent?: Pick<NonNullable<TranscriptBlock["subagent"]>, "origin">;
}): boolean {
  return block.subagent?.origin === AGRCTL_ORIGIN;
}

// isAsyncAgrctl —— 这条 shell 调用是异步 send 升级出来的卡:停止只能停子会话。
export function isAsyncAgrctl(block: {
  subagent?: Pick<NonNullable<TranscriptBlock["subagent"]>, "origin" | "kind">;
}): boolean {
  return isAgrctlSpawn(block) && block.subagent?.kind === AGRCTL_ASYNC_KIND;
}
