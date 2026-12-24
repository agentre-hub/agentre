package chat_svc_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// queuedEngine 自己管排队消息：收下之后由它决定什么时候另开一轮（AutonomousTurn.Queued）。
type queuedEngine struct {
	*queueRunner
	turns chan agentruntime.AutonomousTurn

	mu      sync.Mutex
	running bool
	inbox   []agentruntime.SteerRequest
	// keep 为真时撤不回任何一条，也不说是哪几条：它们已经随停下的一轮作废了（Claude 就是这样）。
	keep bool
	// cancelErr 非 nil 时撤回失败：引擎里还剩什么没人知道。
	cancelErr error
	aborts    int
}

func newQueuedEngine() *queuedEngine {
	return &queuedEngine{queueRunner: newQueueRunner(), turns: make(chan agentruntime.AutonomousTurn, 4)}
}

func (e *queuedEngine) exit() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.turns != nil {
		close(e.turns)
		e.turns = nil
	}
}

func (e *queuedEngine) AutonomousTurns(int64) <-chan agentruntime.AutonomousTurn {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.turns
}

func (e *queuedEngine) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	e.setRunning(true)
	inner, result, err := e.queueRunner.Run(ctx, req)
	out := make(chan agentruntime.Event, 8)
	go func() {
		defer close(out)
		for ev := range inner {
			out <- ev
		}
		e.setRunning(false)
	}()
	return out, result, err
}

func (e *queuedEngine) setRunning(running bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.running = running
}

func (e *queuedEngine) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.running {
		return agentruntime.SteerReceipt{}, agentruntime.ErrNoActiveTurn
	}
	e.inbox = append(e.inbox, req)
	return agentruntime.SteerReceipt{Mode: afterMode, State: agentruntime.SteerAfterTurn, Cancellable: true}, nil
}

func (e *queuedEngine) CancelSteer(_ context.Context, _ int64, id string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.keep || e.cancelErr != nil {
		return nil, e.cancelErr
	}
	var removed []string
	var kept []agentruntime.SteerRequest
	for _, req := range e.inbox {
		if id == "" || req.QueuedID == id {
			removed = append(removed, req.QueuedID)
		} else {
			kept = append(kept, req)
		}
	}
	e.inbox = kept
	return removed, nil
}

func (e *queuedEngine) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer { return nil }

func (e *queuedEngine) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.aborts++
	if !e.running {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindAutonomous}, nil
}

// openedTurn 是引擎为 queued 自己开的一轮，由用例逐条喂内容。
type openedTurn struct {
	events chan agentruntime.Event
	result *agentruntime.RunResult
	engine *queuedEngine
}

// open 取出前 n 条排队消息开一轮。
func (e *queuedEngine) open(n int, result agentruntime.RunResult) *openedTurn {
	e.mu.Lock()
	defer e.mu.Unlock()
	queued := make([]agentruntime.ConsumedSteer, 0, n)
	for _, req := range e.inbox[:n] {
		queued = append(queued, req.Consumed())
	}
	e.inbox, e.running = e.inbox[n:], true
	turn := &openedTurn{events: make(chan agentruntime.Event, 8), result: &result, engine: e}
	e.turns <- agentruntime.AutonomousTurn{Events: turn.events, Result: turn.result, Trigger: "queued_message", Queued: queued}
	return turn
}

func (o *openedTurn) end() {
	o.engine.setRunning(false)
	close(o.events)
}

// queuedRig 起一轮用户的提问，再排进 texts。
func queuedRig(t *testing.T, texts ...string) (*queuedEngine, *leftoverRig, *chat_svc.SendResponse, []string) {
	t.Helper()
	engine := newQueuedEngine()
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, engine)
	t.Cleanup(engine.exit)
	// watcher 没有请求 ctx,用默认库。
	db.SetDefault(db.Ctx(rig.ctx))
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	engine.waitTurn(t)
	ids := make([]string, 0, len(texts))
	for _, text := range texts {
		got, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: text})
		require.NoError(t, err)
		ids = append(ids, got.QueuedID)
	}
	return engine, rig, resp, ids
}

func (rig *leftoverRig) statusesSeen() []string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	return append([]string(nil), rig.statuses...)
}

func requireAwaiting(t *testing.T, rig *leftoverRig) {
	t.Helper()
	require.Eventually(t, func() bool { return chat_svc.AwaitingQueuedTurnForTest(rig.svc, 100) }, 5*time.Second, time.Millisecond)
}

var answered = turnEnd{events: []agentruntime.Event{agentruntime.TextDelta{Text: "first answer"}}}

// Given AI 还在跑时排了两条，When 引擎在这一轮结束之后为它们自己开了一轮，
// Then 它就是用户的一轮：一行提问、一行回复，中间会话没有闲下来过，界面只收到一次收场。
func TestQueuedTurn_IsAnOrdinaryUserTurn(t *testing.T) {
	engine, rig, resp, ids := queuedRig(t, "再查一下 A", "还有 B")
	booked := (&bookedUsage{}).expect(rig.chatMocks)
	rig.session.EXPECT().FindAnyStatus(gomock.Any(), int64(100)).Return(&chat_entity.Session{ID: 100}, nil).AnyTimes()
	engine.finish <- answered
	requireAwaiting(t, rig)
	assert.NotContains(t, rig.statusesSeen(), "idle")

	turn := engine.open(2, agentruntime.RunResult{ProviderSessionID: "sess-abc", UserAnchor: "anchor-q"})
	turn.events <- call("m1", 5)
	turn.events <- agentruntime.TextDelta{Text: "second answer"}
	turn.end()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"user", "assistant", "user", "assistant"}, rig.roles())
	row := rig.reloaded(t, 2)
	assert.Equal(t, "再查一下 A\n\n还有 B", row.Blocks[0].Text)
	assert.Empty(t, rig.reloaded(t, 3).TurnTrigger, "没有后台任务的横幅")
	assert.Equal(t, "anchor-q", rig.anchors()[2003], "能从这一轮重新生成、编辑和分叉")
	assert.Len(t, engine.requests(), 1, "消息引擎自己有，不再发一遍")

	taken := rig.streamEvents(chat_svc.StreamSteerConsumed)
	require.Len(t, taken, 1)
	assert.Equal(t, ids, taken[0].QueuedIDs)
	assert.Equal(t, "running", taken0Status(rig))
	assert.Len(t, rig.streamEvents(chat_svc.StreamDone), 1)
	assert.Empty(t, rig.streamEvents(chat_svc.StreamAutonomousStarted))
	statuses := rig.statusesSeen()
	assert.Equal(t, "idle", statuses[len(statuses)-1])
	assert.NotContains(t, statuses[:len(statuses)-1], "idle")
	assert.Equal(t, 1, rig.turnEndsBefore(chat_svc.StreamAborted), "只宣告一次收场：通知与未读只来一次")
	assert.Equal(t, []string{"m1"}, booked.ids())
}

func taken0Status(rig *leftoverRig) string {
	statuses := rig.statusesSeen()
	return statuses[len(statuses)-2]
}

// Given 引擎先报告一条、开口之前又报告读走了几条，Then 它们都是这一轮的提问：没有断开，也没有空回复。
// 开口之后读走的照常断开。
func TestQueuedTurn_MessagesReadBeforeTheReplyBelongToItsOpening(t *testing.T) {
	engine, rig, resp, ids := queuedRig(t, "A", "B", "C")
	engine.finish <- answered
	requireAwaiting(t, rig)
	turn := engine.open(1, agentruntime.RunResult{})
	image := deliveredImage(7)
	turn.events <- agentruntime.UsageUpdate{}
	turn.events <- consumedOf(agentruntime.ConsumedSteer{
		QueuedID: ids[1], Text: "B", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "B"}, image}, SourcePeer: "sha256:phone",
	})
	turn.events <- agentruntime.TextDelta{Text: "A and B"}
	turn.events <- consumedOf(agentruntime.ConsumedSteer{QueuedID: ids[2], Text: "C"})
	turn.events <- agentruntime.TextDelta{Text: "and C"}
	turn.end()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"user", "assistant", "user", "assistant", "user", "assistant"}, rig.roles())
	opening := rig.reloaded(t, 2)
	assert.Equal(t, "A\n\nB", opening.Blocks[0].Text)
	assert.Equal(t, []string{"data:image/png;base64,Bw=="}, imageURLs(opening))
	assert.Equal(t, "C", rig.reloaded(t, 4).Blocks[0].Text)

	var seen []string
	for _, ev := range rig.streamEvents(chat_svc.StreamSteerConsumed) {
		seen = append(seen, ev.QueuedIDs...)
	}
	assert.Equal(t, ids, seen)
}

// Given 引擎把排着的几条分成几轮，Then 每一轮都接在前一轮后面，直到全部有了下落。
func TestQueuedTurn_NextOneFollowsUntilNothingIsOwed(t *testing.T) {
	engine, rig, resp, _ := queuedRig(t, "/compact", "然后继续")
	engine.finish <- answered
	requireAwaiting(t, rig)
	first := engine.open(1, agentruntime.RunResult{})
	first.events <- agentruntime.TextDelta{Text: "compacted"}
	first.end()
	require.Eventually(t, func() bool { return len(rig.roles()) == 4 }, 5*time.Second, time.Millisecond)
	requireAwaiting(t, rig)
	assert.NotContains(t, rig.statusesSeen(), "idle")
	second := engine.open(1, agentruntime.RunResult{})
	second.events <- agentruntime.TextDelta{Text: "continued"}
	second.end()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, []string{"user", "assistant", "user", "assistant", "user", "assistant"}, rig.roles())
	assert.Equal(t, "idle", rig.sessionStatus())
}

// 等引擎开下一轮的会话不能永远停在运行中。
func TestQueuedTurn_WaitIsAlwaysReleased(t *testing.T) {
	type rigged struct {
		engine *queuedEngine
		rig    *leftoverRig
		ids    []string
	}
	for name, tc := range map[string]struct {
		release func(t *testing.T, r rigged)
		end     chat_svc.ChatStreamEventKind
	}{
		"进程退出，没送达的留给用户处理": {func(_ *testing.T, r rigged) { r.engine.exit() }, chat_svc.StreamAborted},
		"用户停止": {func(t *testing.T, r rigged) {
			_, err := r.rig.svc.Stop(r.rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
		}, chat_svc.StreamAborted},
		"用户停止，引擎没有逐条交代": {func(t *testing.T, r rigged) {
			r.engine.mu.Lock()
			r.engine.keep = true
			r.engine.mu.Unlock()
			_, err := r.rig.svc.Stop(r.rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
		}, chat_svc.StreamAborted},
		"逐条撤回": {func(t *testing.T, r rigged) {
			for i, id := range r.ids {
				_, err := r.rig.svc.CancelQueued(r.rig.ctx, &chat_svc.CancelQueuedRequest{SessionID: 100, QueuedID: id})
				require.NoError(t, err)
				if i == 0 {
					requireAwaiting(t, r.rig)
				}
			}
		}, chat_svc.StreamDone},
	} {
		t.Run(name, func(t *testing.T) {
			engine, rig, resp, ids := queuedRig(t, "A", "B")
			engine.finish <- answered
			requireAwaiting(t, rig)
			tc.release(t, rigged{engine, rig, ids})
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Equal(t, "idle", rig.sessionStatus())
			assert.Len(t, rig.streamEvents(tc.end), 1)
			assert.Equal(t, []string{"user", "assistant"}, rig.roles())
			// 会话真的放开了，也不再惦记那几条。
			resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "再来"})
			require.NoError(t, err)
			engine.finish <- answered
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Equal(t, "idle", rig.sessionStatus())
		})
	}
}

// Given 一轮出错或被停止时还排着消息，Then 不等引擎，会话照常收场，排着的都不再跑。
func TestQueuedTurn_ErrorOrStopWaitsForNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		end    func(t *testing.T, engine *queuedEngine, rig *leftoverRig)
		status string
	}{
		"出错": {func(_ *testing.T, engine *queuedEngine, _ *leftoverRig) {
			engine.finish <- turnEnd{stopErr: errors.New("boom")}
		}, "error"},
		"停止": {func(t *testing.T, _ *queuedEngine, rig *leftoverRig) {
			_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
		}, "idle"},
	} {
		t.Run(name, func(t *testing.T) {
			engine, rig, resp, _ := queuedRig(t, "A")
			tc.end(t, engine, rig)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Equal(t, tc.status, rig.sessionStatus())
			engine.mu.Lock()
			defer engine.mu.Unlock()
			assert.Empty(t, engine.inbox)
		})
	}
}

// Given 停止时还排着消息，When 引擎在停下那一轮时已经把它们一起作废，Then 这是停止的正常结果，不记警告；
// 问不到引擎时才说不准它们会不会再跑，要记下来。
func TestQueuedTurn_StopWarnsOnlyWhenTheEngineCannotBeAsked(t *testing.T) {
	for name, tc := range map[string]struct {
		cancelErr error
		warnings  int
	}{
		"随停止作废": {},
		"问不到引擎": {errors.New("write: broken pipe"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			core, logs := observer.New(zapcore.InfoLevel)
			old := logger.Default()
			logger.SetLogger(zap.New(core))
			t.Cleanup(func() { logger.SetLogger(old) })
			engine, rig, resp, ids := queuedRig(t, "A")
			engine.mu.Lock()
			engine.keep, engine.cancelErr = true, tc.cancelErr
			engine.mu.Unlock()
			_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
			require.NoError(t, err)
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			warned := logs.FilterMessageSnippet("chat_svc.abandonOwed").FilterLevelExact(zapcore.WarnLevel).All()
			require.Len(t, warned, tc.warnings)
			for _, entry := range warned {
				assert.Equal(t, []any{ids[0]}, entry.ContextMap()["queuedIds"])
			}
		})
	}
}

// failingStart 的第一轮收下消息之后没能开起来（连不上网关），排着的随它一起丢掉。
type failingStart struct {
	*queuedEngine
	starting chan struct{}
	fail     chan error
	once     sync.Once
}

func (e *failingStart) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	var err error
	e.once.Do(func() {
		e.setRunning(true)
		close(e.starting)
		err = <-e.fail
		e.mu.Lock()
		defer e.mu.Unlock()
		e.inbox, e.running = nil, false
	})
	if err != nil {
		return nil, nil, err
	}
	return e.queuedEngine.Run(ctx, req)
}

// Given 一轮还没开起来时收下的消息，When 它没能开起来，Then 不再惦记那几条：用户的下一轮正常收场，
// 不会永远停在运行中等引擎来回答它们。
func TestQueuedTurn_AFailedStartOwesNothing(t *testing.T) {
	engine := &failingStart{queuedEngine: newQueuedEngine(), starting: make(chan struct{}), fail: make(chan error)}
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, engine)
	t.Cleanup(engine.exit)
	db.SetDefault(db.Ctx(rig.ctx))
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	<-engine.starting
	_, err = rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "A"})
	require.NoError(t, err)
	engine.fail <- errors.New("gateway unreachable")
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, "error", rig.sessionStatus())

	_, err = rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "再来"})
	require.NoError(t, err)
	engine.finish <- answered
	assert.Eventually(t, func() bool { return rig.sessionStatus() == "idle" }, 5*time.Second, time.Millisecond)
}

// 引擎为排队消息开的那一轮出错或被停止，与任何一轮一样：后面排着的不再跑。
func TestQueuedTurn_ItsOwnErrorOrStopStartsNothingElse(t *testing.T) {
	for name, tc := range map[string]struct {
		stop bool
		err  error
		end  chat_svc.ChatStreamEventKind
		want string
	}{
		"出错": {err: errors.New("boom"), end: chat_svc.StreamError, want: "error"},
		"停止": {stop: true, end: chat_svc.StreamAborted, want: "idle"},
	} {
		t.Run(name, func(t *testing.T) {
			engine, rig, resp, _ := queuedRig(t, "A", "B")
			engine.finish <- answered
			requireAwaiting(t, rig)
			turn := engine.open(1, agentruntime.RunResult{StopErr: tc.err})
			require.Eventually(t, func() bool { return len(rig.roles()) == 4 }, 5*time.Second, time.Millisecond)
			turn.events <- agentruntime.TextDelta{Text: "half"}
			if tc.stop {
				_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
				require.NoError(t, err)
			}
			turn.end()
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
			assert.Equal(t, tc.want, rig.sessionStatus())
			assert.Len(t, rig.streamEvents(tc.end), 1)
			engine.mu.Lock()
			defer engine.mu.Unlock()
			assert.Empty(t, engine.inbox, "没送到的留给用户，不再自己跑")
		})
	}
}

// Given 上一轮刚结束、引擎还没开下一轮，When 用户又发来一条，
// Then 它照常作为一轮发出，不被拒也不丢；引擎随后开的那一轮也照样显示，会话直到两轮都完才闲下来。
func TestQueuedTurn_UserSendDuringTheHandOver(t *testing.T) {
	engine, rig, resp, _ := queuedRig(t, "A")
	engine.finish <- answered
	requireAwaiting(t, rig)

	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "等等"})
	assert.Equal(t, code.ChatSteerNoActive, httpErrCode(t, err), "没有在跑的一轮：界面据此改成直接发送")
	sent, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "等等"})
	require.NoError(t, err)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	engine.waitTurn(t)

	// CLI 先回答排着的那条，用户这一轮排在它后面。
	turn := engine.open(1, agentruntime.RunResult{UserAnchor: "anchor-a"})
	turn.events <- agentruntime.TextDelta{Text: "answer to A"}
	turn.end()
	require.Eventually(t, func() bool { return len(rig.streamEvents(chat_svc.StreamDone)) == 2 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, "running", rig.sessionStatus(), "用户自己的一轮还没跑完")
	started := rig.streamEvents(chat_svc.StreamAutonomousStarted)
	require.Len(t, started, 1)
	assert.Len(t, started[0].QueuedIDs, 1)
	require.Len(t, started[0].UserMessages, 1)
	assert.Equal(t, "A", started[0].UserMessages[0].Blocks[0].Text)
	assert.Empty(t, started[0].Trigger)

	engine.finish <- answered
	chat_svc.WaitForStreamForTest(rig.svc, sent.AssistantMessageID)
	assert.Equal(t, "idle", rig.sessionStatus())
	assert.Equal(t, []string{"user", "assistant", "user", "assistant", "user", "assistant"}, rig.roles())
	assert.Empty(t, rig.reloaded(t, 5).TurnTrigger)
	assert.Equal(t, "anchor-a", rig.anchors()[2005])
}

// Given 桌面端不知道的消息（另一台设备直接排给引擎的），When 会话已经闲下来、引擎为它开了一轮，
// Then 同样是用户的一轮，占着会话、停得下来。
func TestQueuedTurn_OpensOnAnIdleSession(t *testing.T) {
	engine, rig, resp, _ := queuedRig(t)
	engine.finish <- answered
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	require.Equal(t, "idle", rig.sessionStatus())

	engine.mu.Lock()
	engine.inbox = []agentruntime.SteerRequest{{QueuedID: "from-phone", Text: "手机上排的"}}
	engine.mu.Unlock()
	turn := engine.open(1, agentruntime.RunResult{})
	require.Eventually(t, func() bool { return len(rig.streamEvents(chat_svc.StreamAutonomousStarted)) == 1 }, 5*time.Second, time.Millisecond)
	started := rig.streamEvents(chat_svc.StreamAutonomousStarted)[0]
	assert.Equal(t, []string{"from-phone"}, started.QueuedIDs)
	assert.Equal(t, "手机上排的", started.UserMessages[0].Blocks[0].Text)
	assert.Equal(t, "running", rig.sessionStatus())

	_, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "x"})
	assert.Equal(t, code.ChatSendInFlight, httpErrCode(t, err))
	turn.events <- agentruntime.TextDelta{Text: "half"}
	_, err = rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
	require.NoError(t, err)
	turn.end()
	chat_svc.WaitForStreamForTest(rig.svc, started.AssistantMessage.ID)
	assert.Equal(t, "idle", rig.sessionStatus())
	assert.Len(t, rig.streamEvents(chat_svc.StreamAborted), 1)
}

// 后台任务的续轮里排的消息，引擎在它结束后另开一轮：同样接得上。续轮自己仍是后台任务的样子。
func TestQueuedTurn_FollowsABackgroundTurn(t *testing.T) {
	engine, rig, resp, _ := queuedRig(t)
	engine.finish <- answered
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	background := &openedTurn{events: make(chan agentruntime.Event, 8), result: &agentruntime.RunResult{}, engine: engine}
	engine.setRunning(true)
	engine.turns <- agentruntime.AutonomousTurn{Events: background.events, Result: background.result, Trigger: "background_task"}
	background.events <- agentruntime.TextDelta{Text: "task finished"}
	require.Eventually(t, func() bool { return len(rig.streamEvents(chat_svc.StreamAutonomousStarted)) == 1 }, 5*time.Second, time.Millisecond)
	started := rig.streamEvents(chat_svc.StreamAutonomousStarted)[0]
	assert.Equal(t, "background_task", started.Trigger)
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "顺便"})
	require.NoError(t, err)
	background.end()
	requireAwaiting(t, rig)

	turn := engine.open(1, agentruntime.RunResult{})
	turn.events <- agentruntime.TextDelta{Text: "ok"}
	turn.end()
	require.Eventually(t, func() bool { return rig.sessionStatus() == "idle" }, 5*time.Second, time.Millisecond)
	assert.Equal(t, []string{"user", "assistant", "assistant", "user", "assistant"}, rig.roles())
	assert.Equal(t, "background_task", rig.reloaded(t, 2).TurnTrigger)
	assert.Empty(t, rig.reloaded(t, 4).TurnTrigger)
}

// anchors 按消息 id 记最后一次写下的分叉锚点。
func (rig *leftoverRig) anchors() map[int64]string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	out := map[int64]string{}
	for id, anchor := range rig.forkAnchors {
		out[id] = anchor
	}
	return out
}

// Given 引擎只交代了几条里的一条就退出，Then 会话照样放开，剩下的交还给用户。
func TestQueuedTurn_EngineAccountsForOnlySomeOfTheMessages(t *testing.T) {
	engine, rig, resp, _ := queuedRig(t, "A", "B")
	engine.finish <- answered
	requireAwaiting(t, rig)
	turn := engine.open(1, agentruntime.RunResult{})
	turn.events <- agentruntime.TextDelta{Text: "answer to A"}
	turn.end()
	require.Eventually(t, func() bool { return len(rig.roles()) == 4 }, 5*time.Second, time.Millisecond)
	requireAwaiting(t, rig)
	engine.exit()
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, "idle", rig.sessionStatus())
	assert.Len(t, rig.streamEvents(chat_svc.StreamAborted), 1)
	assert.Equal(t, []string{"user", "assistant", "user", "assistant"}, rig.roles())
}
