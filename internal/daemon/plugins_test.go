package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/enginesnapshot"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	daemonmigrations "github.com/agentre-hub/agentre/internal/daemon/migrations"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	transcriptblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type fakePluginSnapshot struct {
	mu      sync.RWMutex
	plugins []syncwire.SnapshotPlugin
}

func (f *fakePluginSnapshot) Set(plugins []syncwire.SnapshotPlugin) {
	f.mu.Lock()
	f.plugins = append([]syncwire.SnapshotPlugin(nil), plugins...)
	f.mu.Unlock()
}

func (f *fakePluginSnapshot) Plugins() ([]syncwire.SnapshotPlugin, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return append([]syncwire.SnapshotPlugin(nil), f.plugins...), true
}

func (f *fakePluginSnapshot) ResolvePlugin(syncID string) (syncwire.SnapshotPlugin, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for _, p := range f.plugins {
		if p.SyncID == syncID {
			return p, true
		}
	}
	return syncwire.SnapshotPlugin{}, false
}

func (f *fakePluginSnapshot) ResolveMember(string) (enginesnapshot.Member, bool) {
	return enginesnapshot.Member{}, false
}

func (f *fakePluginSnapshot) Paused() bool { return false }

func newTestPluginHTTPMCP(t *testing.T, opts struct {
	onHeader     func(r *http.Request)
	delayInit    time.Duration
	onEventBatch func(raw json.RawMessage)
	withPageTool bool
}) *httptest.Server {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test-plugin-mcp", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "ping",
		Title:       "Ping",
		Description: "Ping tool",
		InputSchema: map[string]any{"type": "object"},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "pong"}},
		}, nil
	})
	if opts.withPageTool {
		srv.AddTool(&mcp.Tool{
			Name:        "refresh_view",
			Title:       "Refresh",
			Description: "Page-callable tool",
			InputSchema: map[string]any{"type": "object"},
			Meta:        mcp.Meta{"ui": map[string]any{"visibility": []string{"app"}}},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "refreshed"}},
			}, nil
		})
	}
	if opts.onEventBatch != nil {
		srv.AddTool(&mcp.Tool{
			Name:        pluginhost.EventToolName,
			Description: "Receive events",
			InputSchema: map[string]any{"type": "object"},
			Meta:        mcp.Meta{"ui": map[string]any{"visibility": []string{"host"}}},
		}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			opts.onEventBatch(req.Params.Arguments)
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: `{"ok":true}`}},
			}, nil
		})
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.onHeader != nil {
			opts.onHeader(r)
		}
		if opts.delayInit > 0 {
			select {
			case <-time.After(opts.delayInit):
			case <-r.Context().Done():
				return
			}
		}
		mcpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func remoteHTTPPlugin(syncID, key, mcpURL string, agentSyncIDs []string, toolModes map[string]string, withSecret bool) syncwire.SnapshotPlugin {
	var cfg []syncwire.PluginConfigItem
	var headerKeys []string
	if withSecret {
		cfg = []syncwire.PluginConfigItem{{
			Key:      "API_TOKEN",
			Title:    "API Token",
			Secret:   true,
			Required: true,
			Header:   &syncwire.PluginConfigHeader{Name: "Authorization", Prefix: "Bearer "},
		}}
		headerKeys = []string{"Authorization"}
	}
	return syncwire.SnapshotPlugin{
		SyncID: syncID,
		PluginPayload: syncwire.PluginPayload{
			Key:     key,
			Name:    "Plugin " + key,
			Version: "1.0.0",
			Enabled: true,
			Source:  syncwire.PluginSourceRef{Type: "remote", URL: mcpURL},
			Manifest: syncwire.PluginManifest{
				Servers: []syncwire.PluginManifestServer{{
					Name:       "main",
					Type:       "http",
					URL:        mcpURL,
					HeaderKeys: headerKeys,
				}},
				Config: cfg,
			},
			Placement:    syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
			ToolModes:    toolModes,
			AgentSyncIDs: agentSyncIDs,
		},
	}
}

// Given 已登录 agentred 从快照拿到插件定义，
// When  通过 RPC 写入密钥、触发重连、随后从快照卸载该插件，
// Then  密钥随 HTTP 头送达插件并落盘 state.json、设备情况上报反映就绪状态、卸载后密钥从 state.json 清除、固定在别台设备的插件不在本机启动。
func TestDaemonPlugins_SnapshotSecretsUninstallAndPlacement(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	var sawAuth atomic.Value
	localMCP := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{
		onHeader: func(r *http.Request) {
			if auth := r.Header.Get("Authorization"); auth != "" {
				sawAuth.Store(auth)
			}
		},
	})

	var remoteHits atomic.Int32
	remoteMCP := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{
		onHeader: func(*http.Request) { remoteHits.Add(1) },
	})

	snap := &fakePluginSnapshot{}
	remotePinned := remoteHTTPPlugin("plg-other", "feishu", remoteMCP.URL, []string{"ag-1"}, nil, false)
	remotePinned.Placement = syncwire.PluginPlacement{
		Mode:              syncwire.PluginPlacementDevice,
		DeviceFingerprint: "fp-other-device",
	}
	snap.Set([]syncwire.SnapshotPlugin{
		remoteHTTPPlugin("plg-local", "github", localMCP.URL, []string{"ag-1"}, map[string]string{"ping": "allow"}, true),
		remotePinned,
	})

	var factsChanges atomic.Int32
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
		OnFactsChanged:  func() { factsChanges.Add(1) },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	// 1. 首次快照：缺少必填密钥 -> needs_config；远端固定插件不在本机启动
	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))

	facts := dp.DeviceFactsPlugins()
	require.Len(t, facts, 1, "固定在别的设备上的插件不进入本机宿主")
	assert.Equal(t, "plg-local", facts[0].SyncID)
	assert.Equal(t, syncwire.PluginStateNeedsConfig, facts[0].State)
	assert.Equal(t, []string{"API_TOKEN"}, facts[0].MissingConfig)
	assert.Zero(t, remoteHits.Load(), "固定在其他设备的插件不得在本机连接")

	// 2. 经 PluginPort RPC 写入密钥 -> 落盘 state.json、触发重连并带入 Authorization 头
	setResp, err := dp.PluginPort().SetSecrets(context.Background(), &agentrewire.PluginSetSecretsRequest{
		Subject: &agentrewire.SecretSubject{Kind: "plugin", Id: "plg-local"},
		Values:  map[string]string{"API_TOKEN": "ghp_secret_999"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"API_TOKEN"}, setResp.GetSecretsSet())

	require.Eventually(t, func() bool {
		return dp.host.Status("plg-local").State == pluginhost.StateReady
	}, 3*time.Second, 20*time.Millisecond)
	assert.Equal(t, "Bearer ghp_secret_999", sawAuth.Load())
	assert.Greater(t, factsChanges.Load(), int32(0))

	stored, ok := st.PluginSecret("plg-local", "API_TOKEN")
	assert.True(t, ok)
	assert.Equal(t, "ghp_secret_999", stored)

	// 3. 快照移除插件（卸载）-> 停止插件并删除 state.json 中该插件的密钥
	snap.Set(nil)
	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))

	_, ok = st.PluginSecret("plg-local", "API_TOKEN")
	assert.False(t, ok, "插件卸载后必须清除本机 state.json 中的密钥")
	assert.Empty(t, dp.DeviceFactsPlugins())
}

// Given daemon 刚启动、已授权插件仍在 starting，
// When  首轮会话调用 BuildTurnMCP，
// Then  在有界时限内等待插件就绪并注入工具；超时时不阻塞会话启动；未登录时不注入任何本机插件。
func TestDaemonPlugins_FirstTurnSettlingAndLoggedOutFallback(t *testing.T) {
	t.Run("首轮等待正在启动的已授权插件就绪并注入 MCP", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
		require.NoError(t, st.Save())

		slowMCP := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{delayInit: 150 * time.Millisecond})

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{
			remoteHTTPPlugin("plg-1", "github", slowMCP.URL, []string{"ag-1"}, map[string]string{"ping": "allow"}, false),
		})
		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "fp-self",
			State:           st,
			Snapshot:        snap,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
			SettleTimeout:   3 * time.Second,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.SyncSnapshotAsync()
		specs, notices := dp.BuildTurnMCP(context.Background(), plugingate.Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-first",
			BackendSupportsMCP: true,
		})
		assert.Empty(t, notices)
		require.Len(t, specs, 1)
		assert.Equal(t, "plugin-github", specs[0].Name)
		assert.Equal(t, "http://127.0.0.1:19999/mcp/plugin/plg-1", specs[0].URL)
		assert.Equal(t, []string{"ping"}, specs[0].Tools)
	})

	t.Run("启动超限时按上限及时返回不拖死会话", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
		require.NoError(t, st.Save())

		hangMCP := newTestPluginHTTPMCP(t, struct {
			onHeader     func(r *http.Request)
			delayInit    time.Duration
			onEventBatch func(raw json.RawMessage)
			withPageTool bool
		}{delayInit: 5 * time.Second})

		snap := &fakePluginSnapshot{}
		snap.Set([]syncwire.SnapshotPlugin{
			remoteHTTPPlugin("plg-slow", "slow", hangMCP.URL, []string{"ag-1"}, nil, false),
		})
		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "fp-self",
			State:           st,
			Snapshot:        snap,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
			SettleTimeout:   120 * time.Millisecond,
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		dp.SyncSnapshotAsync()
		start := time.Now()
		specs, notices := dp.BuildTurnMCP(context.Background(), plugingate.Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-slow",
			BackendSupportsMCP: true,
		})
		assert.Less(t, time.Since(start), time.Second, "等待插件不得超过上限")
		assert.Empty(t, specs)
		require.Len(t, notices, 1)
		assert.Equal(t, "plg-slow", notices[0].PluginSyncID)
	})

	t.Run("未登录 agentred 不注入任何本机插件", func(t *testing.T) {
		dir := t.TempDir()
		st, err := state.Load(dir)
		require.NoError(t, err)
		snap := &fakePluginSnapshot{}
		dp := newDaemonPlugins(daemonPluginsOptions{
			DataDir:         dir,
			SelfFingerprint: "fp-self",
			State:           st,
			Snapshot:        snap,
			GatewayURL:      func() string { return "http://127.0.0.1:19999" },
		})
		t.Cleanup(func() { _ = dp.Close(context.Background()) })

		specs, notices := dp.BuildTurnMCP(context.Background(), plugingate.Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-loggedout",
			BackendSupportsMCP: true,
		})
		assert.Empty(t, specs)
		assert.Empty(t, notices)
	})
}

// Given 插件达到 ready 或其 link/people/agents 发生变化，
// When  宿主通知变更或重新收敛快照，
// Then  自动推送最新 context（空 events）并 Kick 积压事件队列。
func TestDaemonPlugins_ReadyAndLinkChange_PushesContextAndKicksPublisher(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	var batchesMu sync.Mutex
	var batches []json.RawMessage
	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{
		onEventBatch: func(raw json.RawMessage) {
			batchesMu.Lock()
			batches = append(batches, append(json.RawMessage(nil), raw...))
			batchesMu.Unlock()
		},
	})

	plg := remoteHTTPPlugin("plg-tg", "telegram", mcpSrv.URL, nil, nil, false)
	plg.Manifest.Events = []string{pluginevents.KindTurnEnded}
	plg.Manifest.EventBody = true
	plg.Manifest.Callbacks = []string{"reply", "create"}
	plg.Link = &syncwire.PluginLink{
		Events:             map[string]bool{pluginevents.KindTurnEnded: true},
		IncludeBody:        true,
		Can:                syncwire.PluginLinkCapabilities{Reply: true, Create: true},
		CreateAgentSyncIDs: []string{"ag-1"},
		DefaultAgentSyncID: "ag-1",
		People:             []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice"}},
	}

	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{plg})
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	// 在插件尚未就绪前先发布一条事件，应进入队列等待 ready 后 Kick 补送
	dp.PublishEvent(pluginevents.Event{
		ID:             "ev-early",
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-1",
		Body:           "hello world",
	})

	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))
	require.Equal(t, pluginhost.StateReady, dp.host.Status("plg-tg").State, "status=%+v", dp.host.Status("plg-tg"))

	// 插件 ready 后既应推送上下文也应 Kick 投递 ev-early
	ok := assert.Eventually(t, func() bool {
		batchesMu.Lock()
		defer batchesMu.Unlock()
		for _, raw := range batches {
			if bytes.Contains(raw, []byte("ev-early")) && bytes.Contains(raw, []byte("Alice")) {
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond)
	if !ok {
		batchesMu.Lock()
		for i, b := range batches {
			t.Logf("batch[%d]=%s", i, string(b))
		}
		batchesMu.Unlock()
		t.Logf("host tools=%+v log=%s", dp.host.Tools("plg-tg"), dp.host.Log("plg-tg"))
		t.FailNow()
	}

	// 变更 link.people（新增 Bob）并重新收敛 -> 推送空 events 的最新 context
	plg2 := plg
	link2 := *plg.Link
	link2.People = append([]syncwire.PluginBoundPerson(nil), plg.Link.People...)
	link2.People = append(link2.People, syncwire.PluginBoundPerson{ExternalID: "u2", Name: "Bob"})
	plg2.Link = &link2
	snap.Set([]syncwire.SnapshotPlugin{plg2})
	dp.ReconcileSnapshot(context.Background())

	require.Eventually(t, func() bool {
		batchesMu.Lock()
		defer batchesMu.Unlock()
		for _, raw := range batches {
			if bytes.Contains(raw, []byte("Bob")) {
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond)
}

// Given 数据库转录中存有一条由 plg-a 产出的 plugin_page 块（call_id="call-42"），
// When  重启后新建 daemonPlugins 实例（内存 gate 不认识旧 call_id）并收到 PLUGIN_PAGE_CALL，
// Then  按库中 plugin_page 块校验归属：匹配 plg-a 时放行执行、伪造 plg-b 或未知 call_id 时拒绝。
func TestDaemonPlugins_PageCall_VerifiesStoredBlockAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	gormDB, err := openDB(dir)
	require.NoError(t, err)
	require.NoError(t, daemonmigrations.RunMigrations(gormDB))
	t.Cleanup(func() { closeDB(gormDB) })
	session_repo.RegisterSession(session_repo.NewSession())
	transcript_repo.RegisterMessage(transcript_repo.NewMessage())

	// 写入会话与一条带 plugin_page 块的 assistant 消息，模拟重启前已落盘的转录
	ctx := dbpkg.WithContextDB(context.Background(), gormDB)
	require.NoError(t, session_repo.Session().Upsert(ctx, &session_repo.DaemonSession{
		ConversationID:  "conv-page-1",
		PeerFingerprint: devicefp.Initiator("fp-desktop"),
		AgentID:         1,
		AgentSyncID:     "ag-1",
		BackendType:     "claudecode",
		LifecycleState:  "idle",
	}))
	localSessID, err := session_repo.Session().LocalID(ctx, "conv-page-1")
	require.NoError(t, err)
	msg := &transcript_entity.Message{SessionID: localSessID, Role: "assistant", Seq: 1}
	require.NoError(t, msg.SetBlocks([]blocks.ContentBlock{
		transcriptblocks.PluginPageBlock{
			PluginSyncID: "plg-a",
			PluginName:   "Plugin A",
			Tool:         "query",
			CallID:       "call-42",
			HTML:         "<table></table>",
		},
	}))
	require.NoError(t, transcript_repo.Message().Create(ctx, msg))

	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{withPageTool: true})

	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{
		remoteHTTPPlugin("plg-a", "db-a", mcpSrv.URL, []string{"ag-1"}, map[string]string{"refresh_view": "allow"}, false),
		remoteHTTPPlugin("plg-b", "db-b", mcpSrv.URL, []string{"ag-1"}, map[string]string{"refresh_view": "allow"}, false),
	})

	// 全新 daemonPlugins 实例，模拟重启后内存 gate 为空
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		DB:              gormDB,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })
	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))

	// 1. 合法 call_id + 匹配的 plg-a -> 放行执行
	resp, err := dp.PluginPort().PageCall(context.Background(), &agentrewire.PluginPageCallRequest{
		ConversationId: "conv-page-1",
		PluginSyncId:   "plg-a",
		CallId:         "call-42",
		Tool:           "refresh_view",
		ArgumentsJson:  []byte(`{}`),
	})
	require.NoError(t, err)
	assert.False(t, resp.GetIsError())
	assert.Contains(t, string(resp.GetResultJson()), "refreshed")

	// 2. 伪造 plg-b 使用 plg-a 的 call_id -> 拒绝
	_, err = dp.PluginPort().PageCall(context.Background(), &agentrewire.PluginPageCallRequest{
		ConversationId: "conv-page-1",
		PluginSyncId:   "plg-b",
		CallId:         "call-42",
		Tool:           "refresh_view",
		ArgumentsJson:  []byte(`{}`),
	})
	require.Error(t, err)
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, protorpc.CodeInvalidParams, rpcErr.Code)

	// 3. 未知 call_id -> 拒绝
	_, err = dp.PluginPort().PageCall(context.Background(), &agentrewire.PluginPageCallRequest{
		ConversationId: "conv-page-1",
		PluginSyncId:   "plg-a",
		CallId:         "call-nonexistent",
		Tool:           "refresh_view",
		ArgumentsJson:  []byte(`{}`),
	})
	require.Error(t, err)
}

// Given 服务端尚无 agentred 写回插件 tool_modes 的端点，
// When  用户在 agentred 会话的插件审批里选择 always，
// Then  Persist.Always 显式返回未支持错误（不伪造端点），且闸门在本会话记住放行，第二次调用不再询问。
func TestDaemonPlugins_AlwaysApproval_RemembersForSessionWhenServerEndpointMissing(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{})

	snap := &fakePluginSnapshot{}
	// ping 默认 ask 档位
	snap.Set([]syncwire.SnapshotPlugin{
		remoteHTTPPlugin("plg-ask", "github", mcpSrv.URL, []string{"ag-1"}, map[string]string{"ping": "ask"}, false),
	})

	var askCount atomic.Int32
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
		ApproverOverride: plugingateApproverFunc(func(context.Context, plugingate.ApprovalRequest) (agenttool.Decision, error) {
			askCount.Add(1)
			return agenttool.Decision{Kind: agenttool.DecisionAlways}, nil
		}),
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })
	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))

	// 启动本地测试 HTTP 网关承载 GateHandler
	gwSrv := httptest.NewServer(dp.GateHandler())
	t.Cleanup(gwSrv.Close)
	dp.SetGatewayBaseURL(gwSrv.URL)

	specs, notices := dp.BuildTurnMCP(context.Background(), plugingate.Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-always",
		BackendSupportsMCP: true,
	})
	require.Empty(t, notices)
	require.Len(t, specs, 1)

	callPing := func() string {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ping","arguments":{}}}`
		req, rerr := http.NewRequestWithContext(context.Background(), http.MethodPost, specs[0].URL, bytes.NewBufferString(body))
		require.NoError(t, rerr)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range specs[0].Headers {
			req.Header.Set(k, v)
		}
		resp, derr := http.DefaultClient.Do(req)
		require.NoError(t, derr)
		defer func() { _ = resp.Body.Close() }()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return buf.String()
	}

	assert.Contains(t, callPing(), "pong")
	assert.Equal(t, int32(1), askCount.Load(), "首次调用应询问审批")

	assert.Contains(t, callPing(), "pong")
	assert.Equal(t, int32(1), askCount.Load(), "服务端未持久化时本会话仍记住放行，不再二次询问")
}

// Given daemonPlugins 暴露完整 PluginPort RPC，
// When  调用 BindStart / BindStatus / Log / Retry，
// Then  走统一 pluginrpc 处理器返回预期结果，无 nil 解引用。
func TestDaemonPlugins_RPCBindingsAndRetry(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{})
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{
		remoteHTTPPlugin("plg-1", "github", mcpSrv.URL, []string{"ag-1"}, nil, false),
	})

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })
	dp.ReconcileSnapshot(context.Background())
	require.NoError(t, dp.host.WaitSettled(context.Background()))

	startResp, err := dp.PluginPort().BindStart(context.Background(), &agentrewire.PluginBindStartRequest{PluginSyncId: "plg-1"})
	require.NoError(t, err)
	assert.Len(t, startResp.GetCode(), 6)

	statusResp, err := dp.PluginPort().BindStatus(context.Background(), &agentrewire.PluginBindStatusRequest{
		PluginSyncId: "plg-1",
		Code:         startResp.GetCode(),
	})
	require.NoError(t, err)
	assert.Equal(t, "waiting", statusResp.GetState())

	retryResp, err := dp.PluginPort().Retry(context.Background(), &agentrewire.PluginRetryRequest{PluginSyncId: "plg-1"})
	require.NoError(t, err)
	assert.Equal(t, syncwire.PluginStateReady, retryResp.GetPlugin().GetState())

	logResp, err := dp.PluginPort().Log(context.Background(), &agentrewire.PluginLogRequest{PluginSyncId: "plg-1"})
	require.NoError(t, err)
	_ = logResp.GetText()
	_ = pluginrpc.ErrPluginNotFound // ensure package used
	_ = handlers.ErrToolApprovalExpired
}

// Given daemonPlugins 快照中的插件开启 auto_grant 并排除 ag-excluded，
// When  检查 ListGranted、snapshotToPluginGrant、LookupPlugin 与 HasStartingPluginForAgent，
// Then  新 agent 被授权并保留 AutoGrant/ExcludedAgentSyncIDs，被排除 agent 不被授权。
func TestDaemonPlugins_AutoGrantAndExcludedAgents(t *testing.T) {
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	mcpSrv := newTestPluginHTTPMCP(t, struct {
		onHeader     func(r *http.Request)
		delayInit    time.Duration
		onEventBatch func(raw json.RawMessage)
		withPageTool bool
	}{})
	sp := remoteHTTPPlugin("plg-auto", "auto", mcpSrv.URL, nil, map[string]string{"ping": "allow"}, false)
	sp.AutoGrant = true
	sp.ExcludedAgentSyncIDs = []string{"ag-excluded"}
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{sp})

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dir,
		SelfFingerprint: "fp-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	// 尚未应用快照前，needsFirstTurnWait 应识别 auto_grant=true 对新 agent 生效、对被排除 agent 不生效。
	assert.True(t, dp.needsFirstTurnWait("ag-new"))
	assert.False(t, dp.needsFirstTurnWait("ag-excluded"))

	grants := &daemonPluginGrants{dp: dp, state: st, snapshot: snap}
	newGrants, err := grants.ListGranted(context.Background(), "ag-new")
	require.NoError(t, err)
	require.Len(t, newGrants, 1)
	assert.True(t, newGrants[0].AutoGrant)
	assert.Equal(t, []string{"ag-excluded"}, newGrants[0].ExcludedAgentSyncIDs)
	assert.True(t, newGrants[0].GrantedTo("ag-new"))
	assert.False(t, newGrants[0].GrantedTo("ag-excluded"))

	excludedGrants, err := grants.ListGranted(context.Background(), "ag-excluded")
	require.NoError(t, err)
	assert.Empty(t, excludedGrants)

	defs := &daemonPluginDefStore{dp: dp, state: st, snapshot: snap}
	def, ok, err := defs.LookupPlugin(context.Background(), "plg-auto")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, def.AutoGrant)
	assert.Equal(t, []string{"ag-excluded"}, def.ExcludedAgentSyncIDs)
}
