package handlers

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// abortedToolText 与引擎自己中止一次调用时给出的结果同一种说法(Pi、内置引擎)。
const abortedToolText = "Operation aborted"

// AbortedToolResults 替一轮被截断时还没等到结果的外层调用各写一条「已中止」的结果:引擎中断一轮时
// 不一定逐个交代(Codex、Claude),不补的话卡片一直转圈。宿主在收尾之前把它们当作 runtime 自己报的
// 事件处理,在看的界面、落库的转录与对端于是一致。正常结束的一轮不要调:Codex 的命令可以比它活得久。
//
// 已经有别的卡说明结局的调用不补:子代理与 agrctl 卡有自己的状态(错误结果会盖掉「已停止」),提问卡
// 与计划审批卡在没人答时标成失效。后台任务的调用早就有结果,不在其中。
func AbortedToolResults(acc *turn.Accumulator) []agentruntime.ToolResult {
	explained := map[string]bool{}
	for _, b := range acc.Snapshot() {
		switch card := b.(type) {
		case *blocks.SubagentStateBlock:
			explained[card.ParentToolCallID] = true
		case *blocks.UserAskBlock:
			explained[card.ToolCallID] = true
		case *blocks.ToolPermissionBlock:
			if card.ToolName == toolNameExitPlanMode {
				explained[card.ToolCallID] = true
			}
		}
	}
	var results []agentruntime.ToolResult
	for _, use := range acc.OuterToolUses() {
		if !use.HasResult && !explained[use.ID] {
			results = append(results, agentruntime.ToolResult{ToolCallID: use.ID, Content: abortedToolText, IsError: true})
		}
	}
	return results
}
