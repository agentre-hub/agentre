package handlers

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// AbandonedRequests 替一轮结束时还没人答复的提问与工具审批(含计划审批)各写一条「已作废」的决议。
// 引擎不再等它们,再点只会报错;宿主把这些事件当作 runtime 自己报的处理,在看的界面、落库的转录与对端
// 于是一致。
//
// awaited 是引擎此刻还在等答复的 requestID:后台子代理的审批可以比发起它的一轮活得久,不作废。
func AbandonedRequests(acc *turn.Accumulator, awaited map[string]struct{}) []agentruntime.Event {
	var out []agentruntime.Event
	for _, b := range acc.Snapshot() {
		switch card := b.(type) {
		case *blocks.UserAskBlock:
			if _, ok := awaited[card.RequestID]; !ok && !card.Answered && !card.Skipped && !card.Expired {
				out = append(out, agentruntime.UserAskResolved{RequestID: card.RequestID, Expired: true})
			}
		case *blocks.ToolPermissionBlock:
			if _, ok := awaited[card.RequestID]; !ok && !card.Resolved {
				out = append(out, agentruntime.ToolPermissionResolved{RequestID: card.RequestID, Expired: true})
			}
		}
	}
	return out
}
