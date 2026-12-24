package transcript

import (
	"slices"
	"time"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// steer_segment.go 是「引擎报告读走了一条插话，这一轮该在哪里断开」这条判断。两个宿主共用
// 一份：同一串事件在两台机器上必须断在同一处。
//
// 断开 = 收口当前这条回复、写下插话、另开一条回复承接后面的内容。报告先攒着，等后面真有
// 内容才断：报告就是这一轮的最后一件事时（Hermes 一律在收尾时报告），另开的那条回复永远是
// 空的，宿主改为把插话直接记在收口的回复之后。当前这条回复还没开口时同样不断开：插话排到它前面，
// 它接着用（chat_svc 与 agentred 的 precedeReply），引擎一条条报告读走时中间才不会夹着空回复。

// SteerSettleDelay 是一条报告等后续内容的上限，过了就当这一轮还在继续、照常断开：模型可能想上
// 几十秒才开口，插话不能一直留在排队条里。收尾时的报告与终态几乎同时到，等不到这么久。
const SteerSettleDelay = 300 * time.Millisecond

// SplitsBefore 报告 ev 到来时，攒着的插话是不是该先断开。toolOpen 是当前这条回复里还有没有
// 等着结果的调用。
//
// 结果要与它的调用留在同一条回复里：claudecode 的 PostToolUse hook 在 CLI 写出 tool_result 帧
// **之前**就取走排队消息，先断开的话结果到了新的那条里找不到调用，工具卡永远停在运行中。
// 别的内容先到，说明那个调用的结果不走这条流（AskUserQuestion 这类），不再等。
func SplitsBefore(ev agentruntime.Event, toolOpen bool) bool {
	switch ev.(type) {
	case agentruntime.ToolResult:
		return !toolOpen
	case agentruntime.SteerConsumed, agentruntime.UsageUpdate, agentruntime.UsageReported, agentruntime.UsageRecorded,
		agentruntime.ContextWindowUpdated, agentruntime.RuntimeStatus, agentruntime.Done, agentruntime.ErrorEvent:
		return false
	}
	return true
}

// SplitsWhenIdle 报告攒着的插话等满 SteerSettleDelay 之后要不要断开。带注记的不断：注记只在
// 一轮收尾时才有（见 agentruntime.SteerNote）。
func SplitsWhenIdle(pending []agentruntime.ConsumedSteer, toolOpen bool) bool {
	return len(pending) > 0 && !toolOpen &&
		!slices.ContainsFunc(pending, func(st agentruntime.ConsumedSteer) bool { return st.Note != "" })
}

// WithoutImageData 交回只说得出有几张图、不带图片字节的副本，给「已取走」这类预览帧用：图片
// 随这条消息的持久帧过线，每一处再各带一份，一张图就要传好几遍。
func WithoutImageData(steers []agentruntime.ConsumedSteer) []agentruntime.ConsumedSteer {
	if !slices.ContainsFunc(steers, func(st agentruntime.ConsumedSteer) bool { return len(st.Blocks) > 0 }) {
		return steers
	}
	out := slices.Clone(steers)
	for i, st := range out {
		images := st.Images()
		for j := range images {
			images[j].Source.Inline = nil
		}
		out[i].Blocks = agentruntime.SteerBlocks(st.Text, images)
	}
	return out
}

// DurableUserMessage 从宿主持久帧里认出一条用户消息的开头，交回它（含来源、注记与第一张图）。
func DurableUserMessage(ev agentruntime.Event) (agentruntime.ConsumedSteer, bool) {
	switch v := ev.(type) {
	case agentruntime.UserMessageEvent:
		return agentruntime.ConsumedSteer{
			Text: v.Text, SourcePeer: v.SourceDevice, SourceName: v.SourceDeviceName, SurfaceReplies: v.SurfaceReplies, Note: v.Note,
		}, true
	case agentruntime.ImageBlockEvent:
		if v.StartsMessage {
			return agentruntime.ConsumedSteer{
				SourcePeer: v.SourceDevice, SourceName: v.SourceDeviceName, Note: v.Note,
				Blocks: []blocks.ContentBlock{imageOf(v)},
			}, true
		}
	}
	return agentruntime.ConsumedSteer{}, false
}

// DurableAttachment 从宿主持久帧里认出前一条用户消息的附件。
func DurableAttachment(ev agentruntime.Event) (blocks.ImageBlock, bool) {
	image, ok := ev.(agentruntime.ImageBlockEvent)
	if !ok || image.StartsMessage {
		return blocks.ImageBlock{}, false
	}
	return imageOf(image), true
}

func imageOf(ev agentruntime.ImageBlockEvent) blocks.ImageBlock {
	return blocks.ImageBlock{MediaType: ev.MediaType, Source: blocks.BlobSource{Inline: ev.Inline, URL: ev.URL}}
}
