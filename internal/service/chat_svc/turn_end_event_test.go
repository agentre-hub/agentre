package chat_svc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
)

// 本文件锁住 spec 2026-11-30「开跑前就失败的一轮」：不管由谁发起，后端发出去的事件足够让每个
// 已打开的会话与会话列表各变一次，与前端何时订阅上这一轮自己的流无关。事件按前端收到的
// JSON 断言。

const turnEndEventName = "chat:turn-end"

var errRunnerCannotStart = errors.New("claude: executable not found")

// uiEvent 是前端收到的一条事件：channel 是 turn（这一轮自己的流）/ session（会话级流）/
// app（应用级的 chat:turn-end）。
type uiEvent struct {
	channel string
	name    string
	body    map[string]any
}

func (e uiEvent) kind() string { return e.channel + ":" + e.str("kind") }

func (e uiEvent) str(key string) string {
	v, _ := e.body[key].(string)
	return v
}

func (e uiEvent) num(key string) int64 {
	v, _ := e.body[key].(float64)
	return int64(v)
}

func (e uiEvent) obj(key string) map[string]any {
	v, _ := e.body[key].(map[string]any)
	return v
}

// userTexts 是事件里带的用户消息的正文。
func (e uiEvent) userTexts() []string {
	var out []string
	rows, _ := e.body["userMessages"].([]any)
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		blocks, _ := row["blocks"].([]any)
		for _, rb := range blocks {
			if b, _ := rb.(map[string]any); b["type"] == "text" {
				text, _ := b["text"].(string)
				out = append(out, text)
			}
		}
	}
	return out
}

type uiRecorder struct {
	mu     sync.Mutex
	events []uiEvent
	// onAppEvent 在 chat:turn-end 发出的那一刻跑。
	onAppEvent func()
}

// recordUI 把 env 的 emitter 换成按前端视角记录的那只。
func recordUI(t *testing.T, env *sessionPinEnv) *uiRecorder {
	t.Helper()
	rec := &uiRecorder{}
	env.svc.emitter = EmitterFunc(func(_ context.Context, name string, payload any) {
		var channel string
		switch {
		case strings.HasPrefix(name, StreamEventPrefix+":"):
			channel = "turn"
		case strings.HasPrefix(name, AutonomousEventPrefix+":"):
			channel = "session"
		case name == turnEndEventName:
			channel = "app"
			if rec.onAppEvent != nil {
				rec.onAppEvent()
			}
		default:
			return
		}
		raw, err := json.Marshal(payload)
		if !assert.NoError(t, err) {
			return
		}
		var body map[string]any
		if !assert.NoError(t, json.Unmarshal(raw, &body)) {
			return
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.events = append(rec.events, uiEvent{channel: channel, name: name, body: body})
	})
	return rec
}

func (r *uiRecorder) all() []uiEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]uiEvent(nil), r.events...)
}

func (r *uiRecorder) kinds() []string {
	out := []string{}
	for _, ev := range r.all() {
		if ev.str("kind") == "chunk" {
			continue // 正文片段的条数不是这里要看的
		}
		out = append(out, ev.kind())
	}
	return out
}

func (r *uiRecorder) app() []uiEvent {
	var out []uiEvent
	for _, ev := range r.all() {
		if ev.channel == "app" {
			out = append(out, ev)
		}
	}
	return out
}

// endingRuntime 是 pinRuntime，但 Run 按 end 收场。
type endingRuntime struct {
	*pinRuntime
	end func() (<-chan agentruntime.Event, *agentruntime.RunResult, error)
}

func (r *endingRuntime) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.record("Run", req.SessionID, req)
	return r.end()
}

func (env *sessionPinEnv) runEndsWith(t *testing.T, end func() (<-chan agentruntime.Event, *agentruntime.RunResult, error)) {
	t.Helper()
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &endingRuntime{pinRuntime: env.rt, end: end}))
}

// headless 是 agrctl 与子 agent 工具拿到的那个端口。
func (env *sessionPinEnv) headless(t *testing.T) HeadlessRunnerGateway {
	t.Helper()
	prev := Chat()
	RegisterChat(env.svc)
	t.Cleanup(func() { RegisterChat(prev) })
	return HeadlessRunnerSvcGateway()
}

// initiator 是能在会话 900 上起一轮的一方；viewer 为 true 时发起方自己从响应里拿到这一轮
// （桌面端界面），其余的都没有界面在看。
type initiator struct {
	name   string
	viewer bool
	send   func(t *testing.T, env *sessionPinEnv, text string) error
}

func turnInitiators() []initiator {
	headless := func(isolated bool) func(*testing.T, *sessionPinEnv, string) error {
		return func(t *testing.T, env *sessionPinEnv, text string) error {
			// agrctl 默认建的是侧栏里可见的会话，那条路带过来的标志是 false。
			_, err := env.headless(t).Send(env.ctx, &SendRequest{SessionID: 900, Text: text, EmitTurnStartedBypass: isolated})
			return err
		}
	}
	return []initiator{
		{name: "desktop UI", viewer: true, send: func(_ *testing.T, env *sessionPinEnv, text string) error {
			_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: text})
			return err
		}},
		{name: "agrctl", send: headless(false)},
		{name: "agrctl --isolated / sub-agent", send: headless(true)},
		{name: "account peer", send: func(_ *testing.T, env *sessionPinEnv, text string) error {
			_, err := env.svc.RunPeerSession(env.ctx, wire.RunParams{ConversationID: convID(900), UserText: text},
				PeerSessionSource{Device: "fp-web"})
			return err
		}},
	}
}

// Given 一条会话，When 任何一方发起的一轮在 runner 那里就起不来，Then 两行照旧落库（assistant
// 行带原因、会话为出错）；没有界面在看的发起方先有一条带用户消息的 started，最后恰好一条
// 应用级终态，带着用户消息、失败的那一行、原因与会话状态。
func TestTurnEnd_GivenTheRunnerCannotStart_ThenEveryInitiatorsTurnIsAnnouncedOnceWithItsMessage(t *testing.T) {
	for _, who := range turnInitiators() {
		t.Run(who.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			rec := recordUI(t, env)
			env.runEndsWith(t, func() (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				return nil, nil, errRunnerCannotStart
			})

			require.NoError(t, who.send(t, env, "请跑一下"))
			env.wait()

			require.Len(t, env.messages, 2)
			user, assistant := env.messages[0], env.messages[1]
			assert.Equal(t, []string{"user", "assistant"}, []string{user.Role, assistant.Role})
			assert.Equal(t, errRunnerCannotStart.Error(), assistant.ErrorText)
			assert.Equal(t, "error", env.row(900).AgentStatus)

			want := []string{"turn:session_status", "turn:error", "app:error"}
			if !who.viewer {
				want = append([]string{"session:autonomous_started"}, want...)
			}
			require.Equal(t, want, rec.kinds())

			events := rec.all()
			if !who.viewer {
				started := events[0]
				assert.Equal(t, []string{"请跑一下"}, started.userTexts(), "提问随 started 一起到，界面上不会只有回答")
				assert.Equal(t, float64(assistant.ID), started.obj("assistantMessage")["id"])
			}
			end := events[len(events)-1]
			assert.Equal(t, int64(900), end.num("sessionId"))
			assert.Equal(t, StreamName(900, assistant.ID), end.str("stream"))
			assert.Equal(t, assistant.ID, end.num("launchMessageId"))
			assert.Equal(t, errRunnerCannotStart.Error(), end.str("error"))
			assert.Equal(t, []string{"请跑一下"}, end.userTexts())
			assert.Equal(t, float64(assistant.ID), end.obj("message")["id"])
			assert.Equal(t, errRunnerCannotStart.Error(), end.obj("message")["errorText"])
			assert.Equal(t, "error", end.obj("sessionStatus")["agentStatus"])
		})
	}
}

// Given 桌面端的其它起轮入口（重新生成、编辑、压缩、新会话首发），When runner 起不来，
// Then 同样恰好一条应用级终态，没有 started；压缩没有用户消息。
func TestTurnEnd_GivenTheRunnerCannotStart_ThenOtherDesktopEntriesAreAnnouncedToo(t *testing.T) {
	for _, tc := range []struct {
		name  string
		users []string
		start func(env *sessionPinEnv) error
	}{
		{"Regenerate", []string{"hi"}, func(env *sessionPinEnv) error {
			_, err := env.svc.Regenerate(env.ctx, &RegenerateRequest{SessionID: 900, MessageID: 2})
			return err
		}},
		{"Edit", []string{"again"}, func(env *sessionPinEnv) error {
			_, err := env.svc.Edit(env.ctx, &EditRequest{SessionID: 900, MessageID: 1, Text: "again"})
			return err
		}},
		{"Compact", nil, func(env *sessionPinEnv) error {
			_, err := env.svc.Compact(env.ctx, &CompactRequest{SessionID: 900})
			return err
		}},
		{"Send a new session", []string{"first"}, func(env *sessionPinEnv) error {
			_, err := env.svc.Send(env.ctx, &SendRequest{AgentID: 401, Text: "first"})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			rec := recordUI(t, env)
			env.runEndsWith(t, func() (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				return nil, nil, errRunnerCannotStart
			})

			require.NoError(t, tc.start(env))
			env.wait()

			require.Equal(t, []string{"turn:session_status", "turn:error", "app:error"}, rec.kinds())
			end := rec.app()[0]
			assistant := env.messages[len(env.messages)-1]
			assert.Equal(t, assistant.SessionID, end.num("sessionId"))
			assert.Equal(t, assistant.ID, end.num("launchMessageId"))
			assert.Equal(t, tc.users, end.userTexts())
			assert.Equal(t, errRunnerCannotStart.Error(), end.obj("message")["errorText"])
		})
	}
}

// Given runner 还没返回用户就点了停止，Then 应用级终态是 aborted、会话回到空闲，哪里都没有错误。
func TestTurnEnd_GivenTheUserStopsBeforeTheStream_ThenItIsAnnouncedAsAbortedNotAsAnError(t *testing.T) {
	for _, who := range turnInitiators() {
		t.Run(who.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			rec := recordUI(t, env)
			env.runEndsWith(t, func() (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				return nil, nil, agentruntime.ErrAborted
			})

			require.NoError(t, who.send(t, env, "停下"))
			env.wait()

			kinds := rec.kinds()
			require.GreaterOrEqual(t, len(kinds), 3)
			assert.Equal(t, []string{"turn:session_status", "turn:aborted", "app:aborted"}, kinds[len(kinds)-3:])
			require.Len(t, rec.app(), 1)
			end := rec.app()[0]
			assert.Empty(t, end.str("error"))
			assert.Equal(t, "idle", end.obj("sessionStatus")["agentStatus"])
			assert.Equal(t, "idle", env.row(900).AgentStatus)
			assert.Empty(t, env.messages[1].ErrorText)
		})
	}
}

// Given 一轮已经开始流式输出，When 它正常结束或刚开始就断了，Then 应用级终态同样恰好一条，
// 排在这一轮自己的终态之后；已经流出去的正文不再随它发第二份。
func TestTurnEnd_GivenAStreamedTurn_ThenTheAnnouncementFollowsTheTurnsOwnTerminalWithoutItsBody(t *testing.T) {
	for _, tc := range []struct {
		name, kind, status string
		stopErr            error
	}{
		{"done", "done", "idle", nil},
		{"stopped with an error", "error", "error", errors.New("stream broke")},
		{"aborted", "aborted", "idle", agentruntime.ErrAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			rec := recordUI(t, env)
			env.runEndsWith(t, func() (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				events := make(chan agentruntime.Event, 1)
				events <- agentruntime.TextDelta{Text: "partial"}
				close(events)
				return events, &agentruntime.RunResult{StopErr: tc.stopErr}, nil
			})
			if errors.Is(tc.stopErr, agentruntime.ErrAborted) {
				env.svc.aborted.Store(int64(900), struct{}{})
			}

			_, err := env.svc.Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
			require.NoError(t, err)
			env.wait()

			require.Equal(t, []string{"turn:session_status", "turn:" + tc.kind, "app:" + tc.kind}, rec.kinds())
			end := rec.app()[0]
			assert.Equal(t, env.messages[1].ID, end.num("launchMessageId"))
			assert.Equal(t, tc.status, end.obj("sessionStatus")["agentStatus"])
			assert.Nil(t, end.obj("message"), "正文可能有几 MB，前端从自己的流或重取里拿")
			assert.Nil(t, end.body["userMessages"])
		})
	}
}

// ── 什么都没保存就被拒绝 ────────────────────────────────────────────────────

// Given 一条还没钉住的会话，When 没有界面在看的一方发起的第一轮钉不上，Then 会话行与转录不变，
// 恰好一条应用级错误带着那句话与原因（没有消息行的 id、没有会话状态）；When 是桌面端界面自己
// 发的，Then 一条都没有 —— 它从响应里拿到错误。发出时轮次锁还没放：之后开的一轮一定排在它后面。
func TestTurnRefused_GivenThePinFails_ThenOnlyOtherInitiatorsAreAnnouncedAndNothingIsSaved(t *testing.T) {
	for _, who := range turnInitiators() {
		t.Run(who.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			before := *env.unpinned()
			rec := recordUI(t, env)
			locked := false
			rec.onAppEvent = func() {
				lock := env.svc.lockFor(900)
				if locked = !lock.TryLock(); !locked {
					lock.Unlock()
				}
			}
			env.pinErrs = []error{errPinWrite}

			requirePinFailed(t, who.send(t, env, "没存下来的话"))
			env.requireNothingLeft(before)

			if who.viewer {
				assert.Empty(t, rec.all())
				return
			}
			require.Equal(t, []string{"app:error"}, rec.kinds())
			refused := rec.app()[0]
			assert.Equal(t, int64(900), refused.num("sessionId"))
			assert.Equal(t, []string{"没存下来的话"}, refused.userTexts())
			assert.Equal(t, i18n.T(env.ctx, code.ChatSessionPinFailed), refused.str("error"), "只有那句话，没有底层原因")
			assert.Zero(t, refused.num("launchMessageId"))
			assert.Empty(t, refused.str("stream"))
			assert.Nil(t, refused.obj("message"))
			assert.Nil(t, refused.obj("sessionStatus"), "会话行没有变")
			assert.True(t, locked, "发出时轮次锁还没放")
		})
	}
}

// Given 请求本身没问题、但会话此刻跑不起来（没有可用设备、没有引擎配置、写消息失败、对端发起时
// 执行设备连不上），Then 与钉不上同样处理。
func TestTurnRefused_GivenTheSessionCannotRun_ThenOtherInitiatorsAreAnnounced(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(t *testing.T, env *sessionPinEnv)
		// peerOnly 只有账号对端发起时才在落库之前失败。
		peerOnly bool
	}{
		{name: "no eligible device", arrange: func(_ *testing.T, env *sessionPinEnv) {
			env.dispatched()
			env.dispatch.plan = &dispatch_svc.Plan{}
		}},
		{name: "no engine profile", arrange: func(_ *testing.T, env *sessionPinEnv) {
			sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
				return nil, nil
			})
		}},
		{name: "the rows cannot be written", arrange: func(_ *testing.T, env *sessionPinEnv) {
			env.createMessageErr = errors.New("database is locked")
		}},
		{name: "the execution device is unreachable", peerOnly: true, arrange: func(_ *testing.T, env *sessionPinEnv) {
			env.dispatched()
			env.remoteDevice()
		}},
	} {
		for _, who := range turnInitiators() {
			if tc.peerOnly && who.name != "account peer" {
				continue
			}
			t.Run(tc.name+"/"+who.name, func(t *testing.T) {
				env := setupSessionPinEnv(t)
				env.unpinned()
				tc.arrange(t, env)
				rec := recordUI(t, env)

				err := who.send(t, env, "跑不起来")
				require.Error(t, err)
				env.wait()

				assert.Empty(t, env.messages)
				assert.Equal(t, "idle", env.row(900).AgentStatus)
				assert.True(t, env.svc.TurnLockFreeForTest(900), "没能开跑也要放开轮次锁，否则会话一直显示正忙")
				if who.viewer {
					assert.Empty(t, rec.all())
					return
				}
				require.Equal(t, []string{"app:error"}, rec.kinds())
				assert.Equal(t, []string{"跑不起来"}, rec.app()[0].userTexts())
				assert.NotEmpty(t, rec.app()[0].str("error"))
				assert.NotContains(t, rec.app()[0].str("error"), ErrPeerExecutionUnavailable.Error())
			})
		}
	}
}

// Given 请求只是被拒绝（正在跑另一轮、空消息、权限模式不合法、不支持图片、会话已删、发起方自己
// 取消了），When 没有界面在看的一方发起，Then 没有任何事件：好好的会话不会变成出错。
func TestTurnRefused_GivenTheRequestIsJustRejected_ThenNothingIsAnnounced(t *testing.T) {
	send := func(req SendRequest) func(t *testing.T, env *sessionPinEnv) error {
		return func(t *testing.T, env *sessionPinEnv) error {
			out := req
			_, err := env.headless(t).Send(env.ctx, &out)
			return err
		}
	}
	const onePixel = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	for _, tc := range []struct {
		name  string
		setup func(env *sessionPinEnv)
		start func(t *testing.T, env *sessionPinEnv) error
		// held：轮次锁本来就被另一轮占着。
		held bool
	}{
		{name: "another turn holds the session", held: true,
			setup: func(env *sessionPinEnv) { env.svc.lockFor(900).TryLock() },
			start: send(SendRequest{SessionID: 900, Text: "hi"})},
		{name: "empty message", start: send(SendRequest{SessionID: 900, Text: "  "})},
		{name: "invalid permission mode", start: send(SendRequest{SessionID: 900, Text: "hi", PermissionMode: "nope"})},
		{name: "the mode cannot change in this state", setup: func(env *sessionPinEnv) {
			env.rt.fixedInTurn = true
			env.rows[900].AgentStatus = "waiting"
		}, start: send(SendRequest{SessionID: 900, Text: "hi", PermissionMode: "plan"})},
		{name: "images are not supported",
			start: send(SendRequest{SessionID: 900, Text: "hi", Images: []SendImage{{Name: "a.png", DataURL: onePixel}}})},
		{name: "no such session", start: send(SendRequest{SessionID: 901, Text: "hi"})},
		{name: "deleted after dispatch", setup: func(env *sessionPinEnv) {
			env.beforePin = func() { delete(env.rows, 900) }
		}, start: send(SendRequest{SessionID: 900, Text: "hi"})},
		{name: "the initiator gave up", setup: func(env *sessionPinEnv) { env.pinErrs = []error{context.Canceled} },
			start: func(t *testing.T, env *sessionPinEnv) error {
				ctx, cancel := context.WithCancel(env.ctx)
				cancel()
				_, err := env.headless(t).Send(ctx, &SendRequest{SessionID: 900, Text: "hi"})
				return err
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			if tc.setup != nil {
				tc.setup(env)
			}
			rec := recordUI(t, env)

			require.Error(t, tc.start(t, env))
			env.wait()

			assert.Empty(t, rec.all())
			assert.Empty(t, env.messages)
			assert.Equal(t, !tc.held, env.svc.TurnLockFreeForTest(900), "只有本来就被别的轮占着的锁才不动")
		})
	}
}

// Given 会话正在跑另一轮（自主续轮不占轮次锁），When 别处发起的一轮没能开跑，Then 不发事件。
func TestTurnRefused_GivenAnotherTurnIsRunning_ThenTheRunningSessionIsNotMarked(t *testing.T) {
	env := setupSessionPinEnv(t)
	env.unpinned()
	rec := recordUI(t, env)
	running := StreamName(900, 77)
	require.True(t, env.svc.peerTurnOpened(900, running))
	env.pinErrs = []error{errPinWrite, errPinWrite}
	send := func() error {
		_, err := env.headless(t).Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})
		return err
	}

	requirePinFailed(t, send())
	assert.Empty(t, rec.all())

	env.svc.peerTurnSettled(env.ctx, 900, running)
	requirePinFailed(t, send())
	assert.Equal(t, []string{"app:error"}, rec.kinds(), "那一轮收口之后照常通知")
}

// Given 会话行是 running、但本进程没有开着的轮（应用重启后还没接回来的远端轮），When 别处发起的
// 一轮没能开跑，Then 同样不发。
func TestTurnRefused_GivenTheStoredStatusIsRunning_ThenTheSessionIsNotMarked(t *testing.T) {
	env := setupSessionPinEnv(t)
	env.unpinned().AgentStatus = "running"
	rec := recordUI(t, env)
	env.pinErrs = []error{errPinWrite}

	_, err := env.headless(t).Send(env.ctx, &SendRequest{SessionID: 900, Text: "hi"})

	requirePinFailed(t, err)
	assert.Empty(t, rec.all())
}

// Given 账号对端挂着这条会话，When 任何一方发起的一轮起不来，Then 对端依次收到开轮、用户消息、
// 带错误的终态各一条；When 一轮没保存就没开跑，Then 一条都没有。
func TestTurnEnd_GivenAnAttachedPeer_ThenItGetsTheMessageAndTheFailureOnceInOrder(t *testing.T) {
	for _, who := range turnInitiators() {
		t.Run(who.name, func(t *testing.T) {
			env := setupSessionPinEnv(t)
			env.unpinned()
			env.runEndsWith(t, func() (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
				return nil, nil, errRunnerCannotStart
			})
			sub := newRecordingPeerSubscriber()
			_, err := env.svc.AttachPeerSession(env.ctx, wire.SessionAttachParams{ConversationID: convID(900)}, sub)
			require.NoError(t, err)

			env.pinErrs = []error{errPinWrite}
			requirePinFailed(t, who.send(t, env, "没存下来"))
			require.NoError(t, who.send(t, env, "请跑一下"))
			env.wait()

			require.Eventually(t, func() bool {
				return len(notificationsOf(sub, wire.NotifyRunResultDone)) > 0
			}, time.Second, time.Millisecond)
			got := sub.notifications()
			methods := make([]string, 0, len(got))
			for _, n := range got {
				methods = append(methods, n.method)
			}
			assert.Equal(t, []string{wire.NotifyTurnStarted, wire.NotifyEvent, wire.NotifyRunResultDone}, methods)
			done := got[2].params.(wire.RunResultDoneFrame)
			assert.Equal(t, errRunnerCannotStart.Error(), done.StopErrMsg)
		})
	}
}
