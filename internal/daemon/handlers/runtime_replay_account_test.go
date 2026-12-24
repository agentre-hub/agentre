package handlers_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// runtime_replay_account_test.go：自主续轮与 Pi 收尾补发残留插话时，同样不能用已经失效的账号
// 配置，不能留下租来的 key；补发的一轮跑着时，它用的租约也不能丢。

// Given 自主续轮收尾时还有没送到的插话，When 最近那一轮用的账号配置已经失效，Then 不拿它开新
// 的一轮，插话留在 backend 里；配置还有效、或没用账号配置的照常补发。
func TestRuntime_AutonomousTurn_GivenAVersionMismatch_ThenItDoesNotReuseTheAccountProfile(t *testing.T) {
	for name, tc := range map[string]struct {
		profile *agentrewire.EngineProfile
		paused  bool
		replays bool
	}{
		"an account profile, paused":  {&agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-readonly"}, true, false},
		"an account profile, running": {&agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-readonly"}, false, true},
		"its own settings, paused":    {&agentrewire.EngineProfile{Type: "claudecode", Name: "desktop"}, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			data := &accountData{}
			turns := newScriptedTurns(2)
			rt := &fullRT{runFn: turns.run, drainFn: drainBatches(nil, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}})}
			src := autonomousSource(rt)
			defer close(src)
			notif, sess, h := newSyncVersionHandlers(t, rt, data, "claudecode")
			cid := convID(9030)
			_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{ConversationId: cid, EngineProfile: tc.profile})
			require.NoError(t, err)
			close(turns.turns[0].events)
			close(turns.turns[1].events)
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
			if tc.paused {
				data.set(true)
			}

			events := make(chan agentruntime.Event)
			close(events)
			src <- agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
			waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "the autonomous turn to end")

			if tc.replays {
				assert.Len(t, rt.runRequests(), 2)
				return
			}
			assert.Len(t, rt.runRequests(), 1)
			assert.Equal(t, 1, rt.drainCount(), "only the user turn asked: the steer stays queued")
		})
	}
}

// Given 最近那一轮的供应商带着租来的 key，When 自主续轮收尾补发插话，Then 留着备用的那份请求
// 里没有 key（租约丢掉之后它不能还在内存里），供应商、模型与网关照旧。
func TestRuntime_AutonomousTurn_GivenALeasedProvider_ThenTheRetainedRequestHasNoKey(t *testing.T) {
	turns := newScriptedTurns(2)
	rt := &fullRT{runFn: turns.run, drainFn: drainBatches(nil, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}})}
	src := autonomousSource(rt)
	defer close(src)
	ctx, notif, gw, lookup, h := setupRuntimeLeaseTest(t, rt, &recordingRunLeases{})
	provider := &llm_provider_entity.LLMProvider{ProviderKey: "pk-1", APIKey: "leased-key", BaseURL: "https://up.example", Status: consts.ACTIVE}
	lookup.EXPECT().FindByKey(gomock.Any(), "pk-1").Return(provider, nil).AnyTimes()
	lookup.EXPECT().ResolveModel(gomock.Any(), "pk-1", "").Return(handlers.EffectiveModel{ModelKey: "mk", ModelID: "claude-x"}, nil).AnyTimes()
	gw.EXPECT().URL().Return("http://127.0.0.1:1").AnyTimes()
	gw.EXPECT().IssueToken(gomock.Any(), gomock.Any(), gomock.Any()).Return("gateway-token", nil).AnyTimes()
	gw.EXPECT().IssueTokenFor(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return("gateway-token", nil).AnyTimes()

	req := claudeRunRequest(t, convID(9031))
	req.LlmProviderKey = "pk-1"
	_, err := h.Run(ctx, req)
	require.NoError(t, err)
	close(turns.turns[0].events)
	close(turns.turns[1].events)
	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the user turn to end")

	events := make(chan agentruntime.Event)
	close(events)
	src <- agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 2, "the replay turn to end")

	runs := rt.runRequests()
	require.Len(t, runs, 2)
	require.NotNil(t, runs[0].Provider)
	require.NotNil(t, runs[1].Provider)
	assert.Equal(t, "leased-key", runs[0].Provider.APIKey)
	assert.Equal(t, "leased-key", runs[0].Effective.APIKey)
	assert.Empty(t, runs[1].Provider.APIKey)
	assert.Empty(t, runs[1].Effective.APIKey)
	assert.Equal(t, "pk-1", runs[1].EffectiveProviderKey())
	assert.Equal(t, "claude-x", runs[1].EffectiveModelID())
	assert.Equal(t, runs[0].GatewayToken, runs[1].GatewayToken)
	assert.Equal(t, "leased-key", provider.APIKey, "the lookup's own entity is left alone")
}

// Given Pi 的一轮收尾时还扣着一条插话，When 它用的账号配置已经失效，Then 不拿它开新的一轮，插话
// 留在 backend 里，会话照常收场；配置还有效时照常补发。
func TestRuntime_PiFanout_GivenAVersionMismatch_ThenItDoesNotReuseTheAccountProfile(t *testing.T) {
	for name, paused := range map[string]bool{"paused": true, "running": false} {
		t.Run(name, func(t *testing.T) {
			data := &accountData{}
			var drains atomic.Int32
			take := drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}})
			rt := &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-session"),
				drain: func(sid int64) []agentruntime.ConsumedSteer {
					drains.Add(1)
					return take(sid)
				},
				replay: scriptedTurn{events: make(chan agentruntime.Event), result: &agentruntime.RunResult{}},
			}
			close(rt.replay.events)
			notif, sess, h := newSyncVersionHandlers(t, rt, data, "piagent")
			cid := convID(9032)
			req := &agentrewire.RuntimeRunRequest{
				ConversationId: cid, PermissionMode: "generation-9032",
				EngineProfile: &agentrewire.EngineProfile{Type: "piagent", SyncId: "eng-readonly"},
			}
			for range 2 {
				ack, err := h.Run(context.Background(), req)
				require.NoError(t, err)
				req.ProviderSessionId = ack.GetProviderSessionId()
			}
			_, err := h.Run(context.Background(), req)
			require.NoError(t, err)
			if paused {
				data.set(true)
			}

			rt.prepared[0].finish()
			waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })

			if !paused {
				assert.Len(t, rt.runRequests(), 1)
				return
			}
			assert.Empty(t, rt.runRequests())
			assert.Zero(t, drains.Load(), "the steer stays queued for the next turn instead of being lost")
		})
	}
}

// Given Pi 的一轮收尾时还排着一条，When 它用的账号配置已经失效，Then 那条撤回来交还给用户。
func TestRuntime_PiFanout_GivenTheProfileIsGone_ThenQueuedSteersGoBackToTheUser(t *testing.T) {
	data := &accountData{}
	rt := &cancelablePiRT{leftoverPiRT: leftoverPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-session"),
		drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}),
	}}
	notif, sess, h := newSyncVersionHandlers(t, rt, data, "piagent")
	cid := convID(9035)
	req := &agentrewire.RuntimeRunRequest{
		ConversationId: cid, PermissionMode: "generation-9035",
		EngineProfile: &agentrewire.EngineProfile{Type: "piagent", SyncId: "eng-readonly"},
	}
	for range 3 {
		ack, err := h.Run(context.Background(), req)
		require.NoError(t, err)
		req.ProviderSessionId = ack.GetProviderSessionId()
	}
	handlers.AcceptSteerForTest(cid, "q1")
	data.set(true)
	rt.prepared[0].finish()

	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
	frames := notif.snapshot()
	assert.Equal(t, wire.ErrCodeAborted, frames[frameIndex(frames, isMethod(wire.NotifyRunResultDone))].params.(*wire.RunResultDoneFrame).StopErrCode)
	assert.EqualValues(t, 1, rt.withdrawn.Load())
	assert.Empty(t, rt.runRequests())
}

// Given 一轮收尾时引擎里还排着一条，进程还在，When 它用的账号配置已经失效、不能再开新的一轮，
// Then 会话照常收场而不是一直等，那条交还给用户，引擎里也不留。
func TestRuntime_Fanout_GivenTheProfileIsGone_ThenQueuedSteersGoBackToTheUser(t *testing.T) {
	data := &accountData{}
	turns := newScriptedTurns(1)
	var withdrawn atomic.Int32
	rt := &fullRT{
		runFn: turns.run,
		cancelSteerFn: func(int64, string) ([]string, error) {
			withdrawn.Add(1)
			return []string{"q1"}, nil
		},
	}
	defer close(autonomousSource(rt)) // 进程一直活到用例结束
	notif, sess, h := newSyncVersionHandlers(t, rt, data, "claudecode")
	cid := convID(9034)
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: cid, EngineProfile: &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-readonly"},
	})
	require.NoError(t, err)
	_, err = h.Steer(context.Background(), &agentrewire.RuntimeSteerRequest{ConversationId: cid, QueuedId: "q1", Text: "later"})
	require.NoError(t, err)
	data.set(true)
	close(turns.turns[0].events)

	waitDone(t, notif, wire.NotifyRunResultDone, 1, "the turn to end")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
	frames := notif.snapshot()
	assert.Equal(t, wire.ErrCodeAborted, frames[frameIndex(frames, isMethod(wire.NotifyRunResultDone))].params.(*wire.RunResultDoneFrame).StopErrCode)
	assert.EqualValues(t, 1, withdrawn.Load())
	assert.Len(t, rt.runRequests(), 1)
}

// Given 上一轮附带的租约留给了会话进程，When 自主续轮补发的那一轮还在跑、会话进程退出，Then
// 租约留到那一轮结束。
func TestRuntime_SessionLeases_GivenAReplayAfterAnAutonomousTurn_WhenTheProcessEnds_ThenTheReplayKeepsTheKey(t *testing.T) {
	first, replay := make(chan agentruntime.Event), make(chan agentruntime.Event)
	rt := newSessionProcessRT(first, replay)
	rt.drainFn = drainBatches(nil, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}})
	f := newSessionLeaseFixture(t, rt)
	f.run(t, 410, "desk-key")
	f.endTurn(t, first, 1)

	events := make(chan agentruntime.Event)
	close(events)
	rt.process <- agentruntime.AutonomousTurn{Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task"}
	waitDone(t, f.notif, wire.NotifyAutonomousTurnStarted, 2, "the replay turn to start")
	close(rt.process)
	require.Never(t, func() bool {
		_, err := f.gatewayKey()
		return err != nil
	}, 200*time.Millisecond, 10*time.Millisecond, "the replay turn still runs")

	close(replay)
	require.Eventually(t, func() bool {
		_, err := f.gatewayKey()
		return err != nil
	}, 2*time.Second, 10*time.Millisecond, "nothing uses the lease any more")
}

// Given 插话刚取出来、补发的那一轮还没开，When 账号配置恰在这时失效，Then 那一轮不交给
// 引擎，以这个理由收场；插话已经取出，留在它的提问里而不是无声消失。
func TestRuntime_SteerReplay_GivenTheProfileIsGoneAfterTheSteersAreTaken_ThenTheReplayDoesNotStart(t *testing.T) {
	data := &accountData{}
	turns := newScriptedTurns(2)
	rt := &fullRT{runFn: turns.run, drainFn: func(int64) []agentruntime.ConsumedSteer {
		data.set(true)
		return []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}
	}}
	notif, sess, h := newSyncVersionHandlers(t, rt, data, "codex")
	cid := convID(9033)
	_, err := h.Run(context.Background(), &agentrewire.RuntimeRunRequest{
		ConversationId: cid, EngineProfile: &agentrewire.EngineProfile{Type: "codex", SyncId: "eng-readonly"},
	})
	require.NoError(t, err)
	close(turns.turns[0].events)
	close(turns.turns[1].events)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+cid) == 1 })
	waitDone(t, notif, wire.NotifyAutonomousTurnDone, 1, "the turn that never started to end")
	assert.Len(t, rt.runRequests(), 1)
	frames := notif.snapshot()
	started := frames[frameIndex(frames, isMethod(wire.NotifyAutonomousTurnStarted))].params.(*wire.AutonomousTurnStartedFrame)
	assert.Equal(t, "q1", started.Queued[0].QueuedID)
	assert.Equal(t, wire.ErrCodeEngineProfileUnavailable, frames[frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))].params.(*wire.RunResultDoneFrame).StopErrCode)
}
