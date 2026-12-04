package peerstream

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// changedCardTranscript 是会话 41 的转录:91 是用户那一行,92 是派了一个子代理的那一轮,
// 卡(subagentStatePeerBlocks)投影出 SubagentDone + SubagentModel 两帧。List 读到的是
// 此刻的 current。
type changedCardTranscript struct {
	mu      sync.Mutex
	current *chat_entity.Message
}

func cardMessageWithToolUses(toolUses int) *chat_entity.Message {
	return &chat_entity.Message{ID: 92, SessionID: 41, Role: "assistant", Seq: 2, Createtime: 2000,
		BlocksJSON: subagentStatePeerBlocks(toolUses)}
}

func (c *changedCardTranscript) set(msg *chat_entity.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current = msg
}

func (c *changedCardTranscript) list() []*chat_entity.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return []*chat_entity.Message{
		{ID: 91, SessionID: 41, Role: "user", Seq: 1, Createtime: 1000, BlocksJSON: `[{"type":"text","data":{"text":"派个子代理"}}]`},
		c.current,
	}
}

func setupChangedCardTest(t *testing.T) (*peerSessionTestDeps, *changedCardTranscript) {
	t.Helper()
	deps := setupPeerSessionTest(t)
	store := &changedCardTranscript{current: cardMessageWithToolUses(1)}
	expectPeerAttachLookups(context.Background(), deps)
	deps.message.EXPECT().List(context.Background(), int64(41)).DoAndReturn(
		func(context.Context, int64) ([]*chat_entity.Message, error) { return store.list(), nil }).AnyTimes()
	deps.message.EXPECT().Find(gomock.Any(), int64(92)).DoAndReturn(
		func(context.Context, int64) (*chat_entity.Message, error) { return store.list()[1], nil }).AnyTimes()
	return deps, store
}

func durableFrames(subscriber *peerRecordingSubscriber) []wire.EventFrame {
	var out []wire.EventFrame
	for _, record := range subscriber.notifications() {
		if frame, ok := record.params.(wire.EventFrame); ok && !frame.Preview {
			out = append(out, frame)
		}
	}
	return out
}

// Given 没有对端 attach
// When 卡的进度在库里变了
// Then 只有变了的 SubagentDone 那一帧取了新号(同一块里没变的 SubagentModel、别的帧都不取);
// 之后 attach 的对端从旧游标往后拉,只拿到这一帧
func TestPublishMessageChange_GivenNoViewer_ThenOnlyTheChangedFrameTakesANewSeq(t *testing.T) {
	deps, store := setupChangedCardTest(t)
	ctx := context.Background()
	_, err := New().AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, newRecordingPeerSubscriber())
	require.NoError(t, err)
	cursor := int64(deps.ledger.rowCount())

	before := cardMessageWithToolUses(1)
	store.set(cardMessageWithToolUses(2))
	deps.svc.PublishMessageChange(ctx, 41, before)
	require.Equal(t, int(cursor)+1, deps.ledger.rowCount())

	later := New()
	subscriber := newRecordingPeerSubscriber()
	_, err = later.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	page, err := later.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41), Cursor: cursor}, subscriber)
	require.NoError(t, err)
	require.Len(t, page.Notifications, 1)
	frame, ok := page.Notifications[0].Params.(*wire.EventFrame)
	require.True(t, ok)
	assert.Equal(t, cursor+1, frame.Seq)
	done, ok := frame.Event.(agentruntime.SubagentDone)
	require.True(t, ok, "变的是卡投影出的 SubagentDone")
	assert.Equal(t, "tu-1", done.ToolCallID)
	assert.Equal(t, 2, done.Info.ToolUses)
}

// Given 对端 attach 着
// When 同一份内容被当成改写报进来
// Then 一个号都不取,什么都不推
func TestPublishMessageChange_GivenUnchangedContent_ThenNothingIsAllocatedOrPushed(t *testing.T) {
	deps, _ := setupChangedCardTest(t)
	ctx := context.Background()
	subscriber := newRecordingPeerSubscriber()
	_, err := deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	rows := deps.ledger.rowCount()

	deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(1))

	assert.Equal(t, rows, deps.ledger.rowCount())
	assert.Empty(t, subscriber.notifications())
}

// Given 没有对端 attach,改写那一发正在台账里取号
// When 取号落库之前有对端 attach,装前缀时读到的是新内容配旧号
// Then 取号完成后这一帧仍以一个更新的号推给它 —— 游标已过旧号的对端不会错过这次改动
func TestPublishMessageChange_GivenAttachWhileAllocating_ThenTheAttachedViewerStillReceivesTheChange(t *testing.T) {
	deps, store := setupChangedCardTest(t)
	ctx := context.Background()
	_, err := New().AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, newRecordingPeerSubscriber())
	require.NoError(t, err)

	store.set(cardMessageWithToolUses(2))
	entered, release := deps.ledger.holdNextAllocate()
	published := make(chan struct{})
	go func() {
		defer close(published)
		deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(1))
	}()
	<-entered

	subscriber := newRecordingPeerSubscriber()
	_, err = deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	page, err := deps.svc.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	release()
	<-published

	require.Eventually(t, func() bool { return len(durableFrames(subscriber)) == 1 }, time.Second, time.Millisecond)
	frame := durableFrames(subscriber)[0]
	assert.Greater(t, frame.Seq, page.Cursor)
	done, ok := frame.Event.(agentruntime.SubagentDone)
	require.True(t, ok)
	assert.Equal(t, 2, done.Info.ToolUses)
}

// Given 对端 attach 着
// When 取号失败
// Then 这次改动不推给它(不让对端持有一个宿主认不回来的号)
func TestPublishMessageChange_GivenAllocationFails_ThenTheChangeIsWithheld(t *testing.T) {
	deps, store := setupChangedCardTest(t)
	ctx := context.Background()
	subscriber := newRecordingPeerSubscriber()
	_, err := deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)

	store.set(cardMessageWithToolUses(2))
	deps.ledger.failAllocate(errors.New("database is locked"))
	deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(1))

	assert.Empty(t, subscriber.notifications())
}

// Given 这条会话从没被 attach 过(台账里一个号都没有,这条消息的帧从没发出去过)
// When 卡在库里变了
// Then 不单独给变了的那一帧取号:之后 attach 时整条转录按投影顺序编号,卡的那一帧仍排在
// 它所在消息的前文之后,对端拿到的是新内容、顺序不变
func TestPublishMessageChange_GivenNeverPublishedSession_ThenTheChangeKeepsTranscriptOrder(t *testing.T) {
	deps, store := setupChangedCardTest(t)
	ctx := context.Background()

	store.set(cardMessageWithToolUses(2))
	deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(1))

	later := New()
	subscriber := newRecordingPeerSubscriber()
	_, err := later.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	page, err := later.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)

	var kinds []string
	var done agentruntime.SubagentDone
	for _, notification := range page.Notifications {
		frame, ok := notification.Params.(*wire.EventFrame)
		if !ok {
			continue
		}
		switch ev := frame.Event.(type) {
		case agentruntime.SubagentDone:
			kinds = append(kinds, "subagent_done")
			done = ev
		case agentruntime.SubagentModel:
			kinds = append(kinds, "subagent_model")
		default:
			kinds = append(kinds, "other")
		}
	}
	require.NotEmpty(t, kinds)
	assert.NotEqual(t, "subagent_done", kinds[0], "the card's frame must not jump ahead of the transcript it lives in: %v", kinds)
	assert.Less(t, indexOf(kinds, "other"), indexOf(kinds, "subagent_done"), "frames: %v", kinds)
	assert.Equal(t, 2, done.Info.ToolUses)
}

func indexOf(kinds []string, kind string) int {
	for i, k := range kinds {
		if k == kind {
			return i
		}
	}
	return -1
}

// Given 对端 attach 着,同一张卡被两处先后改写(先写的那一处报得晚)
// When 后写的先发布,先写的随后才发布
// Then 对端最后收到的仍是库里的最新内容,不被先写那一处改写后的旧内容盖回去
func TestPublishMessageChange_GivenOverlappingWriters_ThenTheLastFrameCarriesTheLatestContent(t *testing.T) {
	deps, store := setupChangedCardTest(t)
	ctx := context.Background()
	subscriber := newRecordingPeerSubscriber()
	_, err := deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	_, err = deps.svc.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)

	// 写入 A:1 → 2;写入 B:2 → 3。B 先发布,A 后发布。
	store.set(cardMessageWithToolUses(3))
	deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(2))
	deps.svc.PublishMessageChange(ctx, 41, cardMessageWithToolUses(1))

	require.Eventually(t, func() bool { return len(durableFrames(subscriber)) == 2 }, time.Second, time.Millisecond)
	var last agentruntime.SubagentDone
	for _, frame := range durableFrames(subscriber) {
		if done, ok := frame.Event.(agentruntime.SubagentDone); ok {
			last = done
		}
	}
	assert.Equal(t, 3, last.Info.ToolUses)
}
