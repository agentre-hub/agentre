package protowire

import (
	"bytes"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

func pngOf(data []byte) blocks.ImageBlock {
	return blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: data}}
}

func throughWire(t *testing.T, method string, frame any) any {
	t.Helper()
	encoded, err := WireNotificationToProto(method, frame)
	require.NoError(t, err)
	raw, err := proto.Marshal(encoded)
	require.NoError(t, err)
	require.Less(t, int64(len(raw)), wirelimits.MaxPayloadBytes)
	decoded := &agentrewire.RpcNotification{}
	require.NoError(t, proto.Unmarshal(raw, decoded))
	gotMethod, got, err := ProtoNotificationToWire(decoded)
	require.NoError(t, err)
	require.Equal(t, method, gotMethod)
	return got
}

// Given 引擎为排着的消息开了一轮，其中有图文、纯图片与带注记的，
// When  开轮帧过线，
// Then  每条的编号、内容、来源与注记原样到达；取走它们的事件同一份形状。
func TestQueuedMessages_GivenImagesSourceAndNote_ThenStartedFrameAndEventCarryThem(t *testing.T) {
	steers := []agentruntime.ConsumedSteer{
		{QueuedID: "q1", Text: "看图", SourcePeer: "sha256:web", SourceName: "Chrome", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, pngOf([]byte{1})}},
		{QueuedID: "q2", Blocks: []blocks.ContentBlock{pngOf([]byte{2}), blocks.ImageBlock{MediaType: "image/webp", Source: blocks.BlobSource{URL: "https://example.test/a.webp"}}}},
		{QueuedID: "q3", Text: "停之前", Note: agentruntime.SteerNoteSentBeforeStop},
	}
	started := &wire.AutonomousTurnStartedFrame{ConversationID: convID(1), Trigger: "queued_message", TurnToken: 7, Queued: steers}
	require.Equal(t, started, throughWire(t, wire.NotifyAutonomousTurnStarted, started))

	event := &wire.EventFrame{ConversationID: convID(1), Preview: true, Event: agentruntime.SteerConsumed{Steers: steers}}
	require.Equal(t, event, throughWire(t, wire.NotifyEvent, event))
}

// Given 几条消息的图片合起来超过一帧的附件预算（各自都合法），
// When  它们在同一帧里过线，
// Then  帧仍在载荷上限之内，超出预算的图片只剩占位，张数、文字与编号不丢。
func TestQueuedMessages_GivenImagesBeyondOneFrame_ThenTheRestKeepAPlaceholder(t *testing.T) {
	big := bytes.Repeat([]byte{7}, int(wirelimits.MaxAttachmentBytes)*2/3)
	steers := []agentruntime.ConsumedSteer{
		{QueuedID: "q1", Text: "一", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "一"}, pngOf(big)}},
		{QueuedID: "q2", Text: "二", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "二"}, pngOf(big), pngOf([]byte{9})}},
	}
	got := throughWire(t, wire.NotifyAutonomousTurnStarted, &wire.AutonomousTurnStartedFrame{ConversationID: convID(1), Queued: steers}).(*wire.AutonomousTurnStartedFrame)

	require.Equal(t, steers[0], got.Queued[0])
	require.Equal(t, "q2", got.Queued[1].QueuedID)
	require.Equal(t, []blocks.ContentBlock{blocks.TextBlock{Text: "二"}, blocks.ImageBlock{MediaType: "image/png"}, pngOf([]byte{9})}, got.Queued[1].Blocks)
}

// Given 被「立即」截断的一轮，When 终态帧过线，Then 对端仍知道它是被截断的，且没有错误。
func TestRunResultDone_GivenPreemptedTurn_ThenTheFactSurvives(t *testing.T) {
	for _, method := range []string{wire.NotifyRunResultDone, wire.NotifyAutonomousTurnDone} {
		done := &wire.RunResultDoneFrame{ConversationID: convID(1), TurnToken: 3, Preempted: true}
		require.Equal(t, done, throughWire(t, method, done))
	}
}

// Given 按会话问来的送达能力，When 编上线再解开，Then 每一格都在；对端没答这一格时说得出「没答」。
func TestDeliveryProfile_RoundTrip(t *testing.T) {
	want := agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		NowKeepsCommands: true, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
	require.Equal(t, want, DeliveryProfileFromProto(DeliveryProfileToProto(want)))
	require.Equal(t, agentruntime.DeliveryProfile{}, DeliveryProfileFromProto(DeliveryProfileToProto(agentruntime.DeliveryProfile{})))
}

// Given 一条带图片、点名送达方式的消息，与一次改送达方式，
// When  请求过线，Then 执行端解出同样的内容；回执也一样。
func TestSteerRequestAndReceipt_RoundTrip(t *testing.T) {
	stored, err := blocks.EncodeAll([]blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, pngOf([]byte{1})})
	require.NoError(t, err)
	for _, want := range []wire.SteerParams{
		{
			ConversationID: convID(1), PeerFingerprint: "fp", QueuedID: "q1", Text: "看图",
			Mode: agentruntime.DeliverNow, UserBlocks: stored,
			SurfaceReplies: []agentruntime.SurfaceReply{{Surface: "tag:card", Digest: "d", Index: 1, Text: "继续"}},
		},
		{ConversationID: convID(1), QueuedID: "q1", Mode: agentruntime.DeliverAfterTurn, ChangeMode: true},
		{ConversationID: convID(1), QueuedID: "q2", Text: "只有文字"},
		{ConversationID: convID(1), QueuedID: "q3", Text: "替手机转交", SourceDevice: "sha256:phone", SourceDeviceName: "iPhone"},
		{ConversationID: convID(1), QueuedID: "q4", Text: "脚本", Origin: &agentruntime.TurnOrigin{Kind: "agrctl"}},
	} {
		require.Equal(t, want, SteerParamsFromProto(SteerParamsToProto(want)))
	}

	result := wire.SteerResult{QueuedID: "q1", Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true}
	require.Equal(t, result, SteerResultFromProto(SteerResultToProto(result)))
}
