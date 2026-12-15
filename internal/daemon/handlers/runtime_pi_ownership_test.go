package handlers_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/handlers/mock_handlers"
	"github.com/agentre-hub/agentre/internal/daemon/sessions"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	wire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func newPiHandlerPair(
	t *testing.T,
	rt agentruntime.Runtime,
	outbound handlers.NotifierPort,
	sess handlers.SessionLifecyclePort,
	query handlers.SessionQueryPort,
	registry handlers.RuntimeGenerationRegistry,
) (*handlers.RuntimeHandlers, *handlers.RuntimeHandlers) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	makeHandler := func() *handlers.RuntimeHandlers {
		return handlers.NewRuntimeHandlersForTest(t, handlers.RuntimeDeps{
			NotifyFor:          func(devicefp.Initiator) handlers.NotifierPort { return outbound },
			Sessions:           sess,
			SessionQuery:       query,
			Gateway:            mock_handlers.NewMockGatewayPort(ctrl),
			Lookup:             mock_handlers.NewMockLLMProviderLookupPort(ctrl),
			GenerationRegistry: registry,
			LoggedInAccountID:  func() string { return "acct-pi" },
			RuntimeFor:         func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		})
	}
	return makeHandler(), makeHandler()
}

func startPiTurnWithCtx(
	t *testing.T,
	ctx context.Context,
	h *handlers.RuntimeHandlers,
	cid, generation string,
) {
	t.Helper()
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: generation,
		Cwd:            "/work",
	}
	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)
}

// abortableScriptedPiRT 扩展 scriptedPreparedPiRT，使跨连接 Abort 真正中断正在跑的那一轮。
type abortableScriptedPiRT struct {
	*scriptedPreparedPiRT
	abortCalls int
	abortMu    sync.Mutex
}

func (r *abortableScriptedPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	r.abortMu.Lock()
	r.abortCalls++
	r.abortMu.Unlock()
	r.mu.Lock()
	active := r.active
	r.mu.Unlock()
	if active == nil {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	active.result.StopErr = agentruntime.ErrAborted
	active.finish()
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

// Given 连接 1 启动了一轮 Pi 对话并已进入流式运行，When 发起它的连接中途断开，
// Then 这一轮不被中止，照常把事件与终态落库并推出，随后另一条连接能开新一轮。
func TestRuntime_PiConnectionClose_GivenStartedTurn_ThenTurnCompletesPersistsTerminalAndAllowsNextConnectionRun(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-conn-1", "pi-conn-2")
	outbound := newRecordingOutbound()
	sess := newRecordingSessions()
	registry := sessions.NewRegistry()
	h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

	ctx1 := accountConnContext(t, "acct-pi")
	ctx2 := accountConnContext(t, "acct-pi")
	cid := convID(201)

	startPiTurnWithCtx(t, ctx1, h1, cid, "generation-201-1")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

	cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, h1.Close(cleanupCtx))

	started, closed := rt.prepared[0].counts()
	assert.Equal(t, 1, started)
	require.Zero(t, closed, "断开连接不得中止已经开始运行的 Pi 轮次")

	rt.prepared[0].events <- agentruntime.TextDelta{Text: "after disconnect"}
	rt.prepared[0].finish()

	waitDone(t, outbound, wire.NotifyRunResultDone, 1, "断连后仍在跑的 Pi 轮次照常发出终态帧")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
	require.Eventually(t, func() bool {
		_, c := rt.prepared[0].counts()
		return c == 1
	}, time.Second, 5*time.Millisecond, "自然结束后仍要回收该代 Pi 资源")

	sawText := false
	for _, f := range outbound.snapshot() {
		if f.method == wire.NotifyEvent {
			if delta, ok := f.params.(*wire.EventFrame).Event.(agentruntime.TextDelta); ok && delta.Text == "after disconnect" {
				sawText = true
			}
		}
	}
	assert.True(t, sawText, "断连后的事件帧必须照常送达当前在线对端")

	// 另一条连接立刻可以发起新一轮，不被旧 generation 预约或卡死的 running 状态挡住。
	startPiTurnWithCtx(t, ctx2, h2, cid, "generation-201-2")
	rt.prepared[1].finish()
	waitDone(t, outbound, wire.NotifyRunResultDone, 2, "第二条连接的新一轮正常结束")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 2 })
}

// Given 发起 Pi 轮次的连接已经断开、轮次仍在跑，When 另一条连接接管并显式 Abort，
// Then 这一轮被中止、落回 idle 并发出中止终态帧，随后可开新一轮。
func TestRuntime_PiConnectionClose_GivenStartedTurn_WhenExplicitAbortOnAnotherConnection_ThenTurnStopsAndSettles(t *testing.T) {
	rt := &abortableScriptedPiRT{scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-abort-1", "pi-abort-2")}
	outbound := newRecordingOutbound()
	sess := newRecordingSessions()
	registry := sessions.NewRegistry()
	h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

	ctx1 := accountConnContext(t, "acct-pi")
	ctx2 := accountConnContext(t, "acct-pi")
	cid := convID(202)

	startPiTurnWithCtx(t, ctx1, h1, cid, "generation-202-1")
	cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, h1.Close(cleanupCtx))

	h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)
	_, err := h2.Abort(ctx2, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
	require.NoError(t, err)

	waitDone(t, outbound, wire.NotifyRunResultDone, 1, "跨连接显式 Abort 后终态帧必须送达")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
	frames := outbound.snapshot()
	idx := frameIndex(frames, isMethod(wire.NotifyRunResultDone))
	require.GreaterOrEqual(t, idx, 0)
	done := frames[idx].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, wire.ErrCodeAborted, done.StopErrCode)

	startPiTurnWithCtx(t, ctx2, h2, cid, "generation-202-2")
	rt.prepared[1].finish()
	waitDone(t, outbound, wire.NotifyRunResultDone, 2, "Abort 收尾后新一轮可正常开始并结束")
}

// Given Pi 轮次已经开始运行，When daemon 关机，Then Close 照旧中止并回收运行中的 Pi 资源，
// 且与并发显式 Abort 不死锁。
func TestRuntime_PiShutdown_GivenStartedTurn_ThenShutdownClosesItWithoutDeadlock(t *testing.T) {
	t.Run("running turn closed on shutdown", func(t *testing.T) {
		rt := newScriptedPreparedPiRT("pi-shutdown-1")
		ctx, notif, _, _, h := setupRuntimeTest(t, rt)
		cid := convID(203)
		startPiTurnWithCtx(t, ctx, h, cid, "generation-203")

		beginShutdownForTest(t)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, h.Close(cleanupCtx))
		started, closed := rt.prepared[0].counts()
		assert.Equal(t, 1, started)
		assert.Equal(t, 1, closed, "关机必须关闭运行中的 Pi 资源")
		assert.Empty(t, notif.snapshot(), "关机打断不向已关闭连接发终态帧")
	})

	t.Run("shutdown after prior disconnect still closes running turn", func(t *testing.T) {
		rt := newScriptedPreparedPiRT("pi-shutdown-2")
		ctx, _, _, _, h := setupRuntimeTest(t, rt)
		cid := convID(204)
		startPiTurnWithCtx(t, ctx, h, cid, "generation-204")

		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, h.Close(cleanupCtx))
		_, closed := rt.prepared[0].counts()
		assert.Zero(t, closed, "普通断连不关运行中的 Pi 轮次")

		beginShutdownForTest(t)
		require.NoError(t, h.Close(cleanupCtx))
		_, closed = rt.prepared[0].counts()
		assert.Equal(t, 1, closed, "随后关机仍须关闭这轮仍在运行的 Pi 资源")
	})

	t.Run("shutdown waits for concurrent explicit abort without deadlock", func(t *testing.T) {
		rt := newBlockingAbortAcceptedPiRT()
		ctx, _, _, _, h := setupRuntimeTest(t, rt)
		cid := convID(205)
		startPiTurnWithCtx(t, ctx, h, cid, "generation-205")

		abortErrC := make(chan error, 1)
		go func() {
			_, abortErr := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- abortErr
		}()
		<-rt.abortEntered

		beginShutdownForTest(t)
		cleanupErrC := make(chan error, 1)
		go func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			cleanupErrC <- h.Close(cleanupCtx)
		}()
		select {
		case <-rt.prepared.closeEntered:
		case <-time.After(time.Second):
			t.Fatal("关机清理未能在 Abort 进行时关闭 Pi 资源")
		}
		close(rt.allowAbort)
		require.NoError(t, <-abortErrC)
		require.NoError(t, <-cleanupErrC)
		assert.Equal(t, 1, rt.prepared.closes())
	})
}

// Given Pi 一轮刚发出终态通知(NotifyRunResultDone)，When 客户端立刻在同一连接或另一条连接上
// 发起下一轮（甚至在通知返回前），Then 不会撞上 stale Pi generation 或旧预约未释放。
func TestRuntime_PiFanout_GivenImmediateNextRunAfterDone_ThenNotRejectedAsStaleGeneration(t *testing.T) {
	for _, crossConn := range []bool{false, true} {
		name := "same connection"
		if crossConn {
			name = "another connection"
		}
		t.Run(name, func(t *testing.T) {
			rt := newScriptedPreparedPiRT("pi-done-1", "pi-done-2")
			notif := &blockingTerminalNotifier{
				recording: newRecordingOutbound(),
				entered:   make(chan struct{}),
				allow:     make(chan struct{}),
			}
			sess := newRecordingSessions()
			registry := sessions.NewRegistry()
			h1, h2 := newPiHandlerPair(t, rt, notif, sess, sess, registry)

			ctx1 := accountConnContext(t, "acct-pi")
			ctx2 := accountConnContext(t, "acct-pi")
			cid := convID(206)
			if crossConn {
				cid = convID(207)
			}

			startPiTurnWithCtx(t, ctx1, h1, cid, "generation-1")
			rt.prepared[0].finish()
			// 停在客户端刚观察到 NotifyRunResultDone 的那一刻（通知尚未返回）。
			<-notif.entered

			nextHandler, nextCtx := h1, ctx1
			if crossConn {
				nextHandler, nextCtx = h2, ctx2
			}
			be := engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			}
			nextParams := &agentrewire.RuntimeRunRequest{
				EngineProfile:  engineProfileProto(t, be),
				ConversationId: cid,
				PermissionMode: "generation-2",
				Cwd:            "/work",
			}
			_, err := nextHandler.Run(nextCtx, nextParams)
			close(notif.allow)
			require.NoError(t, err, "终态通知发出时旧 generation 属主必须已经释放")

			ack, err := nextHandler.Run(nextCtx, nextParams)
			require.NoError(t, err)
			nextParams.ProviderSessionId = ack.GetProviderSessionId()
			_, err = nextHandler.Run(nextCtx, nextParams)
			require.NoError(t, err)
			rt.prepared[1].finish()
			waitDone(t, notif.recording, wire.NotifyRunResultDone, 2, "下一轮正常结束")
		})
	}
}

type finishBarrierSessions struct {
	*recordingSessions
	afterIdle   chan struct{}
	allowReturn chan struct{}
	once        sync.Once
}

func (s *finishBarrierSessions) Finish(ctx context.Context, peer devicefp.Initiator, session string) error {
	if err := s.recordingSessions.Finish(ctx, peer, session); err != nil {
		return err
	}
	s.once.Do(func() { close(s.afterIdle) })
	<-s.allowReturn
	return nil
}

// Given Pi 轮末残留插话补发失败（replay cannot start），When 会话行刚刚落回 idle，
// 客户端立刻发起下一轮，Then 不会被残留的 holder 拒成 stale Pi generation request。
func TestRuntime_PiFanout_GivenReplayCannotStart_WhenNextRunStartsOnFinish_ThenNotRejectedAsStaleGeneration(t *testing.T) {
	rt := &leftoverPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-replay-1", "pi-replay-2"),
		drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}),
		replay:               scriptedTurn{err: errors.New("pi: spawn failed")},
	}
	baseSess := newRecordingSessions()
	sess := &finishBarrierSessions{
		recordingSessions: baseSess,
		afterIdle:         make(chan struct{}),
		allowReturn:       make(chan struct{}),
	}
	outbound := newRecordingOutbound()
	registry := sessions.NewRegistry()
	h, _ := newPiHandlerPair(t, rt, outbound, sess, baseSess, registry)

	ctx := accountConnContext(t, "acct-pi")
	cid := convID(208)

	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: "generation-1",
		Cwd:            "/work",
		Compact:        true,
	}
	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)
	params.ProviderSessionId = ack.GetProviderSessionId()
	_, err = h.Run(ctx, params)
	require.NoError(t, err)

	rt.prepared[0].finish()
	// 停在会话行刚落回 idle、Finish 尚未返回的那一瞬间。
	<-sess.afterIdle

	nextParams := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: "generation-2",
		Cwd:            "/work",
	}
	_, err = h.Run(ctx, nextParams)
	close(sess.allowReturn)
	require.NoError(t, err, "会话落回 idle 时 holder 必须已经摘除，不得报 stale Pi generation request")

	ack2, err := h.Run(ctx, nextParams)
	require.NoError(t, err)
	nextParams.ProviderSessionId = ack2.GetProviderSessionId()
	_, err = h.Run(ctx, nextParams)
	require.NoError(t, err)
	rt.prepared[1].finish()
	waitDone(t, outbound, wire.NotifyRunResultDone, 2, "下一轮正常结束")
}

// 确保 abortableScriptedPiRT 实现 RunPreparer（编译期检查）。
var _ piagentrt.RunPreparer = (*abortableScriptedPiRT)(nil)
