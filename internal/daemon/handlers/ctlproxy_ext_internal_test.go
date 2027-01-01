package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/apphost"
	"github.com/agentre-hub/agentre/internal/pkg/ctlaccount"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/pkg/syncwire"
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
	notified map[string]map[string]bool
	running  map[extidentity.Subject]int
}

func (s *fakeExtSessions) Owner(conversationID string) (extidentity.Subject, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sub, ok := s.owners[conversationID]
	return sub, ok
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

type fakeExtHost struct {
	mu          sync.Mutex
	names       map[extidentity.Subject]string
	reqAccessFn func(ctx context.Context, appID string) error
	recorded    map[string]struct {
		sub    extidentity.Subject
		person string
	}
	redeemed    []string
	pluginTurns map[string]string
}

func (h *fakeExtHost) SubjectName(_ context.Context, sub extidentity.Subject) string {
	return h.names[sub]
}

func (h *fakeExtHost) RequestAppAccess(ctx context.Context, appID string) error {
	if h.reqAccessFn != nil {
		return h.reqAccessFn(ctx, appID)
	}
	return extidentity.ErrNotGranted
}

func (h *fakeExtHost) RecordSessionOwner(_ context.Context, conversationID string, sub extidentity.Subject, person string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.recorded == nil {
		h.recorded = make(map[string]struct {
			sub    extidentity.Subject
			person string
		})
	}
	h.recorded[conversationID] = struct {
		sub    extidentity.Subject
		person string
	}{sub: sub, person: person}
	return nil
}

func (h *fakeExtHost) RedeemBind(_ context.Context, pluginSyncID, code, externalID, name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if code != "123456" {
		return extidentity.ErrCodeInvalid
	}
	h.redeemed = append(h.redeemed, pluginSyncID+":"+externalID+":"+name)
	return nil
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

type fakeExtAccount struct {
	mu       sync.Mutex
	sends    []ctlaccount.SendInput
	sendErr  error
	waitFn   func(ctx context.Context, id string, timeout time.Duration) (ctlaccount.Reply, error)
	stops    []string
	answers  []ctlaccount.AnswerInput
	sessions []ctlaccount.SessionRow
	pending  map[string][]ctlaccount.PendingItem
	sendSeq  int
}

func (a *fakeExtAccount) Send(_ context.Context, in ctlaccount.SendInput) (ctlaccount.Reply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sendErr != nil {
		return ctlaccount.Reply{}, a.sendErr
	}
	a.sends = append(a.sends, in)
	cid := in.Session
	if cid == "" {
		a.sendSeq++
		cid = "conv-ext-1"
		if a.sendSeq > 1 {
			cid = "conv-ext-" + string(rune('0'+a.sendSeq))
		}
	}
	return ctlaccount.Reply{ConversationID: cid, Agent: in.Agent, Status: ctlaccount.StatusRunning}, nil
}

func (a *fakeExtAccount) Wait(ctx context.Context, id string, timeout time.Duration) (ctlaccount.Reply, error) {
	if a.waitFn != nil {
		return a.waitFn(ctx, id, timeout)
	}
	return ctlaccount.Reply{ConversationID: id, Status: ctlaccount.StatusIdle, Text: "done"}, nil
}

func (a *fakeExtAccount) Stop(_ context.Context, id string) (ctlaccount.StopReply, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stops = append(a.stops, id)
	return ctlaccount.StopReply{Stopped: true, Running: true}, nil
}

func (a *fakeExtAccount) Follow(context.Context, string, int64, func(*agentrewire.DurableNotification), func(string)) (string, error) {
	return ctlaccount.StatusIdle, nil
}

func (a *fakeExtAccount) ListSessions(_ context.Context, f ctlaccount.SessionFilter) ([]ctlaccount.SessionRow, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rows := append([]ctlaccount.SessionRow(nil), a.sessions...)
	if f.Limit > 0 && len(rows) > f.Limit {
		rows = rows[:f.Limit]
	}
	return rows, nil
}

func (a *fakeExtAccount) GetSession(_ context.Context, id string) (*ctlaccount.SessionDetail, error) {
	return &ctlaccount.SessionDetail{ID: id, Status: ctlaccount.StatusIdle}, nil
}

func (a *fakeExtAccount) Messages(_ context.Context, id string, _ int, _ int64, _ bool) (ctlaccount.MessagesPage, error) {
	return ctlaccount.MessagesPage{Session: id}, nil
}

func (a *fakeExtAccount) Pending(_ context.Context, id string) ([]ctlaccount.PendingItem, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]ctlaccount.PendingItem(nil), a.pending[id]...), nil
}

func (a *fakeExtAccount) Tail(_ context.Context, w io.Writer, _ string, _ string, _ bool) error {
	_, err := io.WriteString(w, "ok\n")
	return err
}

func (a *fakeExtAccount) Answer(_ context.Context, in ctlaccount.AnswerInput) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answers = append(a.answers, in)
	if in.Allow || in.Deny {
		return "approval", nil
	}
	return "question", nil
}

func (a *fakeExtAccount) Close() {}

type fakeAgentCatalogServer struct {
	agents []*agentrewire.CtlAgent
}

func (s *fakeAgentCatalogServer) Post(_ context.Context, _ string, body []byte) (int, []byte, error) {
	var req agentrewire.CtlRequest
	if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &req) != nil {
		return http.StatusBadRequest, []byte(`{"error":"bad"}`), nil //nolint:nilerr // HTTP 400 is an application response, not a transport error.
	}
	if req.GetList().GetKind() == agentrewire.CtlKind_CTL_KIND_AGENT {
		items := make([]*agentrewire.CtlResource, 0, len(s.agents))
		for _, a := range s.agents {
			items = append(items, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}})
		}
		raw, _ := protojson.Marshal(&agentrewire.CtlResponse{
			Result: &agentrewire.CtlResponse_List{List: &agentrewire.CtlListResponse{Items: items}},
		})
		return http.StatusOK, raw, nil
	}
	return http.StatusForbidden, []byte(`{"error":"unexpected"}`), nil
}

func (s *fakeAgentCatalogServer) Get(context.Context, string) (int, []byte, error) {
	return http.StatusNotFound, nil, nil
}

func doCtlReq(t *testing.T, h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		switch v := body.(type) {
		case []byte:
			buf.Write(v)
		default:
			require.NoError(t, json.NewEncoder(&buf).Encode(v))
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeErrResp(t *testing.T, rec *httptest.ResponseRecorder) (errMsg, code string) {
	t.Helper()
	var out struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return out.Error, out.Code
}

// Given 应用与插件通过 extidentity 令牌访问 agentred ctlproxy，
// When  调用各控制路由，
// Then  按 extidentity.CtlGate 策略放行或返回带 code 的拒绝、带 TurnOrigin 经 CtlAccount 派发并登记归属。
func TestCtlProxy_ExtIdentity_AppAndPluginPolicyAndExecution(t *testing.T) {
	issuer := extidentity.NewIssuer()
	appSub := extidentity.Subject{Kind: extidentity.KindApp, ID: "demo-app"}
	appTok, err := issuer.Issue(appSub)
	require.NoError(t, err)
	plgSub := extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plg-tg"}
	plgTok, err := issuer.Issue(plgSub)
	require.NoError(t, err)

	grants := &fakeExtGrants{
		apps: map[string]extidentity.AppGrant{
			"demo-app": {Enabled: false, AgentSyncIDs: nil},
		},
		plugins: map[string]extidentity.PluginGrant{
			"plg-tg": {
				Enabled:            true,
				CanReply:           true,
				CanApprove:         true,
				CanCreate:          true,
				CreateAgentSyncIDs: []string{"ag-1"},
				People:             []extidentity.Person{{ExternalID: "tg:42", Name: "Alice"}},
			},
		},
	}
	sessions := &fakeExtSessions{
		owners: map[string]extidentity.Subject{
			"conv-foreign": {Kind: extidentity.KindApp, ID: "other-app"},
		},
		notified: map[string]map[string]bool{
			"plg-tg": {"conv-notified": true},
		},
		running: map[extidentity.Subject]int{},
	}
	host := &fakeExtHost{
		names: map[extidentity.Subject]string{
			appSub: "Demo App",
			plgSub: "Telegram",
		},
		reqAccessFn: func(_ context.Context, appID string) error {
			grants.mu.Lock()
			grants.apps[appID] = extidentity.AppGrant{Enabled: true, AgentSyncIDs: []string{"ag-1"}}
			grants.mu.Unlock()
			return nil
		},
	}
	acct := &fakeExtAccount{
		sessions: []ctlaccount.SessionRow{
			{ID: "conv-ext-1", Status: ctlaccount.StatusIdle},
			{ID: "conv-foreign", Status: ctlaccount.StatusIdle},
			{ID: "conv-notified", Status: ctlaccount.StatusWaiting},
		},
		pending: map[string][]ctlaccount.PendingItem{
			"conv-notified": {{ID: "req-1", Session: "conv-notified", Kind: "approval"}},
		},
	}
	srv := &fakeAgentCatalogServer{
		agents: []*agentrewire.CtlAgent{
			{Id: 1, SyncId: "ag-1", Name: "Coder"},
			{Id: 2, SyncId: "ag-2", Name: "SecretAgent"},
		},
	}

	policy := extidentity.NewPolicy(grants, sessions)
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: NewCtlSessions(func() string { return "http://127.0.0.1:1" }),
		Server:   srv,
		Account:  func() (CtlAccount, error) { return acct, nil },
		Ext: &CtlExtIdentity{
			Verifier: issuer,
			Gate:     extidentity.NewCtlGate(policy),
			Grants:   grants,
			Sessions: sessions,
			Host:     host,
		},
	})

	// 1. 应用访问不允许的路由 -> 403 + code=not_allowed / approval_forbidden
	rec := doCtlReq(t, h, http.MethodPost, "/ctl/v1/projects", appTok, map[string]any{})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code := decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrNotAllowed.Code, code)

	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/answer-permission", appTok, map[string]any{})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrApprovalForbidden.Code, code)

	// 2. 应用带 --as 或 isolated -> 在 RequestAppAccess 之前即被拒
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", appTok, map[string]any{"agent": "Coder", "text": "hi", "as": "tg:42"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrNotAllowed.Code, code)

	// 3. 应用首次 send：触发 RequestAppAccess -> 批准后解析 agent -> CheckCreate -> 带 TurnOrigin 派发并登记归属
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", appTok, map[string]any{"agent": "Coder", "text": "build report"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, acct.sends, 1)
	require.NotNil(t, acct.sends[0].Origin)
	assert.Equal(t, "app", acct.sends[0].Origin.GetKind())
	assert.Equal(t, "Demo App", acct.sends[0].Origin.GetName())
	assert.Equal(t, appSub, host.recorded["conv-ext-1"].sub)
	sessions.owners["conv-ext-1"] = appSub

	// 4. 应用调用 agents 只看到已授权的 ag-1，看不到 ag-2
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/agents", appTok, map[string]any{})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Coder")
	assert.NotContains(t, rec.Body.String(), "SecretAgent")

	// 5. 应用越权操作别人的会话 -> 403 not_your_session；回答审批 -> 403 approval_forbidden
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/conversation", appTok, map[string]any{"conversationId": "conv-foreign"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrNotYourSession.Code, code)

	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/answer", appTok, map[string]any{
		"conversationId": "conv-ext-1", "requestId": "req-1", "decision": "allow",
	})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrApprovalForbidden.Code, code)

	// 6. 插件兑换绑定码 -> claimed
	bindBody, err := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Bind{Bind: &agentrewire.CtlBindRequest{
			Code: "123456", ExternalId: "tg:99", Name: "Bob",
		}},
	})
	require.NoError(t, err)
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/resources", plgTok, bindBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "claimed")

	// 7. 插件未绑定 --as -> 403 not_bound；已绑定 --as 创建会话带 TurnOrigin(plugin, Telegram, Alice)
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", plgTok, map[string]any{"agent": "Coder", "text": "hello", "as": "tg:unknown"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrNotBound.Code, code)

	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", plgTok, map[string]any{"agent": "Coder", "text": "hello from tg", "as": "tg:42"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, acct.sends, 2)
	require.NotNil(t, acct.sends[1].Origin)
	assert.Equal(t, "plugin", acct.sends[1].Origin.GetKind())
	assert.Equal(t, "Telegram", acct.sends[1].Origin.GetName())
	assert.Equal(t, "Alice", acct.sends[1].Origin.GetPerson())
	assert.Equal(t, "tg:42", host.recorded["conv-ext-2"].person)

	// 8. 插件对已通知会话回答审批：always 被拒，allow(once) 放行
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/answer", plgTok, map[string]any{
		"conversationId": "conv-notified", "requestId": "req-1", "decision": "always", "as": "tg:42",
	})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	_, code = decodeErrResp(t, rec)
	assert.Equal(t, extidentity.ErrApprovalForbidden.Code, code)

	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/answer", plgTok, map[string]any{
		"conversationId": "conv-notified", "requestId": "req-1", "decision": "allow", "as": "tg:42",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, acct.answers, 1)
	assert.True(t, acct.answers[0].Allow)
	assert.Equal(t, "Telegram · Alice", acct.answers[0].AnsweredBy)

	// 9. 插件回复已有会话即使未传 steer 也默认允许排队（会话运行中不拒跑）
	rec = doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", plgTok, map[string]any{
		"conversationId": "conv-notified", "text": "follow up while running", "as": "tg:42",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, acct.sends, 3)
	assert.True(t, acct.sends[2].Steer, "plugin replies must queue when session is running")

	// 10. 插件回答本机挂起审批卡时直接唤醒 CtlSessions 并署名 "<插件> · <绑定的人>"
	localSessions := NewCtlSessions(nil)
	localCh := localSessions.beginWait("conv-notified", &transcriptblocks.ToolApprovalBlock{
		RequestID: "req-local-1",
		ToolName:  "github.create_issue",
		Offers:    []string{"once", "session", "always", "deny"},
	}, make(chan struct{}))
	hWithLocal := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: localSessions,
		Account:  func() (CtlAccount, error) { return acct, nil },
		Ext: &CtlExtIdentity{
			Verifier: issuer,
			Gate:     extidentity.NewCtlGate(policy),
			Grants:   grants,
			Sessions: sessions,
			Host:     host,
		},
	})
	answersBefore := len(acct.answers)
	rec = doCtlReq(t, hWithLocal, http.MethodPost, "/ctl/v1/answer", plgTok, map[string]any{
		"conversationId": "conv-notified", "requestId": "req-local-1", "decision": "allow", "as": "tg:42",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, answersBefore, len(acct.answers), "local pending approval should be answered directly without round-tripping wire")
	select {
	case dec := <-localCh:
		assert.Equal(t, agenttool.DecisionOnce, dec.Kind)
		assert.Equal(t, "Telegram · Alice", dec.AnsweredBy)
	default:
		t.Fatal("expected local approval channel to receive plugin decision with AnsweredBy")
	}
}

type fakeCtlAppGateway struct {
	mu      sync.Mutex
	apps    map[string]apphost.App
	deleted []string
}

func (g *fakeCtlAppGateway) List() []apphost.App {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]apphost.App, 0, len(g.apps))
	for _, a := range g.apps {
		out = append(out, a)
	}
	return out
}

func (g *fakeCtlAppGateway) Get(appID string) (apphost.App, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.apps[appID]
	if !ok {
		return apphost.App{}, apphost.ErrNotFound
	}
	return a, nil
}

func (g *fakeCtlAppGateway) Install(_ context.Context, req apphost.InstallRequest) (apphost.App, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a := apphost.App{ID: "my-tool", Name: "My Tool", Kind: syncwire.AppKindProgram, State: apphost.StateRunning, Dir: req.Dir}
	if g.apps == nil {
		g.apps = make(map[string]apphost.App)
	}
	g.apps[a.ID] = a
	return a, nil
}

func (g *fakeCtlAppGateway) Control(_ context.Context, appID string, action apphost.Action) (apphost.App, error) {
	return g.Get(appID)
}

func (g *fakeCtlAppGateway) Update(_ context.Context, appID string, _ apphost.UpdateRequest) (apphost.App, error) {
	return g.Get(appID)
}

func (g *fakeCtlAppGateway) Delete(_ context.Context, appID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.apps, appID)
	g.deleted = append(g.deleted, appID)
	return nil
}

type stubApprovalSink struct {
	mu       sync.Mutex
	cards    []*transcriptblocks.ToolApprovalBlock
	resolved map[string]string
	doneCh   chan struct{}
	opened   chan string
}

func (s *stubApprovalSink) beginApproval(_ context.Context, blk *transcriptblocks.ToolApprovalBlock) (int64, error) {
	s.mu.Lock()
	s.cards = append(s.cards, blk)
	s.mu.Unlock()
	select {
	case s.opened <- blk.RequestID:
	default:
	}
	return 1, nil
}

func (s *stubApprovalSink) resolveApproval(_ context.Context, requestID, status, _ string, _ agenttool.Decision) {
	s.mu.Lock()
	if s.resolved == nil {
		s.resolved = make(map[string]string)
	}
	s.resolved[requestID] = status
	s.mu.Unlock()
}

func (s *stubApprovalSink) ended() <-chan struct{} { return s.doneCh }
func (s *stubApprovalSink) appendPluginPage(context.Context, transcriptblocks.PluginPageBlock) error {
	return nil
}
func (s *stubApprovalSink) appendPluginNotice(context.Context, transcriptblocks.PluginNoticeBlock) error {
	return nil
}

// Given 会话内 agent 调用 agrctl create app / list apps / delete app，
// When  通过 agentred ctlproxy 提交，
// Then  list 直接返回，create/delete 经现有会话审批卡批准后在本机执行，kind=web 被直接拒绝。
func TestCtlProxy_SessionAgent_CreateListDeleteAppWithApproval(t *testing.T) {
	ctlSess := NewCtlSessions(func() string { return "http://127.0.0.1:1" }).WithAnswerAuth(func(context.Context) error { return nil })
	ctlSess.bind(42, "peer-a", "conv-app-1", DesktopCtlSession{}, false)
	sink := &stubApprovalSink{doneCh: make(chan struct{}), opened: make(chan string, 2)}
	ctlSess.attachTurn(42, sink)
	tok := ctlSess.Credentials(1, 42).Token
	require.NotEmpty(t, tok)

	appsGW := &fakeCtlAppGateway{}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: ctlSess,
		Apps:     appsGW,
	})
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	post := func(body []byte) (int, string) {
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/ctl/v1/resources", bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := ts.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(raw)
	}

	// 1. kind=web 目录在审批前即被拒绝 (400)
	webDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<h1>x</h1>"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(webDir, "app.json"), []byte(`{"id":"web1","name":"Web1","version":"1.0.0","kind":"web","html":"index.html"}`), 0o600))
	webBody, _ := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
			Op:   agentrewire.CtlOp_CTL_OP_CREATE,
			Kind: agentrewire.CtlKind_CTL_KIND_APP,
			Resource: &agentrewire.CtlResource{
				Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: webDir}},
			},
		}},
	})
	status, bodyStr := post(webBody)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, bodyStr, "program apps")

	// 2. program 目录 -> 出审批卡 -> 批准后安装成功
	progDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(progDir, "app.json"),
		[]byte(`{"id":"my-tool","name":"My Tool","version":"1.0.0","kind":"program","run":["node","server.mjs"],"entry":"/"}`), 0o600))
	createBody, _ := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
			Op:   agentrewire.CtlOp_CTL_OP_CREATE,
			Kind: agentrewire.CtlKind_CTL_KIND_APP,
			Resource: &agentrewire.CtlResource{
				Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Dir: progDir}},
			},
		}},
	})
	type httpResult struct {
		status int
		body   string
	}
	respCh := make(chan httpResult, 1)
	go func() {
		s, b := post(createBody)
		respCh <- httpResult{s, b}
	}()

	var reqID string
	select {
	case reqID = <-sink.opened:
	case early := <-respCh:
		t.Fatalf("expected approval card, got early response %d: %s", early.status, early.body)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approval card")
	}
	_, err := ctlSess.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: "conv-app-1", RequestId: reqID, Decision: "once",
	})
	require.NoError(t, err)
	res := <-respCh
	require.Equal(t, http.StatusOK, res.status, res.body)
	assert.Contains(t, res.body, "my-tool")

	// 3. list apps 免审批返回已安装应用
	listBody, _ := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{Kind: agentrewire.CtlKind_CTL_KIND_APP}},
	})
	status, bodyStr = post(listBody)
	require.Equal(t, http.StatusOK, status)
	assert.Contains(t, bodyStr, "My Tool")

	// 4. delete app 经审批卡批准后删除应用
	delBody, _ := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
			Op:   agentrewire.CtlOp_CTL_OP_DELETE,
			Kind: agentrewire.CtlKind_CTL_KIND_APP,
			Resource: &agentrewire.CtlResource{
				Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Id: "my-tool"}},
			},
		}},
	})
	delCh := make(chan httpResult, 1)
	go func() {
		s, b := post(delBody)
		delCh <- httpResult{s, b}
	}()
	select {
	case reqID = <-sink.opened:
	case early := <-delCh:
		t.Fatalf("expected delete approval card, got early response %d: %s", early.status, early.body)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for delete approval card")
	}
	_, err = ctlSess.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: "conv-app-1", RequestId: reqID, Decision: "once",
	})
	require.NoError(t, err)
	res = <-delCh
	require.Equal(t, http.StatusOK, res.status, res.body)
	assert.Equal(t, []string{"my-tool"}, appsGW.deleted)
}

func TestCtlProxy_ExtConversations_FiltersByOwnerBeforeLimit(t *testing.T) {
	issuer := extidentity.NewIssuer()
	appSub := extidentity.Subject{Kind: extidentity.KindApp, ID: "my-app"}
	appTok, err := issuer.Issue(appSub)
	require.NoError(t, err)

	grants := &fakeExtGrants{
		apps: map[string]extidentity.AppGrant{
			"my-app": {Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		},
	}
	sessions := &fakeExtSessions{
		owners: map[string]extidentity.Subject{
			"conv-mine-1": appSub,
			"conv-mine-2": appSub,
			"conv-mine-3": appSub,
		},
	}
	acct := &fakeExtAccount{
		sessions: []ctlaccount.SessionRow{
			{ID: "conv-other-1", Status: ctlaccount.StatusIdle},
			{ID: "conv-other-2", Status: ctlaccount.StatusIdle},
			{ID: "conv-other-3", Status: ctlaccount.StatusIdle},
			{ID: "conv-other-4", Status: ctlaccount.StatusIdle},
			{ID: "conv-other-5", Status: ctlaccount.StatusIdle},
			{ID: "conv-mine-1", Status: ctlaccount.StatusIdle},
			{ID: "conv-mine-2", Status: ctlaccount.StatusIdle},
			{ID: "conv-mine-3", Status: ctlaccount.StatusIdle},
		},
	}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: NewCtlSessions(func() string { return "http://127.0.0.1:1" }),
		Account:  func() (CtlAccount, error) { return acct, nil },
		Ext: &CtlExtIdentity{
			Verifier: issuer,
			Gate:     extidentity.NewCtlGate(extidentity.NewPolicy(grants, sessions)),
			Grants:   grants,
			Sessions: sessions,
			Host:     &fakeExtHost{},
		},
	})

	rec := doCtlReq(t, h, http.MethodPost, "/ctl/v1/conversations", appTok, map[string]any{"limit": 2})
	require.Equal(t, http.StatusOK, rec.Code)

	var body struct {
		Sessions []ctlaccount.SessionRow `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Sessions, 2, "must filter by owner before applying limit")
	assert.Equal(t, "conv-mine-1", body.Sessions[0].ID)
	assert.Equal(t, "conv-mine-2", body.Sessions[1].ID)
}

func TestCtlProxy_ExtSend_FailedContinueDropsPluginTurnMark(t *testing.T) {
	issuer := extidentity.NewIssuer()
	plugSub := extidentity.Subject{Kind: extidentity.KindPlugin, ID: "plug-tg"}
	plugTok, err := issuer.Issue(plugSub)
	require.NoError(t, err)

	grants := &fakeExtGrants{
		plugins: map[string]extidentity.PluginGrant{
			"plug-tg": {
				Enabled:  true,
				CanReply: true,
				People:   []extidentity.Person{{ExternalID: "tg:42", Name: "Alice"}},
			},
		},
	}
	sessions := &fakeExtSessions{
		notified: map[string]map[string]bool{
			"plug-tg": {"conv-human": true},
		},
	}
	host := &fakeExtHost{}
	acct := &fakeExtAccount{sendErr: errors.New("remote device offline")}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: NewCtlSessions(func() string { return "http://127.0.0.1:1" }),
		Account:  func() (CtlAccount, error) { return acct, nil },
		Ext: &CtlExtIdentity{
			Verifier: issuer,
			Gate:     extidentity.NewCtlGate(extidentity.NewPolicy(grants, sessions)),
			Grants:   grants,
			Sessions: sessions,
			Host:     host,
		},
	})

	rec := doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", plugTok, map[string]any{
		"conversationId": "conv-human",
		"text":           "hi",
		"as":             "tg:42",
	})
	assert.NotEqual(t, http.StatusOK, rec.Code)

	host.mu.Lock()
	_, stillMarked := host.pluginTurns["conv-human"]
	host.mu.Unlock()
	assert.False(t, stillMarked, "failed Send must drop the plugin turn mark")
}

func TestCtlProxy_ExtSend_WaitReleasesReserveBeforeWaiting(t *testing.T) {
	issuer := extidentity.NewIssuer()
	appSub := extidentity.Subject{Kind: extidentity.KindApp, ID: "wait-app"}
	appTok, err := issuer.Issue(appSub)
	require.NoError(t, err)

	grants := &fakeExtGrants{
		apps: map[string]extidentity.AppGrant{
			"wait-app": {Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		},
	}
	sessions := &fakeExtSessions{
		owners:  map[string]extidentity.Subject{},
		running: map[extidentity.Subject]int{},
	}
	// RecordSessionOwner 把新会话记为运行中，模拟生产里 Sessions.Running 立刻计入已创建会话。
	host := &fakeExtHost{}
	waitEntered := make(chan string, 4)
	releaseWait := make(chan struct{})
	acct := &fakeExtAccount{
		waitFn: func(_ context.Context, id string, _ time.Duration) (ctlaccount.Reply, error) {
			sessions.mu.Lock()
			sessions.running[appSub]++
			sessions.mu.Unlock()
			waitEntered <- id
			<-releaseWait
			return ctlaccount.Reply{ConversationID: id, Status: ctlaccount.StatusIdle, Text: "ok"}, nil
		},
	}
	srv := &fakeAgentCatalogServer{
		agents: []*agentrewire.CtlAgent{{Id: 1, SyncId: "ag-1", Name: "Worker"}},
	}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: NewCtlSessions(func() string { return "http://127.0.0.1:1" }),
		Server:   srv,
		Account:  func() (CtlAccount, error) { return acct, nil },
		Ext: &CtlExtIdentity{
			Verifier: issuer,
			Gate:     extidentity.NewCtlGate(extidentity.NewPolicy(grants, sessions)),
			Grants:   grants,
			Sessions: sessions,
			Host:     host,
		},
	})

	// 默认并发上限为 3；发起 2 个带 wait=true 的并发请求并阻塞在 Wait 中后，
	// 第 3 个并发创建必须成功（不能因为 Wait 期间继续占着 Reserve 槽位被双倍计数成 4 而 429）。
	done := make(chan int, 2)
	for range 2 {
		go func() {
			rec := doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", appTok, map[string]any{
				"agent": "Worker",
				"text":  "task",
				"wait":  true,
			})
			done <- rec.Code
		}()
	}
	<-waitEntered
	<-waitEntered

	third := doCtlReq(t, h, http.MethodPost, "/ctl/v1/send", appTok, map[string]any{
		"agent": "Worker",
		"text":  "third task",
	})
	close(releaseWait)
	code1 := <-done
	code2 := <-done

	assert.Equal(t, http.StatusOK, code1)
	assert.Equal(t, http.StatusOK, code2)
	assert.Equal(t, http.StatusOK, third.Code, "waiting sends must release Reserve before Wait so concurrency limit is not double-counted: %s", third.Body.String())
}

type ctxCheckingAppGateway struct {
	fakeCtlAppGateway
	onDelete     func()
	mu           sync.Mutex
	deleteCtxErr error
}

func (g *ctxCheckingAppGateway) Delete(ctx context.Context, appID string) error {
	if g.onDelete != nil {
		g.onDelete()
	}
	g.mu.Lock()
	g.deleteCtxErr = ctx.Err()
	g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return g.fakeCtlAppGateway.Delete(ctx, appID)
}

func TestCtlProxy_SessionAppWrite_ApprovedCompletesWhenCallerDisconnects(t *testing.T) {
	ctlSess := NewCtlSessions(func() string { return "http://127.0.0.1:1" }).
		WithAnswerAuth(func(context.Context) error { return nil })
	ctlSess.bind(43, "peer-a", "conv-app-cancel", DesktopCtlSession{}, false)
	sink := &stubApprovalSink{doneCh: make(chan struct{}), opened: make(chan string, 2)}
	ctlSess.attachTurn(43, sink)
	tok := ctlSess.Credentials(1, 43).Token
	require.NotEmpty(t, tok)

	reqCtx, cancelReq := context.WithCancel(context.Background())
	appsGW := &ctxCheckingAppGateway{
		fakeCtlAppGateway: fakeCtlAppGateway{
			apps: map[string]apphost.App{
				"my-tool": {ID: "my-tool", Name: "My Tool", Kind: "program"},
			},
		},
		// 批准后立即模拟调用方断开连接，验证执行阶段已脱离请求 ctx 取消。
		onDelete: cancelReq,
	}
	h := NewCtlProxyHandler(CtlProxyDeps{
		Sessions: ctlSess,
		Apps:     appsGW,
	})

	delBody, _ := protojson.Marshal(&agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
			Op:   agentrewire.CtlOp_CTL_OP_DELETE,
			Kind: agentrewire.CtlKind_CTL_KIND_APP,
			Resource: &agentrewire.CtlResource{
				Doc: &agentrewire.CtlResource_App{App: &agentrewire.CtlApp{Id: "my-tool"}},
			},
		}},
	})

	req := httptest.NewRequest(http.MethodPost, ctlResourcesPath, bytes.NewReader(delBody)).WithContext(reqCtx)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()

	served := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(served)
	}()

	var reqID string
	select {
	case reqID = <-sink.opened:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approval card")
	}

	_, err := ctlSess.AnswerToolApproval(context.Background(), &agentrewire.ToolApprovalAnswerRequest{
		ConversationId: "conv-app-cancel", RequestId: reqID, Decision: "once",
	})
	require.NoError(t, err)

	<-served
	appsGW.mu.Lock()
	ctxErr := appsGW.deleteCtxErr
	appsGW.mu.Unlock()
	assert.NoError(t, ctxErr, "approved app write must run with context.WithoutCancel(ctx)")
	assert.Equal(t, []string{"my-tool"}, appsGW.deleted)
}
