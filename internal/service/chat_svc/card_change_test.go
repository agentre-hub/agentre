package chat_svc

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
)

// 桌面端会话里一张更早消息里的卡改了状态(迟到的完成、恢复、停止……),这次改动不随任何一轮
// 的发布走。规格 2026-12-01「同步到网页」:它要以新的持久序号重新发出 —— 没人在线时号照样
// 落进台账,在线的对端马上收到;内容没变就不取号;卡留在原消息里。

// cardTranscript 是会话 41 的转录在库里的替身:91 是用户那一行,92 是派了一个后台子代理的
// 那一轮(tool_use + subagent_state)。仓储的读写都落在它上面,读出的是副本。
type cardTranscript struct {
	mu       sync.Mutex
	status   string
	toolUses int
}

func (c *cardTranscript) message(id int64) *chat_entity.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch id {
	case 91:
		return &chat_entity.Message{ID: 91, SessionID: 41, Role: "user", Seq: 1, Createtime: 1000,
			BlocksJSON: `[{"type":"text","data":{"text":"派个子代理"}}]`}
	case 92:
		card, _ := json.Marshal(map[string]any{
			"parent_tool_call_id": "tu-1", "task_id": "t-1", "kind": "local_agent",
			"description": "跑测试", "status": c.status, "tool_uses": c.toolUses,
		})
		return &chat_entity.Message{ID: 92, SessionID: 41, Role: "assistant", Seq: 2, Createtime: 2000,
			BlocksJSON: `[{"type":"text","data":{"text":"这就派"}},` +
				`{"type":"tool_use","data":{"id":"tu-1","name":"Agent","input":{"description":"跑测试"}}},` +
				`{"type":"subagent_state","data":` + string(card) + `}]`}
	}
	return nil
}

func (c *cardTranscript) list() []*chat_entity.Message {
	return []*chat_entity.Message{c.message(91), c.message(92)}
}

func (c *cardTranscript) setToolUses(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.toolUses = n
}

func (c *cardTranscript) setStatus(status string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status = status
}

// expectCardTranscript 让会话 41 的 attach 与卡片读写都落在 store 上。
func expectCardTranscript(deps *peerSessionTestDeps, store *cardTranscript) *chat_entity.Session {
	sess := &chat_entity.Session{ID: 41, AgentID: 7, AgentStatus: "idle", ConversationID: convID(41)}
	deps.session.EXPECT().Find(gomock.Any(), int64(41)).Return(sess, nil).AnyTimes()
	deps.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(agentForPeerSession(), nil).AnyTimes()
	deps.engine.EXPECT().Find(gomock.Any(), int64(11)).Return(nil, nil).AnyTimes()
	deps.message.EXPECT().List(gomock.Any(), int64(41)).DoAndReturn(
		func(context.Context, int64) ([]*chat_entity.Message, error) { return store.list(), nil }).AnyTimes()
	deps.message.EXPECT().Find(gomock.Any(), int64(92)).DoAndReturn(
		func(context.Context, int64) (*chat_entity.Message, error) { return store.message(92), nil }).AnyTimes()
	deps.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(41), "tu-1").DoAndReturn(
		func(context.Context, int64, string) (*chat_entity.Message, error) { return store.message(92), nil }).AnyTimes()
	deps.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(41), "tu-1", gomock.Any()).DoAndReturn(
		func(context.Context, int64, string, string) (*chat_entity.Message, error) {
			return store.message(92), nil
		}).AnyTimes()
	return sess
}

// expectCardFlip 让仓储把 tu-1 那张卡翻成 status。
func expectCardFlip(deps *peerSessionTestDeps, store *cardTranscript, status string) {
	deps.message.EXPECT().FlipSubagentStatus(gomock.Any(), int64(41), "tu-1", "", status, "").DoAndReturn(
		func(context.Context, int64, string, string, string, string) (string, error) {
			store.setStatus(status)
			return "tu-1", nil
		})
}

// attachAndCatchUp 在 svc 上 attach 会话 41 并拉平,交回订阅者与拉平后的游标。
func attachAndCatchUp(t *testing.T, svc *chatSvc, cursor int64) (*peerRecordingSubscriber, wire.SessionPullResult) {
	t.Helper()
	ctx := context.Background()
	subscriber := newRecordingPeerSubscriber()
	_, err := svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, subscriber)
	require.NoError(t, err)
	page, err := svc.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41), Cursor: cursor}, subscriber)
	require.NoError(t, err)
	return subscriber, page
}

func subagentDoneOf(t *testing.T, frame wire.EventFrame) agentruntime.SubagentDone {
	t.Helper()
	done, ok := frame.Event.(agentruntime.SubagentDone)
	require.Truef(t, ok, "want a SubagentDone frame, got %T", frame.Event)
	return done
}

// Given 会话 41 此刻没有任何对端 attach(server 的会话副本早先拉平到了游标 C)
// When 更早那条消息里的后台子代理迟到完成,经 flipper 落库
// Then 台账只给那张卡的那一帧取一个新号;之后 attach 的对端从 C 往后拉,拿到的正是这张卡的新状态
func TestPublishCardChange_GivenNoViewerAttached_ThenTheChangedCardTakesANewSeqALaterPullSees(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "running"}
	sess := expectCardTranscript(deps, store)

	// 会话副本在上一个桌面端进程里拉平过:编号宇宙已经立起来,它手里是游标 C。
	_, mirrored := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), 0)
	cursor := mirrored.Cursor
	require.Positive(t, cursor)
	rows := len(deps.ledger.rows)

	expectCardFlip(deps, store, "completed")
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	require.NoError(t, flipper.FlipSubagentStatus(ctx, "tu-1", "", "completed", ""))

	assert.Len(t, deps.ledger.rows, rows+1, "只有那张卡的那一帧取了新号")

	// 会话副本在新进程里重新 attach,从游标 C 往后拉。
	_, page := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), cursor)
	require.Len(t, page.Notifications, 1, "游标之后只有改过的那张卡,没有空白回复也没有重复的帧")
	frame, ok := page.Notifications[0].Params.(*wire.EventFrame)
	require.True(t, ok)
	assert.Greater(t, frame.Seq, cursor)
	done := subagentDoneOf(t, *frame)
	assert.Equal(t, "tu-1", done.ToolCallID, "仍是原消息里的那张卡")
	assert.Equal(t, "completed", done.Info.Status)
}

// Given 一个对端正 attach 着会话 41 并已拉平
// When 更早那条消息里的卡迟到完成
// Then 它马上收到这张卡的新状态,号接在它已有的号后面
func TestPublishCardChange_GivenViewerAttached_ThenTheChangeIsPushedAtOnce(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "running"}
	sess := expectCardTranscript(deps, store)
	subscriber, page := attachAndCatchUp(t, deps.svc, 0)

	expectCardFlip(deps, store, "completed")
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	require.NoError(t, flipper.FlipSubagentStatus(ctx, "tu-1", "", "completed", ""))

	require.Eventually(t, func() bool { return len(subscriber.notifications()) == 1 }, time.Second, time.Millisecond)
	frame, ok := subscriber.notifications()[0].params.(wire.EventFrame)
	require.True(t, ok)
	assert.False(t, frame.Preview, "是持久帧")
	assert.Equal(t, page.Cursor+1, frame.Seq)
	assert.Equal(t, "completed", subagentDoneOf(t, frame).Info.Status)
}

// Given 那张卡已经是 completed
// When 同一个终态又落一次(内容没变)
// Then 不取号、也不推送
func TestPublishCardChange_GivenUnchangedCard_ThenNoSeqIsAllocated(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "completed"}
	sess := expectCardTranscript(deps, store)
	subscriber, page := attachAndCatchUp(t, deps.svc, 0)
	rows := len(deps.ledger.rows)

	expectCardFlip(deps, store, "completed")
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	require.NoError(t, flipper.FlipSubagentStatus(ctx, "tu-1", "", "completed", ""))

	assert.Len(t, deps.ledger.rows, rows, "内容没变就不取号")
	again, err := deps.svc.PullPeerSession(ctx, wire.SessionPullParams{ConversationID: convID(41), Cursor: page.Cursor}, subscriber)
	require.NoError(t, err)
	assert.Empty(t, again.Notifications)
	assert.Empty(t, subscriber.notifications())
}

// Given 一个对端正 attach 着会话 41,更早那条消息里的卡已经 completed
// When 主代理用 SendMessage 把同一个任务叫起来,恢复按 task_id 把原卡推回 running
// Then 对端马上在原卡上看到 running
func TestPublishCardChange_GivenResumeByTaskID_ThenTheReopenedCardIsPushed(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "completed"}
	sess := expectCardTranscript(deps, store)
	deps.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(41), "t-1").DoAndReturn(
		func(context.Context, int64, string) (*chat_entity.Message, error) { return store.message(92), nil }).AnyTimes()
	subscriber, page := attachAndCatchUp(t, deps.svc, 0)

	deps.message.EXPECT().ResumeSubagentByTaskID(gomock.Any(), int64(41), "t-1", "running").DoAndReturn(
		func(context.Context, int64, string, string) (string, error) {
			store.setStatus("running")
			return "tu-1", nil
		})
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	owner, err := flipper.ResumeSubagentByTaskID(ctx, "t-1", "running")
	require.NoError(t, err)
	require.Equal(t, "tu-1", owner)

	require.Eventually(t, func() bool { return len(subscriber.notifications()) == 1 }, time.Second, time.Millisecond)
	frame, ok := subscriber.notifications()[0].params.(wire.EventFrame)
	require.True(t, ok)
	assert.Equal(t, page.Cursor+1, frame.Seq)
	done := subagentDoneOf(t, frame)
	assert.Equal(t, "tu-1", done.ToolCallID)
	assert.Equal(t, "running", done.Info.Status)
}

// Given 没有对端 attach;完成帧带的是恢复那一段的新 tool call(tu-B),原卡只能按 task_id 找回
// When 它经 flipper 落库
// Then 原卡那一帧照样取了新号,之后从旧游标往后拉的对端看得到它
func TestPublishCardChange_GivenFlipResolvedByTaskID_ThenTheOriginalCardTakesANewSeq(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "running"}
	sess := expectCardTranscript(deps, store)
	deps.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(41), "tu-B", gomock.Any()).Return(nil, nil).AnyTimes()
	deps.message.EXPECT().FindAssistantBySubagentTaskID(gomock.Any(), int64(41), "t-1").DoAndReturn(
		func(context.Context, int64, string) (*chat_entity.Message, error) { return store.message(92), nil }).AnyTimes()
	_, mirrored := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), 0)

	deps.message.EXPECT().FlipSubagentStatus(gomock.Any(), int64(41), "tu-B", "t-1", "completed", "").DoAndReturn(
		func(context.Context, int64, string, string, string, string) (string, error) {
			store.setStatus("completed")
			return "tu-1", nil
		})
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	require.NoError(t, flipper.FlipSubagentStatus(ctx, "tu-B", "t-1", "completed", ""))

	_, page := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), mirrored.Cursor)
	require.Len(t, page.Notifications, 1)
	frame, ok := page.Notifications[0].Params.(*wire.EventFrame)
	require.True(t, ok)
	done := subagentDoneOf(t, *frame)
	assert.Equal(t, "tu-1", done.ToolCallID)
	assert.Equal(t, "completed", done.Info.Status)
}

// Given 一个对端正 attach 着会话 41,后台子代理在会话空闲时还在干活
// When 一轮空闲活动带来新的进度,写回更早那条消息里的卡
// Then 对端收到这张卡的新进度(持久帧,接在已有的号后面)
func TestPublishCardChange_GivenIdleActivityProgress_ThenTheUpdatedCardIsPushed(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	store := &cardTranscript{status: "running", toolUses: 1}
	expectCardTranscript(deps, store)
	subscriber, page := attachAndCatchUp(t, deps.svc, 0)

	deps.message.EXPECT().PatchSubagentProgress(gomock.Any(), int64(41), "tu-1", gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, _ string, p transcript_repo.SubagentProgress) error {
			store.setToolUses(p.ToolUses)
			return nil
		})
	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.SubagentProgress{ToolCallID: "tu-1", Info: agentruntime.SubagentInfo{TaskID: "t-1", ToolUses: 3}}
	close(events)
	deps.svc.driveSubagentActivity(ctx, 41, &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 11, Type: "claudecode"}},
		agentruntime.SubagentActivity{ToolCallID: "tu-1", Events: events}, nil)

	durable := func() []wire.EventFrame {
		var out []wire.EventFrame
		for _, record := range subscriber.notifications() {
			if frame, ok := record.params.(wire.EventFrame); ok && !frame.Preview {
				out = append(out, frame)
			}
		}
		return out
	}
	require.Eventually(t, func() bool { return len(durable()) == 1 }, time.Second, time.Millisecond)
	frame := durable()[0]
	assert.Equal(t, page.Cursor+1, frame.Seq)
	done := subagentDoneOf(t, frame)
	assert.Equal(t, "tu-1", done.ToolCallID)
	assert.Equal(t, 3, done.Info.ToolUses)
}

// Given 没有对端 attach;同一会话里两张卡共用 tu-1:更早那条消息(90)里的那张已被收尾成「结果未知」,
// 更新那条(92)里的那张已完成
// When 更早那张迟到的明确结果(已完成)经 flipper 落库 —— 仓储按共用规则把它落在 90 那张上
// Then 取新号的是 90 那条消息里的那张卡,之后从旧游标往后拉的对端看得到它;92 那张不动
func TestPublishCardChange_GivenCardsSharingTheToolCallID_ThenTheCardTheFlipLandsOnTakesANewSeq(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	var mu sync.Mutex
	olderStatus := "unknown"
	card := func(status string) string {
		b, _ := json.Marshal(map[string]any{"parent_tool_call_id": "tu-1", "task_id": "t-1", "kind": "local_agent", "status": status})
		return string(b)
	}
	message := func(id int64) *chat_entity.Message {
		mu.Lock()
		defer mu.Unlock()
		switch id {
		case 89:
			return &chat_entity.Message{ID: 89, SessionID: 41, Role: "user", Seq: 1, Createtime: 1000,
				BlocksJSON: `[{"type":"text","data":{"text":"派个子代理"}}]`}
		case 90:
			return &chat_entity.Message{ID: 90, SessionID: 41, Role: "assistant", Seq: 2, Createtime: 2000,
				BlocksJSON: `[{"type":"tool_use","data":{"id":"tu-1","name":"Agent","input":{}}},` +
					`{"type":"subagent_state","data":` + card(olderStatus) + `}]`}
		case 92:
			return &chat_entity.Message{ID: 92, SessionID: 41, Role: "assistant", Seq: 3, Createtime: 3000,
				BlocksJSON: `[{"type":"tool_use","data":{"id":"tu-1","name":"Agent","input":{}}},` +
					`{"type":"subagent_state","data":` + card("completed") + `}]`}
		}
		return nil
	}
	sess := &chat_entity.Session{ID: 41, AgentID: 7, AgentStatus: "idle", ConversationID: convID(41)}
	deps.session.EXPECT().Find(gomock.Any(), int64(41)).Return(sess, nil).AnyTimes()
	deps.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(agentForPeerSession(), nil).AnyTimes()
	deps.engine.EXPECT().Find(gomock.Any(), int64(11)).Return(nil, nil).AnyTimes()
	deps.message.EXPECT().List(gomock.Any(), int64(41)).DoAndReturn(
		func(context.Context, int64) ([]*chat_entity.Message, error) {
			return []*chat_entity.Message{message(89), message(90), message(92)}, nil
		}).AnyTimes()
	deps.message.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*chat_entity.Message, error) { return message(id), nil }).AnyTimes()
	// 不带结果的读按共用规则落在最新那张(92);一次「已完成」的改写落在结果未知的那张(90)。
	deps.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(41), "tu-1").DoAndReturn(
		func(context.Context, int64, string) (*chat_entity.Message, error) { return message(92), nil }).AnyTimes()
	deps.message.EXPECT().FindAssistantForSubagentUpdate(gomock.Any(), int64(41), "tu-1", "completed").DoAndReturn(
		func(context.Context, int64, string, string) (*chat_entity.Message, error) { return message(90), nil }).AnyTimes()
	_, mirrored := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), 0)
	rows := len(deps.ledger.rows)

	deps.message.EXPECT().FlipSubagentStatus(gomock.Any(), int64(41), "tu-1", "", "completed", "").DoAndReturn(
		func(context.Context, int64, string, string, string, string) (string, error) {
			mu.Lock()
			olderStatus = "completed"
			mu.Unlock()
			return "tu-1", nil
		})
	flipper := subagentFlipperAdapter{svc: deps.svc, sess: sess}
	require.NoError(t, flipper.FlipSubagentStatus(ctx, "tu-1", "", "completed", ""))

	assert.Len(t, deps.ledger.rows, rows+1, "the card the flip landed on takes a new seq")
	_, page := attachAndCatchUp(t, NewChat(NoopEmitter{}).(*chatSvc), mirrored.Cursor)
	require.Len(t, page.Notifications, 1)
	frame, ok := page.Notifications[0].Params.(*wire.EventFrame)
	require.True(t, ok)
	assert.Equal(t, "completed", subagentDoneOf(t, *frame).Info.Status)
}
