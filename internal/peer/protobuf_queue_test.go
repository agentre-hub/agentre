package peer

import (
	"context"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// Given 对端转交一条插话,When 它写明 / 没写明是替谁提交的,Then 来源照写明的,没写明就是连接上认证过
// 的那台设备,名字用对端报的;应用、插件与 agrctl 照实标。
func TestDesktopSteer_RecordsWhoSubmittedIt(t *testing.T) {
	app := &agentruntime.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}
	for _, tc := range []struct {
		name string
		sent remotewire.SteerParams
		want chat_svc.PeerSessionSource
	}{
		{"什么都没写", remotewire.SteerParams{}, chat_svc.PeerSessionSource{Device: "sha256:caller"}},
		{"只报了自己的名字", remotewire.SteerParams{SourceDeviceName: "书房"}, chat_svc.PeerSessionSource{Device: "sha256:caller", Name: "书房"}},
		{"替别的设备转交", remotewire.SteerParams{SourceDevice: "sha256:phone", SourceDeviceName: "iPhone", Origin: app}, chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got remotewire.SteerParams
			var source chat_svc.PeerSessionSource
			client, ctx := peerControlClient(t, ProtobufInboundDeps{
				SteerSession: func(_ context.Context, p remotewire.SteerParams, src chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
					got, source = p, src
					return &chat_svc.EnqueueResponse{Queued: true, QueuedID: p.QueuedID}, nil
				},
			})
			tc.sent.ConversationID, tc.sent.QueuedID, tc.sent.Text = convID(7), "q-1", "x"
			receipt, err := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer").Steer(ctx, tc.sent)
			require.NoError(t, err)
			assert.Equal(t, tc.want, source)
			assert.Equal(t, tc.sent.Origin, got.Origin)
			assert.Equal(t, []string{"q-1", "q-1"}, []string{got.QueuedID, receipt.QueuedID}, "沿用调用方的编号")
		})
	}
}

// 编号重复与 agentred 答同一个码。
func TestDesktopSteer_ADuplicateIDIsAnInvalidRequest(t *testing.T) {
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		SteerSession: func(context.Context, remotewire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return nil, i18n.NewError(context.Background(), code.ChatQueuedIDExists)
		},
	})
	_, err := wirecall.RuntimeSteer(ctx, &outboundProtoClient{conn: client}, &agentrewire.RuntimeSteerRequest{ConversationId: convID(7), QueuedId: "q", Text: "x"})
	var refused *rpcerror.Error
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, int32(rpcerror.CodeInvalidParams), refused.Code)
}

// Given 桌面端排着带图的消息,When 对端领取,Then 请求原样到达会话层,完整正文、原图与 More 都交回;
// 已经被 AI 读走时对端分得出来。
func TestDesktopServesClaims(t *testing.T) {
	var conversation string
	var got chat_svc.ClaimQueuedMessagesRequest
	claimed := turnhandover.Claimed{
		Messages: []turnhandover.Message{{ID: "q-1", Text: "看图", Blocks: []blocks.ContentBlock{
			blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2, 3}}},
		}}},
		Removed: []string{"q-1"}, More: true,
	}
	var refusal error
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		CancelSteerSession: func(context.Context, remotewire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
			t.Error("领取当成了撤回")
			return nil, nil
		},
		ClaimQueued: func(_ context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			conversation, got = conversationID, req
			return claimed, refusal
		},
	})
	out := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer")
	req := chat_svc.ClaimQueuedMessagesRequest{ClaimID: "c1", Scope: chat_svc.ClaimUndelivered, IDs: []string{"q-1", "q-2"}, Discard: true}

	answer, err := out.ClaimQueued(ctx, convID(7), req)
	require.NoError(t, err)
	assert.Equal(t, convID(7), conversation)
	assert.Equal(t, req, got)
	assert.Equal(t, []string{"q-1"}, answer.Removed)
	assert.True(t, answer.More)
	require.Len(t, answer.Messages, 1)
	assert.Equal(t, "看图", answer.Messages[0].Text)
	assert.Equal(t, chat_svc.ClaimedMessagesOf(claimed.Messages), chat_svc.ClaimedMessagesOf(answer.Messages), "原图也交回")

	refusal = i18n.NewError(ctx, code.ChatCancelNotFound)
	_, err = out.ClaimQueued(ctx, convID(7), req)
	require.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
}

// Given 会话跑在 agentred 上、转交的请求没等到应答就断了线,When 对端插话、改送达方式、撤回或领取,
// Then 它得到的是「结果不明」,与拒绝分得开。
func TestDesktopQueue_AnUnansweredHostIsNotARefusal(t *testing.T) {
	lost := i18n.NewError(context.Background(), code.RemoteRunnerConnectionLost)
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		SteerSession: func(context.Context, remotewire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return nil, lost
		},
		CancelSteerSession: func(context.Context, remotewire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) {
			return nil, lost
		},
		ClaimQueued: func(context.Context, string, chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			return turnhandover.Claimed{}, lost
		},
	})
	caller := &outboundProtoClient{conn: client}
	steer := func(req *agentrewire.RuntimeSteerRequest) func() error {
		return func() error { _, err := wirecall.RuntimeSteer(ctx, caller, req); return err }
	}
	cancel := func(req *agentrewire.RuntimeCancelSteerRequest) func() error {
		return func() error { _, err := wirecall.RuntimeCancelSteer(ctx, caller, req); return err }
	}
	for name, call := range map[string]func() error{
		"插话":    steer(&agentrewire.RuntimeSteerRequest{ConversationId: convID(7), QueuedId: "q", Text: "x"}),
		"改送达方式": steer(&agentrewire.RuntimeSteerRequest{ConversationId: convID(7), QueuedId: "q", Mode: "now", ChangeMode: true}),
		"撤回":    cancel(&agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(7), QueuedId: "q"}),
		"领取":    cancel(&agentrewire.RuntimeCancelSteerRequest{ConversationId: convID(7), ClaimId: "c", Scope: turnhandover.ScopeQueued}),
	} {
		var failed *rpcerror.Error
		require.ErrorAs(t, call(), &failed, name)
		assert.Equal(t, int32(rpcerror.CodeRuntimeOutcomeUnknown), failed.Code, name)
	}
}

// 应答里的队列版本原样交回:发来插话的一端据它认出哪一份快照算上了这一条。
func TestDesktopSteer_ReportsTheQueueRevision(t *testing.T) {
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		SteerSession: func(_ context.Context, p remotewire.SteerParams, _ chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return &chat_svc.EnqueueResponse{Queued: true, QueuedID: p.QueuedID, QueueRevision: 12}, nil
		},
	})
	got, err := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer").Steer(ctx, remotewire.SteerParams{ConversationID: convID(7), QueuedID: "q", Text: "x"})
	require.NoError(t, err)
	assert.Equal(t, uint64(12), got.QueueRevision)
}

// Given 附着着一条桌面端会话,When 它的队列变化,Then 观看的一端得到与执行端自己的界面一样的快照。
func TestOutboundHandleQueue_DeliversTheHostSnapshot(t *testing.T) {
	var subscriber chat_svc.PeerSessionSubscriber
	client, ctx := peerControlClient(t, ProtobufInboundDeps{
		AttachSession: func(_ context.Context, p remotewire.SessionAttachParams, sub chat_svc.PeerSessionSubscriber) (remotewire.SessionAttachResult, error) {
			subscriber = sub
			return remotewire.SessionAttachResult{ConversationID: p.ConversationID}, nil
		},
	})
	type received struct {
		conversation string
		queue        turnhandover.Snapshot
	}
	seen := make(chan received, 1)
	out := NewOutbound(&outboundProtoClient{conn: client}, "sha256:peer")
	out.HandleQueue(func(conversationID string, queue turnhandover.Snapshot) { seen <- received{conversationID, queue} })
	_, err := out.Attach(ctx, remotewire.SessionAttachParams{ConversationID: convID(7)})
	require.NoError(t, err)

	want := turnhandover.Snapshot{
		HostRunID: "run-1", Revision: 4, Queued: []turnhandover.Entry{},
		Undelivered: []turnhandover.Entry{{ID: "q-1", Text: "没送到", Source: turnhandover.Source{Device: "sha256:phone", Name: "iPhone"}}},
	}
	require.NoError(t, subscriber.Notify(remotewire.NotifyMessageQueue, protowire.MessageQueueFrameOf(convID(7), want)))
	select {
	case got := <-seen:
		assert.Equal(t, received{convID(7), want}, got)
	case <-time.After(5 * time.Second):
		t.Fatal("没有收到队列")
	}
}
