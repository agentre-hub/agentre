package plugingate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ── Test fakes ────────────────────────────────────────────────────────────────

type fakeHost struct {
	mu        sync.Mutex
	statuses  map[string]pluginhost.Status
	skills    map[string][]pluginhost.Skill
	skillText map[string]string // syncID+"/"+skill+"/"+path -> text
	skillErr  map[string]error
	resources map[string]*pluginhost.PageResource // syncID+"|"+uri
	resErr    map[string]error
	callFn    func(ctx context.Context, syncID, tool string, args json.RawMessage) (*pluginhost.Result, error)
	calls     []hostCallRecord
}

type hostCallRecord struct {
	SyncID string
	Tool   string
	Args   string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		statuses:  make(map[string]pluginhost.Status),
		skills:    make(map[string][]pluginhost.Skill),
		skillText: make(map[string]string),
		skillErr:  make(map[string]error),
		resources: make(map[string]*pluginhost.PageResource),
		resErr:    make(map[string]error),
	}
}

func (f *fakeHost) Status(syncID string) pluginhost.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.statuses[syncID]
}

func (f *fakeHost) Tools(syncID string) []pluginhost.Tool {
	return f.Status(syncID).Tools
}

func (f *fakeHost) Call(ctx context.Context, syncID, tool string, args json.RawMessage) (*pluginhost.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, hostCallRecord{SyncID: syncID, Tool: tool, Args: string(args)})
	fn := f.callFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, syncID, tool, args)
	}
	return &pluginhost.Result{
		Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"local-ok"}`)},
	}, nil
}

func (f *fakeHost) ReadResource(_ context.Context, syncID, uri string) (*pluginhost.PageResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := syncID + "|" + uri
	if err, ok := f.resErr[key]; ok {
		return nil, err
	}
	if res, ok := f.resources[key]; ok {
		return res, nil
	}
	return nil, pluginhost.ErrResourceInvalid
}

func (f *fakeHost) Skills(syncID string) []pluginhost.Skill {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pluginhost.Skill(nil), f.skills[syncID]...)
}

func (f *fakeHost) ReadSkill(syncID, skill, relPath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if relPath == "" {
		relPath = "SKILL.md"
	}
	key := syncID + "/" + skill + "/" + relPath
	if err, ok := f.skillErr[key]; ok {
		return "", err
	}
	if txt, ok := f.skillText[key]; ok {
		return txt, nil
	}
	return "", pluginhost.ErrSkillNotFound
}

func (f *fakeHost) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeGrants struct {
	mu      sync.RWMutex
	plugins map[string]PluginGrant
}

func newFakeGrants(items ...PluginGrant) *fakeGrants {
	g := &fakeGrants{plugins: make(map[string]PluginGrant)}
	for _, it := range items {
		g.plugins[it.SyncID] = it
	}
	return g
}

func (g *fakeGrants) Set(p PluginGrant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.plugins[p.SyncID] = p
}

func (g *fakeGrants) Delete(syncID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.plugins, syncID)
}

func (g *fakeGrants) ListGranted(_ context.Context, agentSyncID string) ([]PluginGrant, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var out []PluginGrant
	for _, p := range g.plugins {
		if p.GrantedTo(agentSyncID) {
			out = append(out, p)
		}
	}
	return out, nil
}

func (g *fakeGrants) Get(_ context.Context, syncID string) (PluginGrant, bool, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	p, ok := g.plugins[syncID]
	return p, ok, nil
}

type fakeApprover struct {
	mu       sync.Mutex
	requests []ApprovalRequest
	askFn    func(ctx context.Context, req ApprovalRequest) (agenttool.Decision, error)
}

func (a *fakeApprover) Ask(ctx context.Context, req ApprovalRequest) (agenttool.Decision, error) {
	a.mu.Lock()
	a.requests = append(a.requests, req)
	fn := a.askFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
}

func (a *fakeApprover) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

type fakePersist struct {
	mu     sync.Mutex
	calls  [][2]string
	grants *fakeGrants
}

func (p *fakePersist) Always(_ context.Context, syncID, tool string) error {
	p.mu.Lock()
	p.calls = append(p.calls, [2]string{syncID, tool})
	g := p.grants
	p.mu.Unlock()
	if g != nil {
		g.mu.Lock()
		if rec, ok := g.plugins[syncID]; ok {
			if rec.ToolModes == nil {
				rec.ToolModes = make(map[string]string)
			}
			rec.ToolModes[tool] = ToolModeAllow
			g.plugins[syncID] = rec
		}
		g.mu.Unlock()
	}
	return nil
}

type fakeRouter struct {
	mu       sync.Mutex
	statuses map[string]RemotePluginStatus // fp+"|"+syncID
	callFn   func(ctx context.Context, fp string, req RouteCallRequest) (*RouteCallResult, error)
	calls    []RouteCallRequest
	openFn   func(ctx context.Context, fp string, req RouteOpenCallRequest) (Call, error)
	opened   []RouteOpenCallRequest
}

func newFakeRouter() *fakeRouter {
	return &fakeRouter{statuses: make(map[string]RemotePluginStatus)}
}

func (r *fakeRouter) Status(_ context.Context, fp, syncID string) (RemotePluginStatus, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.statuses[fp+"|"+syncID], nil
}

func (r *fakeRouter) Call(ctx context.Context, fp string, req RouteCallRequest) (*RouteCallResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	fn := r.callFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, fp, req)
	}
	return &RouteCallResult{
		Result: &pluginhost.Result{
			Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"remote-ok"}`)},
		},
	}, nil
}

func (r *fakeRouter) OpenCall(ctx context.Context, fp string, req RouteOpenCallRequest) (Call, error) {
	r.mu.Lock()
	r.opened = append(r.opened, req)
	fn := r.openFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, fp, req)
	}
	return nil, &DeviceOfflineError{Fingerprint: fp}
}

type fakePages struct {
	mu    sync.Mutex
	pages []PagePayload
	err   error
}

func (p *fakePages) Emit(_ context.Context, page PagePayload) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.pages = append(p.pages, page)
	return nil
}

type fakeSecrets struct {
	mu   sync.RWMutex
	data map[string]map[string]string
}

func newFakeSecrets() *fakeSecrets {
	return &fakeSecrets{data: make(map[string]map[string]string)}
}

func (s *fakeSecrets) Get(syncID, key string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.data[syncID][key]
	return v, ok, nil
}

func (s *fakeSecrets) Set(syncID, key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data[syncID] == nil {
		s.data[syncID] = make(map[string]string)
	}
	s.data[syncID][key] = value
	return nil
}

func (s *fakeSecrets) Delete(syncID, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data[syncID], key)
	return nil
}

func (s *fakeSecrets) Keys(syncID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	keys := make([]string, 0, len(s.data[syncID]))
	for k := range s.data[syncID] {
		keys = append(keys, k)
	}
	return keys
}

// ── HTTP helpers ──────────────────────────────────────────────────────────────

func rpcPost(t *testing.T, h http.Handler, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type mcpCallEnvelope struct {
	JSONRPC string `json:"jsonrpc"`
	Result  struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text,omitempty"`
			Data     string `json:"data,omitempty"`
			MimeType string `json:"mimeType,omitempty"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
		IsError           bool            `json:"isError,omitempty"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func decodeCallEnvelope(t *testing.T, w *httptest.ResponseRecorder) mcpCallEnvelope {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	var env mcpCallEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), "body=%s", w.Body.String())
	return env
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func TestBuildTurnMCP_FilteringNoticesAndSkills(t *testing.T) {
	ctx := context.Background()

	t.Run("Given backend does not support MCP When BuildTurnMCP is called Then returns nothing", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "ping"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "gh", Name: "GitHub", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"ping": ToolModeAllow},
		})
		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")

		specs, notices := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 10, ConversationID: "conv-no-mcp",
			BackendSupportsMCP: false,
		})
		assert.Empty(t, specs)
		assert.Empty(t, notices)
	})

	t.Run("Given granted ready/unready/empty/skill-only/disabled plugins When BuildTurnMCP is called twice Then notices emit once per session+plugin and empty plugins contribute nothing", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-gh"] = pluginhost.Status{
			SyncID: "plg-gh", Key: "github", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{
				{Name: "list_issues", Description: "List", ReadOnly: true},
				{Name: "create_issue", Description: "Create"},
				{Name: "disabled_tool", Description: "Off"},
				{Name: "app_only_tool", Hidden: true},
			},
		}
		host.statuses["plg-broken"] = pluginhost.Status{
			SyncID: "plg-broken", Key: "linear", State: pluginhost.StateNeedsLogin, Reason: "OAuth required",
		}
		host.statuses["plg-empty"] = pluginhost.Status{
			SyncID: "plg-empty", Key: "empty", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{
				{Name: "only_off"},
				{Name: "only_hidden", Hidden: true},
			},
		}
		host.statuses["plg-skillonly"] = pluginhost.Status{
			SyncID: "plg-skillonly", Key: "guide", State: pluginhost.StateReady,
		}
		host.skills["plg-skillonly"] = []pluginhost.Skill{
			{Name: "deploy", Description: "How to deploy safely"},
		}
		host.statuses["plg-disabled"] = pluginhost.Status{
			SyncID: "plg-disabled", Key: "offplg", State: pluginhost.StateStopped,
		}

		grants := newFakeGrants(
			PluginGrant{
				SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: true,
				AgentSyncIDs: []string{"ag-1"},
				ToolModes:    map[string]string{"list_issues": ToolModeAllow, "disabled_tool": ToolModeOff},
			},
			PluginGrant{
				SyncID: "plg-broken", Key: "linear", Name: "Linear", Enabled: true,
				AgentSyncIDs: []string{"ag-1"},
			},
			PluginGrant{
				SyncID: "plg-empty", Key: "empty", Name: "Empty", Enabled: true,
				AgentSyncIDs: []string{"ag-1"},
				ToolModes:    map[string]string{"only_off": ToolModeOff},
			},
			PluginGrant{
				SyncID: "plg-skillonly", Key: "guide", Name: "Guide", Enabled: true,
				AgentSyncIDs: []string{"ag-1"},
			},
			PluginGrant{
				SyncID: "plg-disabled", Key: "offplg", Name: "Disabled", Enabled: false,
				AgentSyncIDs: []string{"ag-1"},
			},
		)

		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000/")

		sess := Session{
			AgentSyncID: "ag-1", AgentID: 7, SessionID: 0, ConversationID: "conv-1",
			BackendSupportsMCP: true,
			SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
		}
		specs, notices := g.BuildTurnMCP(ctx, sess)

		// 只有 github 和 plugin-skills 两个 MCP server；empty 与 skillonly 不生成 plugin-<key>。
		require.Len(t, specs, 2)
		assert.Equal(t, "plugin-github", specs[0].Name)
		assert.Equal(t, "http://127.0.0.1:9000/mcp/plugin/plg-gh", specs[0].URL)
		assert.ElementsMatch(t, []string{"list_issues", "create_issue"}, specs[0].Tools)
		assert.True(t, strings.HasPrefix(specs[0].Headers["Authorization"], "Bearer "))

		assert.Equal(t, SkillsServerName, specs[1].Name)
		assert.Equal(t, "http://127.0.0.1:9000"+SkillsPath, specs[1].URL)
		assert.Equal(t, []string{SkillsToolName}, specs[1].Tools)

		// 只有 linear（未就绪）发一次 notice，已停用插件不发 notice。
		require.Len(t, notices, 1)
		assert.Equal(t, "plg-broken", notices[0].PluginSyncID)
		assert.Equal(t, "Linear", notices[0].PluginName)
		assert.Equal(t, string(pluginhost.StateNeedsLogin), notices[0].State)
		assert.Equal(t, "OAuth required", notices[0].Reason)

		// 同一会话第二轮再调 BuildTurnMCP：不再重复发同一插件的 notice，且令牌稳定不变。
		specs2, notices2 := g.BuildTurnMCP(ctx, sess)
		assert.Empty(t, notices2)
		require.Len(t, specs2, 2)
		assert.Equal(t, specs[0].Headers["Authorization"], specs2[0].Headers["Authorization"])

		// ForgetSession 后新会话重新提示。
		g.ForgetSession("conv-1")
		_, notices3 := g.BuildTurnMCP(ctx, sess)
		require.Len(t, notices3, 1)
	})
}

func TestHandler_SnapshotToolsListAndImmediateRevocation(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-gh"] = pluginhost.Status{
		SyncID: "plg-gh", Key: "github", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{
			{Name: "get_pr", Description: "Get PR", InputSchema: json.RawMessage(`{"type":"object"}`), ReadOnly: true},
			{Name: "close_pr", Description: "Close PR"},
			{Name: "secret_ui", Hidden: true},
		},
	}
	grants := newFakeGrants(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"get_pr": ToolModeAllow, "close_pr": ToolModeOff},
	})
	g := New(Options{Host: host, Grants: grants})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 11, ConversationID: "conv-snap",
		BackendSupportsMCP: true,
	})
	require.Len(t, specs, 1)
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	// GET 返回 405，缺 token 返回 401。
	getW := httptest.NewRecorder()
	g.Handler().ServeHTTP(getW, httptest.NewRequest(http.MethodGet, "/mcp/plugin/plg-gh", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, getW.Code)

	unauthW := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", "", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	assert.Equal(t, http.StatusUnauthorized, unauthW.Code)

	// 会话开始后把 close_pr 改为 allow：tools/list 仍保持会话开始时的快照，不出现 close_pr。
	grants.Set(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"get_pr": ToolModeAllow, "close_pr": ToolModeAllow},
	})
	listW := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/list",
	})
	require.Equal(t, http.StatusOK, listW.Code)
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &listResp))
	require.Len(t, listResp.Result.Tools, 1)
	assert.Equal(t, "get_pr", listResp.Result.Tools[0].Name)

	// 尝试直接调用隐藏工具：必须拒绝。
	hiddenW := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "secret_ui", "arguments": map[string]any{}},
	})
	hiddenEnv := decodeCallEnvelope(t, hiddenW)
	assert.True(t, hiddenEnv.Result.IsError)
	assert.Zero(t, host.callCount())

	// 立即生效场景 1：把 get_pr 切到 off → 立刻返回 isError "已停用"。
	grants.Set(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"get_pr": ToolModeOff},
	})
	offEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "get_pr", "arguments": map[string]any{}},
	}))
	assert.True(t, offEnv.Result.IsError)
	require.NotEmpty(t, offEnv.Result.Content)
	assert.Contains(t, offEnv.Result.Content[0].Text, "已停用")

	// 立即生效场景 2：停用插件 → 立刻返回 isError "已停用"。
	grants.Set(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: false,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"get_pr": ToolModeAllow},
	})
	disEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "get_pr", "arguments": map[string]any{}},
	}))
	assert.True(t, disEnv.Result.IsError)
	assert.Contains(t, disEnv.Result.Content[0].Text, "已停用")

	// 立即生效场景 3：取消对该 agent 的授权 → 立刻返回 isError "已停用"。
	grants.Set(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Enabled: true,
		AgentSyncIDs: []string{"ag-other"},
		ToolModes:    map[string]string{"get_pr": ToolModeAllow},
	})
	revEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "get_pr", "arguments": map[string]any{}},
	}))
	assert.True(t, revEnv.Result.IsError)
	assert.Contains(t, revEnv.Result.Content[0].Text, "已停用")
	assert.Zero(t, host.callCount())
}

func TestApproval_FourDecisionsAndSecretMasking(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-gh"] = pluginhost.Status{
		SyncID: "plg-gh", Key: "github", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{
			{Name: "t_once"},
			{Name: "t_sess"},
			{Name: "t_always"},
			{Name: "t_deny"},
		},
	}
	grants := newFakeGrants(PluginGrant{
		SyncID: "plg-gh", Key: "github", Name: "GitHub", Icon: "./gh.svg", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		// 所有工具未配置 mode，均缺省为 ask。
	})
	secrets := newFakeSecrets()
	require.NoError(t, secrets.Set("plg-gh", "API_TOKEN", "ghp_super_secret_12345"))

	apv := &fakeApprover{}
	persist := &fakePersist{grants: grants}
	g := New(Options{
		Host: host, Grants: grants, Approver: apv, Persist: persist, Secrets: secrets,
	})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 20, ConversationID: "conv-apv",
		BackendSupportsMCP: true,
	})
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	callTool := func(name string, args map[string]any) mcpCallEnvelope {
		w := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args},
		})
		return decodeCallEnvelope(t, w)
	}

	// 1. once：审批卡片里的密钥被遮盖，实际调用仍收到原参数，第二次仍需审批。
	apv.askFn = func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
	}
	env := callTool("t_once", map[string]any{
		"header": "Bearer ghp_super_secret_12345",
		"nested": map[string]any{"tok": "ghp_super_secret_12345"},
	})
	assert.False(t, env.Result.IsError)
	require.Equal(t, 1, apv.count())
	gotInput := apv.requests[0].Request.ToolInput
	assert.Equal(t, "Bearer ••••", gotInput["header"])
	assert.Equal(t, "••••", gotInput["nested"].(map[string]any)["tok"])
	assert.Equal(t, agenttool.PluginApprovalOffers(), apv.requests[0].Request.Offers)
	// 传给真实插件的参数不被遮盖。
	assert.Contains(t, host.calls[0].Args, "ghp_super_secret_12345")

	// 再调一次 t_once：必须再问一次。
	_ = callTool("t_once", map[string]any{})
	assert.Equal(t, 2, apv.count())

	// 2. session：本会话第二次不再询问；另一会话仍会询问。
	apv.askFn = func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionSession}, nil
	}
	assert.False(t, callTool("t_sess", nil).Result.IsError)
	assert.Equal(t, 3, apv.count())
	assert.False(t, callTool("t_sess", nil).Result.IsError)
	assert.Equal(t, 3, apv.count(), "session decision must skip second prompt in same session")

	// 3. always：调用 Persist.Always，后续不再询问。
	apv.askFn = func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionAlways}, nil
	}
	assert.False(t, callTool("t_always", nil).Result.IsError)
	assert.Equal(t, 4, apv.count())
	require.Len(t, persist.calls, 1)
	assert.Equal(t, [2]string{"plg-gh", "t_always"}, persist.calls[0])
	assert.False(t, callTool("t_always", nil).Result.IsError)
	assert.Equal(t, 4, apv.count())

	// 4. deny：不执行工具，返回 isError "用户拒绝"。
	beforeCalls := host.callCount()
	apv.askFn = func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionDeny}, nil
	}
	denyEnv := callTool("t_deny", nil)
	assert.True(t, denyEnv.Result.IsError)
	assert.Contains(t, denyEnv.Result.Content[0].Text, "用户拒绝")
	assert.Equal(t, beforeCalls, host.callCount())
}

func TestApproval_ConcurrencyRevocationAndSessionCancel(t *testing.T) {
	ctx := context.Background()

	t.Run("Given approval is pending When grant is revoked before user answers always Then tool does not execute and Persist is not called", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		asked := make(chan struct{})
		release := make(chan agenttool.Decision, 1)
		apv := &fakeApprover{askFn: func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			close(asked)
			select {
			case d := <-release:
				return d, nil
			case <-ctx.Done():
				return agenttool.Decision{}, ctx.Err()
			}
		}}
		persist := &fakePersist{grants: grants}
		g := New(Options{Host: host, Grants: grants, Approver: apv, Persist: persist})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 30, ConversationID: "conv-race",
			BackendSupportsMCP: true,
		})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "op", "arguments": map[string]any{}},
			})
		}()

		<-asked
		// 审批挂起期间撤销授权。
		grants.Set(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: nil,
		})
		release <- agenttool.Decision{Kind: agenttool.DecisionAlways}

		env := decodeCallEnvelope(t, <-done)
		assert.True(t, env.Result.IsError)
		assert.Contains(t, env.Result.Content[0].Text, "已停用")
		assert.Zero(t, host.callCount())
		assert.Empty(t, persist.calls)
	})

	t.Run("Given approval is pending When session stops via ForgetSession Then pending Ask context is canceled and tool does not run", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		asked := make(chan struct{})
		canceled := make(chan struct{})
		apv := &fakeApprover{askFn: func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			close(asked)
			<-ctx.Done()
			close(canceled)
			return agenttool.Decision{}, ctx.Err()
		}}
		g := New(Options{Host: host, Grants: grants, Approver: apv})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 31, ConversationID: "conv-stop",
			BackendSupportsMCP: true,
		})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		done := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			done <- rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "op", "arguments": map[string]any{}},
			})
		}()

		<-asked
		g.ForgetSession("conv-stop")
		select {
		case <-canceled:
		case <-time.After(2 * time.Second):
			t.Fatal("pending Ask was not canceled on ForgetSession")
		}
		env := decodeCallEnvelope(t, <-done)
		assert.True(t, env.Result.IsError)
		assert.Zero(t, host.callCount())
	})

	t.Run("Given two parallel calls to the same ask tool When first receives session Then third call skips prompt without race", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		var askSeq atomic.Int32
		bothShown := make(chan struct{})
		rel1 := make(chan agenttool.Decision, 1)
		rel2 := make(chan agenttool.Decision, 1)
		apv := &fakeApprover{askFn: func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			n := askSeq.Add(1)
			if n == 2 {
				close(bothShown)
			}
			ch := rel1
			if n == 2 {
				ch = rel2
			}
			select {
			case d := <-ch:
				return d, nil
			case <-ctx.Done():
				return agenttool.Decision{}, ctx.Err()
			}
		}}
		g := New(Options{Host: host, Grants: grants, Approver: apv})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 32, ConversationID: "conv-par",
			BackendSupportsMCP: true,
		})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		var wg sync.WaitGroup
		wg.Add(2)
		resCh := make(chan mcpCallEnvelope, 2)
		for i := 0; i < 2; i++ {
			go func(id int) {
				defer wg.Done()
				w := rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
					"jsonrpc": "2.0", "id": id, "method": "tools/call",
					"params": map[string]any{"name": "op", "arguments": map[string]any{}},
				})
				resCh <- decodeCallEnvelope(t, w)
			}(i + 1)
		}

		<-bothShown
		rel1 <- agenttool.Decision{Kind: agenttool.DecisionSession}
		rel2 <- agenttool.Decision{Kind: agenttool.DecisionOnce}
		wg.Wait()
		close(resCh)
		for env := range resCh {
			assert.False(t, env.Result.IsError)
		}
		assert.Equal(t, int32(2), askSeq.Load())

		// 第三次调用命中 session 记忆，不再弹窗。
		third := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
			"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{"name": "op", "arguments": map[string]any{}},
		}))
		assert.False(t, third.Result.IsError)
		assert.Equal(t, int32(2), askSeq.Load())
	})
}

func TestFixedDevicePlacement_RoutesAndNeverFallsBack(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	// 本机也有同名插件，用来证明固定到远端设备时绝不回退到本机。
	host.statuses["plg-remote"] = pluginhost.Status{
		SyncID: "plg-remote", Key: "browser", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{{Name: "open_tab"}},
	}
	router := newFakeRouter()
	router.statuses["fp-mac|plg-remote"] = RemotePluginStatus{
		Online: true, DeviceName: "办公室 Mac",
		Status: pluginhost.Status{
			SyncID: "plg-remote", Key: "browser", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "open_tab"}},
		},
	}
	grants := newFakeGrants(PluginGrant{
		SyncID: "plg-remote", Key: "browser", Name: "Browser", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"open_tab": ToolModeAllow},
		Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-mac"},
	})
	g := New(Options{
		Host:                   host,
		Grants:                 grants,
		Router:                 router,
		LocalDeviceFingerprint: "fp-local",
	})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, notices := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 40, ConversationID: "conv-rem",
		BackendSupportsMCP: true,
	})
	require.Len(t, specs, 1)
	assert.Empty(t, notices)
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	// 在线时经 Router.Call 执行，不碰本机 Host。
	okEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-remote", tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "open_tab", "arguments": map[string]any{"url": "https://example.com"}},
	}))
	assert.False(t, okEnv.Result.IsError)
	assert.Equal(t, "remote-ok", okEnv.Result.Content[0].Text)
	assert.Zero(t, host.callCount())
	require.Len(t, router.calls, 1)
	assert.Equal(t, "conv-rem", router.calls[0].ConversationID)

	// 设备中途离线：返回 "<设备名> 不在线"，绝不回退本机 Host。
	router.callFn = func(context.Context, string, RouteCallRequest) (*RouteCallResult, error) {
		return nil, &DeviceOfflineError{Fingerprint: "fp-mac", DeviceName: "办公室 Mac"}
	}
	offEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-remote", tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "open_tab", "arguments": map[string]any{}},
	}))
	assert.True(t, offEnv.Result.IsError)
	assert.Equal(t, "办公室 Mac 不在线", offEnv.Result.Content[0].Text)
	assert.Zero(t, host.callCount())

	// 会话开始时目标设备已离线：不带工具，发出 offline notice。
	router.statuses["fp-mac|plg-remote"] = RemotePluginStatus{Online: false, DeviceName: "办公室 Mac"}
	specs2, notices2 := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 41, ConversationID: "conv-rem-off",
		BackendSupportsMCP: true,
	})
	assert.Empty(t, specs2)
	require.Len(t, notices2, 1)
	assert.Equal(t, "offline", notices2[0].State)
	assert.Equal(t, "办公室 Mac 不在线", notices2[0].Reason)
}

func TestSkillsServer_InstructionsCapAndReadSkill(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-doc"] = pluginhost.Status{SyncID: "plg-doc", Key: "docs", State: pluginhost.StateReady}
	host.skills["plg-doc"] = []pluginhost.Skill{
		{Name: "alpha", Description: "Alpha guide"},
	}
	host.statuses["plg-big"] = pluginhost.Status{SyncID: "plg-big", Key: "zz-big", State: pluginhost.StateReady}
	host.skills["plg-big"] = []pluginhost.Skill{
		{Name: "beta", Description: strings.Repeat("明", 200)},
	}
	host.skillText["plg-doc/alpha/SKILL.md"] = "# Alpha Guide\nStep 1"
	host.skillText["plg-doc/alpha/ref.md"] = "Ref content"
	host.skillErr["plg-doc/alpha/../secret.txt"] = pluginhost.ErrSkillPathEscape

	grants := newFakeGrants(
		PluginGrant{
			SyncID: "plg-doc", Key: "docs", Name: "Docs", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		},
		PluginGrant{
			SyncID: "plg-big", Key: "zz-big", Name: "Big", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		},
	)
	apv := &fakeApprover{}
	g := New(Options{
		Host: host, Grants: grants, Approver: apv,
		MaxSkillsInstructionsBytes: 240,
	})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 50, ConversationID: "conv-sk",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteMCP,
	})
	require.Len(t, specs, 1)
	assert.Equal(t, SkillsServerName, specs[0].Name)
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	// initialize 返回截断后且合法 UTF-8 的 instructions。
	initW := rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-06-18"},
	})
	require.Equal(t, http.StatusOK, initW.Code)
	var initResp struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(initW.Body.Bytes(), &initResp))
	assert.LessOrEqual(t, len(initResp.Result.Instructions), 240)
	assert.True(t, utf8.ValidString(initResp.Result.Instructions))
	assert.Contains(t, initResp.Result.Instructions, "alpha")

	// read_plugin_skill 读默认 SKILL.md 与附带文件，无需审批。
	skEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "docs", "skill": "alpha"}},
	}))
	assert.False(t, skEnv.Result.IsError)
	assert.Equal(t, "# Alpha Guide\nStep 1", skEnv.Result.Content[0].Text)
	assert.Zero(t, apv.count())

	refEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "docs", "skill": "alpha", "path": "ref.md"}},
	}))
	assert.False(t, refEnv.Result.IsError)
	assert.Equal(t, "Ref content", refEnv.Result.Content[0].Text)

	// 越界路径返回 isError。
	escEnv := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "docs", "skill": "alpha", "path": "../secret.txt"}},
	}))
	assert.True(t, escEnv.Result.IsError)
}

func TestPagesPassThroughAndWireLimitTruncation(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-ui"] = pluginhost.Status{
		SyncID: "plg-ui", Key: "chart", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{
			{Name: "render", ResourceURI: "ui://chart/view"},
			{Name: "huge"},
		},
	}
	host.resources["plg-ui|ui://chart/view"] = &pluginhost.PageResource{
		URI:        "ui://chart/view",
		HTML:       "<html><body>chart</body></html>",
		CSPDomains: []string{"https://cdn.example.com"},
	}
	host.callFn = func(_ context.Context, _, tool string, _ json.RawMessage) (*pluginhost.Result, error) {
		if tool == "huge" {
			return &pluginhost.Result{
				Content: []json.RawMessage{
					json.RawMessage(`{"type":"text","text":"` + strings.Repeat("汉", 400) + `"}`),
				},
			}, nil
		}
		return &pluginhost.Result{
			Content: []json.RawMessage{
				json.RawMessage(`{"type":"text","text":"summary"}`),
				json.RawMessage(`{"type":"image","data":"iVBORw0=","mimeType":"image/png"}`),
			},
			StructuredContent: json.RawMessage(`{"count":3}`),
			ResourceURI:       "ui://chart/view",
		}, nil
	}

	grants := newFakeGrants(PluginGrant{
		SyncID: "plg-ui", Key: "chart", Name: "Chart", Icon: "chart.svg", Enabled: true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"render": ToolModeAllow, "huge": ToolModeAllow},
	})
	pages := &fakePages{}
	g := New(Options{Host: host, Grants: grants, Pages: pages, MaxResultBytes: 400})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 60, ConversationID: "conv-pg",
		BackendSupportsMCP: true,
	})
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	// 1. text + image 原样透传，且落 plugin_page 块。
	env := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-ui", tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "render", "arguments": map[string]any{}},
	}))
	assert.False(t, env.Result.IsError)
	require.Len(t, env.Result.Content, 2)
	assert.Equal(t, "text", env.Result.Content[0].Type)
	assert.Equal(t, "summary", env.Result.Content[0].Text)
	assert.Equal(t, "image", env.Result.Content[1].Type)
	assert.Equal(t, "iVBORw0=", env.Result.Content[1].Data)

	require.Len(t, pages.pages, 1)
	assert.Equal(t, "plg-ui", pages.pages[0].PluginSyncID)
	assert.Equal(t, "chart.svg", pages.pages[0].PluginIcon, "页面标题与审批卡用同一个图标")
	assert.Equal(t, "render", pages.pages[0].Tool)
	assert.NotEmpty(t, pages.pages[0].CallID)
	assert.Equal(t, "<html><body>chart</body></html>", pages.pages[0].HTML)
	assert.Equal(t, []string{"https://cdn.example.com"}, pages.pages[0].Domains)

	// 2. Pages.Emit 失败或 ReadResource 失败只丢弃页面，文字/图片结果照常返回。
	pages.err = errors.New("emit failed")
	env2 := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-ui", tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "render", "arguments": map[string]any{}},
	}))
	assert.False(t, env2.Result.IsError)
	assert.Equal(t, "summary", env2.Result.Content[0].Text)

	// 3. 超出 wire 尺寸上限时截断并附截断说明，且结果合法 UTF-8。
	hugeW := rpcPost(t, g.Handler(), "/mcp/plugin/plg-ui", tok, map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "tools/call",
		"params": map[string]any{"name": "huge", "arguments": map[string]any{}},
	})
	hugeEnv := decodeCallEnvelope(t, hugeW)
	assert.False(t, hugeEnv.Result.IsError)
	rawRes, err := json.Marshal(hugeEnv.Result)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(rawRes), 400)
	assert.True(t, utf8.ValidString(hugeEnv.Result.Content[0].Text))
	assert.Contains(t, hugeEnv.Result.Content[0].Text, "截断")
}

func TestCallFromPage_VisibilitySamePluginAndApproval(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-a"] = pluginhost.Status{
		SyncID: "plg-a", Key: "alpha", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{
			{Name: "render", ResourceURI: "ui://a/view"},
			{Name: "app_hidden_ok", Hidden: true, AppHidden: false},
			{Name: "model_only", Hidden: false, AppHidden: true},
			{Name: pluginhost.EventToolName, Hidden: true, AppHidden: true},
		},
	}
	host.statuses["plg-b"] = pluginhost.Status{
		SyncID: "plg-b", Key: "beta", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{{Name: "other_op"}},
	}
	host.resources["plg-a|ui://a/view"] = &pluginhost.PageResource{
		URI: "ui://a/view", HTML: "<html>page</html>",
	}
	host.callFn = func(_ context.Context, syncID, tool string, _ json.RawMessage) (*pluginhost.Result, error) {
		res := &pluginhost.Result{
			Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"` + syncID + ":" + tool + `"}`)},
		}
		if tool == "render" {
			res.ResourceURI = "ui://a/view"
		}
		return res, nil
	}

	grants := newFakeGrants(
		PluginGrant{
			SyncID: "plg-a", Key: "alpha", Name: "Alpha", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"render": ToolModeAllow}, // app_hidden_ok 默认 ask
		},
		PluginGrant{
			SyncID: "plg-b", Key: "beta", Name: "Beta", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"other_op": ToolModeAllow},
		},
	)
	apv := &fakeApprover{askFn: func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
	}}
	pages := &fakePages{}
	g := New(Options{Host: host, Grants: grants, Approver: apv, Pages: pages})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 70, ConversationID: "conv-page",
		BackendSupportsMCP: true,
	})
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	// 先通过 agent 调用 render 落出一张属于 plg-a 的页面。
	_ = decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-a", tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "render", "arguments": map[string]any{}},
	}))
	require.Len(t, pages.pages, 1)
	callID := pages.pages[0].CallID

	// 1. 同一插件的隐藏（app 可见）工具：允许调用并走同一审批闸门。
	res, err := g.CallFromPage(ctx, "conv-page", "plg-a", callID, "app_hidden_ok", json.RawMessage(`{"x":1}`))
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Contains(t, string(res.ResultJSON), "plg-a:app_hidden_ok")
	assert.Equal(t, 1, apv.count())

	// 2. 非 app 可见工具（model_only 与 agentre_events）：拒绝。
	resModelOnly, err := g.CallFromPage(ctx, "conv-page", "plg-a", callID, "model_only", nil)
	require.NoError(t, err)
	assert.True(t, resModelOnly.IsError)

	resEvent, err := g.CallFromPage(ctx, "conv-page", "plg-a", callID, pluginhost.EventToolName, nil)
	require.NoError(t, err)
	assert.True(t, resEvent.IsError)

	// 3. 跨插件调用（拿 plg-a 的 callID 调 plg-b）：拒绝。
	resCross, err := g.CallFromPage(ctx, "conv-page", "plg-b", callID, "other_op", nil)
	require.NoError(t, err)
	assert.True(t, resCross.IsError)
	assert.Equal(t, 1, apv.count())
}

// Given 插件在 1.0.0 版本产出页面，When 插件更新到 2.0.0 后旧页面再次调用工具，
// Then 闸门拒绝调用，防止更新后的旧会话页面继续操作新版本插件。
func TestCallFromPage_RejectsAfterPluginUpdate(t *testing.T) {
	ctx := context.Background()
	host := newFakeHost()
	host.statuses["plg-upd"] = pluginhost.Status{
		SyncID: "plg-upd", Key: "upd", State: pluginhost.StateReady,
		Tools: []pluginhost.Tool{
			{Name: "render"},
			{Name: "query"},
		},
	}
	host.resources["plg-upd|ui://upd/view"] = &pluginhost.PageResource{
		URI: "ui://upd/view", HTML: "<html>v1 page</html>",
	}
	host.callFn = func(_ context.Context, syncID, tool string, _ json.RawMessage) (*pluginhost.Result, error) {
		if tool == "render" {
			return &pluginhost.Result{
				Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"ok"}`)},
				Meta:    json.RawMessage(`{"ui":{"resourceUri":"ui://upd/view"}}`),
			}, nil
		}
		return &pluginhost.Result{
			Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"queried"}`)},
		}, nil
	}
	grants := newFakeGrants(PluginGrant{
		SyncID:       "plg-upd",
		Key:          "upd",
		Name:         "Updater",
		Version:      "1.0.0",
		Enabled:      true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"render": ToolModeAllow, "query": ToolModeAllow},
	})
	pages := &fakePages{}
	g := New(Options{Host: host, Grants: grants, Pages: pages})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	specs, _ := g.BuildTurnMCP(ctx, Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 71, ConversationID: "conv-upd",
		BackendSupportsMCP: true,
	})
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

	_ = decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-upd", tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "render", "arguments": map[string]any{}},
	}))
	require.Len(t, pages.pages, 1)
	assert.Equal(t, "1.0.0", pages.pages[0].PluginVersion)
	callID := pages.pages[0].CallID

	// 更新前可正常调用。
	resBefore, err := g.CallFromPage(ctx, "conv-upd", "plg-upd", callID, "query", nil)
	require.NoError(t, err)
	assert.False(t, resBefore.IsError)

	// 插件更新到 2.0.0 后，旧会话里的页面不得再调用工具。
	grants.Set(PluginGrant{
		SyncID:       "plg-upd",
		Key:          "upd",
		Name:         "Updater",
		Version:      "2.0.0",
		Enabled:      true,
		AgentSyncIDs: []string{"ag-1"},
		ToolModes:    map[string]string{"render": ToolModeAllow, "query": ToolModeAllow},
	})
	resAfter, err := g.CallFromPage(ctx, "conv-upd", "plg-upd", callID, "query", nil)
	require.NoError(t, err)
	assert.True(t, resAfter.IsError, "插件更新后旧页面不得再调用工具")

	// 重启后通过 SessionLookup 恢复旧会话，登记落库版本 1.0.0 时同样拒绝 2.0.0 的工具调用。
	gRestarted := New(Options{
		Host:   host,
		Grants: grants,
		SessionLookup: sessionLookupFunc(func(_ context.Context, convID string) (Session, bool, error) {
			if convID == "conv-upd" {
				return Session{AgentSyncID: "ag-1", AgentID: 1, SessionID: 71, ConversationID: "conv-upd", BackendSupportsMCP: true}, true, nil
			}
			return Session{}, false, nil
		}),
	})
	gRestarted.RegisterPageCallWithVersion("conv-upd", callID, "plg-upd", "1.0.0")
	resRestarted, err := gRestarted.CallFromPage(ctx, "conv-upd", "plg-upd", callID, "query", nil)
	require.NoError(t, err)
	assert.True(t, resRestarted.IsError, "重启恢复后仍应拒绝已更新插件的旧页面工具调用")

	// 伪造或未登记的 callID 不得绕过归属与版本检查。
	resForged, err := g.CallFromPage(ctx, "conv-upd", "plg-upd", "forged-call-id", "query", nil)
	require.NoError(t, err)
	assert.True(t, resForged.IsError, "未登记的 callID 不得绕过页面归属与版本校验")

	resEmptyCall, err := g.CallFromPage(ctx, "conv-upd", "plg-upd", "", "query", nil)
	require.NoError(t, err)
	assert.True(t, resEmptyCall.IsError, "空 callID 必须被拒绝")

	// 未鉴权请求即使载荷不是合法 JSON 也必须返回 401，而不是先解析请求体返回 -32700。
	req := httptest.NewRequest(http.MethodPost, "/mcp/plugin/plg-upd", strings.NewReader("{bad-json"))
	w := httptest.NewRecorder()
	g.Handler().ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

type sessionLookupFunc func(ctx context.Context, conversationID string) (Session, bool, error)

func (f sessionLookupFunc) LookupSession(ctx context.Context, conversationID string) (Session, bool, error) {
	return f(ctx, conversationID)
}

func TestEdgeCases_LocalPinnedRemotePageOversizeImageAndSessionIsolation(t *testing.T) {
	ctx := context.Background()

	t.Run("Given plugin pinned to local device When calling tool Then executes locally without Router", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-loc"] = pluginhost.Status{
			SyncID: "plg-loc", Key: "loc", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "ping"}},
		}
		router := newFakeRouter()
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-loc", Key: "loc", Name: "Loc", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"ping": ToolModeAllow},
			Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-self"},
		})
		g := New(Options{Host: host, Grants: grants, Router: router, LocalDeviceFingerprint: "fp-self"})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")

		specs, _ := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 80, ConversationID: "conv-loc",
			BackendSupportsMCP: true,
		})
		require.Len(t, specs, 1)
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		env := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-loc", tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "ping", "arguments": map[string]any{}},
		}))
		assert.False(t, env.Result.IsError)
		assert.Equal(t, "local-ok", env.Result.Content[0].Text)
		assert.Equal(t, 1, host.callCount())
		assert.Empty(t, router.calls)
	})

	t.Run("Given remote plugin returns UI resource and oversized HTML drops page When calling via Router Then Router.Call page is used", func(t *testing.T) {
		host := newFakeHost()
		router := newFakeRouter()
		router.statuses["fp-mac|plg-r"] = RemotePluginStatus{
			Online: true, DeviceName: "Mac",
			Status: pluginhost.Status{
				SyncID: "plg-r", Key: "remui", State: pluginhost.StateReady,
				Tools: []pluginhost.Tool{{Name: "show", ResourceURI: "ui://rem/v"}},
			},
		}
		htmlBody := "<html>remote page</html>"
		router.callFn = func(context.Context, string, RouteCallRequest) (*RouteCallResult, error) {
			return &RouteCallResult{
				Result: &pluginhost.Result{
					Content:     []json.RawMessage{json.RawMessage(`{"type":"text","text":"ok"}`)},
					ResourceURI: "ui://rem/v",
				},
				Page: &pluginhost.PageResource{URI: "ui://rem/v", HTML: htmlBody, CSPDomains: []string{"https://r.example.com"}},
			}, nil
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-r", Key: "remui", Name: "RemUI", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"show": ToolModeAllow},
			Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-mac"},
		})
		pages := &fakePages{}
		g := New(Options{Host: host, Grants: grants, Router: router, Pages: pages, LocalDeviceFingerprint: "fp-self"})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")

		specs, _ := g.BuildTurnMCP(ctx, Session{
			AgentSyncID: "ag-1", AgentID: 1, SessionID: 81, ConversationID: "conv-rem-ui",
			BackendSupportsMCP: true,
		})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		env := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-r", tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "show", "arguments": map[string]any{}},
		}))
		assert.False(t, env.Result.IsError)
		require.Len(t, pages.pages, 1)
		assert.Equal(t, "<html>remote page</html>", pages.pages[0].HTML)

		// HTML 超 1 MiB：丢弃页面，文字结果照常返回。
		htmlBody = strings.Repeat("a", pluginhost.MaxResourceBytes+1)
		env2 := decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-r", tok, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": "show", "arguments": map[string]any{}},
		}))
		assert.False(t, env2.Result.IsError)
		assert.Len(t, pages.pages, 1, "oversized HTML must not be emitted")
	})

	t.Run("Given oversized image content When capped at wire limit Then replaced with truncation note within limit", func(t *testing.T) {
		res, raw := buildCappedToolResult(&pluginhost.Result{
			Content: []json.RawMessage{
				json.RawMessage(`{"type":"image","data":"` + strings.Repeat("A", 1000) + `","mimeType":"image/png"}`),
			},
		}, 300)
		assert.LessOrEqual(t, len(raw), 300)
		assert.False(t, res.IsError)
		assert.Contains(t, string(raw), "截断")
	})

	t.Run("Given two sessions with SessionID=0 When one gets session allow Then other session still asks and tokens are isolated", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		apv := &fakeApprover{askFn: func(_ context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			return agenttool.Decision{Kind: agenttool.DecisionSession}, nil
		}}
		g := New(Options{Host: host, Grants: grants, Approver: apv})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")

		specs1, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-zero-1", BackendSupportsMCP: true})
		specs2, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-zero-2", BackendSupportsMCP: true})
		tok1 := strings.TrimPrefix(specs1[0].Headers["Authorization"], "Bearer ")
		tok2 := strings.TrimPrefix(specs2[0].Headers["Authorization"], "Bearer ")
		assert.NotEqual(t, tok1, tok2)

		_ = decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok1, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "op", "arguments": map[string]any{}},
		}))
		assert.Equal(t, 1, apv.count())

		// conv-zero-2 仍必须弹窗询问，不受 conv-zero-1 的 session 放行影响。
		_ = decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok2, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": "op", "arguments": map[string]any{}},
		}))
		assert.Equal(t, 2, apv.count())
	})

	t.Run("Given skill plugin revoked mid-session When read_plugin_skill is called Then returns disabled error", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-doc"] = pluginhost.Status{SyncID: "plg-doc", Key: "docs", State: pluginhost.StateReady}
		host.skills["plg-doc"] = []pluginhost.Skill{{Name: "guide", Description: "Guide"}}
		host.skillText["plg-doc/guide/SKILL.md"] = "secret guide"
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-doc", Key: "docs", Name: "Docs", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")

		specs, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-sk-rev", BackendSupportsMCP: true, SkillsRoute: capability.PluginSkillsRouteSystemPrompt})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		// 停用插件后立即拒绝读技能。
		grants.Set(PluginGrant{SyncID: "plg-doc", Key: "docs", Name: "Docs", Enabled: false, AgentSyncIDs: []string{"ag-1"}})
		env := decodeCallEnvelope(t, rpcPost(t, g.Handler(), SkillsPath, tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": SkillsToolName, "arguments": map[string]any{"plugin": "docs", "skill": "guide"}},
		}))
		assert.True(t, env.Result.IsError)
		assert.Contains(t, env.Result.Content[0].Text, "已停用")
	})

	t.Run("Given single pending approval answered concurrently from multiple channels Then only first answer takes effect once", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})

		// 模拟宿主单次生效的并发审批通道（先到的答案生效，其余忽略）。
		var once sync.Once
		answerCh := make(chan agenttool.Decision, 1)
		submit := func(d agenttool.Decision) bool {
			accepted := false
			once.Do(func() {
				answerCh <- d
				accepted = true
			})
			return accepted
		}
		asked := make(chan struct{})
		apv := &fakeApprover{askFn: func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			close(asked)
			select {
			case d := <-answerCh:
				return d, nil
			case <-ctx.Done():
				return agenttool.Decision{}, ctx.Err()
			}
		}}
		g := New(Options{Host: host, Grants: grants, Approver: apv})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-once", BackendSupportsMCP: true})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		done := make(chan mcpCallEnvelope, 1)
		go func() {
			done <- decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "op", "arguments": map[string]any{}},
			}))
		}()

		<-asked
		var acceptedCount atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if submit(agenttool.Decision{Kind: agenttool.DecisionOnce}) {
					acceptedCount.Add(1)
				}
			}()
		}
		wg.Wait()
		env := <-done
		assert.False(t, env.Result.IsError)
		assert.Equal(t, int32(1), acceptedCount.Load())
		assert.Equal(t, 1, host.callCount())
	})

	t.Run("Given CancelSession during pending approval When canceled Then Ask stops but session token remains valid", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-1"] = pluginhost.Status{
			SyncID: "plg-1", Key: "demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "op"}},
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-1", Key: "demo", Name: "Demo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
		})
		asked := make(chan struct{})
		apv := &fakeApprover{askFn: func(ctx context.Context, _ ApprovalRequest) (agenttool.Decision, error) {
			close(asked)
			<-ctx.Done()
			return agenttool.Decision{}, ctx.Err()
		}}
		g := New(Options{Host: host, Grants: grants, Approver: apv})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-cancel", BackendSupportsMCP: true})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		done := make(chan mcpCallEnvelope, 1)
		go func() {
			done <- decodeCallEnvelope(t, rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "op", "arguments": map[string]any{}},
			}))
		}()

		<-asked
		g.CancelSession("conv-cancel")
		env := <-done
		assert.True(t, env.Result.IsError)
		assert.Zero(t, host.callCount())

		// CancelSession 保留会话快照，令牌仍可调 tools/list。
		listW := rpcPost(t, g.Handler(), "/mcp/plugin/plg-1", tok, map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/list",
		})
		assert.Equal(t, http.StatusOK, listW.Code)
	})

	t.Run("Given tool call with sensitive args and result When logged Then logs metadata and outcome without leaking args or results", func(t *testing.T) {
		host := newFakeHost()
		host.statuses["plg-log"] = pluginhost.Status{
			SyncID: "plg-log", Key: "logger-demo", State: pluginhost.StateReady,
			Tools: []pluginhost.Tool{{Name: "secret_op"}},
		}
		host.callFn = func(context.Context, string, string, json.RawMessage) (*pluginhost.Result, error) {
			return &pluginhost.Result{
				Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"SENSITIVE_RESULT_BODY"}`)},
			}, nil
		}
		grants := newFakeGrants(PluginGrant{
			SyncID: "plg-log", Key: "logger-demo", Name: "LoggerDemo", Enabled: true,
			AgentSyncIDs: []string{"ag-1"},
			ToolModes:    map[string]string{"secret_op": ToolModeAllow},
		})
		g := New(Options{Host: host, Grants: grants})
		g.SetGatewayBaseURL("http://127.0.0.1:9000")
		specs, _ := g.BuildTurnMCP(ctx, Session{AgentSyncID: "ag-1", ConversationID: "conv-log", BackendSupportsMCP: true})
		tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")

		core, recorded := observer.New(zapcore.DebugLevel)
		logCtx := logger.WithContextLogger(ctx, zap.New(core))
		rawBody, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "secret_op", "arguments": map[string]any{"secret": "SUPER_SECRET_ARG"}},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/mcp/plugin/plg-log", bytes.NewReader(rawBody)).WithContext(logCtx)
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		g.Handler().ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)

		entries := recorded.FilterMessage("plugingate.callTool: finished").All()
		require.Len(t, entries, 1)
		fields := entries[0].ContextMap()
		assert.Equal(t, "plg-log", fields["pluginSyncId"])
		assert.Equal(t, "logger-demo", fields["pluginKey"])
		assert.Equal(t, "secret_op", fields["tool"])
		assert.Equal(t, "conv-log", fields["conversationId"])
		assert.Equal(t, outcomeOK, fields["outcome"])
		_, hasDuration := fields["durationMs"]
		assert.True(t, hasDuration)
		for _, entry := range recorded.All() {
			raw, _ := json.Marshal(entry.ContextMap())
			assert.NotContains(t, string(raw), "SUPER_SECRET_ARG")
			assert.NotContains(t, string(raw), "SENSITIVE_RESULT_BODY")
		}
	})
}

// 审批卡只能显示对象参数：其余形状必须直接拒绝，不能让用户对着空卡片点允许。
func TestApproval_NonObjectArgumentsAreRefusedBeforeAsking(t *testing.T) {
	for name, mode := range map[string]string{"询问": ToolModeAsk, "允许": ToolModeAllow} {
		t.Run(name, func(t *testing.T) {
			host := newFakeHost()
			host.statuses["plg-gh"] = pluginhost.Status{
				SyncID: "plg-gh", Key: "github", State: pluginhost.StateReady, Tools: []pluginhost.Tool{{Name: "run"}},
			}
			grants := newFakeGrants(PluginGrant{
				SyncID: "plg-gh", Key: "github", Enabled: true, AgentSyncIDs: []string{"ag-1"},
				ToolModes: map[string]string{"run": mode},
			})
			apv := &fakeApprover{askFn: func(context.Context, ApprovalRequest) (agenttool.Decision, error) {
				return agenttool.Decision{Kind: agenttool.DecisionOnce}, nil
			}}
			g := New(Options{Host: host, Grants: grants, Approver: apv})
			g.SetGatewayBaseURL("http://127.0.0.1:9000")
			specs, _ := g.BuildTurnMCP(context.Background(), Session{
				AgentSyncID: "ag-1", AgentID: 1, SessionID: 21, ConversationID: "conv-args", BackendSupportsMCP: true,
			})
			tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
			w := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": "run", "arguments": []string{"rm", "-rf"}},
			})
			env := decodeCallEnvelope(t, w)
			assert.True(t, env.Result.IsError)
			assert.Zero(t, apv.count())
			assert.Zero(t, host.callCount())
		})
	}
}

type failingPersist struct{}

func (failingPersist) Always(context.Context, string, string) error { return errors.New("db locked") }

// 「以后都允许」没存下来时，至少本会话内不再重复询问。
func TestApproval_AlwaysFallsBackToSessionWhenPersistFails(t *testing.T) {
	host := newFakeHost()
	host.statuses["plg-gh"] = pluginhost.Status{
		SyncID: "plg-gh", Key: "github", State: pluginhost.StateReady, Tools: []pluginhost.Tool{{Name: "run"}},
	}
	grants := newFakeGrants(PluginGrant{SyncID: "plg-gh", Key: "github", Enabled: true, AgentSyncIDs: []string{"ag-1"}})
	apv := &fakeApprover{askFn: func(context.Context, ApprovalRequest) (agenttool.Decision, error) {
		return agenttool.Decision{Kind: agenttool.DecisionAlways}, nil
	}}
	g := New(Options{Host: host, Grants: grants, Approver: apv, Persist: failingPersist{}})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")
	specs, _ := g.BuildTurnMCP(context.Background(), Session{
		AgentSyncID: "ag-1", AgentID: 1, SessionID: 22, ConversationID: "conv-persist", BackendSupportsMCP: true,
	})
	tok := strings.TrimPrefix(specs[0].Headers["Authorization"], "Bearer ")
	for range 2 {
		w := rpcPost(t, g.Handler(), "/mcp/plugin/plg-gh", tok, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "run"},
		})
		assert.False(t, decodeCallEnvelope(t, w).Result.IsError)
	}
	assert.Equal(t, 1, apv.count())
}

// Given 插件开启 auto_grant 且排除了 ag-blocked，
// When  新 agent 与被排除 agent 分别构建会话并调用工具，
// Then  新 agent 自动获得授权，被排除 agent 不被授权且工具调用被拒绝。
func TestGate_GivenAutoGrantWithExclusion_ThenAllowsNewAgentAndDeniesExcluded(t *testing.T) {
	host := newFakeHost()
	host.statuses["plg-auto"] = pluginhost.Status{
		SyncID: "plg-auto", Key: "auto", State: pluginhost.StateReady, Tools: []pluginhost.Tool{{Name: "run"}},
	}
	grants := newFakeGrants(PluginGrant{
		SyncID:               "plg-auto",
		Key:                  "auto",
		Enabled:              true,
		AutoGrant:            true,
		ExcludedAgentSyncIDs: []string{"ag-blocked"},
		ToolModes:            map[string]string{"run": ToolModeAllow},
	})
	g := New(Options{Host: host, Grants: grants})
	g.SetGatewayBaseURL("http://127.0.0.1:9000")

	// 未在列表中的新 agent 自动可用。
	specsNew, _ := g.BuildTurnMCP(context.Background(), Session{
		AgentSyncID: "ag-brand-new", AgentID: 1, SessionID: 30, ConversationID: "conv-auto-new", BackendSupportsMCP: true,
	})
	require.Len(t, specsNew, 1)
	tok := strings.TrimPrefix(specsNew[0].Headers["Authorization"], "Bearer ")
	w := rpcPost(t, g.Handler(), "/mcp/plugin/plg-auto", tok, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "run"},
	})
	assert.False(t, decodeCallEnvelope(t, w).Result.IsError)

	// 被排除的 agent 不获得该插件的 MCP 服务。
	specsBlocked, _ := g.BuildTurnMCP(context.Background(), Session{
		AgentSyncID: "ag-blocked", AgentID: 2, SessionID: 31, ConversationID: "conv-auto-blocked", BackendSupportsMCP: true,
	})
	assert.Empty(t, specsBlocked)

	// 实时把 ag-brand-new 加入排除表后，旧令牌下一次调用立刻被拒。
	grants.Set(PluginGrant{
		SyncID:               "plg-auto",
		Key:                  "auto",
		Enabled:              true,
		AutoGrant:            true,
		ExcludedAgentSyncIDs: []string{"ag-blocked", "ag-brand-new"},
		ToolModes:            map[string]string{"run": ToolModeAllow},
	})
	w2 := rpcPost(t, g.Handler(), "/mcp/plugin/plg-auto", tok, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "run"},
	})
	assert.True(t, decodeCallEnvelope(t, w2).Result.IsError)
}
