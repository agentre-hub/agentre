package plugin_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type stubSessionRepo struct {
	mu     sync.RWMutex
	byID   map[int64]*chat_entity.Session
	byConv map[string]*chat_entity.Session
}

func newStubSessionRepo(sessions ...*chat_entity.Session) *stubSessionRepo {
	r := &stubSessionRepo{
		byID:   make(map[int64]*chat_entity.Session),
		byConv: make(map[string]*chat_entity.Session),
	}
	for _, s := range sessions {
		r.byID[s.ID] = s
		if s.ConversationID != "" {
			r.byConv[s.ConversationID] = s
		}
	}
	return r
}

func (r *stubSessionRepo) Find(_ context.Context, id int64) (*chat_entity.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byID[id], nil
}

func (r *stubSessionRepo) FindByConversationID(_ context.Context, convID string) (*chat_entity.Session, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.byConv[convID], nil
}

type stubMessageRepo struct {
	bySess map[int64][]*transcript_entity.Message
}

func (r *stubMessageRepo) List(_ context.Context, sessionID int64) ([]*transcript_entity.Message, error) {
	return r.bySess[sessionID], nil
}

type stubChatPort struct {
	mu        sync.Mutex
	decision  agenttool.Decision
	notices   []blocks.PluginNoticeBlock
	pages     []blocks.PluginPageBlock
	failFirst int
}

func (c *stubChatPort) RequestPluginApproval(_ context.Context, _ int64, _ agenttool.PluginApprovalRequest) (agenttool.Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.decision, nil
}
func (c *stubChatPort) AppendPluginPage(_ context.Context, _ int64, page blocks.PluginPageBlock) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pages = append(c.pages, page)
	return nil
}
func (c *stubChatPort) AppendPluginNotice(_ context.Context, _ int64, notice blocks.PluginNoticeBlock) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failFirst > 0 {
		c.failFirst--
		return errors.New("no active turn yet")
	}
	c.notices = append(c.notices, notice)
	return nil
}

type stubDeviceFactsPort struct {
	views []*device_facts_svc.DeviceFactsView
}

func (p stubDeviceFactsPort) List(context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	return p.views, nil
}

type stubRemoteDevicesWithList struct {
	self devicefp.Carrier
	list []*plugin_svc.RemoteDeviceSummary
}

func (s stubRemoteDevicesWithList) DeviceFingerprint() (devicefp.Carrier, error) { return s.self, nil }
func (s stubRemoteDevicesWithList) List(context.Context) ([]*plugin_svc.RemoteDeviceSummary, error) {
	return s.list, nil
}

func startEchoMCPPluginServer(t *testing.T, delay time.Duration) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "echo-plugin", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Description: "echo ping",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "pong"}},
		}, nil
	})
	baseHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	var first atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 && first.CompareAndSwap(false, true) {
			time.Sleep(delay)
		}
		baseHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// turnSpecs 取一轮会话的插件 MCP 服务；引擎支持 MCP，技能清单走系统提示。
func turnSpecs(svc *plugin_svc.Service, a *agent_entity.Agent, sess *chat_entity.Session) []agentruntime.MCPServerSpec {
	specs, _ := svc.BuildTurnPlugins(context.Background(), plugin_svc.TurnPluginInput{
		Agent:   a,
		Session: sess,
		Capabilities: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}},
	})
	return specs
}

func TestBuildTurnPlugins_LoggedInVsUnloggedAgentredAndBootWaitSettled(t *testing.T) {
	ctx := context.Background()
	mcpURL := startEchoMCPPluginServer(t, 120*time.Millisecond)

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		Key:     "echo",
		Name:    "Echo",
		Version: "1.0.0",
		Enabled: true,
		Status:  1,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpURL}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, row.SetAgentSyncIDs([]string{"ag-with-plugin"}))
	require.NoError(t, repo.Create(ctx, row))

	localSess := &chat_entity.Session{ID: 1, AgentID: 10, ConversationID: "conv-local", ExecDeviceFingerprint: ""}
	unloggedRemoteSess := &chat_entity.Session{ID: 2, AgentID: 10, ConversationID: "conv-lan", ExecDeviceFingerprint: "sha256:lan-only-box"}
	loggedInRemoteSess := &chat_entity.Session{ID: 3, AgentID: 10, ConversationID: "conv-acct", ExecDeviceFingerprint: "sha256:acct-box"}
	noPluginSess := &chat_entity.Session{ID: 4, AgentID: 11, ConversationID: "conv-none", ExecDeviceFingerprint: ""}

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:  repo,
		Sessions: newStubSessionRepo(localSess, unloggedRemoteSess, loggedInRemoteSess, noPluginSess),
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
		DeviceFacts: stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: "sha256:acct-box", Kind: "agentred", Reachable: true, InAccount: true},
			{Fingerprint: "sha256:lan-only-box", Kind: "agentred", Reachable: true, InAccount: false},
		}},
		RemoteDevices: stubRemoteDevicesWithList{
			self: "sha256:self",
			list: []*plugin_svc.RemoteDeviceSummary{
				{ID: 1, DaemonFingerprint: "sha256:lan-only-box", Name: "LAN Box", Online: true, RevokesOnRemove: true},
				{ID: 2, DaemonFingerprint: "sha256:acct-box", Name: "Acct Box", Online: true, RevokesOnRemove: false},
			},
		},
		WaitSettledTimeout: 2 * time.Second,
	})
	defer func() { _ = svc.Close(ctx) }()
	svc.SetGatewayBaseURL("http://127.0.0.1:41234")

	// 触发异步收敛（首连接耗时 120ms，所以立刻处于 stopped/starting）。
	require.NoError(t, svc.ApplyFromRepo(ctx))

	// 1. 没有授权插件的 agent 绝不能等待 WaitSettled。
	agentWithoutPlugin := &agent_entity.Agent{ID: 11, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-no-plugin"}}
	t0 := time.Now()
	specsNone := turnSpecs(svc, agentWithoutPlugin, noPluginSess)
	assert.Empty(t, specsNone)
	assert.Less(t, time.Since(t0), 60*time.Millisecond, "无插件的 agent 不得被启动收敛拖延")

	// 2. 已登录账号的 agentred 执行会话：桌面端不得重复注入。
	agentWithPlugin := &agent_entity.Agent{ID: 10, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-with-plugin"}}
	specsLoggedIn := turnSpecs(svc, agentWithPlugin, loggedInRemoteSess)
	assert.Empty(t, specsLoggedIn, "已登录账号的 agentred 由其自身注入插件，桌面端不得重复注入")

	// 3. 本机会话在启动后首轮：等待插件收敛完成（WaitSettled），首轮即可带上 plugin-echo。
	specsLocal := turnSpecs(svc, agentWithPlugin, localSess)
	require.Len(t, specsLocal, 1)
	assert.Equal(t, "plugin-echo", specsLocal[0].Name)

	// 4. 未登录账号的 agentred 执行会话：桌面端必须注入插件（供 MCP 反向隧道使用）。
	specsLAN := turnSpecs(svc, agentWithPlugin, unloggedRemoteSess)
	require.Len(t, specsLAN, 1)
	assert.Equal(t, "plugin-echo", specsLAN[0].Name)
}

func TestCallPluginPage_DerivesPluginFromStoredTranscriptBlockAfterRestart(t *testing.T) {
	ctx := context.Background()
	mcpURL := startEchoMCPPluginServer(t, 0)

	repo := newMemPluginRepo()
	pReal := &plugin_entity.Plugin{Key: "real-plug", Name: "Real", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, pReal.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpURL}))
	require.NoError(t, pReal.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	require.NoError(t, pReal.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, pReal.SetToolModes(plugin_entity.ToolModes{"ping": plugin_entity.ToolModeAllow}))
	require.NoError(t, pReal.SetAgentSyncIDs([]string{"ag-1"}))
	require.NoError(t, repo.Create(ctx, pReal))

	pOther := &plugin_entity.Plugin{Key: "other-plug", Name: "Other", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, pOther.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpURL}))
	require.NoError(t, pOther.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	require.NoError(t, pOther.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, pOther.SetToolModes(plugin_entity.ToolModes{"ping": plugin_entity.ToolModeAllow}))
	require.NoError(t, pOther.SetAgentSyncIDs([]string{"ag-1"}))
	require.NoError(t, repo.Create(ctx, pOther))

	// 模拟重启后的持久化转录：仅存在 call-1 属于 pReal 的 plugin_page 块，gate 内存中没有任何会话记录。
	msg := &transcript_entity.Message{ID: 100, SessionID: 55, Role: "assistant"}
	require.NoError(t, msg.SetBlocks([]cagoblocks.ContentBlock{
		blocks.PluginPageBlock{
			PluginSyncID: pReal.SyncID,
			PluginName:   "Real",
			Tool:         "ping",
			CallID:       "call-1",
			HTML:         "<div>hello</div>",
		},
	}))

	ctrl := gomock.NewController(t)
	agentRepo := mock_agent_repo.NewMockAgentRepo(ctrl)
	agentRepo.EXPECT().Find(gomock.Any(), int64(10)).Return(&agent_entity.Agent{
		ID:       10,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"},
	}, nil).AnyTimes()

	sess := &chat_entity.Session{ID: 55, AgentID: 10, ConversationID: "conv-restart"}
	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:       repo,
		Agents:        agentRepo,
		Sessions:      newStubSessionRepo(sess),
		Messages:      &stubMessageRepo{bySess: map[int64][]*transcript_entity.Message{55: {msg}}},
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	require.NoError(t, svc.ApplyFromRepo(ctx))
	require.Eventually(t, func() bool {
		v, _ := svc.GetPlugin(ctx, pReal.SyncID)
		return v != nil && len(v.Devices) > 0 && v.Devices[0].State == string(pluginhost.StateReady)
	}, 5*time.Second, 25*time.Millisecond)

	// 1. 伪造/不匹配的 pluginSyncID 必须被拒绝。
	_, err := svc.CallPluginPage(ctx, plugin_svc.CallPluginPageInput{
		ConversationID: "conv-restart",
		PluginSyncID:   pOther.SyncID,
		CallID:         "call-1",
		Tool:           "ping",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, plugin_svc.ErrPageCallMismatch))

	// 2. 不存在的 call_id 必须被拒绝。
	_, err = svc.CallPluginPage(ctx, plugin_svc.CallPluginPageInput{
		ConversationID: "conv-restart",
		PluginSyncID:   pReal.SyncID,
		CallID:         "call-unknown",
		Tool:           "ping",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, plugin_svc.ErrPageCallMismatch))

	// 3. 即使调用方省略 pluginSyncID（或传匹配的），也从落库块反查出 pReal 并执行成功。
	res, err := svc.CallPluginPage(ctx, plugin_svc.CallPluginPageInput{
		ConversationID: "conv-restart",
		CallID:         "call-1",
		Tool:           "ping",
		Arguments:      json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Contains(t, string(res.ResultJSON), "pong")
}

func TestGateRouter_ForwardsCallToolWithPageAndReadsSyncedDeviceFacts(t *testing.T) {
	ctx := context.Background()

	// 模拟远端固定设备上的 PLUGIN_CALL_TOOL 响应（含 result_json 与 page_html + page_domains）。
	var (
		gotMu  sync.Mutex
		gotReq *agentrewire.PluginCallToolRequest
	)
	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL),
		func() *agentrewire.PluginCallToolRequest { return &agentrewire.PluginCallToolRequest{} },
		func(_ context.Context, req *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
			gotMu.Lock()
			gotReq = req
			gotMu.Unlock()
			return &agentrewire.PluginCallToolResponse{
				ResultJson:  []byte(`{"content":[{"type":"text","text":"query ok"}],"resourceUri":"ui://db/table"}`),
				IsError:     false,
				PageHtml:    "<table><tr><td>ok</td></tr></table>",
				PageDomains: []string{"cdn.example.com"},
			}, nil
		})
	fakeCaller := newTestWireCaller(t, reg)

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{Key: "db-query", Name: "DB Query", Version: "1.0.0", Enabled: true, Status: 1}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "https://example.com/mcp"}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{
		Mode:              syncwire.PluginPlacementDevice,
		DeviceFingerprint: "sha256:remote-box",
	}))
	require.NoError(t, row.SetToolModes(plugin_entity.ToolModes{"query": plugin_entity.ToolModeAsk}))
	require.NoError(t, row.SetAgentSyncIDs([]string{"ag-1"}))
	require.NoError(t, repo.Create(ctx, row))

	chatPort := &stubChatPort{decision: agenttool.Decision{Kind: agenttool.DecisionAlways}}
	syncSpy := &spySyncNotifier{}
	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:    repo,
		Keychain:   keychain.NewMemory(),
		DataDir:    t.TempDir(),
		Chat:       chatPort,
		SyncNotify: syncSpy,
		Dialer: pluginrpc.DialerFunc(func(_ context.Context, fp string) (pluginrpc.ConnLease, error) {
			if fp == "sha256:remote-box" {
				return pluginrpc.ConnLease{Caller: fakeCaller}, nil
			}
			return pluginrpc.ConnLease{}, errors.New("offline")
		}),
		DeviceFacts: stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{{
			Fingerprint: "sha256:remote-box",
			Name:        "Remote Box",
			Kind:        "agentred",
			Reachable:   true,
			InAccount:   true,
			Facts: &syncwire.DeviceFactsReport{
				Plugins: []syncwire.DevicePlugin{{
					SyncID: row.SyncID,
					Key:    "db-query",
					State:  syncwire.PluginStateReady,
					Tools:  []syncwire.DevicePluginTool{{Name: "query", Title: "Query", ReadOnly: true}},
				}},
			},
		}}},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()
	svc.SetGatewayBaseURL("http://127.0.0.1:41234")

	// 通过 gate 组装本机会话的 MCP，并调用固定在 remote-box 上的工具，同时验证 Persist.Always 与 Page 落块。
	specs, notices := svc.Gate().BuildTurnMCP(ctx, plugingate.Session{
		AgentSyncID:        "ag-1",
		AgentID:            10,
		SessionID:          77,
		ConversationID:     "conv-remote-tool",
		BackendSupportsMCP: true,
	})
	require.Empty(t, notices)
	require.Len(t, specs, 1)

	// 经 HTTP 调 gate.Handler() 执行 tools/call（直接使用 BuildTurnMCP 返回的 URL）。
	ts := httptest.NewServer(svc.MCPHandler())
	defer ts.Close()
	svc.SetGatewayBaseURL(ts.URL)
	specs, _ = svc.Gate().BuildTurnMCP(ctx, plugingate.Session{
		AgentSyncID:        "ag-1",
		AgentID:            10,
		SessionID:          77,
		ConversationID:     "conv-remote-tool",
		BackendSupportsMCP: true,
	})
	reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"query","arguments":{"sql":"select 1"}}}`
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, specs[0].URL, jsonBodyReader(reqBody))
	require.NoError(t, err)
	httpReq.Header.Set("Authorization", specs[0].Headers["Authorization"])
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	gotMu.Lock()
	require.NotNil(t, gotReq)
	assert.Equal(t, row.SyncID, gotReq.PluginSyncId)
	assert.Equal(t, "query", gotReq.Tool)
	gotMu.Unlock()

	// 审批回答 always 必须经 Persist.Always 持久化为 allow 并通知同步。
	updatedRow, err := repo.FindBySyncID(ctx, row.SyncID)
	require.NoError(t, err)
	modes, err := updatedRow.GetToolModes()
	require.NoError(t, err)
	assert.Equal(t, plugin_entity.ToolModeAllow, modes["query"])
	assert.Contains(t, syncSpy.updated, syncwire.KindPlugin)

	// 远端带回的页面必须经 Pages.Emit 落入 plugin_page 块。
	chatPort.mu.Lock()
	require.Len(t, chatPort.pages, 1)
	assert.Equal(t, "<table><tr><td>ok</td></tr></table>", chatPort.pages[0].HTML)
	assert.Equal(t, []string{"cdn.example.com"}, chatPort.pages[0].Domains)
	chatPort.mu.Unlock()
}

func TestReasonCodeForStatus_AlwaysProvidesStableReasonCode(t *testing.T) {
	rc, cmd := plugin_svc.ReasonCodeForStatus("missing_runtime", `exec: "node": executable file not found in $PATH`, true)
	assert.Equal(t, plugin_svc.ReasonPluginMissingRuntime, rc)
	assert.Equal(t, "node", cmd)

	rc, _ = plugin_svc.ReasonCodeForStatus("failed", "dial tcp 127.0.0.1:9999: connection refused", true)
	assert.Equal(t, plugin_svc.ReasonPluginFailed, rc)

	rc, _ = plugin_svc.ReasonCodeForStatus("ready", "", false)
	assert.Equal(t, plugin_svc.ReasonPluginOffline, rc)

	rc, _ = plugin_svc.ReasonCodeForStatus("needs_login", "oauth authorization denied", true)
	assert.Equal(t, pluginrpc.ReasonPluginOAuthFailed, rc)
}

// Given 同一会话在重启前的转录中已经落过某插件的 plugin_notice，
// When 桌面端重启后新建空白 plugin_svc 并对该会话再次调用 BuildTurnPlugins，
// Then 已提示过的插件不再重复提示，同一会话里未提示过的另一插件与另一会话照常提示一次。
func TestBuildTurnPlugins_PluginNoticeEmittedOnceAcrossTurnsAndRestarts(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()

	brokenA := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-broken-a"},
		Key:      "broken-a",
		Name:     "Linear",
		Enabled:  true,
	}
	require.NoError(t, brokenA.SetManifest(syncwire.PluginManifest{
		Config:  []syncwire.PluginConfigItem{{Key: "API_KEY", Required: true, Secret: true}},
		Servers: []syncwire.PluginManifestServer{{Name: "s", Type: "http", URL: "http://127.0.0.1:1"}},
	}))
	require.NoError(t, brokenA.SetAgentSyncIDs([]string{"ag-1"}))
	require.NoError(t, repo.Create(ctx, brokenA))

	brokenB := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-broken-b"},
		Key:      "broken-b",
		Name:     "Sentry",
		Enabled:  true,
	}
	require.NoError(t, brokenB.SetManifest(syncwire.PluginManifest{
		Config:  []syncwire.PluginConfigItem{{Key: "TOKEN", Required: true, Secret: true}},
		Servers: []syncwire.PluginManifestServer{{Name: "s", Type: "http", URL: "http://127.0.0.1:1"}},
	}))
	require.NoError(t, brokenB.SetAgentSyncIDs([]string{"ag-1"}))
	require.NoError(t, repo.Create(ctx, brokenB))

	priorNoticeMsg := &transcript_entity.Message{SessionID: 42, Role: "assistant"}
	require.NoError(t, priorNoticeMsg.SetBlocks([]cagoblocks.ContentBlock{
		&blocks.PluginNoticeBlock{PluginSyncID: "plg-broken-a", PluginName: "Linear", State: "needs_config", Reason: "missing API_KEY"},
	}))

	sess42 := &chat_entity.Session{ID: 42, ConversationID: "conv-42"}
	sess43 := &chat_entity.Session{ID: 43, ConversationID: "conv-43"}
	sessRepo := newStubSessionRepo(sess42, sess43)
	msgRepo := &stubMessageRepo{bySess: map[int64][]*transcript_entity.Message{
		42: {priorNoticeMsg},
	}}
	chatPort := &stubChatPort{}

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:  repo,
		Sessions: sessRepo,
		Messages: msgRepo,
		Keychain: keychain.NewMemory(),
		Chat:     chatPort,
		DataDir:  t.TempDir(),
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	svc.SetGatewayBaseURL("http://127.0.0.1:52401")
	require.NoError(t, svc.ApplyFromRepo(ctx))

	ag := &agent_entity.Agent{ID: 1, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}

	// 会话 42：plg-broken-a 在重启前已提示过，只应补发 plg-broken-b。
	_ = turnSpecs(svc, ag, sess42)
	chatPort.mu.Lock()
	require.Len(t, chatPort.notices, 1, "重启后不应重复提示会话里已经落过块的插件")
	assert.Equal(t, "plg-broken-b", chatPort.notices[0].PluginSyncID)
	chatPort.mu.Unlock()

	// 会话 43（新会话）：两个不可用插件都应各提示一次。
	_ = turnSpecs(svc, ag, sess43)
	chatPort.mu.Lock()
	require.Len(t, chatPort.notices, 3)
	chatPort.mu.Unlock()
}
