package chat_svc_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover/queuetest"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// 桌面端把自己的队列交给附着的对端:同一套公共约定,从对端那一侧看、由对端来领。
func TestMessageQueue_ContractSeenByAPeer(t *testing.T) {
	queuetest.Run(t, func(t *testing.T, rec *queuetest.Recorder) queuetest.Fixture {
		t.Helper()
		f := newPeerQueue(t)
		f.attach(t, rec.Observe)
		return f
	})
}

func newPeerQueue(t *testing.T) *peerQueue {
	t.Helper()
	f := &peerQueue{desktopQueue: newDesktopQueueFixture(t, queuetest.NewRecorder()).(*desktopQueue)}
	f.rig.frameSeq.EXPECT().Load(gomock.Any(), int64(100)).Return(map[transcript_repo.FrameKey]int64{}, nil).AnyTimes()
	var latest atomic.Int64
	f.rig.frameSeq.EXPECT().Allocate(gomock.Any(), int64(100), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, keys []transcript_repo.FrameKey) (seqs []int64, err error) {
			for range keys {
				seqs = append(seqs, latest.Add(1))
			}
			return seqs, nil
		}).AnyTimes()
	return f
}

type peerHost interface {
	peerInbox
	AttachPeerSession(context.Context, wire.SessionAttachParams, chat_svc.PeerSessionSubscriber) (wire.SessionAttachResult, error)
	PullPeerSession(context.Context, wire.SessionPullParams, chat_svc.PeerSessionSubscriber) (wire.SessionPullResult, error)
	ClaimPeerSessionQueued(ctx context.Context, conversationID string, req chat_svc.ClaimQueuedMessagesRequest) (turnhandover.Claimed, error)
	StopPeerSession(ctx context.Context, conversationID string) (undelivered int, err error)
}

// queueSubscriber 是一个附着的对端,按到达的先后记下队列与终态帧。
type queueSubscriber struct {
	done    chan struct{}
	onQueue func(turnhandover.Snapshot)

	mu     sync.Mutex
	frames []any
}

func (s *queueSubscriber) Notify(_ string, params any) error {
	s.mu.Lock()
	s.frames = append(s.frames, params)
	s.mu.Unlock()
	if queue, ok := params.(*wire.MessageQueueFrame); ok && s.onQueue != nil {
		s.onQueue(protowire.MessageQueueSnapshotOf(queue))
	}
	return nil
}

func (s *queueSubscriber) Done() <-chan struct{} { return s.done }

func (s *queueSubscriber) seen() []any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.frames)
}

type peerQueue struct{ *desktopQueue }

func (f *peerQueue) host() peerHost { return f.rig.svc.(peerHost) }

func (f *peerQueue) attach(t *testing.T, onQueue func(turnhandover.Snapshot)) *queueSubscriber {
	t.Helper()
	sub := &queueSubscriber{done: make(chan struct{}), onQueue: onQueue}
	t.Cleanup(func() { close(sub.done) })
	attached, err := f.host().AttachPeerSession(f.rig.ctx, wire.SessionAttachParams{ConversationID: queueConversation}, sub)
	require.NoError(t, err)
	for cursor := int64(0); cursor < attached.LatestSeq; {
		page, err := f.host().PullPeerSession(f.rig.ctx, wire.SessionPullParams{ConversationID: queueConversation, Cursor: cursor}, sub)
		require.NoError(t, err)
		require.Greater(t, page.Cursor, cursor)
		cursor = page.Cursor
	}
	return sub
}

func (f *peerQueue) enqueue(t *testing.T, params wire.SteerParams) *chat_svc.EnqueueResponse {
	t.Helper()
	params.ConversationID = queueConversation
	got, err := f.host().EnqueuePeerSession(f.rig.ctx, params, chat_svc.PeerSessionSource{Device: "sha256:phone", Name: "iPhone"})
	require.NoError(t, err)
	return got
}

func (f *peerQueue) steer(t *testing.T, params wire.SteerParams) string {
	t.Helper()
	return f.enqueue(t, params).QueuedID
}

func (f *peerQueue) SendRead(t *testing.T, text string) (string, uint64) {
	return f.readAtOnce(func() *chat_svc.EnqueueResponse { return f.enqueue(t, wire.SteerParams{Text: text}) })
}

func (f *peerQueue) Senders() []queuetest.Sender {
	sender := func(kind queuetest.Kind, origin *agentruntime.TurnOrigin) queuetest.Sender {
		return queuetest.Sender{Kind: kind, Want: turnhandover.Source{Device: "sha256:phone", Name: "iPhone", Origin: origin},
			Send: func(t *testing.T, text string) string {
				return f.steer(t, wire.SteerParams{Text: text, Origin: origin})
			}}
	}
	return []queuetest.Sender{
		f.desktopQueue.Senders()[0], // 这台桌面自己的界面发的,对端也看得见
		sender(queuetest.KindDevice, nil),
		sender(queuetest.KindApp, &agentruntime.TurnOrigin{Kind: "app", Name: "周报", Person: "小王"}),
		sender(queuetest.KindPlugin, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Bob"}),
		sender(queuetest.KindAgrctl, &agentruntime.TurnOrigin{Kind: turnhandover.OriginAgrctl}),
	}
}

func (f *peerQueue) SendImage(t *testing.T, text string, png []byte) string {
	return f.steer(t, wire.SteerParams{Text: text, UserBlocks: []blocks.StoredBlock{storedPNG(t, png)}})
}

func (f *peerQueue) Claim(req queuetest.ClaimRequest) ([]queuetest.Claimed, error) {
	got, err := f.host().ClaimPeerSessionQueued(f.rig.ctx, queueConversation, chat_svc.ClaimQueuedMessagesRequest{
		ClaimID: req.ClaimID, Scope: chat_svc.ClaimScope(req.Scope), IDs: req.IDs, Discard: req.Discard,
	})
	if err != nil {
		return nil, err
	}
	out := []queuetest.Claimed{}
	for _, m := range got.Messages {
		claimed := queuetest.Claimed{ID: m.ID, Text: m.Text}
		for _, b := range m.Blocks {
			if image, ok := b.(blocks.ImageBlock); ok {
				claimed.Images = append(claimed.Images, image.Source.Inline)
			}
		}
		out = append(out, claimed)
	}
	return out, nil
}

func (f *peerQueue) StopCounted(t *testing.T) int {
	undelivered, err := f.host().StopPeerSession(f.rig.ctx, queueConversation)
	require.NoError(t, err)
	f.wait()
	return undelivered
}

// Load 是一个此刻才接上的对端收到的第一份。
func (f *peerQueue) Load(t *testing.T) turnhandover.Snapshot {
	first := make(chan turnhandover.Snapshot, 16)
	f.attach(t, func(snap turnhandover.Snapshot) { first <- snap })
	select {
	case snap := <-first:
		return snap
	case <-time.After(5 * time.Second):
		t.Fatal("接上之后没有收到队列")
		return turnhandover.Snapshot{}
	}
}

func queueIDs(entries []turnhandover.Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

// Given 对端附着着、还排着一条,When 对端停止这一轮,Then 应答说出有几条没送到,终态帧之前的最后一份
// 队列已经把它列进「未发送」。
func TestMessageQueue_APeerSeesUndeliveredBeforeTheTurnEnds(t *testing.T) {
	f := newPeerQueue(t)
	sub := f.attach(t, nil)
	id := f.steer(t, wire.SteerParams{Text: "没送到的"})

	undelivered, err := f.host().StopPeerSession(f.rig.ctx, queueConversation)
	require.NoError(t, err)
	assert.Equal(t, 1, undelivered)

	var before *wire.MessageQueueFrame
	require.Eventually(t, func() bool {
		before = nil
		for _, frame := range sub.seen() {
			switch v := frame.(type) {
			case *wire.MessageQueueFrame:
				before = v
			case wire.RunResultDoneFrame:
				return true
			}
		}
		return false
	}, 10*time.Second, time.Millisecond)
	require.NotNil(t, before)
	snap := protowire.MessageQueueSnapshotOf(before)
	assert.Empty(t, snap.Queued)
	assert.Equal(t, []string{id}, queueIDs(snap.Undelivered))
}

// Given 没送到的合起来超过一个应答,When 对端领取,Then 分几次交回,没领到的留在原处;每次换新的领取号。
func TestMessageQueue_APeerClaimsWhatOneResponseCanCarry(t *testing.T) {
	for _, scope := range []chat_svc.ClaimScope{chat_svc.ClaimQueued, chat_svc.ClaimUndelivered} {
		t.Run(string(scope), func(t *testing.T) {
			f := newPeerQueue(t)
			sent := make([]string, 3)
			for i := range sent {
				sent[i] = f.steer(t, wire.SteerParams{Text: strings.Repeat("x", 4<<20)})
			}
			if scope == chat_svc.ClaimUndelivered {
				f.Stop(t)
			}
			var got []string
			more := true
			for page := 0; more; page++ {
				require.Less(t, page, 3)
				claimed, err := f.host().ClaimPeerSessionQueued(f.rig.ctx, queueConversation, chat_svc.ClaimQueuedMessagesRequest{
					ClaimID: fmt.Sprint("c", page), Scope: scope,
				})
				require.NoError(t, err)
				_, err = protowire.ClaimResponseOf(claimed)
				require.NoError(t, err)
				if page == 0 {
					assert.True(t, claimed.More)
				}
				got, more = append(got, claimed.Removed...), claimed.More
			}
			assert.Equal(t, sent, got)
		})
	}
}

// Given 窗口重载过、错过了队列变化,When 一次取回全部,Then 有未处理消息的会话各一份,与打开那条会话
// 看到的一样;处理完就不再列出。
func TestMessageQueue_AllNonEmptyQueuesAtOnce(t *testing.T) {
	f := newPeerQueue(t)
	svc := f.rig.svc
	assert.Equal(t, []chat_svc.ChatMessageQueue{}, svc.MessageQueues(f.rig.ctx))

	left := f.steer(t, wire.SteerParams{Text: "没送到的"})
	require.Len(t, svc.MessageQueues(f.rig.ctx), 1)
	f.Stop(t)
	got := svc.MessageQueues(f.rig.ctx)
	require.Len(t, got, 1)
	assert.Equal(t, int64(100), got[0].SessionID)
	assert.Equal(t, f.desktopQueue.Load(t), got[0].Snapshot)
	assert.Equal(t, []string{left}, queueIDs(got[0].Undelivered))

	_, err := f.Claim(queuetest.ClaimRequest{ClaimID: "c1", Scope: turnhandover.ScopeUndelivered, Discard: true})
	require.NoError(t, err)
	assert.Empty(t, svc.MessageQueues(f.rig.ctx))
}
