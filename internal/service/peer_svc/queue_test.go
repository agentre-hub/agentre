package peer_svc_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/peer"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/peer_svc"
)

const peerDesktop = "sha256:peer-desktop"

// Given 对端会话上排着这台桌面端发去的消息，When 撤回其中一条、再清空，Then 两次都按编号到达
// 对端的撤回路径，交回对端确认撤掉的那几条。
func TestPeerSvc_GivenQueuedRemoteMessages_WhenCancelSteer_ThenReturnsWhatThePeerRemoved(t *testing.T) {
	var got []string
	url := fakePeerServer(t, peer.ProtobufInboundDeps{CancelSteerSession: func(_ context.Context, p wire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
		assert.Equal(t, convID(7), p.ConversationID)
		got = append(got, p.QueuedID)
		return &chat_svc.CancelQueuedResponse{Removed: []string{"desktop-42"}}, nil
	}})
	svc, _ := newTestSvc(t, url)

	for _, id := range []string{"desktop-42", ""} {
		result, err := svc.CancelSteer(context.Background(), peer_svc.CancelSteerRequest{
			Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: id,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"desktop-42"}, result.Removed)
	}
	assert.Equal(t, []string{"desktop-42", ""}, got)
}

// Given 对端会话跑在某个引擎上，When 问它的能力，Then 送达方式按那一条会话答，能力名原样交回。
func TestPeerSvc_GivenRemoteConversation_WhenCapabilities_ThenAnswersForThatConversation(t *testing.T) {
	want := agentruntime.DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverNow}, NowKeepsCommands: true,
	}
	url := fakePeerServer(t, peer.ProtobufInboundDeps{Capabilities: func(_ context.Context, p wire.CapabilitiesParams) (wire.CapabilitiesResult, error) {
		assert.Equal(t, convID(7), p.ConversationID)
		assert.Equal(t, "claudecode", p.BackendType)
		return wire.CapabilitiesResult{
			Capabilities: capability.Capabilities{Set: map[capability.Capability]bool{capability.CapImageInput: true, capability.CapGoal: false}},
			Delivery:     want,
		}, nil
	}})
	svc, _ := newTestSvc(t, url)

	result, err := svc.Capabilities(context.Background(), peer_svc.CapabilitiesRequest{
		Fingerprint: peerDesktop, ConversationID: convID(7), BackendType: "claudecode",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"image_input"}, result.Capabilities)
	assert.Equal(t, want, result.Delivery)
}

// Given 对端把同一段内容发两次（逐片段的预览帧与落库后的持久帧），并宣告一轮的开始与结束，When 经
// 常驻连接收到，Then 前端分得清哪一份是预览，并按先后收到开轮（带着它回答的排队消息）与收场。
func TestPeerSvc_GivenAttachedRemoteConversation_WhenATurnRuns_ThenPreviewsAndBoundariesAreMarked(t *testing.T) {
	event := func(seq int64, preview bool) wire.EventFrame {
		return wire.EventFrame{ConversationID: convID(7), Seq: seq, Preview: preview, Event: agentruntime.TextDelta{Text: "hi"}}
	}
	url := fakePeerServer(t, peer.ProtobufInboundDeps{AttachSession: func(_ context.Context, p wire.SessionAttachParams, subscriber chat_svc.PeerSessionSubscriber) (wire.SessionAttachResult, error) {
		for _, n := range []struct {
			method string
			params any
		}{
			{wire.NotifyTurnStarted, wire.TurnStartedFrame{ConversationID: p.ConversationID}},
			{wire.NotifyEvent, event(0, true)},
			{wire.NotifyEvent, event(13, false)},
			{wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: p.ConversationID}},
			{wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{
				ConversationID: p.ConversationID, Queued: []agentruntime.ConsumedSteer{{QueuedID: "desktop-42", Text: "x"}},
			}},
			{wire.NotifyAutonomousTurnDone, wire.RunResultDoneFrame{ConversationID: p.ConversationID, StopErrMsg: "aborted"}},
		} {
			if err := subscriber.Notify(n.method, n.params); err != nil {
				return wire.SessionAttachResult{}, err
			}
		}
		return wire.SessionAttachResult{ConversationID: p.ConversationID}, nil
	}})
	svc, emitter := newTestSvc(t, url)
	_, err := svc.Attach(context.Background(), peer_svc.AttachRequest{Fingerprint: peerDesktop, ConversationID: convID(7)})
	require.NoError(t, err)

	want := []peer_svc.PeerEvent{
		{Turn: &peer_svc.PeerTurn{}},
		{Preview: true},
		{Seq: 13},
		{Turn: &peer_svc.PeerTurn{Ended: true, OK: true}},
		{Turn: &peer_svc.PeerTurn{QueuedIDs: []string{"desktop-42"}}},
		{Turn: &peer_svc.PeerTurn{Ended: true}},
	}
	for i, expected := range want {
		select {
		case got := <-emitter.events:
			assert.Equal(t, convID(7), got.ConversationID)
			if expected.Turn == nil {
				assert.Contains(t, string(got.Event), `"text_delta"`, i)
			}
			got.Fingerprint, got.ConversationID, got.Event = "", "", nil
			assert.Equal(t, expected, got, i)
		case <-time.After(2 * time.Second):
			t.Fatalf("notification %d never reached the emitter", i)
		}
	}
	_, err = json.Marshal(peer_svc.PeerEvent{Turn: want[0].Turn})
	require.NoError(t, err, "一帧只有轮次边界、没有事件时照样能广播")
}

// Given 对端一条空闲会话，When 发一条带图的消息起新一轮，Then 图片按与插话同一套规则过线。
func TestPeerSvc_GivenIdleRemoteConversation_WhenRunWithImage_ThenTheImageTravels(t *testing.T) {
	var got wire.RunParams
	url := fakePeerServer(t, peer.ProtobufInboundDeps{RunSession: func(_ context.Context, p wire.RunParams, _ chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error) {
		got = p
		return &chat_svc.SendResponse{SessionID: 42}, nil
	}})
	svc, _ := newTestSvc(t, url)

	_, err := svc.Run(context.Background(), peer_svc.RunRequest{
		Fingerprint: peerDesktop, ConversationID: convID(7), UserText: "看这张",
		Images: []chat_svc.SendImage{{DataURL: "data:image/png;base64,AQID"}},
	})
	require.NoError(t, err)
	require.Len(t, got.UserBlocks, 1)
	decoded, err := blocks.DecodeAll(got.UserBlocks)
	require.NoError(t, err)
	image, ok := decoded[0].(blocks.ImageBlock)
	require.True(t, ok)
	assert.Equal(t, []byte{1, 2, 3}, image.Source.Inline)
}

// Given 对端拒绝一次排队操作，When 三种操作收到同一个协议码，Then 都说成本机的那一句：对端的原话
// 随它自己的界面语言变，前端认不出「已被 AI 读走」「这一轮已经结束」。
func TestPeerSvc_GivenThePeerRefuses_WhenQueueOperations_ThenTheReasonIsTheLocalOne(t *testing.T) {
	var refusal error
	url := fakePeerServer(t, peer.ProtobufInboundDeps{
		SteerSession: func(context.Context, wire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return nil, refusal
		},
		CancelSteerSession: func(context.Context, wire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
			return nil, refusal
		},
	})
	svc, _ := newTestSvc(t, url)
	ctx := context.Background()
	queue := map[string]func() error{
		"steer": func() error {
			_, err := svc.Steer(ctx, peer_svc.SteerRequest{Fingerprint: peerDesktop, ConversationID: convID(7), Text: "x"})
			return err
		},
		"change": func() error {
			_, err := svc.ChangeSteerMode(ctx, peer_svc.ChangeSteerModeRequest{Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: "q"})
			return err
		},
		"cancel": func() error {
			_, err := svc.CancelSteer(ctx, peer_svc.CancelSteerRequest{Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: "q"})
			return err
		},
	}
	english := i18n.WithLanguage(ctx, "en")
	for _, want := range []struct {
		op   string
		code int
	}{
		{"steer", code.ChatSteerNoActive}, {"steer", code.ChatSteerUnsupported},
		{"change", code.ChatSteerNoActive}, {"change", code.ChatCancelNotFound}, {"change", code.ChatSteerUnsupported},
		{"cancel", code.ChatSteerNoActive}, {"cancel", code.ChatCancelNotFound}, {"cancel", code.ChatCancelUnsupported},
	} {
		refusal = i18n.NewError(english, want.code)
		assert.EqualError(t, queue[want.op](), i18n.NewError(ctx, want.code).Error(), want.op)
	}
}
