package chat_svc_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// leftoverRunner 每次 Run 回一句话,DrainPending 按批交出 pending。
type leftoverRunner struct {
	compactCap bool
	// beforeEnd 非空时,每一轮在收尾前先调它(此刻那一轮还占着会话)。
	beforeEnd func()

	mu      sync.Mutex
	pending [][]agentruntime.ConsumedSteer
	drains  int
	reqs    []agentruntime.RunRequest
}

func (r *leftoverRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapCompact: r.compactCap}}
}

func (r *leftoverRunner) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	events := make(chan agentruntime.Event, 1)
	events <- agentruntime.TextDelta{Text: "ok"}
	if r.beforeEnd != nil {
		r.beforeEnd()
	}
	close(events)
	return events, &agentruntime.RunResult{ProviderSessionID: "sess-abc"}, nil
}

func (r *leftoverRunner) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drains++
	if len(r.pending) == 0 {
		return nil
	}
	out := r.pending[0]
	r.pending = r.pending[1:]
	return out
}

func (r *leftoverRunner) requests() []agentruntime.RunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentruntime.RunRequest(nil), r.reqs...)
}

func (r *leftoverRunner) drainCalls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.drains
}

// leftoverRig 备好一条 CLI 登录态(不绑供应商)的会话,记下落库的消息行。
type leftoverRig struct {
	*chatMocks
	be *engine_profile_entity.Backend

	mu     sync.Mutex
	status string
	// agentStatus 是读回来的会话状态。
	agentStatus string
	// statuses 会话状态每次落库的值。
	statuses []string
	// forkAnchors 按消息 id 记最后一次整行写下的分叉锚点。
	forkAnchors map[int64]string
	created     []chat_entity.Message
	// errors 落到消息上的非空 error_text,按写入顺序。
	errors []string
	// blocks 按块类型记最后一次落库的正文。
	blocks map[string]string
	// onSave / createErr 见 setOnSave / failCreate。
	onSave    func()
	createErr error
	// execDevice 非空时会话在这台机器上执行。
	execDevice devicefp.Carrier
}

func newLeftoverRig(t *testing.T, backendType engine_profile_entity.BackendType, runner agentruntime.Runtime) *leftoverRig {
	t.Helper()
	m := setupChatTest(t)
	t.Cleanup(agentruntime.SwapRuntimeForTest(backendType, runner))
	rig := &leftoverRig{
		chatMocks: m, status: "idle", agentStatus: "idle", blocks: map[string]string{}, forkAnchors: map[int64]string{},
		be: &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
			ID: 12, Type: string(backendType), EnvJSON: "{}", Status: consts.ACTIVE,
		}},
	}
	m.dbMock.MatchExpectationsInOrder(false)
	for range 12 {
		m.dbMock.ExpectBegin()
		m.dbMock.ExpectCommit()
	}
	m.dbMock.ExpectRollback()
	m.session.EXPECT().Find(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
		return &chat_entity.Session{
			ID: 100, ConversationID: "conv-100", AgentID: 7, AgentStatus: rig.agentStatus, ProviderSessionID: "sess-abc",
			MemorySnapshotTaken: true, Status: consts.ACTIVE, ExecDeviceFingerprint: rig.execDevice,
		}, nil
	}).AnyTimes()
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		rig.status = s.AgentStatus
		rig.statuses = append(rig.statuses, s.AgentStatus)
		return nil
	}).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Eng", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`,
	}, nil).AnyTimes()
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).DoAndReturn(func(context.Context, int64) (*engine_profile_entity.EngineProfile, error) {
		profile := rig.be.EngineProfile
		return &profile, nil
	}).AnyTimes()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).DoAndReturn(func(context.Context, int64) (int, error) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		next := 5
		for i := range rig.created {
			next = max(next, rig.created[i].Seq+1)
		}
		return next, nil
	}).AnyTimes()
	m.message.EXPECT().List(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	m.message.EXPECT().LatestAssistant(gomock.Any(), int64(100)).Return(nil, nil).AnyTimes()
	m.message.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		rig.forkAnchors[msg.ID] = msg.ForkAnchor
		return nil
	}).AnyTimes()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message, rows []*transcript_entity.MessageBlock, _ int) error {
			rig.saving()
			rig.mu.Lock()
			defer rig.mu.Unlock()
			for _, row := range rows {
				rig.blocks[row.Type] = string(row.Data)
			}
			if msg.ErrorText != "" {
				rig.errors = append(rig.errors, msg.ErrorText)
			}
			for i := range rig.created {
				if rig.created[i].ID == msg.ID {
					rig.created[i].Seq = msg.Seq
					if msg.Role == "user" {
						rig.created[i].BlocksJSON = msg.BlocksJSON
					}
				}
			}
			return nil
		}).AnyTimes()
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		if rig.createErr != nil && msg.Role == "user" {
			return rig.createErr
		}
		msg.ID = int64(2001 + len(rig.created))
		rig.created = append(rig.created, *msg)
		return nil
	}).AnyTimes()
	return rig
}

func (rig *leftoverRig) roles() []string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	out := make([]string, 0, len(rig.created))
	for _, msg := range rig.created {
		out = append(out, msg.Role)
	}
	return out
}

func (rig *leftoverRig) errorTexts() []string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	return append([]string(nil), rig.errors...)
}

func (rig *leftoverRig) lastBlock(blockType string) string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	return rig.blocks[blockType]
}

func (rig *leftoverRig) sessionStatus() string {
	rig.mu.Lock()
	defer rig.mu.Unlock()
	return rig.status
}

func (rig *leftoverRig) kinds() []chat_svc.ChatStreamEventKind {
	var out []chat_svc.ChatStreamEventKind
	for _, ev := range rig.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok {
			out = append(out, p.Kind)
		}
	}
	return out
}

// turnEndsBefore / turnEndsAfter 数 kind 第一次出现之前 / 之后宣告了几次轮末（TurnEndEvent）。
func (rig *leftoverRig) turnEndsBefore(kind chat_svc.ChatStreamEventKind) int {
	before, _ := rig.turnEndsAround(kind)
	return before
}

func (rig *leftoverRig) turnEndsAfter(kind chat_svc.ChatStreamEventKind) int {
	_, after := rig.turnEndsAround(kind)
	return after
}

func (rig *leftoverRig) turnEndsAround(kind chat_svc.ChatStreamEventKind) (before, after int) {
	seen := false
	for _, ev := range rig.events {
		switch p := ev.Payload.(type) {
		case chat_svc.ChatStreamEvent:
			seen = seen || p.Kind == kind
		case chat_svc.ChatTurnEnd:
			if seen {
				after++
			} else {
				before++
			}
		}
	}
	return before, after
}

func autonomousTurnOf(result *agentruntime.RunResult) agentruntime.AutonomousTurn {
	evs := make(chan agentruntime.Event, 1)
	evs <- agentruntime.TextDelta{Text: "只有正文,没有工具"}
	close(evs)
	return agentruntime.AutonomousTurn{Events: evs, Result: result, Trigger: "background_task"}
}

// 自动接续的那一轮里排的消息,之后再没有主线工具边界时,只能由这一轮的收尾送出去。
func TestAutonomousTurn_LeftoverSteersBecomeNextTurn(t *testing.T) {
	convey.Convey("Given 自动接续轮正常结束时还有一条没送到的排队消息", t, func() {
		runner := &leftoverRunner{pending: [][]agentruntime.ConsumedSteer{{{QueuedID: "q-left", Text: "排队的话"}}}}
		rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)

		chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, autonomousTurnOf(&agentruntime.RunResult{ProviderSessionID: "sess-abc"}))
		chat_svc.WaitForStreamForTest(rig.svc, 2003)

		convey.Convey("Then 它落成一行用户消息,并作为下一轮跑起来", func() {
			require.Equal(t, []string{"assistant", "user", "assistant"}, rig.roles())
			reqs := runner.requests()
			require.Len(t, reqs, 1)
			assert.Equal(t, "排队的话", reqs[0].UserText)
			assert.False(t, reqs[0].Compact)
			assert.Equal(t, "sess-abc", reqs[0].ProviderSessionID)
			assert.Equal(t, "idle", rig.sessionStatus(), "下一轮跑完才落回 idle")
		})
		convey.Convey("Then 前端先收到「已取走」,中间没有一次收场让它把这条标成未送达", func() {
			kinds := rig.kinds()
			consumed := indexOfKind(kinds, chat_svc.StreamSteerConsumed)
			done := indexOfKind(kinds, chat_svc.StreamDone)
			require.GreaterOrEqual(t, consumed, 0)
			require.Greater(t, done, consumed)
			assert.Equal(t, 1, rig.turnEndsAfter(chat_svc.StreamSteerConsumed), "只有接着跑的那一轮结束时才宣告收场")
			assert.Zero(t, rig.turnEndsBefore(chat_svc.StreamSteerConsumed))
		})
		convey.Convey("Then 会话已经放开,下一条消息照常发得出去", func() {
			_, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "再来一句"})
			assert.NoError(t, err)
			chat_svc.WaitForStreamForTest(rig.svc, 2005)
		})
	})
}

func indexOfKind(kinds []chat_svc.ChatStreamEventKind, want chat_svc.ChatStreamEventKind) int {
	for i, k := range kinds {
		if k == want {
			return i
		}
	}
	return -1
}

func TestAutonomousTurn_LeavesQueueAloneWhenItMustNotContinue(t *testing.T) {
	newRunner := func() *leftoverRunner {
		return &leftoverRunner{pending: [][]agentruntime.ConsumedSteer{{{QueuedID: "q-left", Text: "排队的话"}}}}
	}
	convey.Convey("Given 自动接续轮被截断, Then 不替用户续跑,也不取走", t, func() {
		runner := newRunner()
		rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
		chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, autonomousTurnOf(&agentruntime.RunResult{StopErr: errors.New("boom")}))
		assert.Zero(t, runner.drainCalls())
		assert.Equal(t, "error", rig.sessionStatus())
	})

	convey.Convey("Given 用户自己的一轮已经占着会话, Then 自动接续轮收尾不取,留给那一轮", t, func() {
		runner := newRunner()
		rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
		started, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		runner.beforeEnd = func() {
			first := false
			once.Do(func() { first = true })
			if first {
				close(started)
				<-release
			}
		}
		_, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "我的一轮"})
		require.NoError(t, err)
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("用户轮没有开起来")
		}
		chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, autonomousTurnOf(&agentruntime.RunResult{ProviderSessionID: "sess-abc"}))
		assert.Zero(t, runner.drainCalls())

		close(release)
		require.Eventually(t, func() bool { return len(runner.requests()) == 2 }, 5*time.Second, 5*time.Millisecond)
		assert.Equal(t, "排队的话", runner.requests()[1].UserText)
		chat_svc.WaitForStreamForTest(rig.svc, 2002)
	})
}

// 排队的 /compact 自己占一轮:codex / pi 走压缩调用(没有用户那一行),claudecode 原样发给 CLI。
func TestSend_QueuedCompactRunsAloneThenTheRest(t *testing.T) {
	batches := func() [][]agentruntime.ConsumedSteer {
		return [][]agentruntime.ConsumedSteer{
			{{QueuedID: "q-c", Text: "/compact"}},
			{{QueuedID: "q-b", Text: "压缩完再做"}},
		}
	}
	summary := func(reqs []agentruntime.RunRequest) []string {
		out := make([]string, 0, len(reqs))
		for _, req := range reqs {
			s := req.UserText
			if req.Compact {
				s = strings.TrimSpace("<compact> " + s)
			}
			out = append(out, s)
		}
		return out
	}

	convey.Convey("Given codex 一轮结束时排着 /compact 和后续一句", t, func() {
		runner := &leftoverRunner{compactCap: true, pending: batches()}
		rig := newLeftoverRig(t, engine_profile_entity.TypeCodex, runner)
		resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
		require.NoError(t, err)
		chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

		convey.Convey("Then 先压缩,再发后续", func() {
			assert.Equal(t, []string{"hi", "<compact>", "压缩完再做"}, summary(runner.requests()))
			assert.Equal(t, []string{"user", "assistant", "assistant", "user", "assistant"}, rig.roles())
		})
		convey.Convey("Then 压缩那一条的排队标记也会清掉", func() {
			var ids []string
			for _, ev := range rig.events {
				if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == chat_svc.StreamSteerConsumed {
					ids = append(ids, p.QueuedIDs...)
					assert.NotNil(t, p.AssistantMessage)
				}
			}
			assert.Equal(t, []string{"q-c", "q-b"}, ids)
		})
	})

	convey.Convey("Given claudecode 同样的队列, Then /compact 原样作为单独一轮发给 CLI", t, func() {
		runner := &leftoverRunner{pending: batches()}
		rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
		resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
		require.NoError(t, err)
		chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
		assert.Equal(t, []string{"hi", "/compact", "压缩完再做"}, summary(runner.requests()))
	})
}

// partlyCancelableRunner 只有 held 那些还撤得回来(codex / pi:送进 CLI 的撤不回来)。
type partlyCancelableRunner struct {
	leftoverRunner
	held bool
}

func (r *partlyCancelableRunner) Steer(context.Context, int64, agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{Cancellable: r.held}, nil
}

func TestEnqueue_CancellableFollowsTheMessageNotTheBackend(t *testing.T) {
	for _, held := range []bool{true, false} {
		runner := &partlyCancelableRunner{held: held}
		rig := newLeftoverRig(t, engine_profile_entity.TypeCodex, runner)
		resp, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "x"})
		require.NoError(t, err)
		assert.Equal(t, held, resp.Cancellable)
	}
}
