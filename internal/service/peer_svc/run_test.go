package peer_svc_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/peer"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/peer_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 对端一条会话**空闲**时,插话(runtime.steer)没有轮次可插,对端一律回
// ErrNoActiveTurn —— 用户在 Peer Tab 里对着一条闲着的会话怎么发都发不出去。
// 控制台在这种局面下发的是 runtime.run:对端的 RunPeerSession 解析得出这条对话,
// 于是在**同一条**对话上起新一轮。桌面端出站此前缺这一条路。
//
// 判据是「同一条对话」:RunFresh 自己铸号,拿它顶替等于在对端另开一条会话,
// 用户绑着的那条仍然空着。
func TestPeerSvc_GivenIdleRemoteConversation_WhenRun_ThenFreshTurnLandsOnThatSameConversation(t *testing.T) {
	var got wire.RunParams
	var source chat_svc.PeerSessionSource
	url := fakePeerServer(t, peer.ProtobufInboundDeps{RunSession: func(_ context.Context, p wire.RunParams, src chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error) {
		got = p
		source = src
		return &chat_svc.SendResponse{SessionID: 42}, nil
	}})
	svc, _ := newTestSvc(t, url)

	ack, err := svc.Run(context.Background(), peer_svc.RunRequest{
		Fingerprint:    "sha256:peer-desktop",
		ConversationID: convID(7),
		UserText:       "接着干",
		SurfaceReplies: []agentruntime.SurfaceReply{pollReply},
	})
	require.NoError(t, err)

	assert.Equal(t, []agentruntime.SurfaceReply{pollReply}, got.SurfaceReplies,
		"对端据它判定那一段已经定格")
	assert.Equal(t, convID(7), got.ConversationID,
		"既有对话的身份必须原样过线 —— 铸个新号就是在对端另开一条会话")
	assert.False(t, got.FreshSession,
		"这条对话对端已经有了:声明「必须全新」会让别的执行端丢掉上下文")
	assert.Equal(t, "接着干", got.UserText)
	assert.Equal(t, devicefp.Initiator("sha256:local-desktop"), got.SourceDevice,
		"本机在这条通道上是发起方,这一轮的用户消息要记在本机名下")
	assert.Equal(t, devicefp.Initiator("sha256:test-peer"), source.Device,
		"入站那一侧仍按连接认下的身份盖章")
	assert.Equal(t, convID(7), ack.ConversationID)
}

var pollReply = agentruntime.SurfaceReply{
	Message: 1, Surface: "tag:poll", Digest: "d1", Values: json.RawMessage(`{"cups":2}`), Text: "接着干",
}

// 空指纹 / 空对话号是调用方的 bug,不该变成一次拨号。
func TestPeerSvc_GivenMissingAddressing_WhenRun_ThenRejectsWithoutDialing(t *testing.T) {
	svc, _ := newTestSvc(t, fakePeerServer(t, peer.ProtobufInboundDeps{}))

	_, err := svc.Run(context.Background(), peer_svc.RunRequest{
		ConversationID: convID(7), UserText: "x",
	})
	require.Error(t, err)

	_, err = svc.Run(context.Background(), peer_svc.RunRequest{
		Fingerprint: "sha256:peer-desktop", UserText: "x",
	})
	require.Error(t, err)
}

// Given 对端一条会话正在跑，When 从这里发一条带图的「中断」消息，再改它的送达方式，
// Then 方式与图片原样到达对端，两次都交回对端的回执与它认的号。
func TestPeerSvc_GivenRunningRemoteConversation_WhenSteer_ThenModeImagesAndReceiptSurvive(t *testing.T) {
	var got []wire.SteerParams
	url := fakePeerServer(t, peer.ProtobufInboundDeps{SteerSession: func(_ context.Context, p wire.SteerParams, _ chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
		got = append(got, p)
		return &chat_svc.EnqueueResponse{Queued: true, QueuedID: "desktop-42", Mode: p.Mode, State: agentruntime.SteerSent, Cancellable: true, CanSendNow: true}, nil
	}})
	svc, _ := newTestSvc(t, url)

	receipt, err := svc.Steer(context.Background(), peer_svc.SteerRequest{
		Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), Text: "看这张",
		Mode: agentruntime.DeliverNow, Images: []chat_svc.SendImage{{DataURL: "data:image/png;base64,AQID"}},
	})
	require.NoError(t, err)
	assert.Equal(t, wire.SteerResult{QueuedID: "desktop-42", Mode: agentruntime.DeliverNow, State: agentruntime.SteerSent, Cancellable: true, CanSendNow: true}, receipt)

	receipt, err = svc.ChangeSteerMode(context.Background(), peer_svc.ChangeSteerModeRequest{
		Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), QueuedID: "desktop-42", Mode: agentruntime.DeliverAfterTurn,
	})
	require.NoError(t, err)
	assert.Equal(t, agentruntime.DeliverAfterTurn, receipt.Mode)

	require.Len(t, got, 2)
	assert.Equal(t, agentruntime.DeliverNow, got[0].Mode)
	assert.False(t, got[0].ChangeMode)
	images, err := blocks.DecodeAll(got[0].UserBlocks)
	require.NoError(t, err)
	assert.Equal(t, []blocks.ContentBlock{blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2, 3}}}}, images)
	assert.True(t, got[1].ChangeMode)
	assert.Equal(t, "desktop-42", got[1].QueuedID)
	assert.Equal(t, convID(7), got[1].ConversationID)
}

// 不合规的图片在本端就拒绝，不发一条丢了图的消息过去。
func TestPeerSvc_GivenMalformedImage_WhenSteer_ThenNothingIsSent(t *testing.T) {
	sent := false
	url := fakePeerServer(t, peer.ProtobufInboundDeps{SteerSession: func(context.Context, wire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
		sent = true
		return &chat_svc.EnqueueResponse{}, nil
	}})
	svc, _ := newTestSvc(t, url)

	_, err := svc.Steer(context.Background(), peer_svc.SteerRequest{
		Fingerprint: "sha256:peer-desktop", ConversationID: convID(7), Text: "看这张",
		Images: []chat_svc.SendImage{{DataURL: "not-an-image"}},
	})
	require.Error(t, err)
	assert.False(t, sent)
}

// Given 首条消息只有一张图、没有文字，When 把新对话派到另一台桌面端，Then 图片随首轮
// 过线 —— 丢了图对端就会跑一轮「用户以为发了图、模型没看见」的对话。
func TestPeerSvc_GivenImageOnlyFirstMessage_WhenRunFresh_ThenImageReachesPeer(t *testing.T) {
	var got wire.RunParams
	url := fakePeerServer(t, peer.ProtobufInboundDeps{RunSession: func(_ context.Context, p wire.RunParams, _ chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error) {
		got = p
		return &chat_svc.SendResponse{SessionID: 42}, nil
	}})
	svc, _ := newTestSvc(t, url)

	_, err := svc.RunFresh(context.Background(), peer_svc.RunFreshRequest{
		Fingerprint: "sha256:peer-desktop", AgentID: 3,
		Images: []chat_svc.SendImage{{DataURL: "data:image/png;base64,AQID"}},
	})
	require.NoError(t, err)

	images, err := blocks.DecodeAll(got.UserBlocks)
	require.NoError(t, err)
	assert.Equal(t, []blocks.ContentBlock{blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2, 3}}}}, images)
}

// 不合规的图片在本端就拒绝，不在对端开出一条丢了图的新对话。
func TestPeerSvc_GivenMalformedImage_WhenRunFresh_ThenNoConversationIsStarted(t *testing.T) {
	started := false
	url := fakePeerServer(t, peer.ProtobufInboundDeps{RunSession: func(context.Context, wire.RunParams, chat_svc.PeerSessionSource) (*chat_svc.SendResponse, error) {
		started = true
		return &chat_svc.SendResponse{SessionID: 42}, nil
	}})
	svc, _ := newTestSvc(t, url)

	_, err := svc.RunFresh(context.Background(), peer_svc.RunFreshRequest{
		Fingerprint: "sha256:peer-desktop", AgentID: 3, UserText: "看这张",
		Images: []chat_svc.SendImage{{DataURL: "data:image/png;base64,???"}},
	})
	require.Error(t, err)
	assert.False(t, started)
}
