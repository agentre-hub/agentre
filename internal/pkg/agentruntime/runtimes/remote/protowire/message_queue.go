package protowire

import (
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 一份快照的尺寸预算。队列每变一次就整份发给每个订阅者,而超过载荷上限拆掉的是整条物理连接,
// 所以长的内容只发一段,完整的在领取时交回。
const (
	// maxQueuedTextBytes 是一条消息的正文最多广播多少。
	maxQueuedTextBytes = 4 << 10
	// maxQueueLabelBytes 是一个显示名(设备、应用、插件、人)最多广播多少。
	maxQueueLabelBytes = 256
	// maxQueueReplyBytes 是一份快照里全部回答的值与文字合起来最多多少。
	maxQueueReplyBytes = 512 << 10
	// maxQueueFrameBytes 是整份快照的上限;用到 maxQueueDetailBytes 之后的消息只剩编号与状态。
	maxQueueFrameBytes  = wirelimits.MaxPayloadBytes / 2
	maxQueueDetailBytes = maxQueueFrameBytes - 1<<20
)

// MessageQueueFrameOf 把一条会话此刻的队列做成一帧,尺寸有界。两个执行端都从这里走。
func MessageQueueFrameOf(conversationID string, snap turnhandover.Snapshot) *wire.MessageQueueFrame {
	b := queueBudget{replies: maxQueueReplyBytes}
	frame := &wire.MessageQueueFrame{ConversationID: conversationID, HostRunID: snap.HostRunID, Revision: snap.Revision}
	frame.Queued = b.fit(snap.Queued)
	frame.Undelivered = b.fit(snap.Undelivered)
	return frame
}

// MessageQueueSnapshotOf 是 MessageQueueFrameOf 的反向,给观看别处会话的一端用。截过的文字与没放下的
// 值就是收到的样子。
func MessageQueueSnapshotOf(frame *wire.MessageQueueFrame) turnhandover.Snapshot {
	return turnhandover.Snapshot{
		HostRunID: frame.HostRunID, Revision: frame.Revision,
		Queued: queueEntries(frame.Queued), Undelivered: queueEntries(frame.Undelivered),
	}
}

func queueEntries(messages []wire.QueuedMessage) []turnhandover.Entry {
	out := make([]turnhandover.Entry, 0, len(messages))
	for _, m := range messages {
		out = append(out, turnhandover.Entry{
			ID: m.QueuedID, Text: m.Text, ImageCount: m.ImageCount,
			Source: turnhandover.Source{Device: m.SourceDevice, Name: m.SourceDeviceName, Origin: m.Origin},
			Delivery: turnhandover.Delivery{
				Mode: m.Mode, State: m.State, Cancellable: m.Cancellable, CanSendNow: m.CanSendNow,
				CanSwitchMode: m.CanSwitchMode, NowKeepsCommands: m.NowKeepsCommands, ImagesBlockInsert: m.ImagesBlockInsert,
			},
			SurfaceReplies: m.SurfaceReplies,
		})
	}
	return out
}

type queueBudget struct {
	replies int
	used    int64
}

func (b *queueBudget) fit(entries []turnhandover.Entry) (out []wire.QueuedMessage) {
	for _, e := range entries {
		m := b.message(e)
		size := queuedMessageSize(&m)
		if b.used+size > maxQueueDetailBytes {
			m = wire.QueuedMessage{
				QueuedID: m.QueuedID, TextTruncated: m.Text != "", ImageCount: m.ImageCount, SourceDevice: m.SourceDevice,
				Mode: m.Mode, State: m.State, Cancellable: m.Cancellable, CanSendNow: m.CanSendNow, CanSwitchMode: m.CanSwitchMode,
				NowKeepsCommands: m.NowKeepsCommands, ImagesBlockInsert: m.ImagesBlockInsert,
			}
			if size = queuedMessageSize(&m); b.used+size > maxQueueFrameBytes {
				return out // 几万条才会到这里;前面的处理掉之后它们随下一份出现
			}
		}
		b.used += size
		out = append(out, m)
	}
	return out
}

// queuedMessageSize 是一条在帧里占多少,留出标签与长度前缀。
func queuedMessageSize(m *wire.QueuedMessage) int64 {
	const prefix = 8
	return int64(proto.Size(queuedMessageToProto(m))) + prefix
}

// cutText 交回 s 开头不超过 limit 字节的一段,不从一个字的中间断开。
func cutText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func (b *queueBudget) message(e turnhandover.Entry) wire.QueuedMessage {
	text := cutText(e.Text, maxQueuedTextBytes)
	m := wire.QueuedMessage{
		QueuedID: e.ID, Text: text, TextTruncated: len(text) < len(e.Text), ImageCount: e.ImageCount,
		SourceDevice: e.Source.Device, SourceDeviceName: cutText(e.Source.Name, maxQueueLabelBytes),
		Mode: e.Mode, State: e.State, Cancellable: e.Cancellable, CanSendNow: e.CanSendNow,
		CanSwitchMode: e.CanSwitchMode, NowKeepsCommands: e.NowKeepsCommands, ImagesBlockInsert: e.ImagesBlockInsert,
	}
	if o := e.Source.Origin; o != nil {
		m.Origin = &agentruntime.TurnOrigin{
			Kind: o.Kind, Name: cutText(o.Name, maxQueueLabelBytes), Person: cutText(o.Person, maxQueueLabelBytes),
		}
	}
	for _, r := range e.SurfaceReplies {
		// 值是一段 JSON,截断就解不开:要么完整,要么没有。
		if size := len(r.Values) + len(r.Text); size <= b.replies {
			b.replies -= size
		} else {
			r.Values, r.Text = nil, ""
		}
		m.SurfaceReplies = append(m.SurfaceReplies, r)
	}
	return m
}

func messageQueueToProto(f *wire.MessageQueueFrame) *agentrewire.MessageQueueNotification {
	out := &agentrewire.MessageQueueNotification{ConversationId: f.ConversationID, HostRunId: f.HostRunID, Revision: f.Revision}
	for i := range f.Queued {
		out.Queued = append(out.Queued, queuedMessageToProto(&f.Queued[i]))
	}
	for i := range f.Undelivered {
		out.Undelivered = append(out.Undelivered, queuedMessageToProto(&f.Undelivered[i]))
	}
	return out
}

func messageQueueFromProto(n *agentrewire.MessageQueueNotification) *wire.MessageQueueFrame {
	out := &wire.MessageQueueFrame{ConversationID: n.GetConversationId(), HostRunID: n.GetHostRunId(), Revision: n.GetRevision()}
	for _, m := range n.GetQueued() {
		out.Queued = append(out.Queued, queuedMessageFromProto(m))
	}
	for _, m := range n.GetUndelivered() {
		out.Undelivered = append(out.Undelivered, queuedMessageFromProto(m))
	}
	return out
}

func queuedMessageToProto(m *wire.QueuedMessage) *agentrewire.QueuedMessage {
	return &agentrewire.QueuedMessage{
		QueuedId: m.QueuedID, Text: m.Text, TextTruncated: m.TextTruncated,
		ImageCount:   int32(m.ImageCount), // #nosec G115 -- 一条消息的图片张数
		SourceDevice: string(m.SourceDevice), SourceDeviceName: m.SourceDeviceName, Origin: turnOriginToProto(m.Origin),
		Mode: string(m.Mode), State: string(m.State), Cancellable: m.Cancellable, CanSendNow: m.CanSendNow,
		CanSwitchMode: m.CanSwitchMode, NowKeepsCommands: m.NowKeepsCommands, ImagesBlockInsert: m.ImagesBlockInsert,
		SurfaceReplies: SurfaceRepliesToProto(m.SurfaceReplies),
	}
}

func queuedMessageFromProto(m *agentrewire.QueuedMessage) wire.QueuedMessage {
	return wire.QueuedMessage{
		QueuedID: m.GetQueuedId(), Text: m.GetText(), TextTruncated: m.GetTextTruncated(), ImageCount: int(m.GetImageCount()),
		SourceDevice: devicefp.Initiator(m.GetSourceDevice()), SourceDeviceName: m.GetSourceDeviceName(),
		Origin: turnOriginFromProto(m.GetOrigin()),
		Mode:   agentruntime.DeliveryMode(m.GetMode()), State: agentruntime.SteerState(m.GetState()),
		Cancellable: m.GetCancellable(), CanSendNow: m.GetCanSendNow(), CanSwitchMode: m.GetCanSwitchMode(),
		NowKeepsCommands: m.GetNowKeepsCommands(), ImagesBlockInsert: m.GetImagesBlockInsert(),
		SurfaceReplies: SurfaceRepliesFromProto(m.GetSurfaceReplies()),
	}
}
