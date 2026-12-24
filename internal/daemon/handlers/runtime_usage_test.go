package handlers_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// usageBook 是记账端口的替身:记下归属与笔数,每笔转发一帧。
type usageBook struct {
	mu   sync.Mutex
	by   map[string]usage_svc.Attribution
	news chan struct{}
}

func newUsageBook() *usageBook {
	return &usageBook{by: map[string]usage_svc.Attribution{}, news: make(chan struct{}, 32)}
}

func (b *usageBook) Book(_ context.Context, by usage_svc.Attribution, entries []usage.Entry, publish func(wire.EventFrame)) error {
	for i, e := range entries {
		publish(wire.EventFrame{ConversationID: by.ConversationID, Seq: int64(i + 1), Event: agentruntime.UsageRecorded{Entry: e}})
	}
	b.mu.Lock()
	for _, e := range entries {
		b.by[e.DedupeID] = by
	}
	b.mu.Unlock()
	b.news <- struct{}{}
	return nil
}

func (b *usageBook) await(t *testing.T, ids ...string) map[string]usage_svc.Attribution {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		b.mu.Lock()
		got := map[string]usage_svc.Attribution{}
		for _, id := range ids {
			if by, ok := b.by[id]; ok {
				got[id] = by
			}
		}
		b.mu.Unlock()
		if len(got) == len(ids) {
			return got
		}
		select {
		case <-b.news:
		case <-deadline:
			t.Fatalf("booked %d of %v", len(got), ids)
		}
	}
}

func spent(id string) agentruntime.UsageReported {
	return agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: id, Tokens: usage.Tokens{Output: 1}}}}
}

func events(evs ...agentruntime.Event) <-chan agentruntime.Event {
	ch := make(chan agentruntime.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch
}

// activityRT 另有一条「轮次之间」的活动流(claudecode / codex 的 SubagentActivitySource)。
type activityRT struct {
	*fullRT
	activity chan agentruntime.SubagentActivity
}

func (r activityRT) SubagentActivity(int64) <-chan agentruntime.SubagentActivity { return r.activity }

func usageHandlers(t *testing.T, rt agentruntime.Runtime, book handlers.UsagePort, tune func(*handlers.RuntimeDeps)) (*recordingOutbound, *handlers.RuntimeHandlers) {
	t.Helper()
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	deps := handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Usage: book,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	}
	if tune != nil {
		tune(&deps)
	}
	return notif, handlers.NewRuntimeHandlersForTest(t, deps)
}

func usageRunRequest(t *testing.T, conversationID string) *agentrewire.RuntimeRunRequest {
	t.Helper()
	req := claudeRunRequest(t, conversationID)
	req.AgentSyncId, req.ProjectSyncId = "agent-s", "project-s"
	return req
}

// Given 用户轮、自主续轮与轮次之间的子线程活动各报出一笔, When agentred 消费它们, Then 三笔都
// 记在这条会话名下、带请求里的 Agent 与项目;活动流里别的事件不推给对端。
func TestRuntimeUsage_EveryStreamOfASessionIsBookedUnderItsOwner(t *testing.T) {
	rt := activityRT{
		fullRT: &fullRT{
			runFn: func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				return events(spent("user"), agentruntime.TextDelta{Text: "hi"}), &agentruntime.RunResult{ProcessID: 9}, nil
			},
			autoFn: func(int64) <-chan agentruntime.AutonomousTurn {
				turns := make(chan agentruntime.AutonomousTurn, 1)
				turns <- agentruntime.AutonomousTurn{Events: events(spent("auto")), Result: &agentruntime.RunResult{}, ProcessID: 9}
				close(turns)
				return turns
			},
		},
		activity: make(chan agentruntime.SubagentActivity, 1),
	}
	rt.activity <- agentruntime.SubagentActivity{ProcessID: 9, Events: events(agentruntime.TextDelta{Text: "child"}, spent("child"))}
	close(rt.activity)
	book := newUsageBook()
	notif, h := usageHandlers(t, rt, book, nil)

	_, err := h.Run(context.Background(), usageRunRequest(t, convID(301)))
	require.NoError(t, err)

	want := usage_svc.Attribution{ConversationID: convID(301), AgentSyncID: "agent-s", ProjectSyncID: "project-s", BackendType: "claudecode"}
	for id, by := range book.await(t, "user", "auto", "child") {
		assert.Equal(t, want, by, id)
	}
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "user turn")
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "autonomous turn")
	var texts []string
	recorded := 0
	notif.mu.Lock()
	defer notif.mu.Unlock()
	for _, f := range notif.frames {
		frame, ok := f.params.(*wire.EventFrame)
		if !ok {
			continue
		}
		switch ev := frame.Event.(type) {
		case agentruntime.TextDelta:
			texts = append(texts, ev.Text)
		case agentruntime.UsageRecorded:
			assert.False(t, frame.Preview, "用量随带序号的持久帧走")
			assert.Positive(t, frame.Seq)
			recorded++
		}
	}
	assert.Equal(t, []string{"hi"}, texts)
	assert.Equal(t, 3, recorded)
}

// 谁执行谁上报:agentred 登录着就自己上报(空),除非发起方登录在另一个账号里;它没登录时由发起方代报。
// 登录状态在入账那一刻取:跑到一半退出账号,之后的用量改由发起方代报,之前的不变。
func TestRuntimeUsage_ReporterIsFixedWhenEachCallIsBooked(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ctx            func(*testing.T) context.Context
		server, acct   string
		before, after  string
		loggedInBefore string
	}{
		{"账号通道同账号", func(t *testing.T) context.Context { return accountConnContext(t, "42") }, "", "", "", "fp-account-wide", "42"},
		{"直连配对,请求报出同一个账号", pairedConnContext, "https://a", "42", "", "fp-account-wide", "42"},
		{"直连配对,同一编号但另一台服务器", pairedConnContext, "https://b", "42", "fp-account-wide", "fp-account-wide", "42"},
		{"直连配对,发起方没登录", pairedConnContext, "", "", "", "fp-account-wide", "42"},
		{"agentred 没登录", pairedConnContext, "https://a", "42", "fp-account-wide", "fp-account-wide", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			account := tc.loggedInBefore
			loggedIn := func() string { mu.Lock(); defer mu.Unlock(); return account }
			turns := newScriptedTurns(1)
			book := newUsageBook()
			_, h := usageHandlers(t, &fullRT{runFn: turns.run}, book, func(d *handlers.RuntimeDeps) {
				d.LoggedInAccountID = loggedIn
				d.SharesAccount = func(server, id string) bool { return server == "https://a" && id == loggedIn() }
			})
			req := usageRunRequest(t, convID(302))
			req.OriginatorServerUrl, req.OriginatorAccountId = tc.server, tc.acct
			_, err := h.Run(tc.ctx(t), req)
			require.NoError(t, err)

			turns.turns[0].events <- spent("before")
			assert.Equal(t, tc.before, string(book.await(t, "before")["before"].ReportedBy))
			mu.Lock()
			account = ""
			mu.Unlock()
			turns.turns[0].events <- spent("after")
			assert.Equal(t, tc.after, string(book.await(t, "after")["after"].ReportedBy))
			close(turns.turns[0].events)
		})
	}
}

// Given 绑定了供应商的一轮经本机代理取模型, When 用量在这一轮结束之后才读完, Then 照样记到这条
// 会话并转发。
func TestRuntimeUsage_GatewayUsageArrivingAfterTheTurnIsStillBooked(t *testing.T) {
	for _, backend := range []engine_profile_entity.BackendType{engine_profile_entity.TypeAntigravity, engine_profile_entity.TypeClaudeCode} {
		t.Run(string(backend), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			gw, lookup := mock_handlers.NewMockGatewayPort(ctrl), mock_handlers.NewMockLLMProviderLookupPort(ctrl)
			lookup.EXPECT().FindByKey(gomock.Any(), "gem").Return(&llm_provider_entity.LLMProvider{ProviderKey: "gem", Status: 1}, nil)
			lookup.EXPECT().ResolveModel(gomock.Any(), "gem", "").Return(handlers.EffectiveModel{ModelID: "gemini"}, nil)
			gw.EXPECT().URL().Return("http://gw").AnyTimes()
			gw.EXPECT().IssueTokenFor(gomock.Any(), gomock.Any(), "gem", "", time.Duration(0)).Return("tok", nil)
			var sink httpgateway.UsageSink
			gw.EXPECT().MeterUsage("tok", gomock.Any()).DoAndReturn(func(_ string, s httpgateway.UsageSink) bool { sink = s; return true })

			ran := false
			rt := &fullRT{runFn: func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				ran = true
				assert.NotNil(t, sink, "观察口必须在开跑之前挂好")
				return events(), &agentruntime.RunResult{}, nil
			}}
			book := newUsageBook()
			notif, h := usageHandlers(t, rt, book, func(d *handlers.RuntimeDeps) { d.Gateway, d.Lookup = gw, lookup })
			be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(backend), LLMProviderKey: "gem"}}
			_, err := h.Run(pairedConnContext(t), &agentrewire.RuntimeRunRequest{
				EngineProfile: engineProfileProto(t, be), ConversationId: convID(303), AgentSyncId: "agent-s",
			})
			require.NoError(t, err)
			require.True(t, ran)
			waitDone(t, notif, wire.NotifyRunResultDone, 1, "turn")
			sink(context.Background(), "gem-2", usage.Entry{DedupeID: "g1", Tokens: usage.Tokens{Output: 1}})
			assert.Equal(t, usage_svc.Attribution{
				ConversationID: convID(303), AgentSyncID: "agent-s", BackendType: string(backend), ProviderKey: "gem-2", ReportedBy: "fp-account-wide",
			}, book.await(t, "g1")["g1"])
			notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
				for _, f := range frames {
					if frame, ok := f.params.(*wire.EventFrame); ok {
						if _, ok := frame.Event.(agentruntime.UsageRecorded); ok {
							return true
						}
					}
				}
				return false
			}, func() string { return "the late usage frame" })
		})
	}
}

// Given agentred 重启过、这条会话还没有跑过一轮, When 设置目标让 Codex 自己开轮, Then 经本机代理的
// 用量照样记到这条会话 —— CLI 自己报的那份此时没有人收,也不认。
func TestRuntimeUsage_GoalStartedTurnsAreBookedWithoutARun(t *testing.T) {
	ctrl := gomock.NewController(t)
	gw, lookup := mock_handlers.NewMockGatewayPort(ctrl), mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	lookup.EXPECT().FindByKey(gomock.Any(), "relay").Return(&llm_provider_entity.LLMProvider{ProviderKey: "relay", Status: 1}, nil)
	lookup.EXPECT().ResolveModel(gomock.Any(), "relay", "").Return(handlers.EffectiveModel{ModelID: "gpt"}, nil)
	gw.EXPECT().URL().Return("http://gw").AnyTimes()
	gw.EXPECT().IssueTokenFor(gomock.Any(), gomock.Any(), "relay", "", time.Duration(0)).Return("tok", nil)
	var sink httpgateway.UsageSink
	gw.EXPECT().MeterUsage("tok", gomock.Any()).DoAndReturn(func(_ string, s httpgateway.UsageSink) bool { sink = s; return true })
	book := newUsageBook()
	_, h := usageHandlers(t, &fullRT{}, book, func(d *handlers.RuntimeDeps) { d.Gateway, d.Lookup = gw, lookup })
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "codex", LLMProviderKey: "relay"}}
	objective := "ship it"
	_, err := h.SetGoal(pairedConnContext(t), &agentrewire.RuntimeGoalRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(306), AgentSyncId: "agent-s", Objective: &objective,
	})
	require.NoError(t, err)
	require.NotNil(t, sink)
	sink(context.Background(), "relay", usage.Entry{DedupeID: "g1", Tokens: usage.Tokens{Output: 1}})
	assert.Equal(t, usage_svc.Attribution{
		ConversationID: convID(306), AgentSyncID: "agent-s", BackendType: "codex", ProviderKey: "relay", ReportedBy: "fp-account-wide",
	}, book.await(t, "g1")["g1"])
}

// Given Codex 用自己的登录(不经本机代理)、会话还没有跑过一轮, When 设置目标让它自己开轮, Then
// 它报出的用量记到这条会话,进程按 Agent 的设置启动。
func TestRuntimeUsage_GoalOnTheCLIsOwnLoginIsBooked(t *testing.T) {
	rt := activityRT{fullRT: &fullRT{}, activity: make(chan agentruntime.SubagentActivity, 1)}
	rt.setGoalFn = func(req agentruntime.GoalRequest) (*agentruntime.Goal, error) {
		return &agentruntime.Goal{ThreadID: "th", ProcessID: 4}, nil
	}
	rt.activity <- agentruntime.SubagentActivity{Events: events(spent("goal"))}
	close(rt.activity)
	book := newUsageBook()
	_, h := usageHandlers(t, rt, book, nil)
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "codex"}}
	objective, uiOff := "ship it", false
	_, err := h.SetGoal(pairedConnContext(t), &agentrewire.RuntimeGoalRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(307), AgentSyncId: "agent-s",
		Objective: &objective, UiEnabled: &uiOff,
	})
	require.NoError(t, err)

	got := book.await(t, "goal")["goal"]
	assert.Equal(t, convID(307), got.ConversationID)
	assert.Equal(t, "agent-s", got.AgentSyncID)
	assert.Equal(t, "codex", got.BackendType)
	assert.Empty(t, got.ProviderKey)
	require.Len(t, rt.setGoalCalls, 1)
	assert.False(t, rt.setGoalCalls[0].req.UIEnabled)
}

// Given 一轮没有人再看(agentred 收尾时到的自主续轮), When 事件流被抽干, Then 里面的用量照记。
func TestRuntimeUsage_AbandonedStreamsStillBookWhatTheySpent(t *testing.T) {
	turns := newScriptedTurns(1)
	rt := &fullRT{runFn: turns.run}
	out := autonomousSource(rt)
	defer close(out)
	book := newUsageBook()
	notif, h := usageHandlers(t, rt, book, nil)
	_, err := h.Run(context.Background(), usageRunRequest(t, convID(304)))
	require.NoError(t, err)
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "user turn")

	beginShutdownForTest(t)
	out <- agentruntime.AutonomousTurn{Events: events(spent("late")), Result: &agentruntime.RunResult{}}
	assert.Equal(t, "agent-s", book.await(t, "late")["late"].AgentSyncID)
}

// Given 发起方把会话交给一个新进程换了供应商, When 旧进程随后又起了一轮, Then 旧进程的用量仍
// 算在它自己的归属上。
func TestRuntimeUsage_AutonomousTurnFollowsItsProcess(t *testing.T) {
	turns := newScriptedTurns(2)
	turns.turns[0].result.ProcessID, turns.turns[1].result.ProcessID = 1, 2
	rt := &fullRT{runFn: turns.run}
	out := autonomousSource(rt)
	book := newUsageBook()
	notif, h := usageHandlers(t, rt, book, nil)
	for i, agent := range []string{"agent-old", "agent-new"} {
		req := usageRunRequest(t, convID(305))
		req.AgentSyncId = agent
		_, err := h.Run(context.Background(), req)
		require.NoError(t, err)
		close(turns.turns[i].events)
		waitDone(t, notif, wire.NotifyRunResultDone, i+1, "user turn")
	}
	out <- agentruntime.AutonomousTurn{Events: events(spent("old")), Result: &agentruntime.RunResult{}, ProcessID: 1}
	out <- agentruntime.AutonomousTurn{Events: events(spent("new")), Result: &agentruntime.RunResult{}, ProcessID: 2}
	close(out)
	got := book.await(t, "old", "new")
	assert.Equal(t, "agent-old", got["old"].AgentSyncID)
	assert.Equal(t, "agent-new", got["new"].AgentSyncID)
}

// spendingCanceledPiRT 的 Start 在被取消之后才返回,流里带着已经花掉的一笔。
type spendingCanceledPiRT struct{ *cancelReturningStartPiRT }

func (r spendingCanceledPiRT) PrepareRun(context.Context, agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	return spendingCanceledPiRun{r.prepared}, nil
}

type spendingCanceledPiRun struct{ *cancelReturningStartPiRun }

func (p spendingCanceledPiRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	_, result, err := p.cancelReturningStartPiRun.Start(ctx)
	return events(spent("pi")), result, err
}

// Given Pi 的一轮在启动途中被停止, When 后端仍交回带用量的事件流, Then 那一笔照记在会话名下。
func TestRuntimeUsage_PiTurnCanceledWhileStartingStillBooksWhatItSpent(t *testing.T) {
	rt := spendingCanceledPiRT{newCancelReturningStartPiRT()}
	book := newUsageBook()
	_, h := usageHandlers(t, rt, book, func(d *handlers.RuntimeDeps) { d.GenerationRegistry = newTrackingGenerationRegistry() })
	ctx := context.Background()
	req := usageRunRequest(t, convID(306))
	req.EngineProfile = engineProfileProto(t, engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)}})
	req.PermissionMode = "generation-usage"
	_, err := h.Run(ctx, req)
	require.NoError(t, err)
	ack, err := h.Run(ctx, req)
	require.NoError(t, err)
	req.ProviderSessionId = ack.GetProviderSessionId()
	started := make(chan error, 1)
	go func() {
		_, startErr := h.Run(ctx, req)
		started <- startErr
	}()
	<-rt.prepared.started
	_, _ = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: req.ConversationId})
	require.ErrorIs(t, <-started, context.Canceled)
	assert.Equal(t, usage_svc.Attribution{
		ConversationID: convID(306), AgentSyncID: "agent-s", ProjectSyncID: "project-s", BackendType: "piagent",
	}, book.await(t, "pi")["pi"])
}

// Given 一轮为了马上发出排着的消息而截断, When agentred 续跑下一轮、CLI 又自己为排着的消息开一轮,
// Then 三轮各自的用量都记一次,归属与原来那一轮相同。
func TestRuntimeUsage_PreemptedReplayedAndQueuedTurnsAreEachBookedOnce(t *testing.T) {
	turns := newScriptedTurns(2)
	rt := &fullRT{runFn: turns.run, drainFn: drainOnce(agentruntime.ConsumedSteer{QueuedID: "q1", Text: "立即"})}
	source := autonomousSource(rt)
	defer close(source)
	book := newUsageBook()
	notif, h := usageHandlers(t, rt, book, nil)
	_, err := h.Run(context.Background(), usageRunRequest(t, convID(311)))
	require.NoError(t, err)

	turns.turns[0].events <- spent("preempted")
	turns.turns[0].result.Preempted = true
	close(turns.turns[0].events)
	waitDone(t, notif, wire.NotifyAutonomousTurnStarted, 1, "the replay turn to be announced")
	turns.turns[1].events <- spent("replayed")
	close(turns.turns[1].events)
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "the replay turn to end")
	source <- agentruntime.AutonomousTurn{
		Events: events(spent("queued")), Result: &agentruntime.RunResult{}, Trigger: "queued_message",
		Queued: []agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "排着的"}},
	}
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 2, "the queued turn to end")

	want := usage_svc.Attribution{ConversationID: convID(311), AgentSyncID: "agent-s", ProjectSyncID: "project-s", BackendType: "claudecode"}
	for id, by := range book.await(t, "preempted", "replayed", "queued") {
		assert.Equal(t, want, by, id)
	}
	var recorded []string
	for _, f := range notif.snapshot() {
		if frame, ok := f.params.(*wire.EventFrame); ok {
			if ev, ok := frame.Event.(agentruntime.UsageRecorded); ok {
				recorded = append(recorded, ev.Entry.DedupeID)
			}
		}
	}
	assert.Equal(t, []string{"preempted", "replayed", "queued"}, recorded)
}
