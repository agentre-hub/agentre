package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

func callRuntimeRunAuthed(t *testing.T, h *RuntimeHandlers, peerFP string, req *agentrewire.RuntimeRunRequest) (*agentrewire.RuntimeRunResponse, error) {
	t.Helper()
	reg := protorpc.NewRegistry()
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN),
		func() *agentrewire.RuntimeRunRequest { return &agentrewire.RuntimeRunRequest{} },
		h.Run)
	clientSide, serverSide := relaypeer.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), reg)
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: peerFP})
	go server.Serve(ctx)
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go client.Serve(ctx)
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
	})
	return protorpc.CallMethod[*agentrewire.RuntimeRunRequest, *agentrewire.RuntimeRunResponse](
		ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), req,
		func() *agentrewire.RuntimeRunResponse { return &agentrewire.RuntimeRunResponse{} },
	)
}

type recordingPluginEvents struct {
	mu      sync.Mutex
	events  []pluginevents.Event
	pending map[string]map[string]bool
}

func newRecordingPluginEvents() *recordingPluginEvents {
	return &recordingPluginEvents{pending: map[string]map[string]bool{}}
}

func (r *recordingPluginEvents) Publish(ev pluginevents.Event) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
}

func (r *recordingPluginEvents) MarkPendingOpen(conversationID, requestID string) {
	r.mu.Lock()
	if r.pending[conversationID] == nil {
		r.pending[conversationID] = map[string]bool{}
	}
	r.pending[conversationID][requestID] = true
	r.mu.Unlock()
}

func (r *recordingPluginEvents) MarkPendingClosed(conversationID, requestID string) {
	r.mu.Lock()
	delete(r.pending[conversationID], requestID)
	r.mu.Unlock()
}

func (r *recordingPluginEvents) ClearConversationPending(conversationID string) {
	r.mu.Lock()
	delete(r.pending, conversationID)
	r.mu.Unlock()
}

func (r *recordingPluginEvents) snapshot() []pluginevents.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]pluginevents.Event(nil), r.events...)
}

type pluginTestRuntime struct {
	mu      sync.Mutex
	lastReq agentruntime.RunRequest
	events  []agentruntime.Event
	stopErr error
}

func (r *pluginTestRuntime) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapMCPTools: true}}
}

type stubPluginGateway struct{ url string }

func (g *stubPluginGateway) URL() string { return g.url }
func (g *stubPluginGateway) IssueToken(context.Context, *engine_profile_entity.Backend, time.Duration) (string, error) {
	return "gw-tok", nil
}
func (g *stubPluginGateway) IssueTokenFor(context.Context, *engine_profile_entity.Backend, string, string, time.Duration) (string, error) {
	return "gw-tok", nil
}
func (g *stubPluginGateway) SetTokenTarget(string, string, string) (string, bool) { return "", true }
func (g *stubPluginGateway) RevokeToken(string)                                   {}
func (g *stubPluginGateway) MeterUsage(string, httpgateway.UsageSink) bool        { return true }

func (r *pluginTestRuntime) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.lastReq = req
	evs := append([]agentruntime.Event(nil), r.events...)
	stopErr := r.stopErr
	r.mu.Unlock()

	ch := make(chan agentruntime.Event, len(evs))
	for _, ev := range evs {
		ch <- ev
	}
	close(ch)
	return ch, &agentruntime.RunResult{StopErr: stopErr}, nil
}

func (r *pluginTestRuntime) lastMCPServers() []agentruntime.MCPServerSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentruntime.MCPServerSpec(nil), r.lastReq.MCPServers...)
}

type stubSessionLifecycle struct{}

func (stubSessionLifecycle) Start(context.Context, SessionRecord) error                { return nil }
func (stubSessionLifecycle) Running(context.Context, devicefp.Initiator, string) error { return nil }
func (stubSessionLifecycle) Finish(context.Context, devicefp.Initiator, string) error  { return nil }
func (stubSessionLifecycle) Fail(context.Context, devicefp.Initiator, string) error    { return nil }

// Given 已登录 agentred 装配了 PluginMCP 与 PluginEvents，
// When  执行一轮会话（含内置隧道 MCP、本机插件 MCP、不可用插件提示、工具审批等待与正常结束），
// Then  本机插件 MCP URL 不被改写成桌面隧道、不可用插件落入 plugin_notice、发射 session.waiting 与 turn.ended 事件。
func TestRuntimeHandlers_PluginInjectionNoticesAndEvents(t *testing.T) {
	rt := &pluginTestRuntime{
		events: []agentruntime.Event{
			agentruntime.ToolPermissionRequest{
				RequestID: "perm-1",
				ToolName:  "Bash",
				Input:     json.RawMessage(`{"cmd":"ls"}`),
			},
			agentruntime.ToolPermissionResolved{RequestID: "perm-1", Allowed: true},
			agentruntime.TextDelta{Text: "final answer"},
		},
	}
	evSink := newRecordingPluginEvents()
	ctl := NewCtlSessions(func() string { return "http://127.0.0.1:28888" })
	mem := &memTranscript{assistant: &transcript_entity.Message{ID: 7, SessionID: 11, Role: "assistant", BlocksJSON: "[]"}}
	notifier := &eventSink{}

	h := NewRuntimeHandlers(RuntimeDeps{
		NotifyFor:  func(devicefp.Initiator) NotifierPort { return notifier },
		Transcript: mem,
		Sessions:   stubSessionLifecycle{},
		Ctl:        ctl,
		Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
			assert.Equal(t, "ag-sync-1", sess.AgentSyncID)
			assert.True(t, sess.BackendSupportsMCP)
			return []agentruntime.MCPServerSpec{{
				Name:    "plugin-github",
				URL:     "http://127.0.0.1:28888/mcp/plugin/plg-gh",
				Headers: map[string]string{"Authorization": "Bearer local-tok"},
				Tools:   []string{"list_prs"},
			}}, []plugingate.Notice{{
				PluginSyncID: "plg-db",
				PluginName:   "DB",
				State:        "needs_config",
				Reason:       "missing DB_URL",
			}}
		},
		PluginEvents: evSink,
	})

	convID := "01950000-0000-7000-8000-000000000101"
	_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
		ConversationId: convID,
		AgentId:        1,
		AgentSyncId:    "ag-sync-1",
		Title:          "PR Review",
		EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "claudecode"},
		McpServers: []*agentrewire.MCPServer{{
			Name: "org",
			Url:  "http://127.0.0.1:11111/mcp/org",
		}},
		UserText: "hello",
	})
	require.NoError(t, err)

	// 1. 内置 org 走桌面隧道改写；本机 plugin-github 保持本机 URL（无 peerFingerprint 改写）
	servers := rt.lastMCPServers()
	require.Len(t, servers, 2)
	assert.Equal(t, "org", servers[0].Name)
	assert.Contains(t, servers[0].URL, "peerFingerprint=fp-desktop")
	assert.Equal(t, "plugin-github", servers[1].Name)
	assert.Equal(t, "http://127.0.0.1:28888/mcp/plugin/plg-gh", servers[1].URL)

	// 2. 等待 fanout 完成并验证 session.waiting 与 turn.ended 事件
	require.Eventually(t, func() bool {
		return len(evSink.snapshot()) >= 2
	}, 2*time.Second, 10*time.Millisecond)

	evs := evSink.snapshot()
	assert.Equal(t, pluginevents.KindSessionWaiting, evs[0].Kind)
	require.NotNil(t, evs[0].Pending)
	assert.Equal(t, "perm-1", evs[0].Pending.RequestID)
	assert.Equal(t, pluginevents.PendingTypeApproval, evs[0].Pending.Type)
	assert.Equal(t, "Bash", evs[0].Pending.Tool)

	assert.Equal(t, pluginevents.KindTurnEnded, evs[1].Kind)
	assert.Equal(t, convID, evs[1].ConversationID)
	assert.Equal(t, "PR Review", evs[1].Title)
	assert.Equal(t, "final answer", evs[1].Body)
	require.NotNil(t, evs[1].Agent)
	assert.Equal(t, "ag-sync-1", evs[1].Agent.SyncID)

	// 3. 不可用插件的 PluginNotice 落入转录并推出事件
	var sawNotice bool
	for _, ev := range notifier.snapshot() {
		if n, ok := ev.(agentruntime.PluginNotice); ok && n.PluginSyncID == "plg-db" && n.Reason == "missing DB_URL" {
			sawNotice = true
		}
	}
	assert.True(t, sawNotice, "expected PluginNotice for unavailable plugin")
}

// Given 轮次以故障收场，
// When  fanout 收口，
// Then  发射 session.failed 事件并携带错误说明。
func TestRuntimeHandlers_PluginEvents_EmitsSessionFailedOnTurnFailure(t *testing.T) {
	rt := &pluginTestRuntime{stopErr: errors.New("upstream crashed")}
	evSink := newRecordingPluginEvents()
	h := NewRuntimeHandlers(RuntimeDeps{
		NotifyFor:    func(devicefp.Initiator) NotifierPort { return &eventSink{} },
		Sessions:     stubSessionLifecycle{},
		Gateway:      &stubPluginGateway{url: "http://127.0.0.1:28888"},
		RuntimeFor:   func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		PluginEvents: evSink,
	})

	_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
		ConversationId: "01950000-0000-7000-8000-000000000102",
		AgentSyncId:    "ag-sync-1",
		Title:          "Fail Turn",
		EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "claudecode"},
		UserText:       "go",
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return len(evSink.snapshot()) >= 1
	}, 2*time.Second, 10*time.Millisecond)

	evs := evSink.snapshot()
	assert.Equal(t, pluginevents.KindSessionFailed, evs[0].Kind)
	assert.Contains(t, evs[0].Error, "upstream crashed")
}

// Given 未登录 agentred（PluginMCP 返回空），
// When  桌面端发起会话并携带桌面端的 plugin-* MCP 服务，
// Then  桌面端的 plugin-* MCP 服务保持经桌面隧道改写，不丢不重复。
func TestRuntimeHandlers_NotLoggedIn_KeepsDesktopTunneledPlugins(t *testing.T) {
	rt := &pluginTestRuntime{}
	h := NewRuntimeHandlers(RuntimeDeps{
		NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
		Sessions:   stubSessionLifecycle{},
		Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
		RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		PluginMCP: func(context.Context, plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
			return nil, nil
		},
	})

	_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
		ConversationId: "01950000-0000-7000-8000-000000000103",
		EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "claudecode"},
		McpServers: []*agentrewire.MCPServer{{
			Name: "plugin-github",
			Url:  "http://127.0.0.1:11111/mcp/plugin/plg-gh",
		}},
		UserText: "hello",
	})
	require.NoError(t, err)

	servers := rt.lastMCPServers()
	require.Len(t, servers, 1)
	assert.Equal(t, "plugin-github", servers[0].Name)
	assert.Contains(t, servers[0].URL, "http://127.0.0.1:28888/mcp/plugin/plg-gh")
	assert.Contains(t, servers[0].URL, "peerFingerprint=fp-desktop")
}

func TestPluginRuntime_DefectG_PendingSummaryCappedAt2KiBOnRuneBoundary(t *testing.T) {
	huge := `{"command":"` + strings.Repeat("中文命令", 400) + `"}`
	require.Greater(t, len(huge), 2048)

	rt := &pluginTestRuntime{
		events: []agentruntime.Event{
			agentruntime.ToolPermissionRequest{
				RequestID: "perm-big",
				ToolName:  "Bash",
				Input:     json.RawMessage(huge),
			},
		},
	}
	evSink := newRecordingPluginEvents()
	h := NewRuntimeHandlers(RuntimeDeps{
		NotifyFor:    func(devicefp.Initiator) NotifierPort { return &eventSink{} },
		Sessions:     stubSessionLifecycle{},
		Gateway:      &stubPluginGateway{url: "http://127.0.0.1:28888"},
		RuntimeFor:   func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
		PluginEvents: evSink,
	})

	_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
		ConversationId: "01950000-0000-7000-8000-000000000104",
		AgentSyncId:    "ag-sync-1",
		Title:          "Big Input",
		EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "claudecode"},
		UserText:       "run",
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return len(evSink.snapshot()) >= 1
	}, 2*time.Second, 10*time.Millisecond)

	evs := evSink.snapshot()
	require.NotNil(t, evs[0].Pending)
	assert.LessOrEqual(t, len(evs[0].Pending.Summary), 2048, "pending summary must be capped at 2 KiB")
	assert.True(t, utf8.ValidString(evs[0].Pending.Summary), "truncated summary must end on a valid UTF-8 rune boundary")
}
