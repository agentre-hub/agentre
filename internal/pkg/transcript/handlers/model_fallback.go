package handlers

import (
	"context"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// ModelFallbackHandler 把一次安全拦截切换落成当前位置的持久 notice 块,并即时推给前端:
// 换模型之后往往还要跑很久,等轮末才说就晚了。
type ModelFallbackHandler struct{}

func (ModelFallbackHandler) Apply(ctx context.Context, ev agentruntime.Event, acc *turn.Accumulator, emit turn.Emitter, tc *turn.TurnContext) error {
	text := ev.(agentruntime.ModelFallback).NoticeText()
	if acc != nil {
		acc.AddBlock(&cagoblocks.NoticeBlock{Level: agentruntime.ModelFallbackNoticeLevel, Text: text}, "")
	}
	if emit != nil {
		emit.Emit(ctx, streamOf(tc), map[string]any{
			"kind": "notice", "level": agentruntime.ModelFallbackNoticeLevel, "text": text,
		})
	}
	return nil
}
