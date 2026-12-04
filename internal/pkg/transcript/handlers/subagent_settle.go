package handlers

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
)

// SettleUnfinishedSubagent 是「任务的 agent 进程已不在」时一张原生卡的终态规则(规格
// 2026-12-01「任务的最终状态」),桌面端与 agentred 共用。交回是否改了卡。
//
//   - 没有结果的卡(running / waiting):子代理(Claude 的 local_agent,以及带运行快照的
//     Pi 子代理)改为已停止(canceled);命令(local_bash,前台后台一样)与认不出类型的任务
//     改为结果未知(unknown)—— 命令在崩溃或强杀后可能还在跑,不能说它已停止。
//   - 旧状态 stopped 一律改为已停止,不分类型:它本来就表示已停止。
//   - 卡里没有结果的运行(含旧值 stopped)跟卡用同一个状态;已有结果的运行不变。
//   - 已有结果的卡、agrctl 卡(按它自己的规则收尾)一律不动。
//
// 只改状态:结论、步骤、用量与恢复记录原样保留。已收尾的卡再跑一次不会再变。
func SettleUnfinishedSubagent(b *blocks.SubagentStateBlock) bool {
	if b == nil || b.Origin == agentruntime.SubagentOriginAgrctl {
		return false
	}
	var settled string
	switch {
	case b.Status == legacyStoppedStatus:
		settled = "canceled"
	case isNonTerminalSubagentStatus(b.Status):
		settled = "unknown"
		if isSubagentCard(b) {
			settled = "canceled"
		}
	default:
		return false
	}
	b.Status = settled
	for i := range b.Runs {
		if isNonTerminalSubagentStatus(b.Runs[i].Status) || b.Runs[i].Status == legacyStoppedStatus {
			b.Runs[i].Status = settled
		}
	}
	return true
}

// legacyStoppedStatus 是旧版本写下的「已停止」,现在用 canceled 表示。
const legacyStoppedStatus = "stopped"

// isSubagentCard 判这张卡背后是不是一个子代理:Claude 的 local_agent;Pi 的子代理卡没有
// kind,但总带归一化的运行快照(Mode / Runs)。
func isSubagentCard(b *blocks.SubagentStateBlock) bool {
	if b.Kind == subagentKindLocalAgent {
		return true
	}
	return b.Kind == "" && (b.Mode != "" || len(b.Runs) > 0)
}

// RouteSharedCard 在共用一个 tool_call_id 的几张卡里(statuses 新卡在前)挑出状态为 update 的
// 一次改写该落到的那张,交回下标;没有一张能合法接住它时交回 -1。只有一张卡时总是它(规则不变)。
// 优先最新的还没有结果的卡;否则最新的一张 CardTakesUpdate 的卡。update 为空表示不带结果的
// 读写(进度、步骤、查状态)。
//
// 改动帧不带块的归属(决策 8 不改协议),桌面端的库(transcript_repo)、远端卡片写回与前端
// background-tasks/flip-subagent-status.ts 的 pickSharedCard 都按这一条挑:界面与库改的是同一张。
func RouteSharedCard(statuses []string, update string) int {
	if len(statuses) == 1 {
		return 0
	}
	for i, s := range statuses {
		if isNonTerminalSubagentStatus(s) {
			return i
		}
	}
	for i, s := range statuses {
		if CardTakesUpdate(s, update) {
			return i
		}
	}
	return -1
}

// CardTakesUpdate 报告一张状态为 card 的卡(它与别的卡共用 tool_call_id)能否接住状态为 update
// 的改写(规格 2026-12-01「之后又收到消息」与硬约束「已有结果的任务不被改写」):没有结果的卡
// 什么都接;不带结果的改写(进度、重新叫起)哪张都能接;已有结果的卡只让明确的结果(已完成、
// 失败)替换「已停止」「结果未知」—— 收尾一类的结果不改写已有结果的卡。
func CardTakesUpdate(card, update string) bool {
	switch {
	case isNonTerminalSubagentStatus(card), update == "", isNonTerminalSubagentStatus(update):
		return true
	case update == "completed" || update == "failed":
		return card == "canceled" || card == "unknown"
	}
	return false
}
