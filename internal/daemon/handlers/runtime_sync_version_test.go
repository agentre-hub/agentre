package handlers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// accountData 是账号连接版本状态的替身：pause / resume 与真的一样各换一次段。
type accountData struct {
	mu     sync.Mutex
	epoch  uint64
	paused bool
}

func (a *accountData) Epoch() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.epoch
}

func (a *accountData) Refusal() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.paused {
		return nil
	}
	return rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")
}

func (a *accountData) set(paused bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	a.paused = paused
}

// profile 只在没有暂停时交出账号快照里的那份（enginesnapshot 的行为）。
func (a *accountData) profile(typ string) func(string) (enginesnapshot.Profile, bool) {
	return func(syncID string) (enginesnapshot.Profile, bool) {
		if syncID != "eng-readonly" || a.Refusal() != nil {
			return enginesnapshot.Profile{}, false
		}
		return enginesnapshot.Profile{Type: typ, Name: "read only", EngineProfileConfig: engineConfigWithSandbox("read-only")}, true
	}
}

func newSyncVersionHandlers(t *testing.T, rt agentruntime.Runtime, data *accountData, typ string) (*recordingOutbound, *recordingSessions, *handlers.RuntimeHandlers) {
	notif, sess := newRecordingOutbound(), newRecordingSessions()
	return notif, sess, handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: notif.notifierFor, Sessions: sess, SessionQuery: sess,
		RuntimeFor:             func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		EngineProfileForSyncID: data.profile(typ), AccountData: data,
	})
}

func requireSyncVersionMismatch(t *testing.T, err error) {
	t.Helper()
	server, agentred, ok := rpcerror.SyncVersions(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, []string{"0.2.0", "0.1.0"}, []string{server, agentred})
}

// 版本不一致只替换「查不到这份配置」那一种原因：请求自己写错了、会话在别的对端名下、没点名
// 任何配置，仍按原来的原因拒绝。
func TestRuntime_Run_GivenAVersionMismatch_ThenTheOtherRefusalReasonsStay(t *testing.T) {
	data := &accountData{}
	data.set(true)
	rt := &fullRT{}
	_, sess, h := newSyncVersionHandlers(t, rt, data, "codex")
	pinSession(t, sess, convID(9001), "eng-readonly")
	run := func(conversation int64, profile *agentrewire.EngineProfile) error {
		_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{ConversationId: convID(conversation), EngineProfile: profile})
		return err
	}

	requireSyncVersionMismatch(t, run(9001, &agentrewire.EngineProfile{Type: "codex"}))
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, run(9001, &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-other"}), &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)
	require.ErrorIs(t, run(9002, &agentrewire.EngineProfile{Type: "codex"}), remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.runRequests())
}

// goal 与 run 共用同一个解析器。
func TestRuntime_SetGoal_GivenAVersionMismatch_WhenTheRequestIsAStub_ThenRefused(t *testing.T) {
	data := &accountData{}
	data.set(true)
	rt := &fullRT{}
	_, sess, h := newSyncVersionHandlers(t, rt, data, "codex")
	pinSession(t, sess, convID(9003), "eng-readonly")
	objective := "ship"

	_, err := h.SetGoal(context.Background(), &agentrewire.RuntimeGoalRequest{
		ConversationId: convID(9003), Objective: &objective, EngineProfile: &agentrewire.EngineProfile{Type: "codex"},
	})
	requireSyncVersionMismatch(t, err)
	assert.Empty(t, rt.setGoalCalls)
}

// Pi 登记时缓存的账号配置同样是账号数据：暂停之后不能拿它准备这一轮。空壳被拒绝，完整配置按
// 它自己的设置准备；暂停又恢复过的，按新快照重新解析。
func TestRuntime_Run_GivenAPiGenerationRegisteredBeforeThePause_ThenItsCachedAccountProfileIsNotUsed(t *testing.T) {
	stub := &agentrewire.EngineProfile{Type: "piagent", SyncId: "eng-readonly"}
	full := &agentrewire.EngineProfile{Type: "piagent", SyncId: "eng-readonly", Name: "pi", Sandbox: "own"}
	for name, tc := range map[string]struct {
		profile *agentrewire.EngineProfile
		changes []bool
		want    string // 空 = 拒绝
	}{
		"stub, paused":             {stub, []bool{true}, ""},
		"full, paused":             {full, []bool{true}, "own"},
		"stub, paused and resumed": {stub, []bool{true, false}, "read-only"},
		"stub, unchanged":          {stub, nil, "read-only"},
	} {
		t.Run(name, func(t *testing.T) {
			data := &accountData{}
			rt := newScriptedPreparedPiRT("pi-1")
			_, sess, h := newSyncVersionHandlers(t, rt, data, "piagent")
			request := &agentrewire.RuntimeRunRequest{ConversationId: convID(9010), PermissionMode: "generation", EngineProfile: tc.profile}
			_, err := h.Run(context.Background(), request)
			require.NoError(t, err)
			for _, paused := range tc.changes {
				data.set(paused)
			}

			_, err = h.Run(context.Background(), request)

			if tc.want == "" {
				requireSyncVersionMismatch(t, err)
				assert.Empty(t, rt.requests)
				assert.Empty(t, sess.started())
				return
			}
			require.NoError(t, err)
			require.Len(t, rt.requests, 1)
			assert.Equal(t, tc.want, rt.requests[0].Backend.Sandbox)
		})
	}
}

// Given 一轮按账号配置在跑、还留着一条没送进去的插话，When 收尾前版本不一致，Then agentred 不
// 拿那份账号配置续开一轮，插话留在 backend 里；没用账号配置的一轮照常续跑。
func TestRuntime_SteerReplay_GivenAVersionMismatch_ThenItDoesNotReuseTheAccountProfile(t *testing.T) {
	for name, tc := range map[string]struct {
		profile *agentrewire.EngineProfile
		paused  bool
		replays bool
	}{
		"an account profile, paused":  {&agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"}, true, false},
		"an account profile, running": {&agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"}, false, true},
		"its own settings, paused":    {&agentrewire.EngineProfile{Type: "codex", Name: "desktop"}, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			data := &accountData{}
			turns := newScriptedTurns(2)
			rt := &fullRT{runFn: turns.run, drainFn: drainOnce(agentruntime.ConsumedSteer{QueuedID: "q1", Text: "more"})}
			notif, sess, h := newSyncVersionHandlers(t, rt, data, "codex")
			_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{ConversationId: convID(9020), EngineProfile: tc.profile})
			require.NoError(t, err)
			if tc.paused {
				data.set(true)
			}

			close(turns.turns[0].events)
			close(turns.turns[1].events)
			sess.waitFor(t, func(steps []string) bool {
				return len(steps) > 0 && steps[len(steps)-1] == "finish:"+convID(9020)
			})
			notif.waitFramesUntil(t, func(frames []notifyFrame) bool {
				return frameIndex(frames, isMethod("runtime.runResultDone")) >= 0
			}, func() string { return "the first turn's end" })

			if tc.replays {
				assert.Len(t, rt.runRequests(), 2)
				return
			}
			assert.Len(t, rt.runRequests(), 1)
			assert.Zero(t, rt.drainCount(), "the steer stays queued for the next turn instead of being lost")
		})
	}
}

// 续跑的那一轮也记得自己用的是账号配置：它跑着的时候暂停了，再留下的插话不能接着续。
func TestRuntime_SteerReplay_GivenThePauseStartsDuringAReplay_ThenThereIsNoSecondReplay(t *testing.T) {
	data := &accountData{}
	turns := newScriptedTurns(3)
	for _, turn := range turns.turns {
		close(turn.events)
	}
	var runs atomic.Int32
	rt := &fullRT{
		runFn: func(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
			if runs.Add(1) == 2 {
				data.set(true)
			}
			return turns.run(ctx)
		},
		drainFn: func(int64) []agentruntime.ConsumedSteer {
			return []agentruntime.ConsumedSteer{{QueuedID: "q", Text: "more"}}
		},
	}
	_, sess, h := newSyncVersionHandlers(t, rt, data, "codex")
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: convID(9021), EngineProfile: &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
	})
	require.NoError(t, err)
	sess.waitFor(t, func(steps []string) bool {
		return len(steps) > 0 && steps[len(steps)-1] == "finish:"+convID(9021)
	})
	assert.Len(t, rt.runRequests(), 2)
	assert.Equal(t, 1, rt.drainCount())
}

// 会话选的供应商用不了、改用引擎配置绑定的那个时，后者因版本不一致用不了也照样报版本：报成
// 「没有配置供应商」会让人去查配置。
func TestRuntime_Run_GivenTheFallbackProviderIsPaused_ThenTheVersionsAreReported(t *testing.T) {
	data := &accountData{}
	data.set(true)
	lookup := mock_handlers.NewMockLLMProviderLookupPort(gomock.NewController(t))
	lookup.EXPECT().FindByKey(gomock.Any(), "pk-local").Return(&llm_provider_entity.LLMProvider{ProviderKey: "pk-local"}, nil).AnyTimes()
	lookup.EXPECT().FindByKey(gomock.Any(), "pk").Return(nil, rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")).AnyTimes()
	rt := &fullRT{}
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: newRecordingOutbound().notifierFor, Sessions: sess, SessionQuery: sess, Lookup: lookup, AccountData: data,
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
	})
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: convID(9031), LlmProviderKey: "pk-local",
		EngineProfile: &agentrewire.EngineProfile{Type: "codex", Name: "desktop", LlmProviderKey: "pk"},
	})
	requireSyncVersionMismatch(t, err)
	assert.Empty(t, rt.runRequests())
}

// Given 一轮要的账号供应商供不上，When 版本不一致，Then 在任何副作用之前就拒绝：附带的租约不交给
// 租约缓存，Pi 也不登记 generation。附带租约供得上时照常走到那一步。
func TestRuntime_Run_GivenAnUnsuppliedAccountProvider_WhenPaused_ThenRefusedBeforeAnySideEffect(t *testing.T) {
	data := &accountData{}
	data.set(true)
	rt := newScriptedPreparedPiRT("pi-1")
	runLeases := &recordingRunLeases{}
	lookup := mock_handlers.NewMockLLMProviderLookupPort(gomock.NewController(t))
	lookup.EXPECT().FindByKey(gomock.Any(), "pk").Return(nil, rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")).AnyTimes()
	sess := newRecordingSessions()
	h := handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
		NotifyFor: newRecordingOutbound().notifierFor, Sessions: sess, SessionQuery: sess, Lookup: lookup,
		RuntimeFor:  func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		AccountData: data, RunLeases: runLeases,
	})
	lease := func(key string) *agentrewire.ProviderLease {
		return &agentrewire.ProviderLease{ProviderKey: key, ApiKey: "sk", Type: "anthropic", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	}
	request := &agentrewire.RuntimeRunRequest{
		ConversationId: convID(9030), PermissionMode: "generation", LlmProviderKey: "pk",
		EngineProfile:  &agentrewire.EngineProfile{Type: "piagent", Name: "pi"},
		ProviderLeases: []*agentrewire.ProviderLease{lease("pk-another")},
	}

	expired, bare, keyless := lease("pk"), lease("pk"), lease("pk")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UnixMilli()
	bare.Type = ""
	keyless.ApiKey = ""
	for _, attached := range []*agentrewire.ProviderLease{lease("pk-another"), expired, bare, keyless} {
		request.ProviderLeases = []*agentrewire.ProviderLease{attached}
		for range 2 { // 第一次登记了 generation 的话，第二次就成了准备
			_, err := h.Run(context.Background(), request)
			requireSyncVersionMismatch(t, err)
		}
	}
	assert.Empty(t, runLeases.attached, "a lease that cannot supply the turn is never handed over")

	request.ProviderLeases = []*agentrewire.ProviderLease{lease("pk")}
	_, err := h.Run(context.Background(), request)
	require.NoError(t, err, "the attached lease supplies this turn: the generation registers")
	assert.Len(t, runLeases.attached, 1)
}
