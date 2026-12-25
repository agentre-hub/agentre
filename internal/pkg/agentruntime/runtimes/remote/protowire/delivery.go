package protowire

import (
	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// DeliveryProfileToProto 把一条会话的送达能力编上线。
func DeliveryProfileToProto(p agentruntime.DeliveryProfile) *agentrewire.DeliveryProfile {
	out := &agentrewire.DeliveryProfile{
		NowKeepsCommands: p.NowKeepsCommands, WithdrawInserted: p.WithdrawInserted,
		Receipts: p.Receipts, ImagesMidTurn: p.ImagesMidTurn,
	}
	for _, mode := range p.Modes {
		out.Modes = append(out.Modes, string(mode))
	}
	return out
}

// DeliveryProfileFromProto 反向解出;没有这一格就是运行中发不了。
func DeliveryProfileFromProto(p *agentrewire.DeliveryProfile) agentruntime.DeliveryProfile {
	out := agentruntime.DeliveryProfile{
		NowKeepsCommands: p.GetNowKeepsCommands(), WithdrawInserted: p.GetWithdrawInserted(),
		Receipts: p.GetReceipts(), ImagesMidTurn: p.GetImagesMidTurn(),
	}
	for _, mode := range p.GetModes() {
		out.Modes = append(out.Modes, agentruntime.DeliveryMode(mode))
	}
	return out
}

// SteerParamsToProto 把一条运行中发的消息(或一次改送达方式)编上线。
func SteerParamsToProto(p wire.SteerParams) *agentrewire.RuntimeSteerRequest {
	out := &agentrewire.RuntimeSteerRequest{
		ConversationId: p.ConversationID, PeerFingerprint: string(p.PeerFingerprint),
		QueuedId: p.QueuedID, Text: p.Text, SurfaceReplies: SurfaceRepliesToProto(p.SurfaceReplies),
		Mode: string(p.Mode), ChangeMode: p.ChangeMode,
		SourceDevice: string(p.SourceDevice), SourceDeviceName: p.SourceDeviceName, Origin: turnOriginToProto(p.Origin),
	}
	if len(p.UserBlocks) > 0 {
		out.UserBlocks = blocksToProto(p.UserBlocks)
	}
	return out
}

// SteerParamsFromProto 是 SteerParamsToProto 的反向。
func SteerParamsFromProto(r *agentrewire.RuntimeSteerRequest) wire.SteerParams {
	out := wire.SteerParams{
		ConversationID: r.GetConversationId(), PeerFingerprint: devicefp.Initiator(r.GetPeerFingerprint()),
		QueuedID: r.GetQueuedId(), Text: r.GetText(), SurfaceReplies: SurfaceRepliesFromProto(r.GetSurfaceReplies()),
		Mode: agentruntime.DeliveryMode(r.GetMode()), ChangeMode: r.GetChangeMode(),
		SourceDevice: devicefp.Initiator(r.GetSourceDevice()), SourceDeviceName: r.GetSourceDeviceName(),
		Origin: turnOriginFromProto(r.GetOrigin()),
	}
	if len(r.GetUserBlocks()) > 0 {
		out.UserBlocks = blocksFromProto(r.GetUserBlocks())
	}
	return out
}

func turnOriginToProto(o *agentruntime.TurnOrigin) *agentrewire.TurnOrigin {
	if o == nil {
		return nil
	}
	return &agentrewire.TurnOrigin{Kind: o.Kind, Name: o.Name, Person: o.Person}
}

// turnOriginFromProto 没有种类的当作没填。
func turnOriginFromProto(o *agentrewire.TurnOrigin) *agentruntime.TurnOrigin {
	if o.GetKind() == "" {
		return nil
	}
	return &agentruntime.TurnOrigin{Kind: o.GetKind(), Name: o.GetName(), Person: o.GetPerson()}
}

// SteerResultToProto 把执行端的句柄与引擎的回执编上线。
func SteerResultToProto(r wire.SteerResult) *agentrewire.RuntimeSteerResponse {
	return &agentrewire.RuntimeSteerResponse{
		QueuedId: r.QueuedID, Mode: string(r.Mode), State: string(r.State),
		Cancellable: r.Cancellable, CanSendNow: r.CanSendNow, QueueRevision: r.QueueRevision,
	}
}

// SteerResultFromProto 是 SteerResultToProto 的反向。
func SteerResultFromProto(r *agentrewire.RuntimeSteerResponse) wire.SteerResult {
	return wire.SteerResult{
		QueuedID: r.GetQueuedId(), Mode: agentruntime.DeliveryMode(r.GetMode()), State: agentruntime.SteerState(r.GetState()),
		Cancellable: r.GetCancellable(), CanSendNow: r.GetCanSendNow(), QueueRevision: r.GetQueueRevision(),
	}
}

// consumedSteersToProto 把一帧里的排队消息编上线。每条消息的附件各自合乎
// wirelimits.MaxAttachmentBytes,几条合在一帧里却可能撑过载荷上限;超出的图片只留占位
// (见 wire.proto 的 ConsumedSteer.images)。
func consumedSteersToProto(steers []agentruntime.ConsumedSteer) []*agentrewire.ConsumedSteer {
	budget := wirelimits.MaxAttachmentBytes
	out := make([]*agentrewire.ConsumedSteer, 0, len(steers))
	for _, st := range steers {
		m := &agentrewire.ConsumedSteer{
			QueuedId: st.QueuedID, Text: st.Text,
			SourcePeer: string(st.SourcePeer), SourceName: st.SourceName,
			SurfaceReplies: SurfaceRepliesToProto(st.SurfaceReplies), Note: string(st.Note),
		}
		for _, img := range st.Images() {
			source := &agentrewire.BlobSource{Url: img.Source.URL}
			if size := int64(len(img.Source.Inline)); size <= budget {
				budget -= size
				source.Inline = img.Source.Inline
			}
			m.Images = append(m.Images, &agentrewire.ImageBlock{MediaType: img.MediaType, Source: source})
		}
		out = append(out, m)
	}
	return out
}

func consumedSteersFromProto(in []*agentrewire.ConsumedSteer) []agentruntime.ConsumedSteer {
	if len(in) == 0 {
		return nil
	}
	out := make([]agentruntime.ConsumedSteer, 0, len(in))
	for _, st := range in {
		images := make([]blocks.ImageBlock, 0, len(st.GetImages()))
		for _, img := range st.GetImages() {
			images = append(images, blocks.ImageBlock{
				MediaType: img.GetMediaType(),
				Source:    blocks.BlobSource{Inline: img.GetSource().GetInline(), URL: img.GetSource().GetUrl()},
			})
		}
		out = append(out, agentruntime.ConsumedSteer{
			QueuedID: st.GetQueuedId(), Text: st.GetText(),
			SourcePeer: devicefp.Initiator(st.GetSourcePeer()), SourceName: st.GetSourceName(),
			SurfaceReplies: SurfaceRepliesFromProto(st.GetSurfaceReplies()), Note: agentruntime.SteerNote(st.GetNote()),
			Blocks: agentruntime.SteerBlocks(st.GetText(), images),
		})
	}
	return out
}
