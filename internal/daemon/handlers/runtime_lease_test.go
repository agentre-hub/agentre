package handlers_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/daemon/leases"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// recordingRunLeases 记下每一轮附带的租约,以及这一轮的 release 有没有被调到。
type recordingRunLeases struct {
	mu       sync.Mutex
	attached [][]leases.Lease
	holders  []string
	released int
}

func (r *recordingRunLeases) Attach(holder string, ls []leases.Lease) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attached = append(r.attached, ls)
	r.holders = append(r.holders, holder)
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.released++
		})
	}
}

func (r *recordingRunLeases) releasedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.released
}

func setupRuntimeLeaseTest(t *testing.T, rt agentruntime.Runtime, runLeases handlers.RunLeasePort) (
	context.Context, *recordingOutbound, *mock_handlers.MockGatewayPort, *mock_handlers.MockLLMProviderLookupPort, *handlers.RuntimeHandlers,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	notif := newRecordingOutbound()
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	gw.EXPECT().MeterUsage(gomock.Any(), gomock.Any()).Return(true).AnyTimes()
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		RunLeases:  runLeases,
	})
	return context.Background(), notif, gw, lookup, h
}

// Given 桌面端经直连发来的一轮附带了供应商租约,When 执行,Then 租约在解析供应商之前就交给
// 租约缓存(只在内存),这一轮还在跑时一直留着,一轮结束才丢掉。
func TestRuntime_Run_GivenAttachedLeases_WhenTheRunEnds_ThenTheyAreHeldForTheRunAndDroppedAfter(t *testing.T) {
	events := make(chan agentruntime.Event)
	rt := &fullRT{}
	rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		return events, &agentruntime.RunResult{}, nil
	}
	runLeases := &recordingRunLeases{}
	ctx, notif, _, _, h := setupRuntimeLeaseTest(t, rt, runLeases)
	expires := time.Now().Add(24 * time.Hour).UnixMilli()

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}),
		ConversationId: convID(301),
		ProviderLeases: []*agentrewire.ProviderLease{{
			ProviderKey: "pk-1", ApiKey: "desk-key", BaseUrl: "https://desk.example", ExpiresAt: expires,
			Type: "anthropic", Name: "Desk", DefaultModelKey: "mk",
			Models: []*agentrewire.LLMModel{{ModelKey: "mk", ModelId: "claude-x", Name: "X", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	require.Len(t, runLeases.attached, 1)
	assert.Equal(t, []leases.Lease{{
		ProviderKey: "pk-1", APIKey: "desk-key", BaseURL: "https://desk.example", ExpiresAt: time.UnixMilli(expires),
		Provider: &state.LLMProviderMeta{
			Name: "Desk", Type: "anthropic", BaseURL: "https://desk.example", DefaultModelKey: "mk",
			Models: []state.LLMModelMeta{{ModelKey: "mk", ModelID: "claude-x", Name: "X", Enabled: true}},
		},
	}}, runLeases.attached[0])
	assert.Zero(t, runLeases.releasedCount(), "the run is still going: its leases stay")

	close(events)
	_ = notif.waitFrames(t, 1)
	require.Eventually(t, func() bool { return runLeases.releasedCount() == 1 }, 2*time.Second, 10*time.Millisecond)
}

// 这一轮没开起来(解析供应商失败)时,附带的租约当场丢掉。
func TestRuntime_Run_GivenAttachedLeases_WhenTheRunFailsToStart_ThenTheyAreDroppedRightAway(t *testing.T) {
	rt := &fullRT{}
	runLeases := &recordingRunLeases{}
	ctx, _, _, lookup, h := setupRuntimeLeaseTest(t, rt, runLeases)
	lookup.EXPECT().FindByKey(gomock.Any(), "pk-1").Return(nil, fmt.Errorf("provider %q not configured", "pk-1"))

	_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
		EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
			},
		}),
		ConversationId: convID(302), LlmProviderKey: "pk-1", LlmModelKey: "mk-1",
		ProviderLeases: []*agentrewire.ProviderLease{{ProviderKey: "pk-1", ApiKey: "desk-key", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}},
	})
	require.Error(t, err)
	assert.Equal(t, 1, runLeases.releasedCount())
	assert.Empty(t, rt.runReqs)
}

// Given 账号供应商此刻拿不到租约,When 开一轮,Then 以「凭据租约不可用」失败(桌面端显示
// 「凭据租约过期，账号服务器连不上」),不是「供应商没配」,也不回退到别的供应商。
func TestRuntime_Run_GivenNoLease_WhenStarting_ThenFailsWithLeaseUnavailable(t *testing.T) {
	rt := &fullRT{}
	ctx, _, _, lookup, h := setupRuntimeLeaseTest(t, rt, nil)
	lookup.EXPECT().FindByKey(gomock.Any(), "pk-session").Return(nil, fmt.Errorf("provider %q: %w", "pk-session", rpcerror.ErrProviderLeaseUnavailable))
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "pk-bound",
		},
	}

	for i, modelKey := range []string{"mk-fixed", ""} {
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{
			EngineProfile: engineProfileProto(t, be), CliPath: be.CLIPath, ConversationId: convID(int64(303 + i)), LlmProviderKey: "pk-session", LlmModelKey: modelKey,
		})
		require.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable, "modelKey=%q", modelKey)
		if i == 0 {
			lookup.EXPECT().FindByKey(gomock.Any(), "pk-session").Return(nil, fmt.Errorf("provider %q: %w", "pk-session", rpcerror.ErrProviderLeaseUnavailable))
		}
	}
	assert.Empty(t, rt.runReqs)
}

// Given 账号侧派发(控制台 / agrctl)只点名引擎配置的 sync_id、引擎配置那格只有类型,
// When 执行,Then agentred 按引擎配置从快照补全这一轮(配置、绑定的供应商与模型),
// 并把这一轮的身份记成那份引擎配置。
func TestRuntime_Run_GivenAccountDispatchNamingAnEngineProfile_WhenExecuting_ThenTheSnapshotProfileGoverns(t *testing.T) {
	rt := &fullRT{}
	notif := newRecordingOutbound()
	sess := newRecordingSessions()
	ctrl := gomock.NewController(t)
	lookup := mock_handlers.NewMockLLMProviderLookupPort(ctrl)
	gw := mock_handlers.NewMockGatewayPort(ctrl)
	gw.EXPECT().URL().Return("").AnyTimes()
	var asked []string
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess, Gateway: gw, Lookup: lookup,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: func(syncID string) (enginesnapshot.Profile, bool) {
			asked = append(asked, syncID)
			return enginesnapshot.Profile{
				Type: "codex", ProviderKey: "pk", ModelKey: "mk",
				EngineProfileConfig: syncwire.EngineProfileConfig{Sandbox: "read-only"},
			}, syncID == "EN-9"
		},
	})
	lookup.EXPECT().FindByKey(gomock.Any(), "pk").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk", Type: string(llm_provider_entity.TypeOpenAIResponse), Status: consts.ACTIVE,
	}, nil)
	lookup.EXPECT().ResolveModel(gomock.Any(), "pk", "mk").Return(handlers.EffectiveModel{ModelKey: "mk", ModelID: "gpt-5"}, nil)

	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		EngineProfile:       &agentrewire.EngineProfile{Type: "codex"},
		EngineProfileSyncId: "EN-9",
		ConversationId:      convID(310),
	})
	require.NoError(t, err)
	_ = notif.waitFrames(t, 1)
	assert.Contains(t, asked, "EN-9")
	rt.mu.Lock()
	defer rt.mu.Unlock()
	require.Len(t, rt.runReqs, 1)
	got := rt.runReqs[0].req.Backend
	assert.Equal(t, "read-only", got.Sandbox)
	assert.Equal(t, "pk", got.LLMProviderKey)
	assert.Equal(t, "EN-9", got.SyncID)
}

// perRunLeases 给每一次 Attach 单独记「它的 release 有没有被调到」。
type perRunLeases struct {
	mu       sync.Mutex
	released []bool
}

func (r *perRunLeases) Attach(string, []leases.Lease) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := len(r.released)
	r.released = append(r.released, false)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.released[i] = true
	}
}

func (r *perRunLeases) snapshot() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.released...)
}

// doneGate 让第一次终态帧停在出口,直到测试放行 —— 那一刻上一轮已经收尾(会话回到 idle、
// 终态帧正推出去),它的 fanout 还没退出。
type doneGate struct {
	inner   *recordingOutbound
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func (g *doneGate) notifierFor(peer devicefp.Initiator) handlers.NotifierPort {
	if g.inner.notifierFor(peer) == nil {
		return nil
	}
	return g
}

func (g *doneGate) Notify(notification *agentrewire.RpcNotification) error {
	if method, _, err := protowire.ProtoNotificationToWire(notification); err == nil && method == wire.NotifyRunResultDone {
		g.once.Do(func() {
			close(g.reached)
			<-g.release
		})
	}
	return g.inner.Notify(notification)
}

func (g *doneGate) Request(ctx context.Context, method string, params any, result any) error {
	return g.inner.Request(ctx, method, params, result)
}

// Given 一轮刚收尾(终态帧已在推出)、同一会话的下一轮紧接着带着自己的租约开起来,When 上一轮的
// fanout 随后退出,Then 丢掉的只是上一轮的租约,下一轮的照旧留着、直到它自己收尾。
func TestRuntime_Run_GivenTheNextTurnAttachesBeforeThePreviousFanoutExits_ThenItsLeasesSurvive(t *testing.T) {
	first, second := make(chan agentruntime.Event), make(chan agentruntime.Event)
	streams := []chan agentruntime.Event{first, second}
	var mu sync.Mutex
	rt := &fullRT{}
	rt.runFn = func(context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
		mu.Lock()
		defer mu.Unlock()
		ch := streams[0]
		streams = streams[1:]
		return ch, &agentruntime.RunResult{}, nil
	}
	runLeases := &perRunLeases{}
	gate := &doneGate{inner: newRecordingOutbound(), reached: make(chan struct{}), release: make(chan struct{})}
	ctrl := gomock.NewController(t)
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: gate.notifierFor, Sessions: sess, SessionQuery: sess,
		Gateway: mock_handlers.NewMockGatewayPort(ctrl), Lookup: mock_handlers.NewMockLLMProviderLookupPort(ctrl),
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		RunLeases:  runLeases,
	})
	run := func() error {
		_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
			EngineProfile: engineProfileProto(t, engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypeClaudeCode),
				},
			}),
			ConversationId: convID(310),
			ProviderLeases: []*agentrewire.ProviderLease{{ProviderKey: "pk-1", ApiKey: "desk-key", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}},
		})
		return err
	}

	require.NoError(t, run())
	close(first)
	<-gate.reached
	require.NoError(t, run(), "the first turn has settled: the next one may start")
	close(gate.release)

	require.Eventually(t, func() bool { return runLeases.snapshot()[0] }, 2*time.Second, 10*time.Millisecond,
		"the first turn's leases go when its fanout exits")
	require.Never(t, func() bool { return runLeases.snapshot()[1] }, 200*time.Millisecond, 10*time.Millisecond,
		"the running turn keeps its own leases")

	close(second)
	require.Eventually(t, func() bool { return runLeases.snapshot()[1] }, 2*time.Second, 10*time.Millisecond)
}

// 桌面端直连设目标时附带的租约,在解析供应商之前就交出去;目标会让进程自己继续开轮,所以留到那个
// 进程退出。只读一眼目标、或没设成的,当场放掉。
func TestRuntime_Goal_GivenAttachedLeases_ThenTheyLastAsLongAsTheProcessRunningTheGoal(t *testing.T) {
	exited := make(chan struct{})
	runLeases := &recordingRunLeases{}
	rt := &fullRT{setGoalFn: func(agentruntime.GoalRequest) (*agentruntime.Goal, error) {
		return &agentruntime.Goal{ThreadID: "th", ProcessID: 4, Exited: exited}, nil
	}}
	_, _, gw, lookup, h := setupRuntimeLeaseTest(t, rt, runLeases)
	gw.EXPECT().URL().Return("http://gw").AnyTimes()
	gw.EXPECT().IssueTokenFor(gomock.Any(), gomock.Any(), "relay", "", time.Duration(0)).Return("tok", nil).AnyTimes()
	gw.EXPECT().SetTokenTarget("tok", "relay", "").Return("", true).AnyTimes()
	lookup.EXPECT().FindByKey(gomock.Any(), "relay").DoAndReturn(func(context.Context, string) (*llm_provider_entity.LLMProvider, error) {
		if len(runLeases.attached) == 0 {
			return nil, errors.New("not configured")
		}
		return &llm_provider_entity.LLMProvider{ProviderKey: "relay", Status: 1}, nil
	}).AnyTimes()
	lookup.EXPECT().ResolveModel(gomock.Any(), "relay", "").Return(handlers.EffectiveModel{ModelID: "gpt"}, nil).AnyTimes()
	be := engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "codex", LLMProviderKey: "relay"}}
	request := &agentrewire.RuntimeGoalRequest{
		EngineProfile: engineProfileProto(t, be), ConversationId: convID(308),
		ProviderLeases: []*agentrewire.ProviderLease{{ProviderKey: "relay", ApiKey: "k", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}},
	}

	_, err := h.SetGoal(pairedConnContext(t), request)
	require.NoError(t, err)
	require.Len(t, runLeases.attached, 1)
	assert.Zero(t, runLeases.releasedCount(), "目标还在跑")

	_, err = h.GetGoal(pairedConnContext(t), request)
	require.NoError(t, err)
	assert.Equal(t, 1, runLeases.releasedCount(), "读一眼用完就放")

	close(exited)
	require.Eventually(t, func() bool { return runLeases.releasedCount() == 2 }, 5*time.Second, 5*time.Millisecond)

	rt.setGoalFn = func(agentruntime.GoalRequest) (*agentruntime.Goal, error) { return nil, errors.New("boom") }
	_, err = h.SetGoal(pairedConnContext(t), request)
	require.Error(t, err)
	assert.Equal(t, 3, runLeases.releasedCount(), "没设成当场放掉")
}
