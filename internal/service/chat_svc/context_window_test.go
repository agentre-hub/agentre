package chat_svc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/llmcatalog"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func replaceCatalog(t *testing.T, models ...usagekit.ModelEntry) {
	t.Helper()
	was := llmcatalog.Default().Current()
	t.Cleanup(func() { llmcatalog.Default().Replace(was) })
	llmcatalog.Default().Replace(usagekit.Catalog{Models: models})
}

// 没绑供应商的会话:最近一条回复的模型在模型资料里查;资料换了,下一次打开就是新数字。
func TestLoadSession_ContextWindowFollowsTheCurrentCatalog(t *testing.T) {
	replaceCatalog(t, usagekit.ModelEntry{Name: "glm-5.4", ContextLength: 1_000_000})
	open := func(model string) int {
		m := setupChatTest(t)
		expectLoadSessionBackend(m, m.ctx, 21, 31, 41, engine_profile_entity.TypeClaudeCode, nil,
			&chat_entity.Message{ID: 1, SessionID: 21, Role: "assistant", BlocksJSON: "[]", Seq: 1, Model: model})
		resp, err := m.svc.LoadSession(m.ctx, &chat_svc.LoadSessionRequest{SessionID: 21})
		require.NoError(t, err)
		return resp.Session.ContextWindow
	}
	assert.Equal(t, 1_000_000, open("glm-5.4"))
	assert.Equal(t, 1_000_000, open("some-relay-model[1m]"), "[1m] 标记本身就说明了长度")
	assert.Zero(t, open("glm-5.9"), "资料里没有就不显示,不猜")

	llmcatalog.Default().Replace(usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 750_000}}})
	assert.Equal(t, 750_000, open("glm-5.4"))
}

// 中途打开一条在跑的会话:这一轮实际用的模型(第一轮、CLI 因安全拦截自动换过去的)要等收尾才落到
// 消息上,而报它的那一帧在打开之前就发过了。按正在跑的那个算,不按上一条回复。
func TestLoadSession_ContextWindowOfARunningTurnFollowsTheModelItRunsOn(t *testing.T) {
	replaceCatalog(t, usagekit.ModelEntry{Name: "claude-opus-5-6", ContextLength: 1_000_000},
		usagekit.ModelEntry{Name: "claude-opus-4-8", ContextLength: 200_000})
	m := setupChatTest(t)
	m.session.EXPECT().UpdateContextWindow(gomock.Any(), int64(21), 0).Return(nil).AnyTimes()
	chat_svc.TakeContextWindowForTest(m.ctx, m.svc, &chat_entity.Session{ID: 21, AgentID: 31, Status: consts.ACTIVE},
		&engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 41, Type: string(engine_profile_entity.TypeClaudeCode)}},
		agentruntime.ContextWindowUpdated{Model: "claude-opus-4-8"})

	expectLoadSessionBackend(m, m.ctx, 21, 31, 41, engine_profile_entity.TypeClaudeCode, nil,
		&chat_entity.Message{ID: 1, SessionID: 21, Role: "assistant", BlocksJSON: "[]", Seq: 1, Model: "claude-opus-5-6"})
	resp, err := m.svc.LoadSession(m.ctx, &chat_svc.LoadSessionRequest{SessionID: 21})
	require.NoError(t, err)
	assert.Equal(t, 200_000, resp.Session.ContextWindow)
}

// heldRunner 发完 events 后停在轮中,release 之后再发 then、结束。
type heldRunner struct {
	events, then []agentruntime.Event
	release      chan struct{}
}

func (heldRunner) Capabilities() capability.Capabilities { return scriptedRunner{}.Capabilities() }

func (r heldRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, len(r.events)+len(r.then))
	for _, e := range r.events {
		ch <- e
	}
	go func() {
		<-r.release
		for _, e := range r.then {
			ch <- e
		}
		close(ch)
	}()
	return ch, &agentruntime.RunResult{}, nil
}

// windowEvents 记下发给前端的上下文长度。
type windowEvents struct {
	mu  sync.Mutex
	got []int
}

func (w *windowEvents) Emit(_ context.Context, _ string, payload any) {
	if ev, ok := payload.(chat_svc.ChatStreamEvent); ok && ev.SessionStatus != nil && ev.SessionStatus.ContextWindow > 0 {
		w.mu.Lock()
		w.got = append(w.got, ev.SessionStatus.ContextWindow)
		w.mu.Unlock()
	}
}

func (w *windowEvents) list() []int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]int(nil), w.got...)
}

// runHeldWindowTurn 跑一轮:会话行里存着 stored,后端报出 reported,之后应写成 wantStored;轮还开着时调 during。
func runHeldWindowTurn(t *testing.T, stored, wantStored int, reported agentruntime.Event, during func(w *windowEvents)) (*windowEvents, *chat_entity.Session) {
	t.Helper()
	m := setupChatTest(t)
	w := &windowEvents{}
	m.svc = chat_svc.NewChat(w)
	chat_svc.RegisterChat(m.svc)
	sess := &chat_entity.Session{
		ID: 100, ConversationID: "conv-100", AgentID: 7, AgentStatus: "idle", ContextWindow: stored, Status: consts.ACTIVE,
	}
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil).AnyTimes()
	m.session.EXPECT().UpdateContextWindow(gomock.Any(), int64(100), wantStored).Return(nil).Times(1)
	runner := heldRunner{events: []agentruntime.Event{reported}, release: make(chan struct{})}
	usageTurn(t, m, runner, func(int64) {
		defer close(runner.release)
		during(w)
	})
	return w, sess
}

func eventually(t *testing.T, w *windowEvents, want ...int) {
	t.Helper()
	require.Eventually(t, func() bool { return assert.ObjectsAreEqual(want, w.list()) }, 2*time.Second, 5*time.Millisecond,
		"want %v", want)
}

// 后端说「我没有自己的数字,跑的是这个模型」:会话行里以前存的数字作废,前端拿到按资料解析的
// 数字,且它不写进会话行。资料一换,还开着的这一轮当场换成新数字。
func TestTurn_WindowResolvedFromTheCatalogIsShownNotStored(t *testing.T) {
	replaceCatalog(t, usagekit.ModelEntry{Name: "glm-5.4", ContextLength: 1_000_000})
	w, sess := runHeldWindowTurn(t, 203_000, 0, agentruntime.ContextWindowUpdated{Model: "glm-5.4"},
		func(w *windowEvents) {
			eventually(t, w, 1_000_000)
			llmcatalog.Default().Replace(usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 750_000}}})
			eventually(t, w, 1_000_000, 750_000)
		})
	assert.Zero(t, sess.ContextWindow, "查资料得到的长度不能当成后端实测存下来")

	llmcatalog.Default().Replace(usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 500_000}}})
	assert.Equal(t, []int{1_000_000, 750_000}, w.list(), "轮已收尾,不再往它的流里发")
}

// 后端自己报出来的数字最优先:资料变化盖不掉它。
func TestTurn_WindowMeasuredByTheBackendSurvivesACatalogChange(t *testing.T) {
	replaceCatalog(t, usagekit.ModelEntry{Name: "glm-5.4", ContextLength: 1_000_000})
	w, sess := runHeldWindowTurn(t, 0, 258_400, agentruntime.ContextWindowUpdated{Tokens: 258_400, Model: "glm-5.4"},
		func(w *windowEvents) {
			eventually(t, w, 258_400)
			llmcatalog.Default().Replace(usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 750_000}}})
		})
	assert.Equal(t, []int{258_400}, w.list())
	assert.Equal(t, 258_400, sess.ContextWindow)
}
