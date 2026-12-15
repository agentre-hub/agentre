package desktop

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住自动化端口在桌面端的映射：一次触发怎么变成「开新会话并起一轮」、一轮怎么变成运行
// 记录的状态、重启之后怎么接着跟上一次留下的会话。

// fakeRunner / fakeConversations 是 chat 两个端口的占位：映射用例不真的起轮，只看交出去的请求。
type fakeRunner struct{ chat_svc.HeadlessRunnerGateway }

type fakeConversations struct {
	chat_svc.CtlConversationGateway
}

// installStarterSeams 换掉 starter 的外部接缝，用例结束还原。
func installStarterSeams(t *testing.T, dispatch func(context.Context, chat_svc.CtlConversationGateway,
	chat_svc.HeadlessRunnerGateway, *chat_svc.DispatchedSessionRequest) (*chat_svc.DispatchedSession, error),
	name func(context.Context, int64) (string, error),
) {
	t.Helper()
	prevDispatch, prevName, prevGateways := startDispatchedSession, agentNameOf, chatDispatchGateways
	prevLoad := loadSession
	t.Cleanup(func() {
		startDispatchedSession, agentNameOf, chatDispatchGateways = prevDispatch, prevName, prevGateways
		loadSession = prevLoad
	})
	// 起一轮之后会跟着它，跟随会补读一次会话行：用例不起库，按「读不到」算。
	loadSession = func(context.Context, int64) (*chat_entity.Session, error) { return nil, nil }
	chatDispatchGateways = func() (chat_svc.CtlConversationGateway, chat_svc.HeadlessRunnerGateway) {
		return &fakeConversations{}, fakeRunner{}
	}
	if dispatch != nil {
		startDispatchedSession = dispatch
	}
	if name != nil {
		agentNameOf = name
	}
}

// installFollowerSeams 换掉跟随会话的接缝，用例结束还原。
func installFollowerSeams(t *testing.T,
	observe func(int64) (<-chan chat_svc.TurnResult, func()),
	events func(int64) (<-chan chat_svc.ChatStreamEvent, func()),
	session func(context.Context, int64) (*chat_entity.Session, error),
	lastErr func(context.Context, int64) (string, error),
) {
	t.Helper()
	prevObserve, prevEvents := observeTurn, subscribeSessionEvents
	prevSession, prevLast := loadSession, latestAssistantError
	t.Cleanup(func() {
		observeTurn, subscribeSessionEvents = prevObserve, prevEvents
		loadSession, latestAssistantError = prevSession, prevLast
	})
	if observe != nil {
		observeTurn = observe
	}
	if events != nil {
		subscribeSessionEvents = events
	}
	// 跟随会补读一次会话行：没给会话的用例按「读不到」算（不碰真仓储）。
	loadSession = func(context.Context, int64) (*chat_entity.Session, error) { return nil, nil }
	if session != nil {
		loadSession = session
	}
	if lastErr != nil {
		latestAssistantError = lastErr
	}
}

// Given 一次带执行归属与权限模式的触发 When 起一轮 Then 按「用户对话会话」派发，模型与权限模式
// 走会话覆盖，交回会话身份与已订阅的相位通道。
func TestSessionStarter_DispatchesTheAutomationAsAnOrdinaryUserSession(t *testing.T) {
	var got *chat_svc.DispatchedSessionRequest
	turn := make(chan chat_svc.TurnResult)
	// 用例结束时收掉跟随：交回的通道没人读，这一轮也不会自己结束。
	t.Cleanup(func() { close(turn) })
	installStarterSeams(t,
		func(_ context.Context, _ chat_svc.CtlConversationGateway, _ chat_svc.HeadlessRunnerGateway,
			req *chat_svc.DispatchedSessionRequest,
		) (*chat_svc.DispatchedSession, error) {
			got = req
			return &chat_svc.DispatchedSession{
				SessionID: 77, Device: "sha256:box",
				Conversation:  &chat_svc.CtlConversation{SessionID: 77, ConversationID: "conv-77", Title: "夜间审查 · 12-14", Device: "build-box"},
				Turn:          turn,
				CancelObserve: func() {},
			}, nil
		},
		func(context.Context, int64) (string, error) { return "审查员", nil })

	started, err := SessionStarter{}.Start(t.Context(), automation_svc.StartRequest{
		AgentID: 401, ProjectID: 3, EngineProfileID: 31, DeviceFingerprint: "sha256:box",
		LLMProviderKey: "anthropic", LLMModelKey: "sonnet", PermissionMode: "acceptEdits",
		Title: "夜间审查 · 12-14", Prompt: "审一遍待我审的 PR",
	})
	require.NoError(t, err)

	require.NotNil(t, got)
	assert.Equal(t, chat_svc.SessionPurposeUserChat, got.Purpose, "自动化开出的会话是普通对话会话")
	assert.Equal(t, int64(401), got.AgentID)
	assert.Equal(t, "审查员", got.AgentName)
	assert.Equal(t, int64(3), got.ProjectID)
	assert.Equal(t, int64(31), got.EngineProfileID)
	assert.Equal(t, devicefp.Carrier("sha256:box"), got.Device)
	assert.Equal(t, "夜间审查 · 12-14", got.Title)
	assert.Equal(t, "审一遍待我审的 PR", got.Text)
	assert.Equal(t, chat_svc.CtlOverrides{Model: "anthropic/sonnet", PermissionMode: "acceptEdits"}, got.Overrides)
	assert.True(t, got.Follow, "自动化要跟着这一轮走")

	assert.Equal(t, int64(77), started.SessionID)
	assert.Equal(t, "conv-77", started.ConversationID)
	assert.Equal(t, "夜间审查 · 12-14", started.Title)
	assert.Equal(t, devicefp.Carrier("sha256:box"), started.DeviceFingerprint)
	assert.Equal(t, "build-box", started.DeviceName)
	require.NotNil(t, started.Outcome)
}

// Given 本机会话没有账号展示名，chat_svc 按 ctl 惯例给回英文占位 "this desktop"
// When 自动化起新会话 Then 不把英文占位存进运行记录的 DeviceName（交由界面按当前语言显示本机）。
func TestSessionStarter_GivenLocalCtlDevicePlaceholder_ThenDoesNotPersistEnglishLiteral(t *testing.T) {
	installStarterSeams(t,
		func(_ context.Context, _ chat_svc.CtlConversationGateway, _ chat_svc.HeadlessRunnerGateway,
			_ *chat_svc.DispatchedSessionRequest,
		) (*chat_svc.DispatchedSession, error) {
			return &chat_svc.DispatchedSession{
				SessionID:     88,
				DeviceName:    chat_svc.CtlLocalDevice,
				Conversation:  &chat_svc.CtlConversation{SessionID: 88, ConversationID: "conv-88", Title: "本机任务", Device: chat_svc.CtlLocalDevice},
				CancelObserve: func() {},
			}, nil
		},
		func(context.Context, int64) (string, error) { return "CEO 助手", nil })

	started, err := SessionStarter{}.Start(t.Context(), automation_svc.StartRequest{
		AgentID: 401, Title: "本机任务", Prompt: "ok",
	})
	require.NoError(t, err)
	assert.Empty(t, started.DeviceName, "不把 ctl 英文常量写进运行记录，前端据此按 i18n 显示本机")
}

// Given 只选了供应商、没选模型 When 起一轮 Then 模型覆盖是「这家供应商的默认模型」。
func TestSessionStarter_ProviderWithoutModelAsksForTheProviderDefault(t *testing.T) {
	var got *chat_svc.DispatchedSessionRequest
	installStarterSeams(t,
		func(_ context.Context, _ chat_svc.CtlConversationGateway, _ chat_svc.HeadlessRunnerGateway,
			req *chat_svc.DispatchedSessionRequest,
		) (*chat_svc.DispatchedSession, error) {
			got = req
			return &chat_svc.DispatchedSession{SessionID: 1, Conversation: &chat_svc.CtlConversation{}, CancelObserve: func() {}}, nil
		},
		func(context.Context, int64) (string, error) { return "审查员", nil })

	_, err := SessionStarter{}.Start(t.Context(), automation_svc.StartRequest{
		AgentID: 401, LLMProviderKey: "anthropic", Title: "t", Prompt: "p",
	})
	require.NoError(t, err)
	assert.Equal(t, "anthropic", got.Overrides.Model)
}

// Given 自动化选的 agent 已经不在了 When 起一轮 Then 派发失败，原因是可读的「agent 已删除」，
// 不建任何会话。
func TestSessionStarter_DeletedAgentIsAReadableDispatchFailure(t *testing.T) {
	dispatched := false
	installStarterSeams(t,
		func(context.Context, chat_svc.CtlConversationGateway, chat_svc.HeadlessRunnerGateway,
			*chat_svc.DispatchedSessionRequest,
		) (*chat_svc.DispatchedSession, error) {
			dispatched = true
			return nil, nil
		},
		func(context.Context, int64) (string, error) { return "", nil })

	_, err := SessionStarter{}.Start(t.Context(), automation_svc.StartRequest{AgentID: 401, Title: "t", Prompt: "p"})
	require.Error(t, err)
	var appErr *httputils.Error
	require.ErrorAs(t, err, &appErr)
	assert.Equal(t, code.AutomationAgentNotFound, appErr.Code)
	assert.False(t, dispatched)
}

// Given 派发被规则拒绝 When 起一轮 Then 写进运行记录的原因是界面语言的一句话：每台设备一行
// 原因，不带 agrctl 的命令行写法，也不带原始指纹。
func TestSessionStarter_WritesALocalisedDispatchReason(t *testing.T) {
	installStarterSeams(t,
		func(context.Context, chat_svc.CtlConversationGateway, chat_svc.HeadlessRunnerGateway,
			*chat_svc.DispatchedSessionRequest,
		) (*chat_svc.DispatchedSession, error) {
			return nil, &chat_svc.CtlNowhereToRunError{AgentName: "审查员", Devices: []chat_svc.CtlDevice{
				{Name: chat_svc.CtlLocalDevice, IsSelf: true, Fingerprint: "sha256:self",
					Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonRuntimeMissing), Runtime: "codex"}},
				{Name: "build-box", Fingerprint: "sha256:box",
					Reason: &dispatch_svc.ReasonView{Code: string(dispatch.ReasonOffline)}},
			}}
		},
		func(context.Context, int64) (string, error) { return "审查员", nil })

	_, err := SessionStarter{}.Start(i18n.WithLanguage(t.Context(), "en"),
		automation_svc.StartRequest{AgentID: 401, Title: "t", Prompt: "p"})
	require.Error(t, err)
	assert.Equal(t, "No device can run this agent right now\nthis computer: Codex is not installed\nbuild-box: Offline", err.Error())
	assert.NotContains(t, err.Error(), "--")
	assert.NotContains(t, err.Error(), "sha256:")
}

// Given 这一轮完成 / 出错 / 被用户停止 When 跟着它 Then 交回完成 / 出错（带错误文本）/ 已停止，
// 通道在终态之后关闭。
func TestFollowTurn_MapsTheTurnTerminalState(t *testing.T) {
	for _, tc := range []struct {
		name string
		turn chat_svc.TurnResult
		want automation_svc.SessionState
	}{
		{"completed", chat_svc.TurnResult{}, automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}},
		{"failed", chat_svc.TurnResult{Err: errors.New("boom")},
			automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed, Error: "boom"}},
		{"stopped", chat_svc.TurnResult{Aborted: true}, automation_svc.SessionState{Phase: automation_svc.SessionPhaseStopped}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := make(chan chat_svc.TurnResult, 1)
			installFollowerSeams(t,
				func(int64) (<-chan chat_svc.TurnResult, func()) { return turn, func() {} },
				func(int64) (<-chan chat_svc.ChatStreamEvent, func()) {
					ch := make(chan chat_svc.ChatStreamEvent)
					close(ch)
					return ch, func() {}
				}, nil, nil)
			turn <- tc.turn

			out := followTurn(t.Context(), 77, turn, func() {})
			state, ok := <-out
			require.True(t, ok)
			assert.Equal(t, tc.want, state)
			_, ok = <-out
			assert.False(t, ok, "终态之后通道关闭")
		})
	}
}

// Given 这一轮在订阅之前就已经在等审批 When 跟着它 Then 立刻补报「等你处理」：订阅是起轮之后
// 才建的，起了就要求审批的会话否则会一直显示运行中，直到它结束。
func TestFollowTurn_ReportsWaitingThatStartedBeforeTheSubscription(t *testing.T) {
	turn := make(chan chat_svc.TurnResult, 1)
	events := make(chan chat_svc.ChatStreamEvent)
	t.Cleanup(func() { close(events) })
	installFollowerSeams(t,
		func(int64) (<-chan chat_svc.TurnResult, func()) { return turn, func() {} },
		func(int64) (<-chan chat_svc.ChatStreamEvent, func()) { return events, func() {} },
		func(_ context.Context, id int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: id, Status: consts.ACTIVE, AgentStatus: "waiting"}, nil
		}, nil)

	out := followTurn(t.Context(), 77, turn, func() {})
	select {
	case state := <-out:
		assert.Equal(t, automation_svc.SessionPhaseWaiting, state.Phase)
	case <-time.After(2 * time.Second):
		t.Fatal("订阅之前就在等审批的会话没有补报「等你处理」")
	}
	turn <- chat_svc.TurnResult{}
	assert.Equal(t, automation_svc.SessionPhaseCompleted, (<-out).Phase)
}

// Given 订阅之后会话行是运行中 / 已经收尾 When 跟着它 Then 不补报：运行中本来就是记录的状态，
// 终态由这一轮本身给出。
func TestFollowTurn_DoesNotPreemptTheTurnWithTheSessionRow(t *testing.T) {
	turn := make(chan chat_svc.TurnResult, 1)
	events := make(chan chat_svc.ChatStreamEvent)
	t.Cleanup(func() { close(events) })
	installFollowerSeams(t,
		func(int64) (<-chan chat_svc.TurnResult, func()) { return turn, func() {} },
		func(int64) (<-chan chat_svc.ChatStreamEvent, func()) { return events, func() {} },
		func(_ context.Context, id int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: id, Status: consts.ACTIVE, AgentStatus: "idle"}, nil
		}, nil)

	out := followTurn(t.Context(), 77, turn, func() {})
	select {
	case state := <-out:
		t.Fatalf("不该在起轮刚开始时报终态：%+v", state)
	case <-time.After(100 * time.Millisecond):
	}
	turn <- chat_svc.TurnResult{Err: errors.New("boom")}
	assert.Equal(t, automation_svc.SessionPhaseFailed, (<-out).Phase)
}

// Given 这一轮在等审批 / 提问 When 跟着它 Then 先报「等你处理」，应答后回到「运行中」。
func TestFollowTurn_ReportsWaitingFromSessionStatusEvents(t *testing.T) {
	turn := make(chan chat_svc.TurnResult, 1)
	events := make(chan chat_svc.ChatStreamEvent, 4)
	installFollowerSeams(t,
		func(int64) (<-chan chat_svc.TurnResult, func()) { return turn, func() {} },
		func(int64) (<-chan chat_svc.ChatStreamEvent, func()) { return events, func() {} }, nil, nil)

	out := followTurn(t.Context(), 77, turn, func() {})
	events <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamSessionStatus,
		SessionStatus: &chat_svc.ChatSessionStatusPatch{AgentStatus: "waiting"}}
	assert.Equal(t, automation_svc.SessionPhaseWaiting, (<-out).Phase)
	events <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamSessionStatus,
		SessionStatus: &chat_svc.ChatSessionStatusPatch{AgentStatus: "running"}}
	assert.Equal(t, automation_svc.SessionPhaseRunning, (<-out).Phase)
	turn <- chat_svc.TurnResult{}
	assert.Equal(t, automation_svc.SessionPhaseCompleted, (<-out).Phase)
}

// Given 调用方停止跟随（调度器关停）When 这一轮还没收尾 Then 通道关闭且不写终态：运行记录留在
// 未收尾，交给下次启动恢复。
func TestFollowTurn_StopsWithoutATerminalStateWhenTheCallerGoesAway(t *testing.T) {
	turn := make(chan chat_svc.TurnResult)
	ctx, cancel := context.WithCancel(t.Context())
	installFollowerSeams(t,
		func(int64) (<-chan chat_svc.TurnResult, func()) { return turn, func() {} },
		func(int64) (<-chan chat_svc.ChatStreamEvent, func()) {
			ch := make(chan chat_svc.ChatStreamEvent)
			close(ch)
			return ch, func() {}
		}, nil, nil)

	out := followTurn(ctx, 77, turn, func() {})
	cancel()
	_, ok := <-out
	assert.False(t, ok, "取消之后通道直接关闭，不交终态")
}

// Given 上次留下的会话已经不在了 When 恢复 Then 交回 ErrSessionGone（记录收为出错）。
func TestSessionWatcher_GoneSessionIsErrSessionGone(t *testing.T) {
	installFollowerSeams(t, nil, nil,
		func(context.Context, int64) (*chat_entity.Session, error) { return nil, nil }, nil)

	_, err := SessionWatcher{}.Resume(t.Context(), 77)
	assert.ErrorIs(t, err, automation_svc.ErrSessionGone)
}

// Given 上次留下的会话已经收尾 When 恢复 Then 按会话行与最后一条 assistant 消息给出终态：出错带
// 错误文本，idle 按完成。
func TestSessionWatcher_SettlesFromTheSessionRow(t *testing.T) {
	installFollowerSeams(t, nil, nil,
		func(_ context.Context, id int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: id, Status: consts.ACTIVE, AgentStatus: "error"}, nil
		},
		func(context.Context, int64) (string, error) { return "the CLI exited", nil })

	out, err := SessionWatcher{}.Resume(t.Context(), 77)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.SessionState{Phase: automation_svc.SessionPhaseFailed, Error: "the CLI exited"}, <-out)

	installFollowerSeams(t, nil, nil,
		func(_ context.Context, id int64) (*chat_entity.Session, error) {
			return &chat_entity.Session{ID: id, Status: consts.ACTIVE, AgentStatus: "idle"}, nil
		}, nil)
	out, err = SessionWatcher{}.Resume(t.Context(), 78)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.SessionState{Phase: automation_svc.SessionPhaseCompleted}, <-out)
}

// Given 上次留下的会话还在跑（派到 agentred 上，重启不影响它）When 恢复 Then 先报运行中，等它
// 收尾后报终态。
func TestSessionWatcher_FollowsASessionThatIsStillRunning(t *testing.T) {
	prevInterval := sessionPollInterval
	sessionPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { sessionPollInterval = prevInterval })

	// 会话行被轮询方读，用例改变它的状态：两边都要过锁。
	var statusMu sync.Mutex
	status := "running"
	setStatus := func(s string) {
		statusMu.Lock()
		defer statusMu.Unlock()
		status = s
	}
	installFollowerSeams(t, nil,
		func(int64) (<-chan chat_svc.ChatStreamEvent, func()) {
			ch := make(chan chat_svc.ChatStreamEvent)
			close(ch)
			return ch, func() {}
		},
		func(_ context.Context, id int64) (*chat_entity.Session, error) {
			statusMu.Lock()
			defer statusMu.Unlock()
			return &chat_entity.Session{ID: id, Status: consts.ACTIVE, AgentStatus: status}, nil
		}, nil)

	out, err := SessionWatcher{}.Resume(t.Context(), 77)
	require.NoError(t, err)
	assert.Equal(t, automation_svc.SessionPhaseRunning, (<-out).Phase)
	setStatus("idle")
	state, ok := <-out
	require.True(t, ok)
	assert.Equal(t, automation_svc.SessionPhaseCompleted, state.Phase)
}
