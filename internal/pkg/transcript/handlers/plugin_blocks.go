package handlers

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
)

// PluginPageHandler 把 agentruntime.PluginPage 落成 PluginPageBlock 并向前端发出流事件。
// HTML 超过 1 MiB 上限时丢弃该页面块（不落库、不发事件），保留工具本身的纯文本结果。
type PluginPageHandler struct{}

func (PluginPageHandler) Apply(ctx context.Context, ev agentruntime.Event, acc *turn.Accumulator, emit turn.Emitter, tc *turn.TurnContext) error {
	p := ev.(agentruntime.PluginPage)
	blk := &blocks.PluginPageBlock{
		PluginSyncID: p.PluginSyncID,
		PluginName:   p.PluginName,
		PluginIcon:   p.PluginIcon,
		Tool:         p.Tool,
		CallID:       p.CallID,
		HTML:         p.HTML,
		ResultJSON:   append(json.RawMessage(nil), p.ResultJSON...),
		Domains:      append([]string(nil), p.Domains...),
	}
	// 页面不合格只丢页面，不打断这一轮：工具结果的文字照常在转录里
	if len(blk.HTML) > blocks.MaxPluginPageHTMLBytes {
		return nil
	}
	if acc != nil {
		acc.AddBlock(blk, "")
	}
	if emit != nil && tc != nil {
		emit.Emit(ctx, tc.Stream, map[string]any{
			"kind":         "plugin_page",
			"pluginSyncId": blk.PluginSyncID,
			"pluginName":   blk.PluginName,
			"pluginIcon":   blk.PluginIcon,
			"tool":         blk.Tool,
			"callId":       blk.CallID,
			"html":         blk.HTML,
			"resultJson":   blk.ResultJSON,
			"domains":      blk.Domains,
		})
	}
	return nil
}

// PluginNoticeHandler 把 agentruntime.PluginNotice 落成 PluginNoticeBlock 并向前端发出流事件。
type PluginNoticeHandler struct{}

func (PluginNoticeHandler) Apply(ctx context.Context, ev agentruntime.Event, acc *turn.Accumulator, emit turn.Emitter, tc *turn.TurnContext) error {
	n := ev.(agentruntime.PluginNotice)
	blk := &blocks.PluginNoticeBlock{
		PluginSyncID: n.PluginSyncID,
		PluginName:   n.PluginName,
		State:        n.State,
		Reason:       n.Reason,
	}
	if acc != nil {
		acc.AddBlock(blk, "")
	}
	if emit != nil && tc != nil {
		emit.Emit(ctx, tc.Stream, map[string]any{
			"kind":         "plugin_notice",
			"pluginSyncId": blk.PluginSyncID,
			"pluginName":   blk.PluginName,
			"state":        blk.State,
			"reason":       blk.Reason,
		})
	}
	return nil
}
