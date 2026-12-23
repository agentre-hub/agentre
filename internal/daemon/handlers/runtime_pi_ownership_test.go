package handlers_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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

// Given Pi 轮末残留插话补发失败（replay cannot start），When 没开起来的那一轮刚报完终态，
// 客户端立刻发起下一轮，Then 不会被残留的 holder 拒成 stale Pi generation request。
func TestRuntime_PiFanout_GivenReplayCannotStart_WhenNextRunStartsOnItsEnd_ThenNotRejectedAsStaleGeneration(t *testing.T) {
	rt := &leftoverPiRT{
		scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-replay-1", "pi-replay-2"),
		drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "later"}}),
		replay:               scriptedTurn{err: errors.New("pi: spawn failed")},
	}
	sess := newRecordingSessions()
	outbound := newRecordingOutbound()
	registry := sessions.NewRegistry()
	h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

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
	waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "没开起来的那一轮收场")
	assert.Equal(t, 1, countStep(sess.steps(), "fail:"+cid))

	nextParams := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: "generation-2",
		Cwd:            "/work",
	}
	_, err = h.Run(ctx, nextParams)
	require.NoError(t, err, "报终态时 holder 必须已经摘除，不得报 stale Pi generation request")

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

func liveAccountConnContext(t *testing.T, accountID string) context.Context {
	t.Helper()
	return context.WithoutCancel(accountConnContext(t, accountID))
}

// Given Pi generation 已完成 register + prepare，When start 请求携带无法解码的 UserBlocks，
// Then 拒绝请求、关闭已准备的 generation、释放属主与注册表，且后续合法请求可正常开跑。
func TestRuntime_PiStart_GivenMalformedUserBlocks_ThenRejectsFinalizesAndAllowsNextRun(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-bad-blocks-1", "pi-bad-blocks-2")
	outbound := newRecordingOutbound()
	sess := newRecordingSessions()
	registry := sessions.NewRegistry()
	h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

	ctx := liveAccountConnContext(t, "acct-pi")
	cid := convID(211)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: "generation-211-1",
		Cwd:            "/work",
	}
	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)

	badStart := &agentrewire.RuntimeRunRequest{
		EngineProfile:     engineProfileProto(t, be),
		ConversationId:    cid,
		PermissionMode:    "generation-211-1",
		ProviderSessionId: ack.GetProviderSessionId(),
		Cwd:               "/work",
		UserBlocks: []*agentrewire.StoredBlock{
			{Type: "image", Data: []byte("{invalid-json")},
		},
	}
	_, err = h.Run(ctx, badStart)
	require.ErrorContains(t, err, "decode user blocks")

	started, closed := rt.prepared[0].counts()
	assert.Zero(t, started, "坏附件必须在 prepared.Start 之前拒绝")
	assert.Equal(t, 1, closed, "坏附件拒绝时必须关闭已准备的 Pi generation")
	assert.Zero(t, countStep(sess.steps(), "start:"+cid), "未启动的坏请求不得把会话行标成 running")
	assert.False(t, handlers.HasLiveTurnStop(cid), "坏请求不得留下 liveTurnStops 记号")

	waited := make(chan struct{})
	go func() {
		h.WaitActivePiGenerations()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("坏附件失败后 WaitActivePiGenerations 永久阻塞")
	}

	// 同一会话紧接着发一轮合法请求必须被接受并正常完成。
	startPiTurnWithCtx(t, ctx, h, cid, "generation-211-2")
	rt.prepared[1].finish()
	waitDone(t, outbound, wire.NotifyRunResultDone, 1, "后续合法轮次应正常结束")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
}

// startHookPiRun 在 Start 返回前发信号，方便把 Shutdown 与 startPreparedPi 的收尾竞态对准。
type startHookPiRun struct {
	*scriptedPreparedPiRun
	onStart func()
}

func (p *startHookPiRun) Start(ctx context.Context) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ev, res, err := p.scriptedPreparedPiRun.Start(ctx)
	if p.onStart != nil {
		p.onStart()
	}
	return ev, res, err
}

type startHookPiRT struct {
	*scriptedPreparedPiRT
	onStart func()
}

func (r *startHookPiRT) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	p, err := r.scriptedPreparedPiRT.PrepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	return &startHookPiRun{scriptedPreparedPiRun: p.(*scriptedPreparedPiRun), onStart: r.onStart}, nil
}

// Given Pi start 正把轮次发布为 started，When Shutdown 并发到达，
// Then 在 -race 下无数据竞争，且收尾后不残留 liveTurnStops 记号。
func TestRuntime_PiStartShutdownRace_ThenNoDataRaceAndNoLeakedLiveTurnStop(t *testing.T) {
	// 并发对另一条会话做 Abort 制造 h.mu / liveTurnStops.mu 轻微竞争，使 startPreparedPi
	// 在 h.mu.Unlock() 与写入 owner.stop 之间更容易被调度切走，从而命中真实竞态窗口。
	for i := range 400 {
		var ready atomic.Bool
		rt := &startHookPiRT{
			scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-race-1"),
			onStart:              func() { ready.Store(true) },
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		ctx := accountConnContext(t, "acct-pi")
		cid := convID(212)
		otherCID := convID(299)
		be := engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		}
		params := &agentrewire.RuntimeRunRequest{
			EngineProfile:  engineProfileProto(t, be),
			ConversationId: cid,
			PermissionMode: fmt.Sprintf("gen-race-%d", i),
			Cwd:            "/work",
		}
		_, err := h.Run(ctx, params)
		require.NoError(t, err)
		ack, err := h.Run(ctx, params)
		require.NoError(t, err)
		params.ProviderSessionId = ack.GetProviderSessionId()

		stopChurn := make(chan struct{})
		churnDone := make(chan struct{})
		go func() {
			defer close(churnDone)
			for {
				select {
				case <-stopChurn:
					return
				default:
					_, _ = h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: otherCID})
				}
			}
		}()

		shutdownDone := make(chan error, 1)
		go func() {
			for !ready.Load() {
			}
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			shutdownDone <- h.Shutdown(shutdownCtx)
		}()
		_, _ = h.Run(ctx, params)
		require.NoError(t, <-shutdownDone)
		close(stopChurn)
		<-churnDone
		h.WaitActivePiGenerations()

		require.False(t, handlers.HasLiveTurnStop(cid), "iter %d: Shutdown 与 start 竞态后不得残留 liveTurnStops 条目", i)
	}
}

// failingAbortPiRT 让 Abort 按需阻塞并返回错误；Close 可选阻塞以便覆盖先/后认领终态两种顺序。
type failingAbortPiRT struct {
	*scriptedPreparedPiRT
	abortErr     error
	abortEntered chan struct{}
	allowAbort   chan struct{}
	abortOnce    sync.Once

	closeStopErr error
	closeEntered chan struct{}
	allowClose   chan struct{}
	closeOnce    sync.Once
}

func (r *failingAbortPiRT) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	p, err := r.scriptedPreparedPiRT.PrepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	base := p.(*scriptedPreparedPiRun)
	if base != r.prepared[0] {
		return base, nil
	}
	return &gatedClosePiRun{
		scriptedPreparedPiRun: base,
		closeStopErr:          r.closeStopErr,
		closeEntered:          r.closeEntered,
		allowClose:            r.allowClose,
		closeOnce:             &r.closeOnce,
	}, nil
}

func (r *failingAbortPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	if r.abortEntered != nil {
		r.abortOnce.Do(func() { close(r.abortEntered) })
	}
	if r.allowAbort != nil {
		<-r.allowAbort
	}
	return agentruntime.AbortOutcome{}, r.abortErr
}

type gatedClosePiRun struct {
	*scriptedPreparedPiRun
	closeStopErr error
	closeEntered chan struct{}
	allowClose   chan struct{}
	closeOnce    *sync.Once
}

func (p *gatedClosePiRun) Close(ctx context.Context) error {
	if p.closeEntered != nil {
		p.closeOnce.Do(func() { close(p.closeEntered) })
	}
	if p.allowClose != nil {
		<-p.allowClose
	}
	if p.closeStopErr != nil {
		p.result.StopErr = p.closeStopErr
	}
	return p.scriptedPreparedPiRun.Close(ctx)
}

// Given 已启动的 Pi 轮次遭遇 Aborter 返回错误，When 错误发生在 fanout 认领终态之前或之后，
// Then fanout 始终独占并完成唯一一次收尾（落库 idle、发一次终态帧、接受下一轮、WaitActivePiGenerations 返回）。
func TestRuntime_PiAbort_GivenAborterReturnsError_ThenFanoutStillSettlesOnceInBothOrders(t *testing.T) {
	t.Run("abort error before fanout claims terminal", func(t *testing.T) {
		abortBoom := errors.New("pi abort rpc failed")
		rt := &failingAbortPiRT{
			scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-abort-err-1", "pi-abort-err-2"),
			abortErr:             abortBoom,
			closeStopErr:         errors.New("pi subprocess killed"),
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(213)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-213-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		_, abortErr := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
		require.ErrorIs(t, abortErr, abortBoom)
		assert.NotErrorIs(t, abortErr, context.Canceled)
		assert.NotErrorIs(t, abortErr, context.DeadlineExceeded)

		waitDone(t, outbound, wire.NotifyRunResultDone, 1, "Abort 报错后 fanout 仍须发出唯一终态帧")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.Zero(t, countStep(sess.steps(), "fail:"+cid), "被 Abort 打断后杀死进程应落回 idle 而不是 failed")

		frames := outbound.snapshot()
		doneCount := 0
		for _, f := range frames {
			if f.method == wire.NotifyRunResultDone {
				doneCount++
				assert.Equal(t, wire.ErrCodeAborted, f.params.(*wire.RunResultDoneFrame).StopErrCode)
			}
		}
		assert.Equal(t, 1, doneCount)
		_, closed := rt.prepared[0].counts()
		assert.Equal(t, 1, closed)

		waited := make(chan struct{})
		go func() {
			h.WaitActivePiGenerations()
			close(waited)
		}()
		select {
		case <-waited:
		case <-time.After(time.Second):
			t.Fatal("WaitActivePiGenerations 未能返回")
		}

		// 紧接着发起下一轮必须被接受并完成。
		startPiTurnWithCtx(t, ctx, h, cid, "gen-213-2")
		rt.prepared[1].finish()
		waitDone(t, outbound, wire.NotifyRunResultDone, 2, "下一轮应正常接受并完成")
	})

	t.Run("abort error after fanout claims terminal", func(t *testing.T) {
		abortBoom := errors.New("pi abort rpc failed after claim")
		rt := &failingAbortPiRT{
			scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-abort-after-1", "pi-abort-after-2"),
			abortErr:             abortBoom,
			abortEntered:         make(chan struct{}),
			allowAbort:           make(chan struct{}),
			closeEntered:         make(chan struct{}),
			allowClose:           make(chan struct{}),
		}
		notif := &blockingTerminalNotifier{
			recording: newRecordingOutbound(),
			entered:   make(chan struct{}),
			allow:     make(chan struct{}),
		}
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, notif, sess, sess, registry)

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(214)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-214-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		waited := make(chan struct{})
		go func() {
			h.WaitActivePiGenerations()
			close(waited)
		}()

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-rt.abortEntered

		// 让 fanout 先收口并认领终态，进入 releasePiTurn 的 Close。
		rt.prepared[0].finish()
		<-rt.closeEntered

		// 此时 fanout 已认领终态，放行 Abort 返回错误，随后放行 Close 与终态通知。
		close(rt.allowAbort)
		close(rt.allowClose)
		<-notif.entered
		close(notif.allow)

		abortErr := <-abortErrC
		require.ErrorIs(t, abortErr, abortBoom)
		assert.NotErrorIs(t, abortErr, context.Canceled)
		assert.NotErrorIs(t, abortErr, context.DeadlineExceeded)

		waitDone(t, notif.recording, wire.NotifyRunResultDone, 1, "终态帧应且仅应发出一次")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		_, closed := rt.prepared[0].counts()
		assert.Equal(t, 1, closed)

		select {
		case <-waited:
		case <-time.After(time.Second):
			t.Fatal("WaitActivePiGenerations 未能返回或自旋")
		}

		startPiTurnWithCtx(t, ctx, h, cid, "gen-214-2")
		rt.prepared[1].finish()
		waitDone(t, notif.recording, wire.NotifyRunResultDone, 2, "下一轮应正常接受并完成")
	})
}

// handoverLeftoverPiRT 在第一轮 Close 时阻塞于交棒窗口，便于观测 WaitActivePiGenerations 与 Abort。
type handoverLeftoverPiRT struct {
	*leftoverPiRT
	closeEntered chan struct{}
	allowClose   chan struct{}
	closeOnce    sync.Once

	replayStarted chan struct{}
	replayOnce    sync.Once

	runEntered chan struct{}
	allowRun   chan struct{}
	runOnce    sync.Once

	// replays 不为空时按次序返回每一轮补发的 scriptedTurn（用于验证多轮补发不被错误抑制）。
	replays   []scriptedTurn
	replayIdx int

	abortEntered chan struct{}
	abortOnce    sync.Once
	abortCalls   atomic.Int32
	onAbort      func(replayActive bool) (agentruntime.AbortOutcome, error)
	replayActive atomic.Bool
}

func (r *handoverLeftoverPiRT) PrepareRun(ctx context.Context, req agentruntime.RunRequest) (piagentrt.PreparedRun, error) {
	p, err := r.leftoverPiRT.PrepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	base := p.(*scriptedPreparedPiRun)
	if base != r.prepared[0] {
		return base, nil
	}
	return &gatedClosePiRun{
		scriptedPreparedPiRun: base,
		closeEntered:          r.closeEntered,
		allowClose:            r.allowClose,
		closeOnce:             &r.closeOnce,
	}, nil
}

func (r *handoverLeftoverPiRT) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if r.runEntered != nil {
		first := false
		r.runOnce.Do(func() {
			first = true
			close(r.runEntered)
		})
		if first && r.allowRun != nil {
			<-r.allowRun
		}
	}
	var ev <-chan agentruntime.Event
	var res *agentruntime.RunResult
	var err error
	if len(r.replays) > 0 {
		r.runMu.Lock()
		r.runs = append(r.runs, req)
		idx := r.replayIdx
		if idx < len(r.replays) {
			r.replayIdx++
			turn := r.replays[idx]
			ev, res, err = turn.events, turn.result, turn.err
		} else {
			err = errors.New("unexpected extra replay turn")
		}
		r.runMu.Unlock()
	} else {
		ev, res, err = r.leftoverPiRT.Run(ctx, req)
	}
	if err == nil {
		r.replayActive.Store(true)
	}
	if r.replayStarted != nil {
		r.replayOnce.Do(func() { close(r.replayStarted) })
	}
	return ev, res, err
}

func (r *handoverLeftoverPiRT) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	r.abortCalls.Add(1)
	if r.abortEntered != nil {
		r.abortOnce.Do(func() { close(r.abortEntered) })
	}
	if r.onAbort != nil {
		return r.onAbort(r.replayActive.Load())
	}
	// 交棒窗口里旧轮已结束、续跑轮尚未开起，真实 Pi runtime 此时回答 ErrNoActiveTurn。
	return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
}

// Given Pi 第一轮结束后带着残留插话进入交棒窗口并续跑下一轮，
// When 发起连接已断开、daemon 正在调用 WaitActivePiGenerations，
// Then WaitActivePiGenerations 必须贯穿整个交棒窗口与续跑轮，直到续跑轮真正结束才返回。
func TestRuntime_PiLeftoverSteer_WaitActivePiGenerationsWaitsThroughHandoverAndReplay(t *testing.T) {
	replayEvents := make(chan agentruntime.Event)
	rt := &handoverLeftoverPiRT{
		leftoverPiRT: &leftoverPiRT{
			scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-wait-1"),
			drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "follow-up"}}),
			replay:               scriptedTurn{events: replayEvents, result: &agentruntime.RunResult{}},
		},
		closeEntered:  make(chan struct{}),
		allowClose:    make(chan struct{}),
		replayStarted: make(chan struct{}),
	}
	outbound := newRecordingOutbound()
	sess := newRecordingSessions()
	registry := sessions.NewRegistry()
	h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

	ctx := liveAccountConnContext(t, "acct-pi")
	cid := convID(215)
	startPiTurnWithCtx(t, ctx, h, cid, "gen-215-1")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

	cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, h.Close(cleanupCtx))

	waited := make(chan struct{})
	go func() {
		h.WaitActivePiGenerations()
		close(waited)
	}()

	// 第一轮结束，进入交棒窗口（holder 已就位，第一轮正在 finalizePiGeneration）。
	rt.prepared[0].finish()
	<-rt.closeEntered
	close(rt.allowClose)

	// 等续跑轮开起来；此时第一轮的 owner.terminalDone 已经关闭，WaitActivePiGenerations 仍不得提前返回。
	<-rt.replayStarted
	select {
	case <-waited:
		t.Fatal("续跑轮仍在运行时 WaitActivePiGenerations 不得提前返回")
	case <-time.After(100 * time.Millisecond):
	}

	// 结束续跑轮后，WaitActivePiGenerations 必须及时返回。
	close(replayEvents)
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
	select {
	case <-waited:
	case <-time.After(time.Second):
		t.Fatal("续跑轮结束后 WaitActivePiGenerations 应及时返回")
	}
}

// requireLeftToTheUser 断言那一轮的终态说明有插话没送出去，也没有谁说它们已被取走：界面据此把
// 它们交还给用户。
func requireLeftToTheUser(t *testing.T, outbound *recordingOutbound) {
	t.Helper()
	waitDone(t, outbound, wire.NotifyRunResultDone, 1, "那一轮收场")
	frames := outbound.snapshot()
	done := frames[frameIndex(frames, isMethod(wire.NotifyRunResultDone))].params.(*wire.RunResultDoneFrame)
	assert.Equal(t, wire.ErrCodeAborted, done.StopErrCode)
	assert.Negative(t, frameIndex(frames, func(f notifyFrame) bool {
		event, ok := f.params.(*wire.EventFrame)
		if !ok {
			return false
		}
		_, taken := event.Event.(agentruntime.SteerConsumed)
		return taken
	}))
}

// Given Pi 第一轮结束后带着残留插话停在交棒窗口（holder 已入表、旧代正在关闭、补发尚未开跑），
// When 用户在同连接或跨连接发起 Abort，
// Then Abort 返回成功而非 ErrNoActiveTurn，补发轮不得启动，会话落回 idle 且可开新一轮。
func TestRuntime_PiLeftoverSteer_AbortDuringHandoverPreventsReplayAndSucceeds(t *testing.T) {
	for _, crossConn := range []bool{false, true} {
		name := "same connection"
		if crossConn {
			name = "cross connection"
		}
		t.Run(name, func(t *testing.T) {
			rt := &handoverLeftoverPiRT{
				leftoverPiRT: &leftoverPiRT{
					scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-abort-1", "pi-handover-abort-2"),
					drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "do not run"}}),
					replay:               scriptedTurn{events: make(chan agentruntime.Event), result: &agentruntime.RunResult{}},
				},
				closeEntered: make(chan struct{}),
				allowClose:   make(chan struct{}),
				abortEntered: make(chan struct{}),
			}
			outbound := newRecordingOutbound()
			sess := newRecordingSessions()
			registry := sessions.NewRegistry()
			h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

			ctx1 := liveAccountConnContext(t, "acct-pi")
			ctx2 := liveAccountConnContext(t, "acct-pi")
			cid := convID(216)
			if crossConn {
				cid = convID(217)
			}

			abortWaiting := make(chan struct{})
			var abortWaitOnce sync.Once
			if !crossConn {
				h1.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
					BeforeFinalizationWait: func() {
						abortWaitOnce.Do(func() { close(abortWaiting) })
					},
				})
			}

			startPiTurnWithCtx(t, ctx1, h1, cid, "gen-handover-1")
			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })
			if crossConn {
				h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)
			}

			// 结束第一轮，停在交棒窗口（holder 已装入，owner 正在 Close）。
			rt.prepared[0].finish()
			<-rt.closeEntered

			abortErrC := make(chan error, 1)
			go func() {
				abortH, abortCtx := h1, ctx1
				if crossConn {
					abortH, abortCtx = h2, ctx2
				}
				_, err := abortH.Abort(abortCtx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
				abortErrC <- err
			}()

			// 等 Abort 确实进入交棒窗口登记停止后再放行旧代 Close。
			if crossConn {
				<-rt.abortEntered
			} else {
				<-abortWaiting
			}
			close(rt.allowClose)

			abortErr := <-abortErrC
			require.NoError(t, abortErr, "交棒窗口里的 Abort 必须返回成功而非 ErrNoActiveTurn")

			sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
			assert.Empty(t, rt.runRequests(), "交棒窗口里收到停止后不得启动残留插话补发轮")
			assert.Negative(t, frameIndex(outbound.snapshot(), isMethod(wire.NotifyAutonomousTurnStarted)))
			requireLeftToTheUser(t, outbound)
			assert.False(t, handlers.HasLiveTurnStop(cid), "停止交棒后不得残留 liveTurnStops 条目")

			waited := make(chan struct{})
			go func() {
				h1.WaitActivePiGenerations()
				close(waited)
			}()
			select {
			case <-waited:
			case <-time.After(time.Second):
				t.Fatal("交棒被中止后 WaitActivePiGenerations 应及时返回")
			}

			// 后续新轮次可正常启动并完成。
			startPiTurnWithCtx(t, ctx1, h1, cid, "gen-handover-2")
			rt.prepared[1].finish()
			waitDone(t, outbound, wire.NotifyRunResultDone, 2, "后续新轮次应正常结束")
		})
	}
}

// Given Pi 第一轮的 fanout 已经认领终态，但尚未把交棒 holder 装进会话表，
// When Abort 在此窗口内到达（同连接或跨连接，以及补发在记号写入前已被提交的情况），
// Then 要么原子阻止补发并返回成功，要么在补发已提交时沿在跑轮次路径中断补发轮，
// 绝不允许 Abort 返回成功而补发轮无人打断地继续运行。
func TestRuntime_PiLeftoverSteer_AbortAfterTerminalClaimBeforeHolderPreventsReplay(t *testing.T) {
	t.Run("same connection before succeedHandover", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		var closeReplayOnce sync.Once

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-claimed-same-1", "pi-claimed-same-2"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "must not replay"}}),
				replay:               scriptedTurn{events: replayEvents, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)
		t.Cleanup(func() { closeReplayOnce.Do(func() { close(replayEvents) }) })

		inSettle := make(chan struct{})
		allowHandover := make(chan struct{})
		abortWaiting := make(chan struct{})
		var settleOnce, abortWaitOnce sync.Once
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeSucceedHandover: func() {
				settleOnce.Do(func() { close(inSettle) })
				<-allowHandover
			},
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})
		var releaseHandoverOnce sync.Once
		t.Cleanup(func() { releaseHandoverOnce.Do(func() { close(allowHandover) }) })

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(218)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-claimed-same-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-inSettle

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-abortWaiting
		releaseHandoverOnce.Do(func() { close(allowHandover) })

		require.NoError(t, <-abortErrC)
		assert.Empty(t, rt.runRequests(), "终态认领后、装入 holder 前到达的 Abort 必须阻止残留插话补发")
		assert.Negative(t, frameIndex(outbound.snapshot(), isMethod(wire.NotifyAutonomousTurnStarted)))
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid), "阻止交棒后不得残留 liveTurnStops 条目")

		// 后续新轮次可正常启动并完成（第一轮未取走的插话由后续正常轮次照常带走并收尾）。
		startPiTurnWithCtx(t, ctx, h, cid, "gen-claimed-same-2")
		rt.prepared[1].finish()
		waitDone(t, outbound, wire.NotifyRunResultDone, 2, "后续新轮次应正常结束")
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "未取走的插话应由后续正常轮次续跑")
		closeReplayOnce.Do(func() { close(replayEvents) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "后续轮次的续跑应正常结束")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 2 })
	})

	t.Run("same connection between succeedHandover and holder install", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		var closeReplayOnce sync.Once

		inDrain := make(chan struct{})
		allowDrain := make(chan struct{})
		var drainOnce, releaseDrainOnce sync.Once

		baseDrain := drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "must not replay"}})
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-claimed-drain-1", "pi-claimed-drain-2"),
				drain: func(sid int64) []agentruntime.ConsumedSteer {
					drainOnce.Do(func() { close(inDrain) })
					<-allowDrain
					return baseDrain(sid)
				},
				replay: scriptedTurn{events: replayEvents, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)
		t.Cleanup(func() {
			releaseDrainOnce.Do(func() { close(allowDrain) })
			closeReplayOnce.Do(func() { close(replayEvents) })
		})

		abortWaiting := make(chan struct{})
		var abortWaitOnce sync.Once
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(219)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-claimed-drain-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-inDrain

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-abortWaiting
		releaseDrainOnce.Do(func() { close(allowDrain) })

		require.NoError(t, <-abortErrC)
		assert.Empty(t, rt.runRequests(), "succeedHandover 之后、装入 holder 之前到达的 Abort 必须阻止残留插话补发")
		assert.Negative(t, frameIndex(outbound.snapshot(), isMethod(wire.NotifyAutonomousTurnStarted)))
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid), "阻止交棒后不得残留 liveTurnStops 条目")
	})

	t.Run("cross connection before succeedHandover", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		var closeReplayOnce sync.Once

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-claimed-cross-1", "pi-claimed-cross-2"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "must not replay"}}),
				replay:               scriptedTurn{events: replayEvents, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			abortEntered: make(chan struct{}),
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		inSettle := make(chan struct{})
		allowHandover := make(chan struct{})
		var settleOnce, releaseHandoverOnce sync.Once
		t.Cleanup(func() {
			releaseHandoverOnce.Do(func() { close(allowHandover) })
			closeReplayOnce.Do(func() { close(replayEvents) })
		})
		h1.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeSucceedHandover: func() {
				settleOnce.Do(func() { close(inSettle) })
				<-allowHandover
			},
		})

		ctx1 := liveAccountConnContext(t, "acct-pi")
		ctx2 := liveAccountConnContext(t, "acct-pi")
		cid := convID(220)
		startPiTurnWithCtx(t, ctx1, h1, cid, "gen-claimed-cross-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })
		h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)

		rt.prepared[0].finish()
		<-inSettle

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h2.Abort(ctx2, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-rt.abortEntered
		releaseHandoverOnce.Do(func() { close(allowHandover) })

		require.NoError(t, <-abortErrC, "跨连接在终态认领后、交棒前到达的 Abort 必须返回成功而非 ErrNoActiveTurn")
		assert.Empty(t, rt.runRequests(), "跨连接 Abort 必须阻止残留插话补发")
		assert.Negative(t, frameIndex(outbound.snapshot(), isMethod(wire.NotifyAutonomousTurnStarted)))
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid), "阻止交棒后不得残留 liveTurnStops 条目")
	})

	t.Run("same connection when replay committed before stop mark", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-claimed-commit-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay then interrupt"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				finishReplay(agentruntime.ErrAborted)
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		inSettle := make(chan struct{})
		allowHandover := make(chan struct{})
		capturedOwner := make(chan struct{})
		allowAbortMark := make(chan struct{})
		var settleOnce, captureOnce, releaseHandoverOnce, releaseAbortOnce sync.Once
		t.Cleanup(func() {
			releaseHandoverOnce.Do(func() { close(allowHandover) })
			releaseAbortOnce.Do(func() { close(allowAbortMark) })
			finishReplay(nil)
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeSucceedHandover: func() {
				settleOnce.Do(func() { close(inSettle) })
				<-allowHandover
			},
			BeforeClaimedAbort: func() {
				captureOnce.Do(func() { close(capturedOwner) })
				<-allowAbortMark
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(221)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-claimed-commit-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-inSettle

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-capturedOwner

		// 放行交棒，让补发轮真正提交并开跑（finishHandover 已经落定），再放行 Abort。
		releaseHandoverOnce.Do(func() { close(allowHandover) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "补发轮应已提交并宣告启动")

		releaseAbortOnce.Do(func() { close(allowAbortMark) })
		require.NoError(t, <-abortErrC)
		require.Equal(t, int32(1), rt.abortCalls.Load(), "补发已提交时 Abort 必须转走常规在跑轮次路径真正中断补发轮")
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "被中断的补发轮必须正常收尾")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})
}

// Given Abort 在交棒窗口捕获了 holder 与 holderStop 并释放 h.mu，
// When settlePiTurn 在 Abort 记下停止前完成了 openSteerReplay、handOver 与 finishHandover，
// Then Abort 不得把停止记到已接棒的补发轮记号上并凭 holder.terminalDone 直接返回成功，
// 必须重新解析当前属主按在跑轮次路径中断补发轮；若中断失败则如实报错且不污染补发轮的停止状态。
func TestRuntime_PiLeftoverSteer_AbortAfterHolderCapturedAndReplayCommitted(t *testing.T) {
	t.Run("interrupts committed replay through running-turn path", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-committed-int-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay turn"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				finishReplay(agentruntime.ErrAborted)
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
			},
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		capturedHolder := make(chan struct{})
		allowAbortMark := make(chan struct{})
		var captureOnce, releaseAbortOnce, releaseCloseOnce sync.Once
		t.Cleanup(func() {
			releaseCloseOnce.Do(func() { close(rt.allowClose) })
			releaseAbortOnce.Do(func() { close(allowAbortMark) })
			finishReplay(nil)
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeHandoverAbort: func() {
				captureOnce.Do(func() { close(capturedHolder) })
				<-allowAbortMark
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(222)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-committed-int-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		// 停在 holder 已入表、旧代正在 Close 的交棒窗口。
		rt.prepared[0].finish()
		<-rt.closeEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-capturedHolder

		// 放行旧代 Close，让补发轮真正提交、handOver 关掉 holder.terminalDone 并完成 finishHandover。
		releaseCloseOnce.Do(func() { close(rt.allowClose) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "补发轮应已提交并启动")

		// 放行 Abort：必须重解析属主并中断在跑的补发轮，不得靠已关闭的 holder.terminalDone 直接返回成功。
		releaseAbortOnce.Do(func() { close(allowAbortMark) })
		require.NoError(t, <-abortErrC)
		require.Equal(t, int32(1), rt.abortCalls.Load(), "Abort 必须真正调用底层 Abort 中断已提交的补发轮")

		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮被中断后应发出终态帧")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		assert.Equal(t, wire.ErrCodeAborted, frames[idx].params.(*wire.RunResultDoneFrame).StopErrCode)
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("failed replay abort does not return success or misclassify replay failure", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		abortBoom := errors.New("replay abort transport failed")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-committed-fail-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay turn"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		capturedHolder := make(chan struct{})
		allowAbortMark := make(chan struct{})
		var captureOnce, releaseAbortOnce, releaseCloseOnce sync.Once
		t.Cleanup(func() {
			releaseCloseOnce.Do(func() { close(rt.allowClose) })
			releaseAbortOnce.Do(func() { close(allowAbortMark) })
			finishReplay(nil)
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeHandoverAbort: func() {
				captureOnce.Do(func() { close(capturedHolder) })
				<-allowAbortMark
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(223)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-committed-fail-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.closeEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-capturedHolder

		releaseCloseOnce.Do(func() { close(rt.allowClose) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "补发轮应已提交并启动")

		releaseAbortOnce.Do(func() { close(allowAbortMark) })
		abortErr := <-abortErrC
		require.ErrorIs(t, abortErr, abortBoom, "补发轮中断失败时 Abort 必须如实返回错误而非成功")
		require.Equal(t, int32(1), rt.abortCalls.Load())

		// 补发轮随后因自身故障收尾：不得因先前失败的 Abort 被误判成用户中止。
		replayBoom := errors.New("replay backend crashed")
		finishReplay(replayBoom)
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮故障应发出终态帧")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		done := frames[idx].params.(*wire.RunResultDoneFrame)
		assert.Equal(t, replayBoom.Error(), done.StopErrMsg)
		assert.NotEqual(t, wire.ErrCodeAborted, done.StopErrCode, "未被打断的补发轮的真实故障不得被误判为 ErrCodeAborted")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("failed replay abort does not suppress replay leftover steers", func(t *testing.T) {
		replay1Events := make(chan agentruntime.Event)
		replay2Events := make(chan agentruntime.Event)
		var close1Once, close2Once sync.Once

		abortBoom := errors.New("replay abort refused")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-committed-chain-1"),
				drain: drainBatches(
					[]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "first replay"}},
					[]agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "second replay"}},
				),
			},
			replays: []scriptedTurn{
				{events: replay1Events, result: &agentruntime.RunResult{}},
				{events: replay2Events, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		capturedHolder := make(chan struct{})
		allowAbortMark := make(chan struct{})
		var captureOnce, releaseAbortOnce, releaseCloseOnce sync.Once
		t.Cleanup(func() {
			releaseCloseOnce.Do(func() { close(rt.allowClose) })
			releaseAbortOnce.Do(func() { close(allowAbortMark) })
			close1Once.Do(func() { close(replay1Events) })
			close2Once.Do(func() { close(replay2Events) })
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeHandoverAbort: func() {
				captureOnce.Do(func() { close(capturedHolder) })
				<-allowAbortMark
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(224)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-committed-chain-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.closeEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-capturedHolder

		releaseCloseOnce.Do(func() { close(rt.allowClose) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "第一轮补发应已启动")

		releaseAbortOnce.Do(func() { close(allowAbortMark) })
		require.ErrorIs(t, <-abortErrC, abortBoom)

		// 第一轮补发正常结束：由于未被打断，它自身携带的残留插话必须照常续跑成第二轮补发。
		close1Once.Do(func() { close(replay1Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 2, "未被打断的补发轮收尾时不得被污染记号压制后续残留插话")
		require.Len(t, rt.runRequests(), 2)
		assert.Equal(t, "second replay", rt.runRequests()[1].UserText)

		close2Once.Do(func() { close(replay2Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 2, "第二轮补发应正常收尾")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})
}

// Given Pi 残留插话交棒已进入 openSteerReplay，且有 Abort 在交棒窗口内落标等待，
// When settlePiTurn 向刚提交的补发轮下发中断却失败或返回 TurnKindNone，
// Then 等待中的 Abort 绝不返回成功，且不得留下已送达记号误改补发轮随后的真实故障或压制后续残留插话。
func TestRuntime_PiLeftoverSteer_HandoverInterruptFailureNotSwallowed(t *testing.T) {
	t.Run("aborter succeeds during handover commit and returns TurnKind", func(t *testing.T) {
		replay1Events := make(chan agentruntime.Event)
		replay1Result := &agentruntime.RunResult{}
		replay2Events := make(chan agentruntime.Event)
		var close1Once, close2Once, releaseRunOnce sync.Once
		finishReplay1 := func(stopErr error) {
			close1Once.Do(func() {
				replay1Result.StopErr = stopErr
				close(replay1Events)
			})
		}

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-int-ok-1"),
				drain: drainBatches(
					[]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "first replay"}},
					[]agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "must not chain after abort"}},
				),
			},
			replays: []scriptedTurn{
				{events: replay1Events, result: replay1Result},
				{events: replay2Events, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				finishReplay1(errors.New("unclassified soft interrupt"))
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		abortWaiting := make(chan struct{})
		var abortWaitOnce sync.Once
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			finishReplay1(nil)
			close2Once.Do(func() { close(replay2Events) })
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(232)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-handover-int-ok-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.runEntered

		type abortResult struct {
			resp *agentrewire.RuntimeAbortResponse
			err  error
		}
		abortResC := make(chan abortResult, 1)
		go func() {
			resp, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortResC <- abortResult{resp: resp, err: err}
		}()
		<-abortWaiting
		releaseRunOnce.Do(func() { close(rt.allowRun) })

		res := <-abortResC
		require.NoError(t, res.err)
		assert.Equal(t, string(agentruntime.TurnKindUser), res.resp.GetTurnKind())

		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "被打断的补发轮应正常收尾")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		done := frames[idx].params.(*wire.RunResultDoneFrame)
		assert.Equal(t, wire.ErrCodeAborted, done.StopErrCode, "真送达的中断必须把补发轮软中断收尾记为用户中止")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.Len(t, rt.runRequests(), 1, "被打断的补发轮不得继续链式补发第二轮残留插话")
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("aborter error propagates and does not misclassify replay failure", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		abortBoom := errors.New("handover replay abort rpc failed")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-int-err-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		abortWaiting := make(chan struct{})
		var abortWaitOnce, releaseRunOnce sync.Once
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			finishReplay(nil)
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(225)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-handover-int-err-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.runEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-abortWaiting
		releaseRunOnce.Do(func() { close(rt.allowRun) })

		abortErr := <-abortErrC
		require.ErrorIs(t, abortErr, abortBoom, "交棒里向补发轮下发中断失败时，等待中的 Abort 必须返回错误而非吞成成功")

		replayBoom := errors.New("replay backend exploded")
		finishReplay(replayBoom)
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮自身故障应发出终态帧")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		done := frames[idx].params.(*wire.RunResultDoneFrame)
		assert.Equal(t, replayBoom.Error(), done.StopErrMsg)
		assert.NotEqual(t, wire.ErrCodeAborted, done.StopErrCode, "交棒中断失败后不得保留已送达记号误把补发轮故障改写成用户中止")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("aborter TurnKindNone does not report success and leaves replay unmarked", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-int-none-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindNone}, nil
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		abortWaiting := make(chan struct{})
		var abortWaitOnce, releaseRunOnce sync.Once
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			finishReplay(nil)
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(226)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-handover-int-none-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.runEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-abortWaiting
		releaseRunOnce.Do(func() { close(rt.allowRun) })

		abortErr := <-abortErrC
		require.Error(t, abortErr, "交棒中断返回 TurnKindNone（未打断补发轮）时，等待中的 Abort 绝不能报告成功")

		replayBoom := errors.New("replay crashed after TurnKindNone")
		finishReplay(replayBoom)
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮自身故障应发出终态帧")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		done := frames[idx].params.(*wire.RunResultDoneFrame)
		assert.Equal(t, replayBoom.Error(), done.StopErrMsg)
		assert.NotEqual(t, wire.ErrCodeAborted, done.StopErrCode, "TurnKindNone 未送达中断，不得把补发轮后续故障误判成用户中止")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("aborter error does not suppress replay leftover steers", func(t *testing.T) {
		replay1Events := make(chan agentruntime.Event)
		replay2Events := make(chan agentruntime.Event)
		var close1Once, close2Once, releaseRunOnce sync.Once

		abortBoom := errors.New("handover abort refused")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-handover-int-chain-1"),
				drain: drainBatches(
					[]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "first replay"}},
					[]agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "second replay"}},
				),
			},
			replays: []scriptedTurn{
				{events: replay1Events, result: &agentruntime.RunResult{}},
				{events: replay2Events, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

		abortWaiting := make(chan struct{})
		var abortWaitOnce sync.Once
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			close1Once.Do(func() { close(replay1Events) })
			close2Once.Do(func() { close(replay2Events) })
		})
		h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
			BeforeFinalizationWait: func() {
				abortWaitOnce.Do(func() { close(abortWaiting) })
			},
		})

		ctx := liveAccountConnContext(t, "acct-pi")
		cid := convID(227)
		startPiTurnWithCtx(t, ctx, h, cid, "gen-handover-int-chain-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })

		rt.prepared[0].finish()
		<-rt.runEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h.Abort(ctx, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-abortWaiting
		releaseRunOnce.Do(func() { close(rt.allowRun) })

		require.ErrorIs(t, <-abortErrC, abortBoom)

		close1Once.Do(func() { close(replay1Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 2, "交棒中断失败后不得保留已送达记号压制后续残留插话")
		require.Len(t, rt.runRequests(), 2)
		assert.Equal(t, "second replay", rt.runRequests()[1].UserText)

		close2Once.Do(func() { close(replay2Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 2, "第二轮补发应正常收尾")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})
}

// Given 跨连接在 Pi 交棒窗口内发起 Abort，
// When backend 返回真实错误而非 ErrNoActiveTurn，或返回 ErrNoActiveTurn 时交棒已结束，
// Then 真实错误绝不提前把停止记为已送达（不压制补发、不误改补发轮故障、不压制后续插话），
// 而交棒已结束时的 ErrNoActiveTurn 必须重解析并沿在跑轮次路径中断补发轮。
func TestRuntime_PiLeftoverSteer_CrossConnHandoverAbortOnlyMarksDeliveredOnActualDelivery(t *testing.T) {
	t.Run("real error during openSteerReplay leaves stop unmarked for replay failure", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce, releaseRunOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		abortBoom := errors.New("cross-conn handover abort rpc failed")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-cross-err-replay-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			onAbort: func(bool) (agentruntime.AbortOutcome, error) {
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			finishReplay(nil)
		})

		ctx1 := liveAccountConnContext(t, "acct-pi")
		ctx2 := liveAccountConnContext(t, "acct-pi")
		cid := convID(228)
		startPiTurnWithCtx(t, ctx1, h1, cid, "gen-cross-err-replay-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })
		h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)

		rt.prepared[0].finish()
		<-rt.runEntered

		_, abortErr := h2.Abort(ctx2, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
		require.ErrorIs(t, abortErr, abortBoom)

		releaseRunOnce.Do(func() { close(rt.allowRun) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "补发轮应正常启动")
		assert.Equal(t, int32(1), rt.abortCalls.Load(), "已失败的跨连接 Abort 不得触发 finishHandover 二次中断")

		replayBoom := errors.New("replay crashed on its own")
		finishReplay(replayBoom)
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮故障应发出终态帧")
		frames := outbound.snapshot()
		idx := frameIndex(frames, isMethod(wire.NotifyAutonomousTurnDone))
		require.GreaterOrEqual(t, idx, 0)
		done := frames[idx].params.(*wire.RunResultDoneFrame)
		assert.Equal(t, replayBoom.Error(), done.StopErrMsg)
		assert.NotEqual(t, wire.ErrCodeAborted, done.StopErrCode, "失败的跨连接 Abort 不得留下 delivered 记号误改补发轮故障")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "fail:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("real error during handover does not suppress replay or subsequent leftover steers", func(t *testing.T) {
		replay1Events := make(chan agentruntime.Event)
		replay2Events := make(chan agentruntime.Event)
		var close1Once, close2Once, releaseCloseOnce sync.Once

		abortBoom := errors.New("cross-conn handover rpc broken")
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-cross-err-chain-1"),
				drain: drainBatches(
					[]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "first replay"}},
					[]agentruntime.ConsumedSteer{{QueuedID: "q2", Text: "second replay"}},
				),
			},
			replays: []scriptedTurn{
				{events: replay1Events, result: &agentruntime.RunResult{}},
				{events: replay2Events, result: &agentruntime.RunResult{}},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			onAbort: func(bool) (agentruntime.AbortOutcome, error) {
				return agentruntime.AbortOutcome{}, abortBoom
			},
		}
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)
		t.Cleanup(func() {
			releaseCloseOnce.Do(func() { close(rt.allowClose) })
			close1Once.Do(func() { close(replay1Events) })
			close2Once.Do(func() { close(replay2Events) })
		})

		ctx1 := liveAccountConnContext(t, "acct-pi")
		ctx2 := liveAccountConnContext(t, "acct-pi")
		cid := convID(229)
		startPiTurnWithCtx(t, ctx1, h1, cid, "gen-cross-err-chain-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })
		h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)

		rt.prepared[0].finish()
		<-rt.closeEntered

		_, abortErr := h2.Abort(ctx2, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
		require.ErrorIs(t, abortErr, abortBoom)

		releaseCloseOnce.Do(func() { close(rt.allowClose) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "失败的跨连接 Abort 不得压制第一轮补发")

		close1Once.Do(func() { close(replay1Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 2, "失败的跨连接 Abort 不得压制第二轮补发")
		require.Len(t, rt.runRequests(), 2)
		assert.Equal(t, "second replay", rt.runRequests()[1].UserText)

		close2Once.Do(func() { close(replay2Events) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 2, "第二轮补发应正常收尾")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})

	t.Run("ErrNoActiveTurn after handover closed loops to abort committed replay", func(t *testing.T) {
		replayEvents := make(chan agentruntime.Event)
		replayResult := &agentruntime.RunResult{}
		var closeReplayOnce, releaseRunOnce, releaseAbortOnce sync.Once
		finishReplay := func(stopErr error) {
			closeReplayOnce.Do(func() {
				replayResult.StopErr = stopErr
				close(replayEvents)
			})
		}

		allowFirstAbort := make(chan struct{})
		var firstAbortBlocked sync.Once
		rt := &handoverLeftoverPiRT{
			leftoverPiRT: &leftoverPiRT{
				scriptedPreparedPiRT: newScriptedPreparedPiRT("pi-cross-retry-1"),
				drain:                drainBatches([]agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "replay to abort"}}),
				replay:               scriptedTurn{events: replayEvents, result: replayResult},
			},
			closeEntered: make(chan struct{}),
			allowClose:   make(chan struct{}),
			runEntered:   make(chan struct{}),
			allowRun:     make(chan struct{}),
			abortEntered: make(chan struct{}),
			onAbort: func(replayActive bool) (agentruntime.AbortOutcome, error) {
				isFirst := false
				firstAbortBlocked.Do(func() { isFirst = true })
				if isFirst {
					<-allowFirstAbort
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				if !replayActive {
					return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
				}
				finishReplay(agentruntime.ErrAborted)
				return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
			},
		}
		close(rt.allowClose)
		outbound := newRecordingOutbound()
		sess := newRecordingSessions()
		registry := sessions.NewRegistry()
		h1, h2 := newPiHandlerPair(t, rt, outbound, sess, sess, registry)
		t.Cleanup(func() {
			releaseRunOnce.Do(func() { close(rt.allowRun) })
			releaseAbortOnce.Do(func() { close(allowFirstAbort) })
			finishReplay(nil)
		})

		ctx1 := liveAccountConnContext(t, "acct-pi")
		ctx2 := liveAccountConnContext(t, "acct-pi")
		cid := convID(230)
		startPiTurnWithCtx(t, ctx1, h1, cid, "gen-cross-retry-1")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "start:"+cid) == 1 })
		h2.Adopt(ctx2, cid, engine_profile_entity.TypePiAgent)

		rt.prepared[0].finish()
		<-rt.runEntered

		abortErrC := make(chan error, 1)
		go func() {
			_, err := h2.Abort(ctx2, &agentrewire.RuntimeAbortRequest{ConversationId: cid})
			abortErrC <- err
		}()
		<-rt.abortEntered

		// 放行补发轮并等它对外启动（finishHandover 已落定），再放行拿到 ErrNoActiveTurn 的第一次 Abort。
		releaseRunOnce.Do(func() { close(rt.allowRun) })
		waitDone(t, outbound, wire.NotifyAutonomousTurnStarted, 1, "补发轮应已启动")
		assert.Equal(t, int32(1), rt.abortCalls.Load(), "在途跨连接 Abort 尚未返回前，finishHandover 不得抢先补打中断")

		releaseAbortOnce.Do(func() { close(allowFirstAbort) })
		require.NoError(t, <-abortErrC)
		assert.Equal(t, int32(2), rt.abortCalls.Load(), "交棒已关闭后收到 ErrNoActiveTurn 必须重解析并再次向补发轮下发中断")

		waitDone(t, outbound, wire.NotifyAutonomousTurnDone, 1, "补发轮应被重解析后的中断收尾")
		sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
		assert.False(t, handlers.HasLiveTurnStop(cid))
	})
}

// Given Pi generation 已完成 register + prepare，
// When 带坏附件的 start 请求在释放锁后、finalizePiGeneration 之前与同一代的合法 start 并发，
// Then 坏附件请求在锁内已将属主标为取消，并发的合法 start 必须被拒且不得启动 prepared，坏请求完成回收后新一轮可正常开跑。
func TestRuntime_PiStart_GivenMalformedUserBlocksRaceWithValidStart_ThenRejectsConcurrentValidStart(t *testing.T) {
	rt := newScriptedPreparedPiRT("pi-bad-race-1", "pi-bad-race-2")
	outbound := newRecordingOutbound()
	sess := newRecordingSessions()
	registry := sessions.NewRegistry()
	h, _ := newPiHandlerPair(t, rt, outbound, sess, sess, registry)

	inBadStart := make(chan struct{})
	allowFinalize := make(chan struct{})
	var badStartOnce, releaseFinalizeOnce sync.Once
	t.Cleanup(func() { releaseFinalizeOnce.Do(func() { close(allowFinalize) }) })
	h.SetPiHandoverHooksForTest(handlers.PiHandoverHooksForTest{
		BeforeMalformedStartFinalize: func() {
			badStartOnce.Do(func() { close(inBadStart) })
			<-allowFinalize
		},
	})

	ctx := liveAccountConnContext(t, "acct-pi")
	cid := convID(231)
	be := engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypePiAgent),
		},
	}
	params := &agentrewire.RuntimeRunRequest{
		EngineProfile:  engineProfileProto(t, be),
		ConversationId: cid,
		PermissionMode: "gen-bad-race-1",
		Cwd:            "/work",
	}
	_, err := h.Run(ctx, params)
	require.NoError(t, err)
	ack, err := h.Run(ctx, params)
	require.NoError(t, err)

	badStart := &agentrewire.RuntimeRunRequest{
		EngineProfile:     engineProfileProto(t, be),
		ConversationId:    cid,
		PermissionMode:    "gen-bad-race-1",
		ProviderSessionId: ack.GetProviderSessionId(),
		Cwd:               "/work",
		UserBlocks: []*agentrewire.StoredBlock{
			{Type: "image", Data: []byte("{invalid-json")},
		},
	}
	badErrC := make(chan error, 1)
	go func() {
		_, runErr := h.Run(ctx, badStart)
		badErrC <- runErr
	}()
	<-inBadStart

	validStart := &agentrewire.RuntimeRunRequest{
		EngineProfile:     engineProfileProto(t, be),
		ConversationId:    cid,
		PermissionMode:    "gen-bad-race-1",
		ProviderSessionId: ack.GetProviderSessionId(),
		Cwd:               "/work",
	}
	_, validErr := h.Run(ctx, validStart)
	require.ErrorContains(t, validErr, "does not own", "坏附件解锁前已认领并取消属主，同代合法 start 不得穿过归属检查")

	started, _ := rt.prepared[0].counts()
	assert.Zero(t, started, "被拒的并发合法 start 不得调用 prepared.Start")

	releaseFinalizeOnce.Do(func() { close(allowFinalize) })
	require.ErrorContains(t, <-badErrC, "decode user blocks")

	started, closed := rt.prepared[0].counts()
	assert.Zero(t, started)
	assert.Equal(t, 1, closed)
	assert.False(t, handlers.HasLiveTurnStop(cid))

	// 回收完成后，同一会话的新一代合法轮次可正常启动并收尾。
	startPiTurnWithCtx(t, ctx, h, cid, "gen-bad-race-2")
	rt.prepared[1].finish()
	waitDone(t, outbound, wire.NotifyRunResultDone, 1, "后续新一代合法轮次应正常结束")
	sess.waitFor(t, func(steps []string) bool { return countStep(steps, "finish:"+cid) == 1 })
}
