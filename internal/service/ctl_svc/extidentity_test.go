package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

type fakeExtGrants struct {
	mu      sync.RWMutex
	apps    map[string]extidentity.AppGrant
	plugins map[string]extidentity.PluginGrant
}

func (g *fakeExtGrants) App(id string) (extidentity.AppGrant, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	v, ok := g.apps[id]
	return v, ok
}

func (g *fakeExtGrants) Plugin(syncID string) (extidentity.PluginGrant, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	v, ok := g.plugins[syncID]
	return v, ok
}

type fakeExtSessions struct {
	mu       sync.RWMutex
	owners   map[string]extidentity.Subject
	running  map[extidentity.Subject]int
	notified map[string]map[string]bool
}

func (s *fakeExtSessions) Owner(conversationID string) (extidentity.Subject, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.owners[conversationID]
	return v, ok
}

func (s *fakeExtSessions) Running(sub extidentity.Subject) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running[sub]
}

func (s *fakeExtSessions) Notified(pluginSyncID, conversationID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.notified[pluginSyncID][conversationID]
}

type recordedOwner struct {
	conversationID string
	subject        extidentity.Subject
	person         string
}

type fakeExtHost struct {
	mu           sync.Mutex
	names        map[extidentity.Subject]string
	requestFn    func(ctx context.Context, appID string) error
	recorded     []recordedOwner
	bindings     *extidentity.Bindings
	accessPrompt int
	pluginTurns  map[string]string
}

func (h *fakeExtHost) SubjectName(_ context.Context, sub extidentity.Subject) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.names[sub]
}

func (h *fakeExtHost) RequestAppAccess(ctx context.Context, appID string) error {
	h.mu.Lock()
	h.accessPrompt++
	fn := h.requestFn
	h.mu.Unlock()
	if fn != nil {
		return fn(ctx, appID)
	}
	return extidentity.ErrNotGranted
}

func (h *fakeExtHost) RecordSessionOwner(_ context.Context, conversationID string, sub extidentity.Subject, person string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recorded = append(h.recorded, recordedOwner{conversationID: conversationID, subject: sub, person: person})
	return nil
}

func (h *fakeExtHost) RedeemBind(_ context.Context, pluginSyncID, code, externalID, name string) error {
	if h.bindings == nil {
		return extidentity.ErrCodeInvalid
	}
	return h.bindings.Redeem(pluginSyncID, code, externalID, name)
}

func (h *fakeExtHost) NotePluginTurn(conversationID, pluginSyncID, externalID string) func() {
	h.mu.Lock()
	if h.pluginTurns == nil {
		h.pluginTurns = make(map[string]string)
	}
	val := pluginSyncID + ":" + externalID
	h.pluginTurns[conversationID] = val
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		if h.pluginTurns[conversationID] == val {
			delete(h.pluginTurns, conversationID)
		}
		h.mu.Unlock()
	}
}

func newExtTestEnv(t *testing.T) (
	*ctlSvc,
	http.Handler,
	*extidentity.Issuer,
	*fakeExtGrants,
	*fakeExtSessions,
	*fakeExtHost,
	*fakeChat,
	*fakeConversations,
) {
	t.Helper()
	issuer := extidentity.NewIssuer()
	grants := &fakeExtGrants{
		apps: map[string]extidentity.AppGrant{
			"status-panel": {Enabled: true, AgentSyncIDs: []string{"sync-planner"}},
		},
		plugins: map[string]extidentity.PluginGrant{
			"plug-tg": {
				Enabled:            true,
				CanReply:           true,
				CanApprove:         true,
				CanCreate:          true,
				CreateAgentSyncIDs: []string{"sync-planner"},
				People:             []extidentity.Person{{ExternalID: "tg:42", Name: "Alice"}},
			},
		},
	}
	sessions := &fakeExtSessions{
		owners: map[string]extidentity.Subject{
			convA: {Kind: extidentity.KindApp, ID: "status-panel"},
			convB: {Kind: extidentity.KindPlugin, ID: "plug-tg"},
		},
		running: map[extidentity.Subject]int{},
		notified: map[string]map[string]bool{
			"plug-tg": {convA: true},
		},
	}
	policy := extidentity.NewPolicy(grants, sessions)
	host := &fakeExtHost{
		names: map[extidentity.Subject]string{
			{Kind: extidentity.KindApp, ID: "status-panel"}:  "状态面板",
			{Kind: extidentity.KindPlugin, ID: "plug-tg"}:    "Telegram",
			{Kind: extidentity.KindApp, ID: "ungranted-app"}: "未授权应用",
		},
		bindings: extidentity.NewBindings(nil),
	}

	planner := &agent_entity.Agent{ID: 1, Name: "planner", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "sync-planner"}}
	other := &agent_entity.Agent{ID: 2, Name: "other", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "sync-other"}}
	agents := &fakeAgents{
		list:   []*agent_entity.Agent{planner, other},
		byName: map[string]*agent_entity.Agent{"planner": planner, "other": other},
		byID:   map[int64]*agent_entity.Agent{1: planner, 2: other},
	}
	chat := &fakeChat{
		ensured:  &chat_svc.EnsureSessionResponse{SessionID: 100, Created: true},
		sendResp: &chat_svc.SendResponse{AssistantMessageID: 200, Stream: "s-1"},
	}
	cA := conv(100, convA, chat_svc.CtlStatusIdle)
	cA.AgentID, cA.AgentName = 1, "planner"
	cB := conv(42, convB, chat_svc.CtlStatusRunning)
	cB.AgentID, cB.AgentName = 1, "planner"
	convs := newFakeConversations(cA, cB)
	convs.list = []*chat_svc.CtlConversation{cA, cB}
	convs.detail = &chat_svc.CtlConversationDetail{}
	convs.messages = &chat_svc.CtlMessagesPage{Messages: []chat_svc.CtlMessage{{Role: "assistant", Text: "ok"}}}

	resData := fakeResourceData()
	resData.agents = []*agentrewire.CtlAgent{
		{Id: 1, Name: "planner", SyncId: "sync-planner"},
		{Id: 2, Name: "other", SyncId: "sync-other"},
	}

	svc := newCtlSvc()
	svc.token = testToken
	svc.RegisterDeps(agents, &fakeProjects{}, chat)
	svc.RegisterResources(resData.resources())
	svc.RegisterConversations(convs)
	svc.RegisterExtIdentity(ExtIdentityConfig{
		Verifier: issuer,
		Policy:   policy,
		Grants:   grants,
		Sessions: sessions,
		Host:     host,
	})
	return svc, svc.ControlHandler(), issuer, grants, sessions, host, chat, convs
}

func decodeErrBody(t *testing.T, rec *httptest.ResponseRecorder) (code, msg string) {
	t.Helper()
	var out struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), "body=%s", rec.Body.String())
	return out.Code, out.Error
}

func TestExtIdentity_AppSendCreate_RecordsOwnerSetsTurnOriginAndEnforcesPolicy(t *testing.T) {
	_, h, issuer, grants, sessions, host, chat, _ := newExtTestEnv(t)
	appSub := extidentity.Subject{Kind: extidentity.KindApp, ID: "status-panel"}
	appTok, err := issuer.Issue(appSub)
	require.NoError(t, err)

	t.Run("happy path records app_sessions owner and attaches app TurnOrigin", func(t *testing.T) {
		chat.lastSend = nil
		host.recorded = nil
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", appTok, `{"agent":"planner","text":"diagnose 502"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, chat.lastSend)
		require.Equal(t, &agentruntime.TurnOrigin{Kind: "app", Name: "状态面板"}, chat.lastSend.Origin)
		require.Len(t, host.recorded, 1)
		assert.Equal(t, recordedOwner{conversationID: convA, subject: appSub, person: ""}, host.recorded[0])
	})

	t.Run("app using --as is rejected with not_allowed", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", appTok, `{"agent":"planner","as":"tg:42","text":"hi"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_allowed", code)
	})

	t.Run("app overriding permissionMode is rejected", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", appTok, `{"agent":"planner","permissionMode":"bypassPermissions","text":"hi"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_allowed", code)
	})

	t.Run("ungranted agent returns agent_not_allowed", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", appTok, `{"agent":"other","text":"hi"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "agent_not_allowed", code)
	})

	t.Run("concurrency limit returns 429 busy", func(t *testing.T) {
		sessions.mu.Lock()
		sessions.running[appSub] = extidentity.DefaultMaxRunning
		sessions.mu.Unlock()
		defer func() {
			sessions.mu.Lock()
			sessions.running[appSub] = 0
			sessions.mu.Unlock()
		}()
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", appTok, `{"agent":"planner","text":"hi"}`)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "busy", code)
	})

	t.Run("list agents and list sessions are filtered to granted/owned items only", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/ctl/v1/agents", appTok, "")
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "planner")
		assert.NotContains(t, rec.Body.String(), "other")

		rec = postResources(t, h, appTok, `{"list":{"kind":"CTL_KIND_AGENT"}}`)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), "planner")
		assert.NotContains(t, rec.Body.String(), "other")

		rec = do(t, h, http.MethodPost, "/ctl/v1/conversations", appTok, `{}`)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Contains(t, rec.Body.String(), convA)
		assert.NotContains(t, rec.Body.String(), convB)
	})

	t.Run("app cannot read or stop another session or approve", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/ctl/v1/messages", appTok, `{"conversationId":"`+convB+`"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_your_session", code)

		rec = do(t, h, http.MethodPost, "/ctl/v1/answer", appTok, `{"conversationId":"`+convA+`","requestId":"r1","decision":"allow"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ = decodeErrBody(t, rec)
		assert.Equal(t, "approval_forbidden", code)

		rec = postResources(t, h, appTok, `{"bind":{"code":"123456","externalId":"tg:1","name":"Bob"}}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ = decodeErrBody(t, rec)
		assert.Equal(t, "not_allowed", code)
	})

	t.Run("revoking app grant immediately blocks follow-up operations", func(t *testing.T) {
		grants.mu.Lock()
		grants.apps["status-panel"] = extidentity.AppGrant{Enabled: false}
		grants.mu.Unlock()
		rec := do(t, h, http.MethodPost, "/ctl/v1/messages", appTok, `{"conversationId":"`+convA+`"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_granted", code)
	})
}

func TestExtIdentity_AppSend_WaitsForFirstGrantAndRespectsCancel(t *testing.T) {
	_, h, issuer, grants, _, host, chat, _ := newExtTestEnv(t)
	ungranted := extidentity.Subject{Kind: extidentity.KindApp, ID: "ungranted-app"}
	tok, err := issuer.Issue(ungranted)
	require.NoError(t, err)

	access := extidentity.NewAccessRequests(nil, 2*time.Second)
	prompted := make(chan struct{}, 2)
	host.requestFn = func(ctx context.Context, appID string) error {
		dec, err := access.Request(ctx, appID, 0, func() { prompted <- struct{}{} })
		if err != nil {
			return err
		}
		grants.mu.Lock()
		grants.apps[appID] = extidentity.AppGrant{Enabled: dec.Allow, AgentSyncIDs: dec.AgentSyncIDs}
		grants.mu.Unlock()
		return nil
	}

	t.Run("request waits on AccessRequests and proceeds when user grants", func(t *testing.T) {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- do(t, h, http.MethodPost, "/ctl/v1/send", tok, `{"agent":"planner","text":"hello"}`)
		}()
		<-prompted
		_, ok := access.Answer("ungranted-app", true, []string{"sync-planner"})
		require.True(t, ok)

		rec := <-done
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, chat.lastSend)
		assert.Equal(t, &agentruntime.TurnOrigin{Kind: "app", Name: "未授权应用"}, chat.lastSend.Origin)
	})

	t.Run("canceling request context aborts AccessRequests wait", func(t *testing.T) {
		grants.mu.Lock()
		delete(grants.apps, "ungranted-app")
		grants.mu.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			r := httptest.NewRequest(http.MethodPost, "/ctl/v1/send",
				jsonBody(t, map[string]any{"agent": "planner", "text": "wait"})).WithContext(ctx)
			r.Header.Set("Authorization", "Bearer "+tok)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			done <- rec
		}()
		<-prompted
		cancel()
		rec := <-done
		assert.Equal(t, http.StatusRequestTimeout, rec.Code)
	})
}

func TestExtIdentity_PluginBindSendStopAndAnswer(t *testing.T) {
	_, h, issuer, _, _, host, chat, convs := newExtTestEnv(t)
	plugSub := extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plug-tg"}
	plugTok, err := issuer.Issue(plugSub)
	require.NoError(t, err)

	t.Run("bind redeems 6-digit code and rejects invalid code", func(t *testing.T) {
		ch, err := host.bindings.BindStart("plug-tg")
		require.NoError(t, err)

		bad := postResources(t, h, plugTok, `{"bind":{"code":"000000","externalId":"tg:99","name":"Bob"}}`)
		assert.Equal(t, http.StatusBadRequest, bad.Code)
		code, _ := decodeErrBody(t, bad)
		assert.Equal(t, "code_invalid", code)

		okRec := postResources(t, h, plugTok, `{"bind":{"code":"`+ch.Code+`","externalId":"tg:99","name":"Bob"}}`)
		require.Equal(t, http.StatusOK, okRec.Code, okRec.Body.String())
		assert.Contains(t, okRec.Body.String(), `"claimed"`)
		assert.Contains(t, okRec.Body.String(), `"Bob"`)
	})

	t.Run("plugin send without --as or unbound --as returns not_bound", func(t *testing.T) {
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"agent":"sync-planner","text":"hi"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_bound", code)

		rec = do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"agent":"sync-planner","as":"tg:stranger","text":"hi"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ = decodeErrBody(t, rec)
		assert.Equal(t, "not_bound", code)
	})

	t.Run("plugin send resolves agent by syncId, records owner+person, and sets TurnOrigin", func(t *testing.T) {
		chat.lastSend = nil
		host.recorded = nil
		rec := do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"agent":"sync-planner","as":"tg:42","text":"check"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, chat.lastSend)
		assert.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, chat.lastSend.Origin)
		assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"}, chat.lastSend.EventOrigin)
		assert.Equal(t, "check", chat.lastEnsure.Title)
		require.Len(t, host.recorded, 1)
		assert.Equal(t, recordedOwner{conversationID: convA, subject: plugSub, person: "tg:42"}, host.recorded[0])
	})

	t.Run("plugin reply while running queues automatically without explicit steer flag", func(t *testing.T) {
		convs.lastSteerOrigin = nil

		rec := do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"conversationId":"`+convB+`","as":"tg:42","text":"queued follow-up"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, convs.lastSteerOrigin)
		assert.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, convs.lastSteerOrigin.Display)
		assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"}, convs.lastSteerOrigin.Event)
	})

	t.Run("plugin steer while running carries display TurnOrigin and event Origin", func(t *testing.T) {
		convs.lastSteerOrigin = nil

		rec := do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"conversationId":"`+convB+`","as":"tg:42","steer":true,"text":"also check disk"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, convs.lastSteerOrigin)
		assert.Equal(t, &agentruntime.TurnOrigin{Kind: "plugin", Name: "Telegram", Person: "Alice"}, convs.lastSteerOrigin.Display)
		assert.Equal(t, &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"}, convs.lastSteerOrigin.Event)
	})

	t.Run("plugin stop allowed on owned session, denied on notified-only session", func(t *testing.T) {
		chat.stopped = false
		rec := do(t, h, http.MethodPost, "/ctl/v1/stop", plugTok, `{"conversationId":"`+convB+`","as":"tg:42"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.True(t, chat.stopped)

		rec = do(t, h, http.MethodPost, "/ctl/v1/stop", plugTok, `{"conversationId":"`+convA+`","as":"tg:42"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "not_your_session", code)
	})

	t.Run("plugin answer records once/deny only and sets answered_by Plugin · Person", func(t *testing.T) {
		convs.approvals = []chat_svc.CtlPendingApproval{{RequestID: "apr-1", Kind: "plugin", Title: "github"}}
		convs.answeredApproval = nil

		rec := do(t, h, http.MethodPost, "/ctl/v1/answer", plugTok, `{"conversationId":"`+convA+`","requestId":"apr-1","decision":"allow","as":"tg:42"}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, convs.answeredApproval)
		assert.Equal(t, agenttool.DecisionOnce, convs.lastApprovalDecision.Kind)
		assert.Equal(t, "Telegram · Alice", convs.lastApprovalDecision.AnsweredBy)

		// Attempting always/session from plugin is forbidden.
		rec = do(t, h, http.MethodPost, "/ctl/v1/answer", plugTok, `{"conversationId":"`+convA+`","requestId":"apr-1","decision":"always","as":"tg:42"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
		code, _ := decodeErrBody(t, rec)
		assert.Equal(t, "approval_forbidden", code)

		// Missing item returns 404 with code already_handled.
		convs.approvals = nil
		convs.pending = wire.SessionPendingWaitersResult{}
		rec = do(t, h, http.MethodPost, "/ctl/v1/answer", plugTok, `{"conversationId":"`+convA+`","requestId":"apr-1","decision":"allow","as":"tg:42"}`)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		code, _ = decodeErrBody(t, rec)
		assert.Equal(t, "already_handled", code)
	})

	t.Run("plugin cannot access disallowed routes like agents or wait", func(t *testing.T) {
		rec := do(t, h, http.MethodGet, "/ctl/v1/agents", plugTok, "")
		assert.Equal(t, http.StatusForbidden, rec.Code)
		rec = do(t, h, http.MethodPost, "/ctl/v1/wait", plugTok, `{"conversationId":"`+convB+`"}`)
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})
}

// Given 专用身份调用 send，When 它想换别人会话的模型设置、或开一个侧栏看不见的会话，Then 一律拒绝。
func TestExtIdentity_SendOptionsThatOutliveOrHideTheTurnAreRefused(t *testing.T) {
	_, h, issuer, _, _, _, chat, _ := newExtTestEnv(t)
	plugTok, err := issuer.Issue(extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plug-tg"})
	require.NoError(t, err)
	appTok, err := issuer.Issue(extidentity.Subject{Kind: extidentity.KindApp, ID: "status-panel"})
	require.NoError(t, err)

	for name, tc := range map[string]struct{ token, body string }{
		"plugin changes the model of a notified session": {plugTok, `{"conversationId":"` + convA + `","as":"tg:42","text":"hi","model":"p/m"}`},
		"plugin changes the CLI model":                   {plugTok, `{"conversationId":"` + convA + `","as":"tg:42","text":"hi","cliModel":"m"}`},
		"plugin changes the effort":                      {plugTok, `{"conversationId":"` + convA + `","as":"tg:42","text":"hi","effort":"high"}`},
		"plugin picks an engine":                         {plugTok, `{"agent":"sync-planner","as":"tg:42","text":"hi","engine":"e"}`},
		"plugin picks a project":                         {plugTok, `{"agent":"sync-planner","as":"tg:42","text":"hi","projectId":3}`},
		"plugin starts a hidden session":                 {plugTok, `{"agent":"sync-planner","as":"tg:42","text":"hi","isolated":true}`},
		"app starts a hidden session":                    {appTok, `{"agent":"sync-planner","text":"hi","isolated":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			chat.lastSend = nil
			rec := do(t, h, http.MethodPost, "/ctl/v1/send", tc.token, tc.body)
			assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			code, _ := decodeErrBody(t, rec)
			assert.Equal(t, "not_allowed", code)
			assert.Nil(t, chat.lastSend)
		})
	}
}

func jsonBody(t *testing.T, v any) *strings.Reader {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return strings.NewReader(string(b))
}

func TestExtIdentity_Conversations_FiltersByOwnerBeforeLimit(t *testing.T) {
	_, h, issuer, _, sessions, _, _, convs := newExtTestEnv(t)
	appSub := extidentity.Subject{Kind: extidentity.KindApp, ID: "status-panel"}
	appTok, err := issuer.Issue(appSub)
	require.NoError(t, err)

	sessions.owners["conv-mine-1"] = appSub
	sessions.owners["conv-mine-2"] = appSub
	sessions.owners["conv-mine-3"] = appSub
	convs.list = []*chat_svc.CtlConversation{
		{SessionID: 1, ConversationID: "conv-other-1", Status: chat_svc.CtlStatusIdle},
		{SessionID: 2, ConversationID: "conv-other-2", Status: chat_svc.CtlStatusIdle},
		{SessionID: 3, ConversationID: "conv-other-3", Status: chat_svc.CtlStatusIdle},
		{SessionID: 4, ConversationID: "conv-mine-1", Status: chat_svc.CtlStatusIdle},
		{SessionID: 5, ConversationID: "conv-mine-2", Status: chat_svc.CtlStatusIdle},
		{SessionID: 6, ConversationID: "conv-mine-3", Status: chat_svc.CtlStatusIdle},
	}

	rec := do(t, h, http.MethodPost, "/ctl/v1/conversations", appTok, `{"limit":2}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		Sessions []struct {
			ID string `json:"id"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Len(t, resp.Sessions, 2, "must filter by owner before applying limit")
	assert.Equal(t, "conv-mine-1", resp.Sessions[0].ID)
	assert.Equal(t, "conv-mine-2", resp.Sessions[1].ID)
}

func TestExtIdentity_PluginSendFailureDropsTurnMark(t *testing.T) {
	_, h, issuer, _, sessions, host, chat, convs := newExtTestEnv(t)
	plugTok, err := issuer.Issue(extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plug-tg"})
	require.NoError(t, err)

	sessions.notified["plug-tg"] = map[string]bool{convA: true}
	convs.sessions[100] = &chat_svc.CtlConversation{SessionID: 100, ConversationID: convA, AgentID: 7, Status: chat_svc.CtlStatusIdle}
	chat.sendErr = errors.New("remote device offline")

	rec := do(t, h, http.MethodPost, "/ctl/v1/send", plugTok, `{"conversationId":"`+convA+`","text":"hi","as":"tg:42"}`)
	assert.NotEqual(t, http.StatusOK, rec.Code)

	host.mu.Lock()
	_, stillMarked := host.pluginTurns[convA]
	host.mu.Unlock()
	assert.False(t, stillMarked, "failed Send must drop the plugin turn mark")
}

func TestExtIdentity_PluginAnswerApproval_AcceptsOnceDecision(t *testing.T) {
	_, h, issuer, _, sessions, _, _, convs := newExtTestEnv(t)
	plugTok, err := issuer.Issue(extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plug-tg"})
	require.NoError(t, err)

	sessions.notified["plug-tg"] = map[string]bool{convA: true}
	convs.sessions[100] = &chat_svc.CtlConversation{SessionID: 100, ConversationID: convA, AgentID: 7, Status: chat_svc.CtlStatusWaiting}
	convs.approvals = []chat_svc.CtlPendingApproval{{RequestID: "req-once", Title: "deploy"}}

	rec := do(t, h, http.MethodPost, "/ctl/v1/answer", plugTok, `{"conversationId":"`+convA+`","requestId":"req-once","decision":"once","as":"tg:42"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, agenttool.DecisionOnce, convs.lastApprovalDecision.Kind)
}
