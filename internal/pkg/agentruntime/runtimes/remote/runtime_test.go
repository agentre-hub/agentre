package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/mock_agentruntime"
	piagentrt "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/orderedpipe"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// Compile-time guard: *Runtime must satisfy the full Runtime contract +
// every optional sub-interface. Adding a new sub-interface to agentruntime
// without implementing it here fails the build instead of silently being
// downgraded by chat_svc's type assertions.
var (
	_ agentruntime.Runtime              = (*Runtime)(nil)
	_ agentruntime.Steerer              = (*Runtime)(nil)
	_ agentruntime.SteerCanceler        = (*Runtime)(nil)
	_ agentruntime.SteerModeChanger     = (*Runtime)(nil)
	_ agentruntime.DeliveryProfiler     = (*Runtime)(nil)
	_ agentruntime.Aborter              = (*Runtime)(nil)
	_ agentruntime.PermissionModeSetter = (*Runtime)(nil)
	_ agentruntime.AskAnswerSink        = (*Runtime)(nil)
	_ agentruntime.ToolPermissionSink   = (*Runtime)(nil)
	_ agentruntime.GoalController       = (*Runtime)(nil)
	_ piagentrt.RunPreparer             = (*Runtime)(nil)
)

// handlerCapture grabs the Handle("runtime.event"|"runtime.runResultDone")
// callbacks that *Runtime registers on the conn during New(), so tests can
// drive server-push notifications synchronously.
type handlerCapture struct {
	mu    sync.Mutex
	funcs map[string]func(context.Context, json.RawMessage) (any, error)
}

func newHandlerCapture() *handlerCapture {
	return &handlerCapture{funcs: map[string]func(context.Context, json.RawMessage) (any, error){}}
}

func (h *handlerCapture) record(method string, fn func(context.Context, json.RawMessage) (any, error)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.funcs[method] = fn
}

func (h *handlerCapture) deliver(t *testing.T, method string, payload any) {
	t.Helper()
	h.deliverContext(t, context.Background(), method, payload)
}

func (h *handlerCapture) deliverContext(t *testing.T, ctx context.Context, method string, payload any) {
	t.Helper()
	h.mu.Lock()
	fn, ok := h.funcs[method]
	h.mu.Unlock()
	require.True(t, ok, "no handler captured for %s", method)
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	_, err = fn(ctx, raw)
	require.NoError(t, err)
}

func setupRemote(t *testing.T) (
	*gomock.Controller,
	*mock_agentruntime.MockDaemonClientPort,
	*handlerCapture,
	*Runtime,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	cli := mock_agentruntime.NewMockDaemonClientPort(ctrl)
	capture := newHandlerCapture()
	cli.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(
		func(method string, fn func(context.Context, json.RawMessage) (any, error)) {
			capture.record(method, fn)
		}).AnyTimes()
	// Closed() 由 New() 调用一次起 watchClose goroutine;返回 nil 等价于"不监
	// 听断连"——单测不需要触发断连分支,默认走纯 RPC 路径。
	cli.EXPECT().Closed().Return(nil).AnyTimes()
	rt := New(protorpctest.WrapConnection(cli), WithConversationIDResolver(convOf))
	return ctrl, cli, capture, rt
}

// ── Run ─────────────────────────────────────────────────────────────────────

func TestPrepareRun_PiExposesIdentityBeforePromptAndStartsThroughExistingRunRPC(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)

	var (
		mu       sync.Mutex
		runCalls []wire.RunParams
	)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			mu.Lock()
			runCalls = append(runCalls, rp)
			call := len(runCalls)
			mu.Unlock()
			switch call {
			case 1:
				assert.Equal(t, "pi-session-old", rp.ProviderSessionID)
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			case 2:
				assert.Equal(t, "pi-session-old", rp.ProviderSessionID)
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "pi-session-new"}
			case 3:
				assert.Equal(t, "pi-session-new", rp.ProviderSessionID,
					"Start must identify the exact prepared generation through the existing provider-session form")
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "pi-session-new"}
			default:
				t.Fatalf("unexpected runtime.run call %d", call)
			}
			return nil
		}).Times(3)

	prepared, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID:         42,
		ProviderSessionID: "pi-session-old",
		ForkAnchor:        "pi-entry-1",
		UserText:          "replacement",
	})
	require.NoError(t, err)
	identity, ok := prepared.(piagentrt.PreparedRunIdentity)
	require.True(t, ok)
	assert.Equal(t, "pi-session-new", identity.ProviderSessionID())
	mu.Lock()
	assert.Len(t, runCalls, 2, "registration + preparation must return before the prompt-start RPC")
	mu.Unlock()

	events, result, err := prepared.Start(context.Background())
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "pi-session-new", result.ProviderSessionID)
	mu.Lock()
	assert.Len(t, runCalls, 3)
	require.NotEmpty(t, runCalls[0].PermissionMode)
	assert.Equal(t, runCalls[0].PermissionMode, runCalls[1].PermissionMode)
	assert.Equal(t, runCalls[1].PermissionMode, runCalls[2].PermissionMode)
	mu.Unlock()

	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(42), ProviderSessionID: "pi-session-new",
	})
	_, ok = <-events
	assert.False(t, ok)
}

func TestPrepareRun_PreAckBurstReturnsAckBeforeConsumerDrainsAndPreservesOrder(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	const burst = 96

	call := 0
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			call++
			rp := params.(wire.RunParams)
			switch call {
			case 1:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			case 2:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "pi-session-burst"}
			case 3:
				for i := 0; i < burst; i++ {
					capture.deliver(t, wire.NotifyEvent, wire.EventFrame{
						ConversationID: rp.ConversationID,
						Event:          agentruntime.TextDelta{Text: fmt.Sprintf("event-%03d", i)},
					})
				}
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "pi-session-burst"}
			default:
				t.Fatalf("unexpected runtime.run call %d", call)
			}
			return nil
		}).Times(3)

	prepared, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID: 164,
	})
	require.NoError(t, err)

	type startResult struct {
		events <-chan agentruntime.Event
		result *agentruntime.RunResult
		err    error
	}
	started := make(chan startResult, 1)
	go func() {
		events, result, startErr := prepared.Start(context.Background())
		started <- startResult{events: events, result: result, err: startErr}
	}()

	var got startResult
	select {
	case got = <-started:
	case <-time.After(time.Second):
		// Release the historical direct-send deadlock so the failed RED leaves no
		// parked goroutine or mock expectation behind.
		rt.mu.RLock()
		blocked := rt.sessions[int64(164)]
		rt.mu.RUnlock()
		require.NotNil(t, blocked)
		go func() {
			for i := 0; i < burst; i++ {
				<-blocked.events.Out()
			}
		}()
		got = <-started
		capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
			ConversationID: convOf(164), ProviderSessionID: "pi-session-burst",
		})
		t.Fatal("Start acknowledgement was blocked by the pre-ack event burst")
	}
	require.NoError(t, got.err)
	require.NotNil(t, got.result)

	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(164), ProviderSessionID: "pi-session-burst",
	})
	for i := 0; i < burst; i++ {
		event, open := <-got.events
		require.True(t, open, "event stream closed at %d/%d", i, burst)
		assert.Equal(t, agentruntime.TextDelta{Text: fmt.Sprintf("event-%03d", i)}, event)
	}
	_, open := <-got.events
	assert.False(t, open)
}

// TestPrepareRun_FinalizedGenerationDropsStaleFramesAndAllowsRetry 锁定同一条
// SessionID 上「上一轮已收尾 → 重试新开一轮」的交接:上一轮的迟到帧不得漏进新那一轮。
//
// 这条用例原本叫 ...SlowConsumerOverflowCancelsExactGeneration...,用「灌爆 128 格
// 缓冲触发溢出」来结束第一轮。溢出取消已经去掉了(消费方慢一下就判死用户一轮的代价
// 太重,改走 orderedpipe,见 handleEvent),所以改用**正常终态帧**结束第一轮 ——
// 它要守的交接语义与用什么方式结束上一轮无关。
//
// 「非消费方不得阻塞事件投递」那一半由
// TestPrepareRun_SlowConsumerKeepsItsTurnAndLosesNoEvents 接管,并且守得更严:
// 那里还要求一条事件都不丢。
func TestPrepareRun_FinalizedGenerationDropsStaleFramesAndAllowsRetry(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	const (
		sessionID = int64(165)
		secret    = "private-stale-event-payload"
	)

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "shared-native-session"}
			return nil
		}).AnyTimes()

	first, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID: sessionID,
	})
	require.NoError(t, err)
	firstEvents, firstResult, err := first.Start(context.Background())
	require.NoError(t, err)

	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{
		ConversationID: convOf(sessionID),
		Event:          agentruntime.TextDelta{Text: secret + "-first"},
	})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(sessionID), ProviderSessionID: "shared-native-session", Model: "first-model",
	})
	for range firstEvents { //nolint:revive // 抽干到 close
	}
	require.NoError(t, firstResult.StopErr, "正常终态收尾,不该带错误")

	// 这一轮已经收尾,generation 也已从会话表摘掉。
	_, err = rt.Abort(context.Background(), sessionID, 0)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)

	// 收尾之后、重试装上之前的迟到帧必须被丢掉,不能漏进新那一轮。
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{
		ConversationID: convOf(sessionID),
		Event:          agentruntime.TextDelta{Text: secret + "-late"},
	})

	second, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID: sessionID,
	})
	require.NoError(t, err)
	secondEvents, secondResult, err := second.Start(context.Background())
	require.NoError(t, err)
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{
		ConversationID: convOf(sessionID),
		Event:          agentruntime.TextDelta{Text: "retry-current"},
	})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(sessionID), ProviderSessionID: "shared-native-session", Model: "retry-model",
	})
	event, open := <-secondEvents
	require.True(t, open)
	assert.Equal(t, agentruntime.TextDelta{Text: "retry-current"}, event,
		"上一轮的迟到帧漏进了重试那一轮")
	_, open = <-secondEvents
	assert.False(t, open)
	assert.Equal(t, "retry-model", secondResult.Model)
}

func TestPrepareRun_StopDuringRegistrationWaitsForOwnerAckThenAborts(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	registrationEntered := make(chan struct{})
	allowRegistration := make(chan struct{})
	abortCalled := make(chan struct{})

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			close(registrationEntered)
			<-allowRegistration
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			return nil
		})
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(72)}, gomock.Any()).
		DoAndReturn(func(context.Context, string, any, any) error {
			close(abortCalled)
			return nil
		})

	prepareErrC := make(chan error, 1)
	go func() {
		_, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			},
			SessionID: 72,
		})
		prepareErrC <- err
	}()
	<-registrationEntered

	abortStarted := make(chan struct{})
	abortErrC := make(chan error, 1)
	go func() {
		close(abortStarted)
		_, err := rt.Abort(context.Background(), 72, 0)
		abortErrC <- err
	}()
	<-abortStarted
	select {
	case <-abortCalled:
		t.Fatal("Abort reached agentred before the registration owner was acknowledged")
	default:
	}
	close(allowRegistration)

	require.NoError(t, <-abortErrC)
	require.ErrorIs(t, <-prepareErrC, context.Canceled)
	<-abortCalled
}

func TestPrepareRun_PendingPiAbortCancelsTheRegisteredGeneration(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	entered := make(chan struct{})
	call := 0

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ string, params any, result any) error {
			call++
			rp := params.(wire.RunParams)
			if call == 1 {
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
				return nil
			}
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}).Times(2)
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(73)}, gomock.Any()).
		Return(nil)

	errC := make(chan error, 1)
	go func() {
		_, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			},
			SessionID: 73,
		})
		errC <- err
	}()
	<-entered

	_, err := rt.Abort(context.Background(), 73, 0)
	require.NoError(t, err)
	require.ErrorIs(t, <-errC, context.Canceled)
	_, err = rt.Abort(context.Background(), 73, 0)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestPrepareRun_RequestCancellationAbortsPendingDaemonGeneration(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	entered := make(chan struct{})
	abortCalled := make(chan struct{})
	call := 0

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ string, params any, result any) error {
			call++
			rp := params.(wire.RunParams)
			if call == 1 {
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
				return nil
			}
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		}).Times(2)
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(74)}, gomock.Any()).
		DoAndReturn(func(context.Context, string, any, any) error {
			close(abortCalled)
			return nil
		})

	ctx, cancel := context.WithCancel(context.Background())
	errC := make(chan error, 1)
	go func() {
		_, err := rt.PrepareRun(ctx, agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			},
			SessionID: 74,
		})
		errC <- err
	}()
	<-entered
	cancel()

	require.ErrorIs(t, <-errC, context.Canceled)
	<-abortCalled
	_, err := rt.Abort(context.Background(), 74, 0)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestPrepareRun_StartCancellationAbortsPromptAcknowledgement(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	startEntered := make(chan struct{})
	abortCalled := make(chan struct{})
	call := 0

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, _ string, params any, result any) error {
			call++
			rp := params.(wire.RunParams)
			switch call {
			case 1:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
				return nil
			case 2:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "pi-session-new"}
				return nil
			default:
				close(startEntered)
				<-ctx.Done()
				return ctx.Err()
			}
		}).Times(3)
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(75)}, gomock.Any()).
		DoAndReturn(func(context.Context, string, any, any) error {
			close(abortCalled)
			return nil
		})

	prepared, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID: 75,
	})
	require.NoError(t, err)
	startCtx, cancelStart := context.WithCancel(context.Background())
	startErrC := make(chan error, 1)
	go func() {
		_, _, err := prepared.Start(startCtx)
		startErrC <- err
	}()
	<-startEntered
	cancelStart()

	require.ErrorIs(t, <-startErrC, context.Canceled)
	<-abortCalled
	_, err = rt.Abort(context.Background(), 75, 0)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestPrepareRun_CurrentPiCompletionIsNotConsumedWhenAbortedOwnerEmitsNoTerminalFrame(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)

	call := 0
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			call++
			rp := params.(wire.RunParams)
			switch call {
			case 1, 4:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			case 2, 3, 5, 6:
				*(result.(*wire.RunAck)) = wire.RunAck{
					ConversationID: rp.ConversationID, ProviderSessionID: "shared-native-session",
				}
			default:
				t.Fatalf("unexpected runtime.run call %d", call)
			}
			return nil
		}).Times(6)
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(83)}, gomock.Any()).Return(nil)

	first, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID:         83,
		ProviderSessionID: "shared-native-session",
	})
	require.NoError(t, err)
	firstEvents, _, err := first.Start(context.Background())
	require.NoError(t, err)
	require.NoError(t, first.Close(context.Background()))
	_, open := <-firstEvents
	assert.False(t, open)

	second, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID:         83,
		ProviderSessionID: "shared-native-session",
	})
	require.NoError(t, err)
	secondEvents, result, err := second.Start(context.Background())
	require.NoError(t, err)

	currentEvent := agentruntime.TextDelta{Text: "current generation"}
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(83), Event: currentEvent})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(83), ProviderSessionID: "shared-native-session", Model: "current-model",
	})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(83), ProviderSessionID: "shared-native-session", Model: "duplicate-model",
	})

	select {
	case event, ok := <-secondEvents:
		require.True(t, ok)
		assert.Equal(t, agentruntime.TextDelta{Text: "current generation"}, event)
	case <-time.After(time.Second):
		t.Fatal("current generation event was consumed by the aborted owner")
	}
	_, open = <-secondEvents
	assert.False(t, open)
	assert.Equal(t, "current-model", result.Model)
}

func TestPrepareRun_StaleCloseCannotOverlapNewRegistrationWhenTerminalIdentityIsEmpty(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	abortEntered := make(chan struct{})
	allowAbort := make(chan struct{})
	secondRegistrationEntered := make(chan struct{})
	var (
		mu   sync.Mutex
		call int
	)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			mu.Lock()
			call++
			currentCall := call
			mu.Unlock()
			rp := params.(wire.RunParams)
			switch currentCall {
			case 1, 4:
				if currentCall == 4 {
					close(secondRegistrationEntered)
				}
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			case 2, 3, 5, 6:
				*(result.(*wire.RunAck)) = wire.RunAck{
					ConversationID: rp.ConversationID, ProviderSessionID: "shared-native-session",
				}
			default:
				t.Fatalf("unexpected runtime.run call %d", currentCall)
			}
			return nil
		}).Times(6)
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, wire.AbortParams{ConversationID: convOf(82)}, gomock.Any()).
		DoAndReturn(func(context.Context, string, any, any) error {
			close(abortEntered)
			<-allowAbort
			return nil
		})

	first, err := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
			},
		},
		SessionID:         82,
		ProviderSessionID: "shared-native-session",
	})
	require.NoError(t, err)
	firstEvents, _, err := first.Start(context.Background())
	require.NoError(t, err)

	closeErrC := make(chan error, 1)
	go func() { closeErrC <- first.Close(context.Background()) }()
	<-abortEntered
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(82), Model: "completed-before-abort-response",
	})
	_, open := <-firstEvents
	assert.False(t, open)

	preparedC := make(chan piagentrt.PreparedRun, 1)
	errC := make(chan error, 1)
	go func() {
		prepared, prepareErr := rt.PrepareRun(context.Background(), agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					Type: string(engine_profile_entity.TypePiAgent),
				},
			},
			SessionID:         82,
			ProviderSessionID: "shared-native-session",
		})
		preparedC <- prepared
		errC <- prepareErr
	}()

	registeredBeforeAbortSettled := false
	select {
	case <-secondRegistrationEntered:
		registeredBeforeAbortSettled = true
	case <-time.After(100 * time.Millisecond):
	}
	close(allowAbort)
	require.NoError(t, <-closeErrC)
	assert.False(t, registeredBeforeAbortSettled,
		"a stale Close must finish its exact abort before a retry can register on the daemon")
	if !registeredBeforeAbortSettled {
		<-secondRegistrationEntered
	}

	require.NoError(t, <-errC)
	second := <-preparedC
	require.NotNil(t, second)
	secondEvents, result, err := second.Start(context.Background())
	require.NoError(t, err)
	currentEvent := agentruntime.TextDelta{Text: "current generation"}
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(82), Event: currentEvent})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(82), Model: "current-model",
	})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(82), Model: "duplicate-model",
	})

	event, open := <-secondEvents
	require.True(t, open)
	assert.Equal(t, agentruntime.TextDelta{Text: "current generation"}, event)
	_, open = <-secondEvents
	assert.False(t, open)
	assert.Equal(t, "current-model", result.Model)
}

func TestHandleEvent_UnknownAndMalformedFramesNeverLogPayload(t *testing.T) {
	_, _, _, rt := setupRemote(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContextLogger(context.Background(), zap.New(core))
	const secret = "private-prompt-and-image-payload"

	// 直接构造线上字节:这里要模拟的就是「对端发来一段本地词表以外的载荷」,
	// 而 EventFrame 现在装的是密封值,用结构体根本拼不出这种帧。
	unknown := json.RawMessage(fmt.Sprintf(
		`{"sessionId":901,"event":{"kind":%q,"text":%q}}`, secret, secret))
	_, err := rt.handleEvent(ctx, unknown)
	require.NoError(t, err)

	rt.mu.Lock()
	rt.sessions[902] = &remoteSession{id: 902, events: orderedpipe.New[agentruntime.Event](), result: &agentruntime.RunResult{}}
	rt.mu.Unlock()
	malformed := json.RawMessage(fmt.Sprintf(
		`{"sessionId":902,"event":{"kind":"not_real","detail":%q}}`, secret))
	_, err = rt.handleEvent(ctx, malformed)
	require.NoError(t, err)

	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, secret)
		for _, value := range entry.ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), secret)
		}
	}
}

func TestHandleRunResultDone_LateFrameNeverLogsStopPayload(t *testing.T) {
	_, _, _, rt := setupRemote(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContextLogger(context.Background(), zap.New(core))
	const secret = "private-late-error-payload"

	raw, err := json.Marshal(wire.RunResultDoneFrame{
		ConversationID: convOf(903), StopErrMsg: secret, StopErrCode: wire.ErrCodeAborted,
	})
	require.NoError(t, err)
	_, err = rt.handleRunResultDone(ctx, raw)
	require.NoError(t, err)

	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, secret)
		for _, value := range entry.ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), secret)
		}
	}
}

func TestRun_Success_DispatchesEventsThenCloses(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)

	runCalls := 0
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			runCalls++
			rp, ok := params.(wire.RunParams)
			require.True(t, ok, "expected wire.RunParams, got %T", params)
			assert.Equal(t, convOf(42), rp.ConversationID)
			assert.Equal(t, "hello", rp.UserText)
			assert.True(t, rp.Compact)
			switch runCalls {
			case 1:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			case 2:
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "psid-early"}
			case 3:
				assert.Equal(t, "psid-early", rp.ProviderSessionID)
				*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "psid-early"}
			}
			return nil
		}).Times(3)

	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypePiAgent),
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 42,
		UserText:  "hello",
		Compact:   true,
	})
	require.NoError(t, err)
	require.NotNil(t, runResult)
	assert.Equal(t, "psid-early", runResult.ProviderSessionID)

	// Deliver a TextDelta then a runResultDone with Usage + Model.
	textJSON := agentruntime.TextDelta{Text: "hi"}
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(42), Event: textJSON})
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID:    convOf(42),
		ProviderSessionID: "psid-early",
		Model:             "claude-sonnet-4-6",
		ContextWindow:     200000,
		Usage:             &wire.UsageWire{PromptTokens: 10, TotalTokens: 10},
	})

	// First event arrives.
	select {
	case ev := <-events:
		td, ok := ev.(agentruntime.TextDelta)
		require.True(t, ok, "got %T", ev)
		assert.Equal(t, "hi", td.Text)
	case <-time.After(time.Second):
		t.Fatal("never got text delta")
	}

	// Channel must close after runResultDone.
	select {
	case _, ok := <-events:
		assert.False(t, ok, "events channel must close after runResultDone")
	case <-time.After(time.Second):
		t.Fatal("events channel never closed")
	}

	// RunResult fields hydrated.
	assert.Equal(t, "psid-early", runResult.ProviderSessionID)
	assert.Equal(t, "claude-sonnet-4-6", runResult.Model)
	assert.Equal(t, 200000, runResult.ContextWindow)
	require.NotNil(t, runResult.Usage)
	assert.Equal(t, 10, runResult.Usage.PromptTokens)
	assert.NoError(t, runResult.StopErr)
}

// TestAutonomousTurns_ReconstructsForwardedTurn 验证 client 把 daemon 转发的
// Started → Event → Done 三帧还原成一个 agentruntime.AutonomousTurn:Events 收到
// 文本后 close,Result 在 close 后填好。
func TestAutonomousTurns_ReconstructsForwardedTurn(t *testing.T) {
	_, _, capture, rt := setupRemote(t)
	turns := rt.AutonomousTurns(42)

	capture.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{
		ConversationID: convOf(42), Trigger: "background_task",
	})

	var at agentruntime.AutonomousTurn
	select {
	case at = <-turns:
	case <-time.After(time.Second):
		t.Fatal("never got autonomous turn")
	}
	assert.Equal(t, "background_task", at.Trigger)
	require.NotNil(t, at.Result)

	textJSON := agentruntime.TextDelta{Text: "autonomous:listing"}
	capture.deliver(t, wire.NotifyAutonomousTurnEvent, wire.EventFrame{ConversationID: convOf(42), Event: textJSON})
	capture.deliver(t, wire.NotifyAutonomousTurnDone, wire.RunResultDoneFrame{
		ConversationID: convOf(42), ProviderSessionID: "psid-1", Model: "claude-sonnet-4-6",
	})

	select {
	case ev := <-at.Events:
		td, ok := ev.(agentruntime.TextDelta)
		require.True(t, ok, "got %T", ev)
		assert.Equal(t, "autonomous:listing", td.Text)
	case <-time.After(time.Second):
		t.Fatal("never got autonomous event")
	}
	select {
	case _, ok := <-at.Events:
		assert.False(t, ok, "events must close after done")
	case <-time.After(time.Second):
		t.Fatal("events never closed")
	}
	assert.Equal(t, "psid-1", at.Result.ProviderSessionID)
	assert.Equal(t, "claude-sonnet-4-6", at.Result.Model)
}

// TestAutonomousTurnEvent_ClosingRaceMustNotPanic 锁定一个真实并发缺陷:
// daemon 在自主续轮投递事件期间断连时,watchClose goroutine 调
// closeAllAutoSessions() 收尾 cur.events;关与送若不互斥 → send-on-closed-channel
// panic(读循环 goroutine 无 recover → 整进程崩)。
//
// 投递走 orderedpipe,Push 永不 park,要防的是 Push 与 Close 真并发。所以让**多路并发
// 投递**与断连收尾直接对撞,由 -race 与 recover 同时把关。它不依赖任何缓冲容量,换实现
// 也照样成立。
func TestAutonomousTurnEvent_ClosingRaceMustNotPanic(t *testing.T) {
	_, _, capture, rt := setupRemote(t)
	_ = rt.AutonomousTurns(42)

	capture.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{
		ConversationID: convOf(42), Trigger: "background_task",
	})
	require.Eventually(t, func() bool {
		a := rt.lookupAutoSession(42)
		if a == nil {
			return false
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.cur != nil
	}, time.Second, time.Millisecond, "typed notification handler must install the autonomous turn")

	newFrame := func() *wire.EventFrame {
		return &wire.EventFrame{ConversationID: convOf(42), Event: agentruntime.TextDelta{Text: "x"}}
	}

	// 八路并发投递,与断连收尾对撞。谁先谁后不确定,正是要覆盖的窗口。
	panicked := make(chan any, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { panicked <- recover() }()
			for k := 0; k < 64; k++ {
				_, _ = rt.handleAutonomousTurnEvent(context.Background(), newFrame())
			}
		}()
	}
	rt.closeAllAutoSessions(ErrDaemonDisconnected)
	wg.Wait()
	close(panicked)
	for got := range panicked {
		require.Nil(t, got,
			"closeAllAutoSessions 与 handleAutonomousTurnEvent 竞争时不得 send-on-closed panic;got=%v", got)
	}
}

// TestAutonomousTurnStarted_ClosingRaceMustNotPanic 是同一条不变量在「起一轮」路径
// 上的版本:handleAutonomousTurnStarted 往 a.out 投新 turn,而 closeAllAutoSessions()
// (watchClose goroutine,daemon 断连触发)收尾 a.out。
//
// 复现手法与 event 版一起换掉,理由同上。
func TestAutonomousTurnStarted_ClosingRaceMustNotPanic(t *testing.T) {
	_, _, _, rt := setupRemote(t)
	_ = rt.AutonomousTurns(42)

	// 预 marshal 一次,goroutine 内复用,避免在非测试 goroutine 里调 testify。
	startedFrame := &wire.AutonomousTurnStartedFrame{
		ConversationID: convOf(42), Trigger: "background_task",
	}

	panicked := make(chan any, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { panicked <- recover() }()
			for k := 0; k < 32; k++ {
				_, _ = rt.handleAutonomousTurnStarted(context.Background(), startedFrame)
			}
		}()
	}
	rt.closeAllAutoSessions(ErrDaemonDisconnected)
	wg.Wait()
	close(panicked)
	for got := range panicked {
		require.Nil(t, got,
			"closeAllAutoSessions 与 handleAutonomousTurnStarted 竞争时不得 send-on-closed panic;got=%v", got)
	}
}

func TestRun_DeliversEventArrivingBeforeRunAckReturns(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	textJSON := agentruntime.TextDelta{Text: "early"}

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp, ok := params.(wire.RunParams)
			require.True(t, ok, "expected wire.RunParams, got %T", params)
			capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: rp.ConversationID, Event: textJSON})
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			return nil
		})

	events, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 42,
		UserText:  "hello",
	})
	require.NoError(t, err)

	select {
	case ev := <-events:
		td, ok := ev.(agentruntime.TextDelta)
		require.True(t, ok, "got %T", ev)
		assert.Equal(t, "early", td.Text)
	case <-time.After(time.Second):
		t.Fatal("early event was dropped before Run ack returned")
	}

	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convOf(42)})
}

// Given agentred 起完一轮就立刻收尾(CLI 秒退、一轮只有 Done):它的 fanout 协程在
//
//	runtime.run 的应答写出**之前**就把 runResultDone 推了过来 —— 同一条有序连接上,
//	通知排在应答前面;
//
// When  桌面端的 Run 还在等这条应答;
// Then  Run 照样拿到应答、返回这一轮(事件流已收口、结果带着终态帧的内容),而不是
//
//	因为终态帧收尾时取消了这一轮的上下文、把在途的 runtime.run 一并取消,报
//	context canceled 判这一轮失败 —— 那一轮在 agentred 上已经跑完了。
func TestRun_TerminalFrameArrivingBeforeRunAck_StillReturnsTheTurn(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
				ConversationID: rp.ConversationID, ProviderSessionID: "provider-early", Model: "model-early",
			})
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "provider-early"}
			return nil
		})

	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 43,
		UserText:  "hello",
	})
	require.NoError(t, err, "终态帧先于应答到达不得把在途的 runtime.run 取消掉")
	require.NotNil(t, runResult)
	select {
	case _, ok := <-events:
		require.False(t, ok, "终态帧已经到过,事件流应当已经收口")
	case <-time.After(time.Second):
		t.Fatal("终态帧先到的一轮,事件流没有收口")
	}
	assert.Equal(t, "model-early", runResult.Model)
	assert.NoError(t, runResult.StopErr)
}

func TestRun_StopErrAborted_Rehydrates(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(7)}
			return nil
		})
	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 7,
	})
	require.NoError(t, err)

	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID: convOf(7),
		StopErrMsg:     "aborted by user",
		StopErrCode:    wire.ErrCodeAborted,
	})
	select {
	case _, ok := <-events:
		require.False(t, ok, "typed terminal notification must close the event stream")
	case <-time.After(time.Second):
		t.Fatal("typed terminal notification did not finish the run")
	}

	require.Error(t, runResult.StopErr)
	assert.ErrorIs(t, runResult.StopErr, agentruntime.ErrAborted)
}

func TestRun_RPCError_PropagatesAndDoesNotRegister(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		Return(errors.New("transport down"))
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 5,
	})
	require.Error(t, err)

	// Steer after failed Run must see ErrNoActiveTurn — session was never
	// registered.
	err = steerErr(rt.Steer(context.Background(), 5, agentruntime.SteerRequest{QueuedID: "", Text: "x"}))
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestRun_EventForUnknownSession_DroppedSilently(t *testing.T) {
	_, _, capture, _ := setupRemote(t)
	// No Run call → no session known. Delivering an event must not panic
	// nor produce an error from the handler.
	textJSON := agentruntime.TextDelta{Text: "noise"}
	capture.deliver(t, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(999), Event: textJSON})
}

func TestRuntimeNotificationLogsRedactFramesWhileDeliveryAndStopErrorStayLossless(t *testing.T) {
	const (
		unknownSentinel    = "SENTINEL_REMOTE_UNKNOWN_EVENT"
		untrustedKindValue = "SENTINEL_REMOTE_UNTRUSTED_KIND"
		malformedSentinel  = "SENTINEL_REMOTE_MALFORMED_EVENT"
		resultSentinel     = "SENTINEL_REMOTE_TOOL_RESULT"
		metaSentinel       = "SENTINEL_REMOTE_TOOL_META"
		stopErrSentinel    = "SENTINEL_REMOTE_STOP_ERROR"
	)
	_, cli, capture, rt := setupRemote(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContextLogger(context.Background(), zap.New(core))

	unknownEvent := agentruntime.ToolCall{
		ID: "unknown-safe-id", Name: "subagent", Input: json.RawMessage(`{"task":"` + unknownSentinel + `"}`),
	}
	_, err := rt.handleEvent(ctx, &wire.EventFrame{ConversationID: convOf(999), Event: unknownEvent})
	require.NoError(t, err)

	// 载荷坏掉的那一档现在挡在**转换**这一步,进不了 handler 了(帧装的是密封值)。
	// 转换失败的错误会被补齐循环原样 zap.Error 出去(reconnect.go 的
	// "replay skipped unknown Protobuf notification"),所以这里守的是那段错误文本:
	// canonical 解不出来时不得把载荷抄进错误里。
	_, _, conversionErr := protowire.ProtoNotificationToWire(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_RuntimeEvent{RuntimeEvent: &agentrewire.RuntimeEventNotification{
			ConversationId: convOf(998), Seq: 1,
			Event: &agentrewire.RuntimeEventNotification_ToolCall{ToolCall: &agentrewire.ToolCall{
				Id: "bad-safe-id", Name: "subagent",
				Input:     []byte(`{"payload":"` + malformedSentinel + `"}`),
				Canonical: []byte(`{"kind":"file_write","path":{"` + untrustedKindValue + `":true}}`),
			}},
		}},
	})
	require.Error(t, conversionErr, "坏 canonical 必须在转换这一步就被挡下")
	logger.Ctx(ctx).Warn("remote runtime: replay skipped unknown Protobuf notification",
		zap.Error(conversionErr))

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(7)}
			return nil
		})
	events, runResult, err := rt.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		}, SessionID: 7,
	})
	require.NoError(t, err)

	forwardedEvent := agentruntime.ToolResult{
		ToolCallID: "result-safe-id",
		Content:    resultSentinel,
		Meta:       json.RawMessage(`{"detail":"` + metaSentinel + `"}`),
	}
	capture.deliverContext(t, ctx, wire.NotifyEvent, wire.EventFrame{ConversationID: convOf(7), Event: forwardedEvent})
	select {
	case event := <-events:
		result, ok := event.(agentruntime.ToolResult)
		require.True(t, ok, "got %T", event)
		assert.Equal(t, resultSentinel, result.Content)
		assert.Contains(t, string(result.Meta), metaSentinel)
	case <-time.After(time.Second):
		t.Fatal("forwarded event was not delivered")
	}

	_, err = rt.handleRunResultDone(ctx, &wire.RunResultDoneFrame{
		ConversationID: convOf(7), StopErrMsg: stopErrSentinel,
	})
	require.NoError(t, err)
	select {
	case _, ok := <-events:
		assert.False(t, ok)
	case <-time.After(time.Second):
		t.Fatal("events channel did not close")
	}
	require.EqualError(t, runResult.StopErr, stopErrSentinel)
	captured := observedRemoteLogText(logs)
	for _, sentinel := range []string{unknownSentinel, untrustedKindValue, malformedSentinel, resultSentinel, metaSentinel, stopErrSentinel} {
		assert.NotContains(t, captured, sentinel)
	}
	// 认得出的事件、但没有对应会话:身份取 Go 类型名,由类型系统给出,天然安全。
	unknownLogs := logs.FilterMessage("remote.handleEvent: event for unknown session dropped").All()
	require.Len(t, unknownLogs, 1)
	assert.Equal(t, "agentruntime.ToolCall", unknownLogs[0].ContextMap()["eventType"])

	// 坏载荷现在挡在转换这一步,而补齐循环把转换错误原样 zap.Error 出去 —— 上面
	// 那圈 sentinel 断言覆盖的正是这条:错误文本里不得夹带任何载荷。
	rejected := logs.FilterMessage("remote runtime: replay skipped unknown Protobuf notification").All()
	require.Len(t, rejected, 1)
	assert.NotEmpty(t, rejected[0].ContextMap()["error"], "转换失败必须留下可诊断的错误")
	resultLogs := logs.FilterMessage("remote.handleRunResultDone: session ended").All()
	require.Len(t, resultLogs, 1)
	assert.Equal(t, int64(len(stopErrSentinel)), resultLogs[0].ContextMap()["stopErrBytes"])
}

func observedRemoteLogText(logs *observer.ObservedLogs) string {
	var out strings.Builder
	for _, entry := range logs.All() {
		_, _ = fmt.Fprintf(&out, "%s %v\n", entry.Message, entry.ContextMap())
	}
	return out.String()
}

// ── Steer ───────────────────────────────────────────────────────────────────

func TestSteer_Success(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(9)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 9,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp, ok := params.(wire.SteerParams)
			require.True(t, ok)
			assert.Equal(t, convOf(9), sp.ConversationID)
			assert.Equal(t, "q-1", sp.QueuedID)
			assert.Equal(t, "stop", sp.Text)
			return nil
		})
	require.NoError(t, steerErr(rt.Steer(context.Background(), 9, agentruntime.SteerRequest{QueuedID: "q-1", Text: "stop"})))
}

// Given agentred 逐条说这条插话撤不撤得掉(codex / pi 已经送进 CLI 的撤不回来),
// When 插话收下, Then 回执照它说的答。
func TestSteer_CancellableFollowsTheAnswerForThatMessage(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(9)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "codex"}},
		SessionID: 9,
	})
	require.NoError(t, err)

	for id, want := range map[string]bool{"q-held": true, "q-sent": false} {
		cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
				*(result.(*wire.SteerResult)) = wire.SteerResult{QueuedID: id, Cancellable: want}
				return nil
			})
		receipt, err := rt.Steer(context.Background(), 9, agentruntime.SteerRequest{QueuedID: id, Text: "x"})
		require.NoError(t, err)
		assert.Equal(t, want, receipt.Cancellable, id)
	}
}

// queueOnlyRT 是不能插入当前轮的后端（ACP）在本机登记的那一份。
type queueOnlyRT struct{ agentruntime.Runtime }

func (queueOnlyRT) DeliveryProfile(int64) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn, agentruntime.DeliverNow}}
}

// startRemoteTurn 在 conversation 9 上开一轮，之后的插话都有在跑的一轮。
func startRemoteTurn(t *testing.T, cli *mock_agentruntime.MockDaemonClientPort, rt *Runtime, bt engine_profile_entity.BackendType) (<-chan agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(9)}
			return nil
		})
	events, result, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: string(bt)}},
		SessionID: 9,
	})
	require.NoError(t, err)
	return events, result
}

// Given 一条点名了送达方式、带图片的消息，When 发给远端会话，
// Then 方式与图片原样到执行端，回执就是执行端的那一份：采用的方式与请求的不同也照实说。
func TestSteer_GivenModeAndImages_ThenTheFarEndGetsThemAndItsReceiptComesBack(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	startRemoteTurn(t, cli, rt, engine_profile_entity.TypeACP)
	content := []blocks.ContentBlock{&blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1, 2}}}}

	cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			sent := params.(wire.SteerParams)
			assert.Equal(t, agentruntime.DeliverInsert, sent.Mode)
			assert.False(t, sent.ChangeMode)
			decoded, err := blocks.DecodeAll(sent.UserBlocks)
			require.NoError(t, err)
			assert.Equal(t, []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, content[1]}, decoded)
			*(result.(*wire.SteerResult)) = wire.SteerResult{
				QueuedID: "q", Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true,
			}
			return nil
		})
	receipt, err := rt.Steer(context.Background(), 9, agentruntime.SteerRequest{QueuedID: "q", Text: "看图", Blocks: content, Mode: agentruntime.DeliverInsert})
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{
		Mode: agentruntime.DeliverAfterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true,
	}, receipt)
}

// Given 远端会话上排着一条，When 改它的送达方式，Then 执行端收到的是改方式而不是新消息，
// 回执是它的新回执。
func TestChangeSteerMode_GivenAQueuedMessage_ThenTheFarEndChangesIt(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	startRemoteTurn(t, cli, rt, engine_profile_entity.TypeClaudeCode)
	cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			assert.Equal(t, wire.SteerParams{ConversationID: convOf(9), QueuedID: "q", Mode: agentruntime.DeliverNow, ChangeMode: true}, params)
			*(result.(*wire.SteerResult)) = wire.SteerResult{QueuedID: "q", Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}
			return nil
		})
	receipt, err := rt.ChangeSteerMode(context.Background(), 9, "q", agentruntime.DeliverNow)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: agentruntime.DeliverNow, State: agentruntime.SteerWaitingStep}, receipt)

	_, err = rt.ChangeSteerMode(context.Background(), 404, "q", agentruntime.DeliverNow)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// Given 执行端以某个原因拒绝，When 插话、改方式或撤回，Then 本端拿到的是同一个原因。
func TestSteerFamily_GivenTheFarEndRefuses_ThenTheReasonKeepsItsIdentity(t *testing.T) {
	for _, want := range []error{agentruntime.ErrNoActiveTurn, agentruntime.ErrSteerNotFound, agentruntime.ErrUnsupported} {
		_, cli, _, rt := setupRemote(t)
		startRemoteTurn(t, cli, rt, engine_profile_entity.TypeClaudeCode)
		cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).Return(wire.ToRPCError(want)).Times(2)
		cli.EXPECT().Call(gomock.Any(), wire.MethodCancelSteer, gomock.Any(), gomock.Any()).Return(wire.ToRPCError(want))

		_, err := rt.Steer(context.Background(), 9, agentruntime.SteerRequest{QueuedID: "q", Text: "x", Mode: agentruntime.DeliverNow})
		assert.ErrorIs(t, err, want)
		_, err = rt.ChangeSteerMode(context.Background(), 9, "q", agentruntime.DeliverInsert)
		assert.ErrorIs(t, err, want)
		_, err = rt.CancelSteer(context.Background(), 9, "q")
		assert.ErrorIs(t, err, want)
	}
}

// Given 执行端对这条会话的答法与它对这个后端的通常答法不同，
// When 按会话问过之后，Then 本端照这条会话的答；没问过的会话按那台设备的通常答法，连那也没问过
// 时按本机登记的同一个后端。
func TestDeliveryProfile_MirrorsTheFarEndPerSession(t *testing.T) {
	const bt = engine_profile_entity.TypeACP
	t.Cleanup(agentruntime.SwapRuntimeForTest(bt, queueOnlyRT{}))
	_, cli, _, rt := setupRemote(t)
	startRemoteTurn(t, cli, rt, bt)
	assert.Equal(t, queueOnlyRT{}.DeliveryProfile(0), rt.DeliveryProfile(9))

	usual := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverAfterTurn}}
	perSession := agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow},
		NowKeepsCommands: true, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
	answer := func(want wire.CapabilitiesParams, delivery agentruntime.DeliveryProfile, err error) {
		cli.EXPECT().Call(gomock.Any(), wire.MethodCapabilities, want, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
				*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Delivery: delivery}
				return err
			})
	}
	answer(wire.CapabilitiesParams{BackendType: string(bt)}, usual, nil)
	require.NoError(t, rt.Prefetch(context.Background(), bt))
	assert.Equal(t, usual, rt.DeliveryProfile(9))

	answer(wire.CapabilitiesParams{BackendType: string(bt), ConversationID: convOf(9)}, perSession, nil)
	got, err := rt.SessionDeliveryProfile(context.Background(), 9, bt)
	require.NoError(t, err)
	assert.Equal(t, perSession, got)
	assert.Equal(t, perSession, rt.DeliveryProfile(9))

	answer(wire.CapabilitiesParams{BackendType: string(bt), ConversationID: convOf(9)}, agentruntime.DeliveryProfile{}, errors.New("gone"))
	got, err = rt.SessionDeliveryProfile(context.Background(), 9, bt)
	require.Error(t, err)
	assert.Equal(t, perSession, got, "问不到时仍用上一次的答法")
}

// Given 远端引擎为排着的消息自己开了一轮，之后这一轮被「立即」截断，
// When 开轮帧与终态帧到达，Then 本端的自主轮带着那几条消息，结果说得出它是被截断的。
func TestAutonomousTurn_GivenQueuedMessagesAndPreemption_ThenBothReachTheHost(t *testing.T) {
	_, _, capture, rt := setupRemote(t)
	turns := rt.AutonomousTurns(9)
	queued := []agentruntime.ConsumedSteer{{
		QueuedID: "q", Text: "看图", SourcePeer: "sha256:web",
		Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}}},
	}}
	capture.deliver(t, wire.NotifyAutonomousTurnStarted, wire.AutonomousTurnStartedFrame{ConversationID: convOf(9), Trigger: "queued_message", Queued: queued})
	at := <-turns
	assert.Equal(t, queued, at.Queued)

	capture.deliver(t, wire.NotifyAutonomousTurnDone, wire.RunResultDoneFrame{ConversationID: convOf(9), Preempted: true})
	for range at.Events {
	}
	assert.True(t, at.Result.Preempted)
	assert.NoError(t, at.Result.StopErr)
}

// Given 远端一轮被「立即」截断，When 终态帧到达，Then 本端知道它被中途截断、且没有出错。
func TestRunResultDone_GivenPreempted_ThenTheHostKnowsTheTurnWasCut(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	events, result := startRemoteTurn(t, cli, rt, engine_profile_entity.TypeClaudeCode)
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convOf(9), Preempted: true})
	for range events {
	}
	assert.True(t, result.Preempted)
	assert.NoError(t, result.StopErr)
}

func TestSteer_NoSession_ErrNoActiveTurn(t *testing.T) {
	_, _, _, rt := setupRemote(t)
	err := steerErr(rt.Steer(context.Background(), 1, agentruntime.SteerRequest{QueuedID: "", Text: "x"}))
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestSteer_ServerSentinel_Rehydrates(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(3)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 3,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodSteer, gomock.Any(), gomock.Any()).
		Return(&rpcerror.Error{Code: wire.ErrCodeUnsupported, Message: "no"})
	err = steerErr(rt.Steer(context.Background(), 3, agentruntime.SteerRequest{QueuedID: "", Text: "x"}))
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
}

// ── CancelSteer / DrainPending / Abort / SetPermissionMode ─────────────────

func TestCancelSteer_HappyAndSentinel(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(1)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 1,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodCancelSteer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.CancelSteerResult)) = wire.CancelSteerResult{Removed: []string{"a"}}
			return nil
		})
	removed, err := rt.CancelSteer(context.Background(), 1, "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, removed)

	cli.EXPECT().Call(gomock.Any(), wire.MethodCancelSteer, gomock.Any(), gomock.Any()).
		Return(&rpcerror.Error{Code: wire.ErrCodeSteerNotFound})
	_, err = rt.CancelSteer(context.Background(), 1, "ghost")
	assert.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
}

// Given 与 agentred 断开之后本机不再登记这条会话, When 用户处理一条「未发送」的消息,
// Then 撤回照样送到 agentred:那边的一轮可能还在跑、那条还排着,本机替它答「没有可撤的」,用户
// 重发之后 AI 就会处理两遍。
func TestCancelSteer_GivenNoLocalSession_ThenAgentredDecides(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodCancelSteer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			assert.Equal(t, convOf(9), params.(wire.CancelSteerParams).ConversationID)
			*(result.(*wire.CancelSteerResult)) = wire.CancelSteerResult{Removed: []string{"q"}}
			return nil
		})
	removed, err := rt.CancelSteer(context.Background(), 9, "q")
	require.NoError(t, err)
	assert.Equal(t, []string{"q"}, removed)
}

// Given 会话在 agentred 上执行, When 桌面端的一轮收尾, Then 桌面端拿不到「取走残留
// 插话」这一能力:残留由 agentred 自己按原顺序开下一轮送出(spec 2026-11-25 Design 10),
// 桌面端再取一次就是把同一条插话送两遍。chat_svc 只在 runner 实现 SteerDrainer 时补发,
// 所以「远端不实现它」就是「桌面端不替 agentred 会话补发」的全部。本机会话不受影响。
func TestRuntime_GivenAgentredReplaysLeftoverSteers_ThenTheRemoteRuntimeIsNotASteerDrainer(t *testing.T) {
	var rt agentruntime.Runtime = &Runtime{}
	_, drains := rt.(agentruntime.SteerDrainer)
	assert.False(t, drains, "the desktop must not drain steers of a turn agentred executes")
}

func TestAbort_SuccessAndNoSession(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(4)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 4,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort, gomock.Any(), gomock.Any()).
		Return(nil)
	_, err = rt.Abort(context.Background(), 4, 0)
	require.NoError(t, err)

	// Unknown session
	_, err = rt.Abort(context.Background(), 999, 0)
	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

// TestAbort_PassesTurnTokenAndReturnsInterruptedTurnKind 钉死决策 1 的远端链路:
// remote.Runtime.Abort 把调用方的 turnToken 原样透传到 wire.AbortParams,并把 daemon
// 返回的 wire.AbortResult.TurnKind 带回给调用方(AbortOutcome.TurnKind)—— spec 测试接缝
// 「remote wire + daemon handler:AbortParams 携带 token,daemon 侧透传并返回轮类型」。
func TestAbort_PassesTurnTokenAndReturnsInterruptedTurnKind(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(4)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 4,
	})
	require.NoError(t, err)

	// 断言 AbortParams 携带 turnToken=42,并让 daemon 应答一个具体的被中断轮类型。
	cli.EXPECT().Call(gomock.Any(), wire.MethodAbort,
		gomock.Eq(wire.AbortParams{ConversationID: convOf(4), TurnToken: 42}), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.AbortResult)) = wire.AbortResult{TurnKind: agentruntime.TurnKindAutonomous}
			return nil
		})
	outcome, err := rt.Abort(context.Background(), 4, 42)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindAutonomous, outcome.TurnKind)
}

func TestStopBackgroundTask_SuccessAndNoSession(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(4)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 4,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodStopBackgroundTask, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp := params.(wire.StopBackgroundTaskParams)
			assert.Equal(t, convOf(4), sp.ConversationID)
			assert.Equal(t, "b0n82mqaj", sp.TaskID)
			return nil
		})
	require.NoError(t, rt.StopBackgroundTask(context.Background(), 4, "b0n82mqaj"))
}

// 规格 2026-12-01「什么时候处理」→ 点「停止」而 agent 已经不在时:桌面端这一轮早已结束(本机
// 不再登记这条会话),停止也要送到 agentred —— 后台任务活过轮次,agent 不在时只有 agentred 能
// 按 task_id 找到它的卡并收尾。agentred 的回答原样交回。
func TestStopBackgroundTask_GivenTheDesktopTurnEnded_ThenTheStopStillReachesAgentred(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodStopBackgroundTask, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp := params.(wire.StopBackgroundTaskParams)
			assert.Equal(t, convOf(999), sp.ConversationID)
			assert.Equal(t, "b0n82mqaj", sp.TaskID)
			return &rpcerror.Error{Code: wire.ErrCodeNoActiveTurn, Message: "no active turn"}
		})

	err := rt.StopBackgroundTask(context.Background(), 999, "b0n82mqaj")

	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn, "agentred 说 agent 已不在:原样交回")
}

func TestStopBackgroundTask_GivenNoConversationIdentity_ThenNoActiveTurnWithoutRPC(t *testing.T) {
	ctrl := gomock.NewController(t)
	cli := mock_agentruntime.NewMockDaemonClientPort(ctrl)
	cli.EXPECT().Handle(gomock.Any(), gomock.Any()).AnyTimes()
	cli.EXPECT().Closed().Return(nil).AnyTimes()
	// 从没在 agentred 上跑过的会话没有对话身份,agentred 上也就没有它的任务:不发 RPC。
	rt := New(protorpctest.WrapConnection(cli), WithConversationIDResolver(func(int64) string { return "" }))

	err := rt.StopBackgroundTask(context.Background(), 999, "b0n82mqaj")

	assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
}

func TestSetPermissionMode_Success(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(6)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 6,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodSetPermissionMode, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp := params.(wire.SetPermissionModeParams)
			assert.Equal(t, "plan", sp.Mode)
			return nil
		})
	require.NoError(t, rt.SetPermissionMode(context.Background(), 6, "plan"))
}

func TestSubmitAnswer_Success(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(8)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 8,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodSubmitAnswer, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp := params.(wire.SubmitAnswerParams)
			assert.Equal(t, "r-1", sp.RequestID)
			assert.True(t, sp.Skipped)
			return nil
		})
	require.NoError(t, rt.SubmitAnswer(context.Background(), 8, "r-1", nil, nil, true))
}

func TestSubmitToolPermission_Success(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(10)}
			return nil
		})
	_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
			},
		},
		SessionID: 10,
	})
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodSubmitToolPermission, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, _ any) error {
			sp := params.(wire.SubmitToolPermissionParams)
			assert.True(t, sp.Allow)
			assert.True(t, sp.AlwaysAllowSession)
			return nil
		})
	require.NoError(t, rt.SubmitToolPermission(context.Background(), 10, "p-1", true, true, ""))
}

func TestSubmitControls_GivenAlreadyHandledResult_WhenSubmitted_ThenReturnsWaiterNotFound(t *testing.T) {
	tests := []struct {
		name   string
		method string
		drive  func(*Runtime) error
	}{
		{
			name:   "answer",
			method: wire.MethodSubmitAnswer,
			drive: func(rt *Runtime) error {
				return rt.SubmitAnswer(context.Background(), 18, "r-1", nil, nil, true)
			},
		},
		{
			name:   "tool permission",
			method: wire.MethodSubmitToolPermission,
			drive: func(rt *Runtime) error {
				return rt.SubmitToolPermission(context.Background(), 18, "p-1", true, false, "")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, cli, _, rt := setupRemote(t)
			cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
					*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: convOf(18)}
					return nil
				})
			_, _, err := rt.Run(context.Background(), agentruntime.RunRequest{
				Backend: &engine_profile_entity.Backend{
					EngineProfile: engine_profile_entity.EngineProfile{
						Type: "claudecode",
					},
				},
				SessionID: 18,
			})
			require.NoError(t, err)

			cli.EXPECT().Call(gomock.Any(), tc.method, gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
					return json.Unmarshal([]byte(`{"alreadyHandled":true}`), result)
				})
			err = tc.drive(rt)
			assert.ErrorIs(t, err, agentruntime.ErrWaiterNotFound)
		})
	}
}

// ── R12 桌面侧:对端 origin 传播 ─────────────────────────────────────────────

const (
	peerSid int64 = 77 // 对端 A 发起的会话
	ownSid  int64 = 78 // 本客户端自己的会话(origin 空)
)

func strptr(s string) *string { return &s }

// peerOriginRig 造一台已登录 daemon 的连接并完成一次账号级补齐:清单交回两条运行中的
// 会话 —— 对端 A 发起(origin "peer-A")与本地自己的(origin 空),两者都被接管进 tracked。
func peerOriginRig(t *testing.T) (*fakeConn, *Runtime) {
	t.Helper()
	conn := newFakeConn()
	conn.script(func(method string, params, result any) error {
		switch method {
		case wire.MethodSessionList:
			*(result.(*wire.SessionListResult)) = wire.SessionListResult{Sessions: []wire.SessionSummary{
				{ConversationID: convOf(peerSid), PeerFingerprint: "peer-A",
					LifecycleState: wire.SessionLifecycleRunning},
				{ConversationID: convOf(ownSid), LifecycleState: wire.SessionLifecycleRunning},
			}}
		case wire.MethodSessionAttach:
			p := params.(wire.SessionAttachParams)
			*(result.(*wire.SessionAttachResult)) = wire.SessionAttachResult{
				ConversationID: p.ConversationID,
				LifecycleState: wire.SessionLifecycleRunning,
			}
		case wire.MethodSessionPull:
			p := params.(wire.SessionPullParams)
			*(result.(*wire.SessionPullResult)) = wire.SessionPullResult{Cursor: p.Cursor}
		case wire.MethodSessionPendingWaiters:
			*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{}
		}
		return nil
	})
	rt, _, _ := newRestartRuntime(t, conn, 0)
	live, err := rt.CatchUpSessions(context.Background(), []int64{peerSid, ownSid})
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{peerSid, ownSid}, live)
	return conn, rt
}

// peerFingerprintOf 从一条控制请求参数里抽出 PeerFingerprint。
func peerFingerprintOf(t *testing.T, method string, params any) devicefp.Initiator {
	t.Helper()
	switch p := params.(type) {
	case wire.SteerParams:
		return p.PeerFingerprint
	case wire.CancelSteerParams:
		return p.PeerFingerprint
	case wire.AbortParams:
		return p.PeerFingerprint
	case wire.StopBackgroundTaskParams:
		return p.PeerFingerprint
	case wire.SetPermissionModeParams:
		return p.PeerFingerprint
	case wire.SubmitAnswerParams:
		return p.PeerFingerprint
	case wire.SubmitToolPermissionParams:
		return p.PeerFingerprint
	case wire.GoalParams:
		return p.PeerFingerprint
	default:
		t.Fatalf("unexpected control params type %T for %s", params, method)
		return ""
	}
}

// Given 已登录 daemon 上同账号客户端要操作另一对端发起的会话,When 桌面端提交一条控制
// 请求,Then 请求把清单里学到的 PeerFingerprint 原样带过去 —— daemon 据此解析到发起对端
// (R12);本客户端自己的会话(origin 空)则省略该字段。
func TestControlRequests_CarryPeerOrigin(t *testing.T) {
	conn, rt := peerOriginRig(t)

	// 每条控制请求都驱动一次,并在 wire 参数里核对 origin。
	drive := []struct {
		name   string
		drive  func() error
		method string
	}{
		{"Steer", func() error {
			return steerErr(rt.Steer(context.Background(), peerSid, agentruntime.SteerRequest{QueuedID: "q-1", Text: "stop"}))
		}, wire.MethodSteer},
		{"CancelSteer", func() error { _, err := rt.CancelSteer(context.Background(), peerSid, "q-1"); return err }, wire.MethodCancelSteer},
		{"Abort", func() error { _, err := rt.Abort(context.Background(), peerSid, 0); return err }, wire.MethodAbort},
		{"StopBackgroundTask", func() error { return rt.StopBackgroundTask(context.Background(), peerSid, "t-1") }, wire.MethodStopBackgroundTask},
		{"SetPermissionMode", func() error { return rt.SetPermissionMode(context.Background(), peerSid, "plan") }, wire.MethodSetPermissionMode},
		{"SubmitAnswer", func() error { return rt.SubmitAnswer(context.Background(), peerSid, "r-1", nil, nil, true) }, wire.MethodSubmitAnswer},
		{"SubmitToolPermission", func() error { return rt.SubmitToolPermission(context.Background(), peerSid, "p-1", true, false, "") }, wire.MethodSubmitToolPermission},
		{"SetGoal", func() error {
			_, err := rt.SetGoal(context.Background(), agentruntime.GoalRequest{SessionID: peerSid, Objective: strptr("x")})
			return err
		}, wire.MethodSetGoal},
	}
	for _, tc := range drive {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, tc.drive())
			calls := conn.methodCalls(tc.method)
			require.Len(t, calls, 1, "%s 应恰好发一次 RPC", tc.method)
			assert.Equal(t, devicefp.Initiator("peer-A"), peerFingerprintOf(t, tc.method, calls[0].Params),
				"%s 必须把对端 origin 带进请求", tc.method)
		})
	}

	// 本地自己的会话:origin 空 → 省略该字段。
	require.NoError(t, steerErr(rt.Steer(context.Background(), ownSid, agentruntime.SteerRequest{QueuedID: "q-2", Text: "go"})))
	steers := conn.methodCalls(wire.MethodSteer)
	require.Len(t, steers, 2)
	assert.Empty(t, steers[1].Params.(wire.SteerParams).PeerFingerprint)
}

// ── Capabilities ────────────────────────────────────────────────────────────

func TestCapabilities_DefaultBeforePrefetch(t *testing.T) {
	_, _, _, rt := setupRemote(t)
	caps := rt.Capabilities()
	// Default placeholder: must at minimum expose CapSteer + CapAbort + CapAnswerUserAsk
	// so chat_svc UI gating doesn't false-flag a fresh, unprefetched runtime.
	assert.True(t, caps.Has(capability.CapSteer))
	assert.True(t, caps.Has(capability.CapAbort))
	assert.True(t, caps.Has(capability.CapAnswerUserAsk))
	// claudecode/codex(daemon 最常见 backend)都声明 CapSkills;占位矩阵对齐它们,
	// 这样 Prefetch 失败兜底时也不会误判远端不支持技能(enabledPluginsForTurn 不被吞)。
	assert.True(t, caps.Has(capability.CapSkills))
}

func TestPrefetch_CachesAndCapabilitiesReturnsIt(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	wantCaps := capability.Capabilities{
		Set: map[capability.Capability]bool{
			capability.CapSteer:               true,
			capability.CapCancelSteer:         true,
			capability.CapDrainSteer:          true,
			capability.CapAbort:               true,
			capability.CapAnswerUserAsk:       true,
			capability.CapToolPermission:      true,
			capability.CapSetPermission:       true,
			capability.CapForkSession:         true,
			capability.CapReportContextWindow: true,
		},
		PermissionModeMeta: capability.PermissionModeMeta{
			AllowedModes: []string{"default", "plan"},
			DefaultMode:  "default",
		},
	}
	cli.EXPECT().Call(gomock.Any(), wire.MethodCapabilities, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			cp := params.(wire.CapabilitiesParams)
			assert.Equal(t, "claudecode", cp.BackendType)
			*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Capabilities: wantCaps}
			return nil
		})
	require.NoError(t, rt.Prefetch(context.Background(), engine_profile_entity.TypeClaudeCode))

	caps := rt.Capabilities()
	assert.Equal(t, wantCaps, caps)

	// Second Prefetch with same backend type must hit cache → no extra RPC.
	require.NoError(t, rt.Prefetch(context.Background(), engine_profile_entity.TypeClaudeCode))
}

// CachedCapabilities 只回答「这个后端类型的能力矩阵已经缓存了吗」：没有缓存就是 (空, false)，
// 不返占位矩阵、不拨号；缓存按后端类型分开，不被同设备上别的类型串味。
func TestCachedCapabilities_OnlyAfterPrefetchAndPerBackendType(t *testing.T) {
	_, cli, _, rt := setupRemote(t)

	_, ok := rt.CachedCapabilities(engine_profile_entity.TypeClaudeCode)
	assert.False(t, ok, "未 Prefetch：不是占位矩阵，而是未知")

	cli.EXPECT().Call(gomock.Any(), wire.MethodCapabilities, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ any, result any) error {
			*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Capabilities: capability.Capabilities{
				Set: map[capability.Capability]bool{capability.CapMemory: true},
			}}
			return nil
		})
	require.NoError(t, rt.Prefetch(context.Background(), engine_profile_entity.TypeClaudeCode))

	caps, ok := rt.CachedCapabilities(engine_profile_entity.TypeClaudeCode)
	require.True(t, ok)
	assert.True(t, caps.Has(capability.CapMemory))

	_, ok = rt.CachedCapabilities(engine_profile_entity.TypeCodex)
	assert.False(t, ok, "别的后端类型没缓存")
}

// TestRun_LaunchPermissionMode_PassThrough 钉死 RunAck.LaunchPermissionMode
// 在 remote 客户端被同步写入 RunResult.LaunchPermissionMode —— chat_svc 依赖
// 这条线在主进程侧持久化 session.PermissionModeAtLaunch(daemon 进程不
// bootstrap chat_repo,不能直接写库)。
func TestRun_LaunchPermissionMode_PassThrough(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{
				ConversationID:       rp.ConversationID,
				LaunchPermissionMode: "bypassPermissions",
			}
			return nil
		})

	_, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 77,
		UserText:  "go",
	})
	require.NoError(t, err)
	assert.Equal(t, "bypassPermissions", runResult.LaunchPermissionMode)
}

// TestWatchClose_InjectsStopErrAndClosesEvents 模拟 daemon 进程崩 / 网络断:
// client.Closed() 触发后,所有在飞 session 的 events channel 必须被关闭,
// RunResult.StopErr 必须 = ErrDaemonDisconnected,这样 chat_svc.runTurn 才能
// 跳出 `for ev := range events` 走 StreamError 通路解锁前端「生成中」状态。
func TestWatchClose_InjectsStopErrAndClosesEvents(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	cli := mock_agentruntime.NewMockDaemonClientPort(ctrl)
	capture := newHandlerCapture()
	cli.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(
		func(method string, fn func(context.Context, json.RawMessage) (any, error)) {
			capture.record(method, fn)
		}).AnyTimes()
	closeCh := make(chan struct{})
	cli.EXPECT().Closed().Return((<-chan struct{})(closeCh)).AnyTimes()
	rt := New(protorpctest.WrapConnection(cli), WithConversationIDResolver(convOf))

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID}
			return nil
		})

	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "claudecode",
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 99,
		UserText:  "hi",
	})
	require.NoError(t, err)

	// 模拟 daemon 断连。
	close(closeCh)

	// events 必须在合理时限内关闭。
	select {
	case _, ok := <-events:
		assert.False(t, ok, "events should be closed after daemon disconnect")
	case <-time.After(time.Second):
		t.Fatal("events channel not closed after daemon disconnect")
	}
	assert.ErrorIs(t, runResult.StopErr, ErrDaemonDisconnected)
}

// TestBuildRunParams_ForwardsMCPServers 钉死 buildRunParams 把 RunRequest.MCPServers
// 透传到 wire.RunParams，且 JSON round-trip 保留该字段（含 Headers map）。
// 修复 Edit 1–3 之前此测试会 FAIL（params.MCPServers 为 nil / 字段不存在）。
func TestBuildRunParams_ForwardsMCPServers(t *testing.T) {
	specs := []agentruntime.MCPServerSpec{{
		Name:    "group",
		URL:     "http://127.0.0.1:1/mcp/group/",
		Headers: map[string]string{"Authorization": "Bearer t"},
		Tools:   []string{"group_send"},
	}}
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:    &engine_profile_entity.Backend{},
		SessionID:  9,
		MCPServers: specs,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if len(params.MCPServers) != 1 || params.MCPServers[0].Name != "group" || params.MCPServers[0].Tools[0] != "group_send" {
		t.Fatalf("buildRunParams dropped MCPServers: %+v", params.MCPServers)
	}

	// wire JSON round-trip preserves the field.
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out wire.RunParams
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.MCPServers) != 1 || out.MCPServers[0].Headers["Authorization"] != "Bearer t" {
		t.Fatalf("MCPServers not preserved across wire JSON: %+v", out.MCPServers)
	}
}

// TestBuildRunParams_ForwardsEngineProfile 钉死「开一轮的请求带引擎配置」（spec 2026-11-25）：
// chat_svc 交来的这一轮钉在哪份引擎配置上，必须随 wire 过线 —— 漏传则执行端只看得到旧的
// backend 那一格。
func TestBuildRunParams_ForwardsEngineProfile(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: "codex",
			},
		},
		SessionID:       9,
		EngineProfileID: 31,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.EngineProfileID != 31 {
		t.Fatalf("buildRunParams dropped EngineProfileID: %+v", params)
	}
}

// TestBuildRunParams_ForwardsFreshSession 钉死挂账修复(2026-08-11)的映射:chat_svc 在
// 本地 sess.ProviderSessionID 为空时置 RunRequest.FreshSession=true,必须随 wire 过线到
// daemon —— 漏传则 daemon 拿落库旧 id 续话,regenerate / provider 会话失效恢复又变回坏路径。
func TestBuildRunParams_ForwardsFreshSession(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:      &engine_profile_entity.Backend{},
		SessionID:    9,
		FreshSession: true,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if !params.FreshSession {
		t.Fatalf("buildRunParams dropped FreshSession: %+v", params)
	}

	// wire JSON round-trip preserves the field.
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out wire.RunParams
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.FreshSession {
		t.Fatalf("FreshSession not preserved across wire JSON: %+v", out)
	}
}

// TestBuildRunParams_ForwardsReasoningEffort 钉死本轮有效思考力度作为**独立 run 参数**
// 过线(spec 2026-09-01 决策 4):浏览器端派发时 backend 负载只有一个 {type} 空壳,力度
// 若只塞在负载里,那条路径上恒为空。桌面端这一侧交给 runtime 的 Backend 已是本轮合成过
// 的副本,所以这里直接取它那一格。
func TestBuildRunParams_ForwardsReasoningEffort(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ReasoningEffort: "xhigh",
			},
		},
		SessionID: 9,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.ReasoningEffort != "xhigh" {
		t.Fatalf("buildRunParams dropped ReasoningEffort: %+v", params)
	}

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out wire.RunParams
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.ReasoningEffort != "xhigh" {
		t.Fatalf("ReasoningEffort not preserved across wire JSON: %+v", out)
	}
}

// TestBuildRunParams_OmitsReasoningEffortWithoutBackendValue 空档是「跟随后端配置」
// 合成后仍然为空的那一格:线上必须缺席(omitempty),新 agentred 才能按硬不变量 6 回落
// backend 负载,而不是把缺省读成「用户选了默认档」。
func TestBuildRunParams_OmitsReasoningEffortWithoutBackendValue(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{},
		SessionID: 9,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "reasoningEffort") {
		t.Fatalf("空档必须缺席线上帧: %s", raw)
	}
}

// TestBuildRunParams_CarriesDesktopCtlCredentials 钉死远端一轮把桌面端签的会话级
// agrctl token 与它绑定的桌面会话 id 带上 runtime.run(spec 2026-09-22「桌面端派发到
// agentred 的会话」):agentred 的 ctl 代理要凭它把调用转回桌面端,且据它判定会话归
// 桌面端所有。取值必须来自 RunRequest.CtlCredentials() —— 与本地 CLI 注入同一个来源。
func TestBuildRunParams_CarriesDesktopCtlCredentials(t *testing.T) {
	t.Cleanup(func() { agentruntime.RegisterCtlCredentialSource(nil) })
	agentruntime.RegisterCtlCredentialSource(func(agentID, sessionID int64) agentruntime.CtlCredentials {
		if agentID != 3 || sessionID != 9 {
			t.Fatalf("credential source asked for (%d,%d), want (3,9)", agentID, sessionID)
		}
		return agentruntime.CtlCredentials{Endpoint: "http://127.0.0.1:1/ctl", Token: "ctl-session-token"} //nolint:gosec // G101: credential-shaped fixture for the injection test.
	})

	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{}, AgentID: 3, SessionID: 9,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	pb, err := protowire.RunRequestToProto(params)
	if err != nil {
		t.Fatalf("RunRequestToProto: %v", err)
	}
	if pb.GetDesktopCtlToken() != "ctl-session-token" || pb.GetDesktopSessionId() != 9 {
		t.Fatalf("runtime.run dropped desktop ctl credentials: token=%q session=%d", pb.GetDesktopCtlToken(), pb.GetDesktopSessionId())
	}
}

// TestBuildRunParams_OmitsDesktopCtlCredentialsWithoutSource 没有签发来源(或签不出)
// 时两格成对缺席:空 token 配一个非零会话 id 会让 agentred 误判会话归属。
func TestBuildRunParams_OmitsDesktopCtlCredentialsWithoutSource(t *testing.T) {
	agentruntime.RegisterCtlCredentialSource(nil)
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{}, AgentID: 3, SessionID: 9,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.DesktopCtlToken != "" || params.DesktopSessionID != 0 {
		t.Fatalf("no credential source must leave both fields empty: %+v", params)
	}
}

// TestBuildRunParams_ForwardsEnabledPlugins 钉死 buildRunParams 把
// RunRequest.EnabledPlugins 透传到 wire.RunParams，且 JSON round-trip 保留该字段。
func TestBuildRunParams_ForwardsEnabledPlugins(t *testing.T) {
	plugins := map[string]bool{
		"browser@openai-bundled":     true,
		"superpowers@openai-curated": false,
	}
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:        &engine_profile_entity.Backend{},
		SessionID:      9,
		EnabledPlugins: plugins,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if len(params.EnabledPlugins) != 2 || !params.EnabledPlugins["browser@openai-bundled"] || params.EnabledPlugins["superpowers@openai-curated"] {
		t.Fatalf("buildRunParams dropped EnabledPlugins: %+v", params.EnabledPlugins)
	}

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out wire.RunParams
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.EnabledPlugins) != 2 || !out.EnabledPlugins["browser@openai-bundled"] || out.EnabledPlugins["superpowers@openai-curated"] {
		t.Fatalf("EnabledPlugins not preserved across wire JSON: %+v", out.EnabledPlugins)
	}
}

// Given RunRequest.UIEnabled 分别为 true 与 false，
// When buildRunParams 构造远端运行参数并经 Protobuf 往返，
// Then wire.RunParams.UIEnabled 与 RuntimeRunRequest.ui_enabled 均显式保留对应布尔值。
func TestBuildRunParams_ForwardsUIEnabled(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
			Backend:   &engine_profile_entity.Backend{},
			SessionID: 9,
			UIEnabled: enabled,
		})
		if err != nil {
			t.Fatalf("buildRunParams(UIEnabled=%v): %v", enabled, err)
		}
		if params.UIEnabled == nil || *params.UIEnabled != enabled {
			t.Fatalf("buildRunParams(UIEnabled=%v) got UIEnabled=%v", enabled, params.UIEnabled)
		}
		pb, err := protowire.RunRequestToProto(params)
		if err != nil {
			t.Fatalf("RunRequestToProto(UIEnabled=%v): %v", enabled, err)
		}
		if pb.UiEnabled == nil || pb.GetUiEnabled() != enabled {
			t.Fatalf("protobuf ui_enabled mismatch for %v: %v", enabled, pb.UiEnabled)
		}
	}
}

// TestBuildRunParams_ForwardsLLMProviderKey 钉死决策 9 的 wire 契约:req.LLMProviderKey
// (会话 provider_key 优先的 effectiveProviderKey)必须随 buildRunParams 透传到
// wire.RunParams.LLMProviderKey,daemon 才能按它自解。
func TestBuildRunParams_ForwardsLLMProviderKey(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:        &engine_profile_entity.Backend{},
		SessionID:      9,
		LLMProviderKey: "session-key",
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.LLMProviderKey != "session-key" {
		t.Fatalf("buildRunParams dropped LLMProviderKey: %+v", params)
	}

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out wire.RunParams
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.LLMProviderKey != "session-key" {
		t.Fatalf("LLMProviderKey not preserved across wire JSON: %+v", out)
	}
}

// TestRun_SurfacesProviderFallbackKeyFromAck 钉死决策 9 信号回传的 remote 侧:daemon
// 在 ack.ProviderFallbackKey 回传被回退的会话 provider_key 时,remote runtime 必须把
// 它透进 RunResult,让 chat_svc 据此追加一条持久 notice(与本地 Q3 一致)。
func TestRun_SurfacesProviderFallbackKeyFromAck(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)
	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp := params.(wire.RunParams)
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderFallbackKey: "session-key"}
			return nil
		}).Times(1)

	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "x",
			},
		},
		SessionID: 42,
		UserText:  "hello",
	})
	require.NoError(t, err)
	require.NotNil(t, runResult)
	assert.Equal(t, "session-key", runResult.ProviderFallbackKey, "ack 的 ProviderFallbackKey 必须透进 RunResult")

	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{ConversationID: convOf(42)})
	_, ok := <-events
	assert.False(t, ok)
}

func TestGoal_DispatchesWireRPCsWithBackendMetadata(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	objective := "ship goal rpc"
	status := "active"
	budget := 123
	req := agentruntime.GoalRequest{
		SessionID:         42,
		AgentID:           7,
		ProviderSessionID: "thread-goal",
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				ID:   3,
				Type: string(engine_profile_entity.TypeCodex),
				Name: "codex",
			},
		},
		Cwd:         "/tmp/work",
		Objective:   &objective,
		Status:      &status,
		TokenBudget: &budget,
	}

	cli.EXPECT().Call(gomock.Any(), wire.MethodSetGoal, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			gp, ok := params.(wire.GoalParams)
			require.True(t, ok, "expected wire.GoalParams, got %T", params)
			assert.Equal(t, convOf(42), gp.ConversationID)
			assert.Equal(t, int64(7), gp.AgentID)
			assert.Equal(t, "thread-goal", gp.ProviderSessionID)
			assert.Equal(t, "/tmp/work", gp.Cwd)
			assert.Contains(t, string(gp.Backend), `"Name":"codex"`)
			assert.Contains(t, string(gp.Backend), `"Type":"codex"`)
			require.NotNil(t, gp.Objective)
			assert.Equal(t, "ship goal rpc", *gp.Objective)
			require.NotNil(t, gp.Status)
			assert.Equal(t, "active", *gp.Status)
			require.NotNil(t, gp.TokenBudget)
			assert.Equal(t, 123, *gp.TokenBudget)
			*(result.(*wire.GoalResult)) = wire.GoalResult{Goal: &agentruntime.Goal{ThreadID: "thread-goal", Objective: "ship goal rpc", Status: "active"}}
			return nil
		})
	goal, err := rt.SetGoal(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, goal)
	assert.Equal(t, "ship goal rpc", goal.Objective)

	cli.EXPECT().Call(gomock.Any(), wire.MethodGetGoal, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			gp, ok := params.(wire.GoalParams)
			require.True(t, ok, "expected wire.GoalParams, got %T", params)
			assert.Equal(t, "thread-goal", gp.ProviderSessionID)
			assert.Contains(t, string(gp.Backend), `"Name":"codex"`)
			assert.Contains(t, string(gp.Backend), `"Type":"codex"`)
			*(result.(*wire.GoalResult)) = wire.GoalResult{Goal: &agentruntime.Goal{ThreadID: "thread-goal", Objective: "ship goal rpc", Status: "active"}}
			return nil
		})
	_, err = rt.GetGoal(context.Background(), req)
	require.NoError(t, err)

	cli.EXPECT().Call(gomock.Any(), wire.MethodClearGoal, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			gp, ok := params.(wire.GoalParams)
			require.True(t, ok, "expected wire.GoalParams, got %T", params)
			assert.Equal(t, "thread-goal", gp.ProviderSessionID)
			assert.Contains(t, string(gp.Backend), `"Name":"codex"`)
			assert.Contains(t, string(gp.Backend), `"Type":"codex"`)
			*(result.(*wire.GoalClearResult)) = wire.GoalClearResult{Cleared: true}
			return nil
		})
	cleared, err := rt.ClearGoal(context.Background(), req)
	require.NoError(t, err)
	assert.True(t, cleared)
}

func TestRun_DirectForkTurnAcceptsChangedProviderSessionID(t *testing.T) {
	_, cli, capture, rt := setupRemote(t)

	cli.EXPECT().Call(gomock.Any(), wire.MethodRun, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			rp, ok := params.(wire.RunParams)
			require.True(t, ok, "expected wire.RunParams, got %T", params)
			assert.Equal(t, convOf(42), rp.ConversationID)
			// A direct (non-Pi) run carries the resumed identity in the ack...
			*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: rp.ConversationID, ProviderSessionID: "orig-session"}
			return nil
		}).Times(1)

	events, runResult, err := rt.Run(context.Background(), agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "cc",
			},
		},
		SessionID: 42,
		UserText:  "hello",
	})
	require.NoError(t, err)
	require.NotNil(t, runResult)
	assert.Equal(t, "orig-session", runResult.ProviderSessionID)

	// A claudecode fork (Regenerate) legitimately changes the provider session
	// identity during the turn: the ack carries the resumed session and the final
	// runResultDone carries the forked session. That final frame must still
	// finalize the run instead of being dropped as a stale generation.
	capture.deliver(t, wire.NotifyRunResultDone, wire.RunResultDoneFrame{
		ConversationID:    convOf(42),
		ProviderSessionID: "forked-session",
	})

	select {
	case _, ok := <-events:
		assert.False(t, ok, "events channel must close after runResultDone")
	case <-time.After(time.Second):
		t.Fatal("events channel never closed: fork runResultDone was dropped")
	}
	assert.Equal(t, "forked-session", runResult.ProviderSessionID)
}

// 派给 agentred 的一轮以桌面端解析出的上下文窗口为准,所以它要随请求过线。
func TestBuildRunParams_ForwardsTheContextWindowTheDesktopResolved(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{},
		SessionID: 9,
		Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "pk", ContextWindow: 600_000},
	})
	require.NoError(t, err)
	assert.Equal(t, 600_000, params.ContextWindow)
}

// TestBuildRunParams_ForwardsLLMModelKey 钉死决策 11 的 wire 契约:RunParams 必须
// 携带 LLMModelKey。优先取执行侧解析结果的 ModelKey（chat_svc 对远端只透传目标
// key），未提供时回落 backend 主绑定固定模型；两者皆空 = provider-default。
func TestBuildRunParams_ForwardsLLMModelKey(t *testing.T) {
	t.Run("from effective config", func(t *testing.T) {
		params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					LLMModelKey: "backend-model",
				},
			},
			SessionID: 9,
			Effective: &agentruntime.EffectiveLLMConfig{
				Mode:     agentruntime.EffectiveModeFixedModel,
				ModelKey: "session-model",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "session-model", params.LLMModelKey, "执行侧 ModelKey 优先于 backend 绑定")
	})

	t.Run("fallback to backend fixed model", func(t *testing.T) {
		params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					LLMModelKey: "backend-model",
				},
			},
			SessionID: 9,
		})
		require.NoError(t, err)
		assert.Equal(t, "backend-model", params.LLMModelKey, "无执行侧结果时回落 backend 固定模型")
	})

	t.Run("provider-default stays empty", func(t *testing.T) {
		params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					LLMProviderKey: "pk",
				},
			},
			SessionID: 9,
		})
		require.NoError(t, err)
		assert.Equal(t, "", params.LLMModelKey, "provider-default 的 model key 为空")
	})

	t.Run("pinned provider-default beats backend fixed model", func(t *testing.T) {
		// spec 决策 1：会话钉了 Provider 且选 provider-default（ModelKey 空）时，即使
		// backend 主绑定同家并固定了模型，wire 也必须保持空 model key（provider-default），
		// 不能被 backend 的固定模型带偏 —— 远端与本地同一解析语义（sessionModelKeyFor）。
		params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{
				EngineProfile: engine_profile_entity.EngineProfile{
					LLMProviderKey: "pk",
					LLMModelKey:    "backend-model",
				},
			},
			SessionID: 9,
			Effective: &agentruntime.EffectiveLLMConfig{
				Mode:        agentruntime.EffectiveModeProviderDefault,
				ProviderKey: "pk",
				ModelKey:    "",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "", params.LLMModelKey, "会话钉 provider-default 必须保持空 model key，不能被 backend 固定模型带偏")
	})
}

// TestGoalParams_ForwardsLLMTargetKeys 钉死决策 11 的 Goal 侧 wire 契约:GoalParams
// 补齐了 LLMProviderKey + LLMModelKey（与 Run 同形），goal 与 turn 共用同一会话池，
// 两边解析必须同源。
func TestGoalParams_ForwardsLLMTargetKeys(t *testing.T) {
	_, cli, _, rt := setupRemote(t)
	req := agentruntime.GoalRequest{
		SessionID: 42,
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeCodex),
				Name: "codex",
			},
		},
		Effective: &agentruntime.EffectiveLLMConfig{
			Mode:        agentruntime.EffectiveModeFixedModel,
			ProviderKey: "session-provider",
			ModelKey:    "session-model",
		},
	}
	cli.EXPECT().Call(gomock.Any(), wire.MethodSetGoal, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			gp, ok := params.(wire.GoalParams)
			require.True(t, ok)
			assert.Equal(t, "session-provider", gp.LLMProviderKey)
			assert.Equal(t, "session-model", gp.LLMModelKey)
			*(result.(*wire.GoalResult)) = wire.GoalResult{Goal: &agentruntime.Goal{ThreadID: "t"}}
			return nil
		})
	_, err := rt.SetGoal(context.Background(), req)
	require.NoError(t, err)

	// 未提供执行侧结果时回落 backend 绑定。
	cli.EXPECT().Call(gomock.Any(), wire.MethodGetGoal, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, params any, result any) error {
			gp, ok := params.(wire.GoalParams)
			require.True(t, ok)
			assert.Equal(t, "", gp.LLMProviderKey)
			assert.Equal(t, "", gp.LLMModelKey)
			*(result.(*wire.GoalResult)) = wire.GoalResult{}
			return nil
		})
	_, err = rt.GetGoal(context.Background(), agentruntime.GoalRequest{SessionID: 42, Backend: &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: "codex",
		},
	}})
	require.NoError(t, err)
}

// TestBuildRunParams_OmitsLocalAgentIDWhenSyncIDPresent 钉死跨机边界上不发桌面端的
// 本地自增主键。
//
// agentred 收到一轮时按 ResolveAgentCwd 解析 Agent 工作目录:agent_id > 0 就用
// <AppDataDir>/agents/<agent_id>/。而 agent_id 是**发起端**库里的自增主键,两台桌面端
// 的主键各自从 1 开始 —— 同一个 agentred 上,桌面端 A 的 agent#3 与桌面端 B 的 agent#3
// 会落进同一个目录,两个毫不相干的 Agent 的文件混在一起,且不报任何错。
//
// 这正是 SyncAccountID 记下的那次事故的同一形状(「两套自建部署的第一个用户都是 1」)。
// 账号级同步标识是跨机唯一的那一个,过线只发它,让对端走 agents/sync-<syncID>/ 分支。
func TestBuildRunParams_OmitsLocalAgentIDWhenSyncIDPresent(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:     &engine_profile_entity.Backend{},
		SessionID:   9,
		AgentID:     3,
		AgentSyncID: "01JAGENTSYNCID0000000000AA",
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.AgentID != 0 {
		t.Fatalf("本地自增主键过线了 agentID=%d：对端会拿它当自己机器上的目录名，两台桌面端同号即撞目录", params.AgentID)
	}
	if params.AgentSyncID != "01JAGENTSYNCID0000000000AA" {
		t.Fatalf("跨机身份没过线: %+v", params.AgentSyncID)
	}
}

// TestBuildRunParams_KeepsLocalAgentIDWithoutSyncID 钉死兜底:同步标识为空时照旧发
// 本地主键。
//
// sync_id 在 DDL 上是 not null default ”(唯一索引因此是 WHERE sync_id != ” 的部分
// 索引),空值在老库里是可能的。两个身份都不发会让 ResolveAgentCwd 两头落空直接报错 ——
// 把一条本来能跑的跨机执行变成失败。没有跨机身份可用时,撞号风险无解,但保持原样至少
// 不制造新的失败路径。
func TestBuildRunParams_KeepsLocalAgentIDWithoutSyncID(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).buildRunParams(agentruntime.RunRequest{
		Backend:   &engine_profile_entity.Backend{},
		SessionID: 9,
		AgentID:   3,
	})
	if err != nil {
		t.Fatalf("buildRunParams: %v", err)
	}
	if params.AgentID != 3 {
		t.Fatalf("没有同步标识时应保留本地主键兜底，得到 %d", params.AgentID)
	}
}

// TestGoalParams_OmitsLocalAgentIDWhenSyncIDPresent 是 buildRunParams 那条在 goal
// 路径上的同款：目标与轮次共用同一个工作目录，两条路径对「拿什么当 Agent 身份」
// 的口径必须一致，否则同一条会话的 goal 与 turn 会落进两个目录。
func TestGoalParams_OmitsLocalAgentIDWhenSyncIDPresent(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).goalParams(agentruntime.GoalRequest{
		Backend:     &engine_profile_entity.Backend{},
		SessionID:   9,
		AgentID:     3,
		AgentSyncID: "01JAGENTSYNCID0000000000AA",
	})
	if err != nil {
		t.Fatalf("goalParams: %v", err)
	}
	if params.AgentID != 0 {
		t.Fatalf("本地自增主键过线了 agentID=%d：对端会拿它当自己机器上的目录名", params.AgentID)
	}
	if params.AgentSyncID != "01JAGENTSYNCID0000000000AA" {
		t.Fatalf("跨机身份没过线: %q", params.AgentSyncID)
	}
}

// TestGoalParams_KeepsLocalAgentIDWithoutSyncID 兜底同 buildRunParams：没有同步标识
// 时照旧发本地主键，不制造新的失败路径。
func TestGoalParams_KeepsLocalAgentIDWithoutSyncID(t *testing.T) {
	params, err := New(newFakeConn(), WithConversationIDResolver(convOf)).goalParams(agentruntime.GoalRequest{
		Backend:   &engine_profile_entity.Backend{},
		SessionID: 9,
		AgentID:   3,
	})
	if err != nil {
		t.Fatalf("goalParams: %v", err)
	}
	if params.AgentID != 3 {
		t.Fatalf("没有同步标识时应保留本地主键兜底，得到 %d", params.AgentID)
	}
}

func steerErr(_ agentruntime.SteerReceipt, err error) error { return err }
