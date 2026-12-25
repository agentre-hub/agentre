package peer_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/peer"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/peer_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const peerDesktop = "sha256:peer-desktop"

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
		{Turn: &peer_svc.PeerTurn{}},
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
		CancelSteerSession: func(context.Context, wire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) { return nil, nil },
		ClaimQueued: func(context.Context, string, chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			return turnhandover.Claimed{}, refusal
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
		"claim": func() error {
			_, err := svc.ClaimQueued(ctx, peer_svc.ClaimQueuedRequest{Fingerprint: peerDesktop, ConversationID: convID(7), ClaimID: "c", Scope: chat_svc.ClaimQueued})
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
		{"claim", code.ChatSteerNoActive}, {"claim", code.ChatCancelNotFound}, {"claim", code.ChatCancelUnsupported},
	} {
		refusal = i18n.NewError(english, want.code)
		assert.EqualError(t, queue[want.op](), i18n.NewError(ctx, want.code).Error(), want.op)
	}
}

func awaitQueue(t *testing.T, emitter *spyEmitter) peer_svc.PeerMessageQueue {
	t.Helper()
	select {
	case queue := <-emitter.queues:
		return queue
	case <-time.After(5 * time.Second):
		t.Fatal("没有收到对端的队列")
		return peer_svc.PeerMessageQueue{}
	}
}

// Given 接着一条对端会话,When 对端的队列变化,Then 原样转给前端并留着最后一份给后打开的界面;对端
// 重启后换了运行编号,版本号从头数起也照收;关掉标签页之后不再留着。
func TestPeerSvc_GivenAttachedRemoteConversation_WhenTheQueueChanges_ThenTheLastOneIsKept(t *testing.T) {
	subscribers := make(chan chat_svc.PeerSessionSubscriber, 1)
	url := fakePeerServer(t, peer.ProtobufInboundDeps{AttachSession: func(_ context.Context, p wire.SessionAttachParams, subscriber chat_svc.PeerSessionSubscriber) (wire.SessionAttachResult, error) {
		subscribers <- subscriber
		return wire.SessionAttachResult{ConversationID: p.ConversationID}, nil
	}})
	svc, emitter := newTestSvc(t, url)
	assert.Nil(t, svc.MessageQueue(peerDesktop, convID(7)))
	_, err := svc.Attach(context.Background(), peer_svc.AttachRequest{Fingerprint: peerDesktop, ConversationID: convID(7)})
	require.NoError(t, err)
	host := <-subscribers

	entry := turnhandover.Entry{ID: "q-1", Text: "看图", ImageCount: 1, Source: turnhandover.Source{Device: "sha256:phone", Name: "iPhone"}}
	for _, snap := range []turnhandover.Snapshot{
		{HostRunID: "run-1", Revision: 4, Queued: []turnhandover.Entry{entry}, Undelivered: []turnhandover.Entry{}},
		{HostRunID: "run-1", Revision: 9, Queued: []turnhandover.Entry{}, Undelivered: []turnhandover.Entry{entry}},
		{HostRunID: "run-2", Revision: 1, Queued: []turnhandover.Entry{}, Undelivered: []turnhandover.Entry{}},
	} {
		require.NoError(t, host.Notify(wire.NotifyMessageQueue, protowire.MessageQueueFrameOf(convID(7), snap)))
		want := peer_svc.PeerMessageQueue{Fingerprint: peerDesktop, ConversationID: convID(7), Snapshot: snap}
		assert.Equal(t, want, awaitQueue(t, emitter))
		require.NotNil(t, svc.MessageQueue(peerDesktop, convID(7)))
		assert.Equal(t, want, *svc.MessageQueue(peerDesktop, convID(7)))
	}
	require.NoError(t, svc.Detach(context.Background(), peerDesktop, convID(7)))
	assert.Nil(t, svc.MessageQueue(peerDesktop, convID(7)))
}

// Given 接着的会话,When 连接断了,Then 前端得知是哪几条、最后看到的队列还留着,再接一次就收到对端此刻
// 的一份;用户自己关掉标签页不算断线。
func TestPeerSvc_GivenAttachedRemoteConversation_WhenTheConnectionDrops_ThenTheFrontendCanAttachAgain(t *testing.T) {
	var attaches atomic.Int32
	deps := peer.ProtobufInboundDeps{
		VerifyAccountCredential: func(context.Context, string) (auth.Introspection, error) {
			return auth.Introspection{PeerFingerprint: "sha256:test-peer"}, nil
		},
		AttachSession: func(_ context.Context, p wire.SessionAttachParams, subscriber chat_svc.PeerSessionSubscriber) (wire.SessionAttachResult, error) {
			n := attaches.Add(1)
			err := subscriber.Notify(wire.NotifyMessageQueue, protowire.MessageQueueFrameOf(p.ConversationID, turnhandover.Snapshot{
				HostRunID: fmt.Sprint("run-", n), Revision: 1,
			}))
			return wire.SessionAttachResult{ConversationID: p.ConversationID}, err
		},
	}
	url := fakePeerServer(t, deps)
	dialer := &droppingDialer{directDialer: directDialer{url: url}}
	svc, emitter := newTestSvcWith(t, dialer)
	attach := func() string {
		t.Helper()
		_, err := svc.Attach(context.Background(), peer_svc.AttachRequest{Fingerprint: peerDesktop, ConversationID: convID(7)})
		require.NoError(t, err)
		return awaitQueue(t, emitter).HostRunID
	}
	assert.Equal(t, "run-1", attach())
	dialer.drop()
	select {
	case gone := <-emitter.disconnected:
		assert.Equal(t, peer_svc.PeerDisconnected{Fingerprint: peerDesktop, ConversationIDs: []string{convID(7)}}, gone)
	case <-time.After(5 * time.Second):
		t.Fatal("前端不知道连接断了")
	}
	require.NotNil(t, svc.MessageQueue(peerDesktop, convID(7)))
	assert.Equal(t, "run-1", svc.MessageQueue(peerDesktop, convID(7)).HostRunID)
	assert.Equal(t, "run-2", attach())

	require.NoError(t, svc.Detach(context.Background(), peerDesktop, convID(7)))
	<-dialer.last().Closed()
	assert.Never(t, func() bool { return len(emitter.disconnected) > 0 }, 50*time.Millisecond, time.Millisecond)
}

// Given 对端一次装不下全部,When 领取,Then 换着领取号领完,前端一次得到全部内容;同一个领取号重试
// 走的是同一串领取号,对端才认得出来。
func TestPeerSvc_GivenMoreThanOneResponse_WhenClaiming_ThenEverythingComesBackTogether(t *testing.T) {
	var ids []string
	pages := []turnhandover.Claimed{
		{Removed: []string{"a"}, More: true, Messages: []turnhandover.Message{{ID: "a", Text: "看图", Blocks: []blocks.ContentBlock{
			blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2, 3}}},
		}}}},
		{Removed: []string{"b"}, Messages: []turnhandover.Message{{ID: "b", Text: "第二条"}}},
	}
	var second error
	url := fakePeerServer(t, claimDeps(func(_ context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
		assert.Equal(t, convID(7), conversationID)
		assert.Equal(t, chat_svc.ClaimUndelivered, req.Scope)
		assert.Equal(t, []string{"a", "b"}, req.IDs)
		ids = append(ids, req.ClaimID)
		if len(ids)%2 == 0 {
			return pages[1], second
		}
		return pages[0], nil
	}))
	svc, _ := newTestSvc(t, url)
	req := peer_svc.ClaimQueuedRequest{
		Fingerprint: peerDesktop, ConversationID: convID(7), ClaimID: "c1", Scope: chat_svc.ClaimUndelivered, IDs: []string{"a", "b"},
	}
	for range 2 {
		got, err := svc.ClaimQueued(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, []chat_svc.ClaimedMessage{
			{ID: "a", Text: "看图", Images: []chat_svc.SendImage{{DataURL: "data:image/png;base64,AQID"}}},
			{ID: "b", Text: "第二条", Images: []chat_svc.SendImage{}},
		}, got.Messages)
	}
	require.Len(t, ids, 4)
	assert.NotEqual(t, ids[0], ids[1], "同一个领取号只会拿回同一批")
	assert.Equal(t, ids[:2], ids[2:])

	second = i18n.NewError(context.Background(), code.ChatCancelNotFound)
	got, err := svc.ClaimQueued(context.Background(), req)
	require.NoError(t, err, "先领到的已经离开对端,不能跟着后面的一起丢掉")
	assert.Len(t, got.Messages, 1)
}

func claimDeps(claim func(context.Context, string, chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error)) peer.ProtobufInboundDeps {
	return peer.ProtobufInboundDeps{
		CancelSteerSession: func(context.Context, wire.CancelSteerParams) (*chat_svc.CancelQueuedResponse, error) { return nil, nil },
		ClaimQueued:        claim,
	}
}

// Given 插话由前端编号,When 发往对端,Then 编号与这台电脑的名字一起过线。
func TestPeerSvc_GivenAFrontendID_WhenSteer_ThenItAndTheDeviceNameTravel(t *testing.T) {
	var got wire.SteerParams
	url := fakePeerServer(t, peer.ProtobufInboundDeps{SteerSession: func(_ context.Context, p wire.SteerParams, _ chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
		got = p
		return &chat_svc.EnqueueResponse{Queued: true, QueuedID: p.QueuedID}, nil
	}})
	svc, _ := newTestSvc(t, url)
	receipt, err := svc.Steer(context.Background(), peer_svc.SteerRequest{Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: "q-1", Text: "x"})
	require.NoError(t, err)
	host, err := os.Hostname()
	require.NoError(t, err)
	assert.Equal(t, []string{"q-1", "q-1", host}, []string{got.QueuedID, receipt.QueuedID, got.SourceDeviceName})
}

// 前端要分得出:没有在跑的一轮、这一条已经没有了、不知道对端收没收到、对端拒绝了。
func TestPeerSvc_GivenAFailedQueueOperation_ThenTheFrontendCanTellWhy(t *testing.T) {
	codeOf := func(err error) int {
		var coded *httputils.Error
		if errors.As(err, &coded) {
			return coded.Code
		}
		return 0
	}
	ctx := context.Background()
	steer := peer_svc.SteerRequest{Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: "q", Text: "x"}
	claim := peer_svc.ClaimQueuedRequest{Fingerprint: peerDesktop, ConversationID: convID(7), ClaimID: "c", Scope: chat_svc.ClaimQueued}

	t.Run("对端答了", func(t *testing.T) {
		var refusal error
		deps := claimDeps(func(context.Context, string, chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			return turnhandover.Claimed{}, refusal
		})
		deps.SteerSession = func(context.Context, wire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			return nil, refusal
		}
		svc, _ := newTestSvc(t, fakePeerServer(t, deps))
		for _, want := range []struct{ host, seen int }{
			{code.ChatSteerNoActive, code.ChatSteerNoActive}, {code.ChatCancelNotFound, code.ChatCancelNotFound},
			{code.ChatQueuedIDExists, 0}, {code.ChatSteerInternal, 0},
			// 对端把它转给会话所在的 agentred 之后断了线:那边可能已经收下,当成被拒绝会让用户重发成两份。
			{code.RemoteRunnerConnectionLost, code.RemoteRunnerConnectionLost},
		} {
			refusal = i18n.NewError(ctx, want.host)
			_, err := svc.ClaimQueued(ctx, claim)
			require.Error(t, err)
			assert.Equal(t, want.seen, codeOf(err), want.host)
			_, err = svc.Steer(ctx, steer)
			require.Error(t, err)
			assert.Equal(t, want.seen, codeOf(err), want.host)
			_, err = svc.ChangeSteerMode(ctx, peer_svc.ChangeSteerModeRequest{Fingerprint: peerDesktop, ConversationID: convID(7), QueuedID: "q", Mode: agentruntime.DeliverNow})
			require.Error(t, err)
			assert.Equal(t, want.seen, codeOf(err), want.host)
		}
	})

	t.Run("领到一半对端与 agentred 断了线", func(t *testing.T) {
		var claims []string
		svc, _ := newTestSvc(t, fakePeerServer(t, claimDeps(func(_ context.Context, _ string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			claims = append(claims, req.ClaimID)
			if len(claims) == 2 {
				return turnhandover.Claimed{}, i18n.NewError(ctx, code.RemoteRunnerConnectionLost)
			}
			return turnhandover.Claimed{Removed: []string{req.ClaimID}, Messages: []turnhandover.Message{{ID: req.ClaimID}}, More: req.ClaimID == "c"}, nil
		})))
		_, err := svc.ClaimQueued(ctx, claim)
		assert.Equal(t, code.RemoteRunnerConnectionLost, codeOf(err))
		got, err := svc.ClaimQueued(ctx, claim)
		require.NoError(t, err)
		assert.Len(t, got.Messages, 2)
		assert.Equal(t, []string{"c", "c/2", "c", "c/2"}, claims, "重试走同一串领取号")
	})

	t.Run("应答没回来", func(t *testing.T) {
		dialer := &droppingDialer{}
		deps := claimDeps(func(context.Context, string, chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error) {
			dialer.drop()
			return turnhandover.Claimed{}, nil
		})
		deps.SteerSession = func(context.Context, wire.SteerParams, chat_svc.PeerSessionSource) (*chat_svc.EnqueueResponse, error) {
			dialer.drop()
			return nil, nil
		}
		dialer.url = fakePeerServer(t, deps)
		svc, _ := newTestSvcWith(t, dialer)
		_, err := svc.ClaimQueued(ctx, claim)
		assert.Equal(t, code.RemoteRunnerConnectionLost, codeOf(err), "%v", err)
		_, err = svc.Steer(ctx, steer)
		assert.Equal(t, code.RemoteRunnerConnectionLost, codeOf(err), "%v", err)
	})

	t.Run("连不上", func(t *testing.T) {
		svc, _ := newTestSvcWith(t, &droppingDialer{refuse: server_svc.ErrDesktopAppNotRunning})
		_, err := svc.ClaimQueued(ctx, claim)
		assert.Equal(t, code.RemoteRunnerConnectionLost, codeOf(err), "重试一次没送达的领取时,上一次领没领到仍不知道")
		assert.ErrorIs(t, err, server_svc.ErrDesktopAppNotRunning)
		_, err = svc.Steer(ctx, steer)
		assert.Zero(t, codeOf(err), "确知没发出去,不是结果未知")
		assert.ErrorIs(t, err, server_svc.ErrDesktopAppNotRunning)
	})
}

// droppingDialer 拨出去的连接可以从外面断掉;refuse 非 nil 时拨不通。
type droppingDialer struct {
	directDialer
	refuse error

	mu    sync.Mutex
	conns []client.ProtobufConnection
}

func (d *droppingDialer) DialDesktopRelay(ctx context.Context, target devicefp.Carrier, self devicefp.Initiator) (client.ProtobufConnection, error) {
	if d.refuse != nil {
		return nil, d.refuse
	}
	conn, err := d.directDialer.DialDesktopRelay(ctx, target, self)
	if err == nil {
		d.mu.Lock()
		d.conns = append(d.conns, conn)
		d.mu.Unlock()
	}
	return conn, err
}

func (d *droppingDialer) last() client.ProtobufConnection {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conns[len(d.conns)-1]
}

func (d *droppingDialer) drop() { _ = d.last().Close() }
