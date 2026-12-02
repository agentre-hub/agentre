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
