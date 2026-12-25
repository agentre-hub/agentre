package plugin_svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestEventMapping_RoundTripPreservesOwnedStartedByPendingAndApp(t *testing.T) {
	orig := pluginevents.Event{
		ID:             "ev-123",
		Kind:           pluginevents.KindSessionWaiting,
		At:             1700000123456,
		ConversationID: "conv-9",
		Title:          "Deploy service",
		Agent:          &pluginevents.AgentRef{SyncID: "ag-1", Name: "DevOps"},
		Device:         &pluginevents.DeviceRef{Fingerprint: "sha256:dev1", Name: "Mac"},
		URL:            "https://app.example.com/c/conv-9",
		Pending: &pluginevents.PendingInfo{
			RequestID: "req-7",
			Type:      pluginevents.PendingTypeApproval,
			Tool:      "github_create_pr",
			Summary:   "Create PR #42",
			Options:   []string{"once", "deny"},
		},
		Error:     "timeout",
		Body:      "Waiting for approval",
		App:       &pluginevents.AppRef{ID: "app-42", Name: "StatusBoard"},
		Owned:     true,
		StartedBy: "tg:user-99",
	}

	hostEv, err := plugin_svc.ToHostEvent(orig)
	require.NoError(t, err)
	assert.Equal(t, orig.ID, hostEv.ID)
	assert.Equal(t, orig.Kind, hostEv.Kind)
	assert.Equal(t, orig.At, hostEv.At)
	assert.True(t, hostEv.Owned)
	assert.Equal(t, "tg:user-99", hostEv.StartedBy)

	back, err := plugin_svc.FromHostEvent(hostEv)
	require.NoError(t, err)
	assert.Equal(t, orig, back)

	// 经过 wire Protobuf 编解码后再还原，所有字段依然完整保留。
	pbEvs := pluginrpc.PluginEventsToProto([]pluginhost.Event{hostEv})
	hostBack := pluginrpc.PluginEventsFromProto(pbEvs)
	require.Len(t, hostBack, 1)
	backFromWire, err := plugin_svc.FromHostEvent(hostBack[0])
	require.NoError(t, err)
	assert.Equal(t, orig, backFromWire)
}

func startFakeEventPluginServer(t *testing.T) (string, func() []json.RawMessage) {
	t.Helper()
	var (
		mu       sync.Mutex
		received []json.RawMessage
	)

	srv := mcp.NewServer(&mcp.Implementation{Name: "fake-event-plugin", Version: "1.0.0"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        pluginhost.EventToolName,
		Description: "receive events",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		mu.Lock()
		received = append(received, append(json.RawMessage(nil), req.Params.Arguments...))
		mu.Unlock()
		var body struct {
			Events []struct {
				ID string `json:"id"`
			} `json:"events"`
		}
		_ = json.Unmarshal(req.Params.Arguments, &body)
		accepted := make([]string, 0, len(body.Events))
		for _, ev := range body.Events {
			if ev.ID != "" {
				accepted = append(accepted, ev.ID)
			}
		}
		respRaw, _ := json.Marshal(map[string]any{"accepted_ids": accepted})
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(respRaw)}},
		}, nil
	})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	return ts.URL, func() []json.RawMessage {
		mu.Lock()
		defer mu.Unlock()
		out := make([]json.RawMessage, len(received))
		copy(out, received)
		return out
	}
}

func TestPluginSvc_ReadyAndLinkChangePushContextAndKick_DisableStopsDelivery(t *testing.T) {
	ctx := context.Background()
	mcpURL, getCalls := startFakeEventPluginServer(t)

	ctrl := gomock.NewController(t)
	agentRepo := mock_agent_repo.NewMockAgentRepo(ctrl)
	agentRepo.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 1, Name: "Coder", SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-coder"}},
	}, nil).AnyTimes()

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		Key:       "notify-bot",
		Name:      "Notify Bot",
		Version:   "1.0.0",
		Enabled:   true,
		LocalOnly: false,
		Status:    1,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: mcpURL}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Events:    []string{pluginevents.KindTurnEnded},
		EventBody: true,
		Callbacks: []string{"reply", "create"},
		Servers:   []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "sha256:self"}))
	require.NoError(t, row.SetLink(&plugin_entity.Link{
		Events:             map[string]bool{pluginevents.KindTurnEnded: true},
		IncludeBody:        true,
		Can:                plugin_entity.LinkCapabilities{Reply: true, Create: true},
		CreateAgentSyncIDs: []string{"ag-coder"},
		DefaultAgentSyncID: "ag-coder",
		People:             []plugin_entity.BoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 1000}},
	}))
	require.NoError(t, repo.Create(ctx, row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Agents:        agentRepo,
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 插件就绪后应自动触发 Inbox.PushContext，把当前 people/agents/defaultAgent/can 送达。
	require.NoError(t, svc.ApplyFromRepo(ctx))
	require.Eventually(t, func() bool {
		return len(getCalls()) >= 1
	}, 5*time.Second, 25*time.Millisecond, "插件就绪后应推送初始上下文")

	firstPayload := string(getCalls()[0])
	assert.Contains(t, firstPayload, `"externalId":"u1"`)
	assert.Contains(t, firstPayload, `"defaultAgent":{"syncId":"ag-coder","name":"Coder"}`)

	// 修改绑定人员（UnbindPerson）后应再次推送更新后的空 people 上下文。
	countBeforeUnbind := len(getCalls())
	require.NoError(t, svc.UnbindPerson(ctx, row.SyncID, "u1"))
	require.Eventually(t, func() bool {
		return len(getCalls()) > countBeforeUnbind
	}, 5*time.Second, 25*time.Millisecond, "人员解绑后应推送新上下文")
	latestPayload := string(getCalls()[len(getCalls())-1])
	assert.Contains(t, latestPayload, `"people":[]`)

	// 停用插件后，即使再发布事件也不再向该插件投递任何内容。
	disabled := false
	_, err := svc.PatchPlugin(ctx, row.SyncID, plugin_svc.PluginPatchInput{Enabled: &disabled})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	countAfterDisable := len(getCalls())

	svc.Publisher().Publish(pluginevents.Event{
		ID:             "ev-after-disable",
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-disabled",
		Body:           "should not deliver",
	})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, countAfterDisable, len(getCalls()), "停用后不得再投递任何事件")
}

// Given 桌面端与未登录 agentred / 已登录 agentred 会话，
// When PublishSessionEvent 发布会话事件，
// Then 补齐 agent 名、设备名、登录态控制台链接（未登录留空）与 app_sessions 会话归属；已登录 agentred 不重复发布。
func TestPublishSessionEvent_EnrichesAgentDeviceConsoleURLAndSessionOrigin(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	mcpURL, getCalls := startFakeEventPluginServer(t)

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-tg"},
		Key:      "telegram",
		Name:     "Telegram",
		Version:  "1.0.0",
		Enabled:  true,
	}
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Events:    []string{pluginevents.KindTurnEnded},
		EventBody: true,
		Callbacks: []string{"reply", "create"},
		Servers:   []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	// 故意关闭 turn.ended 与 includeBody：归属会话（SessionOrigin 命中）仍须投递且带正文。
	require.NoError(t, row.SetLink(&plugin_entity.Link{
		Events:      map[string]bool{pluginevents.KindTurnEnded: false},
		IncludeBody: false,
		Can:         plugin_entity.LinkCapabilities{Reply: true, Create: true},
		People:      []plugin_entity.BoundPerson{{ExternalID: "tg:42", Name: "Alice", BoundAt: 100}},
	}))
	require.NoError(t, repo.Create(ctx, row))

	agentsMock := mock_agent_repo.NewMockAgentRepo(ctrl)
	agentsMock.EXPECT().List(gomock.Any()).Return([]*agent_entity.Agent{
		{ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-ops"}, Name: "OpsBot"},
	}, nil).AnyTimes()
	agentsMock.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-ops"}, Name: "OpsBot",
	}, nil).AnyTimes()

	consoleBase := "https://app.agentrehub.com/"
	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:  repo,
		Agents:   agentsMock,
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
		Hostname: func() (string, error) { return "My-MacBook", nil },
		RemoteDevices: &stubRemoteDevicesWithList{
			self: "sha256:self-mac",
			list: []*plugin_svc.RemoteDeviceSummary{
				{ID: 2, Name: "LAN-Box", DaemonFingerprint: "sha256:lan-box", Online: true, RevokesOnRemove: true},
				{ID: 3, Name: "Cloud-Box", DaemonFingerprint: "sha256:cloud-box", Online: true, RevokesOnRemove: false},
			},
		},
		DeviceFacts: stubDeviceFactsPort{
			views: []*device_facts_svc.DeviceFactsView{
				{Fingerprint: "sha256:cloud-box", InAccount: true},
			},
		},
		ConsoleURL: func(context.Context) string { return consoleBase },
		SessionOrigin: func(_ context.Context, convID string) *pluginevents.Origin {
			if convID == "conv-owned" || convID == "conv-lan" || convID == "conv-offline" {
				return &pluginevents.Origin{PluginSyncID: "plg-tg", ExternalID: "tg:42"}
			}
			return nil
		},
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	require.NoError(t, svc.ApplyFromRepo(ctx))
	require.Eventually(t, func() bool { return len(getCalls()) >= 1 }, 5*time.Second, 25*time.Millisecond)

	localSess := &chat_entity.Session{ID: 1, AgentID: 7, ConversationID: "conv-owned", Title: "本地会话"}
	lanSess := &chat_entity.Session{ID: 2, AgentID: 7, ConversationID: "conv-lan", Title: "局域网会话", ExecDeviceFingerprint: devicefp.Carrier("sha256:lan-box")}
	accountDaemonSess := &chat_entity.Session{ID: 3, AgentID: 7, ConversationID: "conv-cloud", Title: "账号节点", ExecDeviceFingerprint: devicefp.Carrier("sha256:cloud-box")}

	assert.True(t, svc.ShouldPublishSessionEvents(ctx, localSess))
	assert.True(t, svc.ShouldPublishSessionEvents(ctx, lanSess))
	assert.False(t, svc.ShouldPublishSessionEvents(ctx, accountDaemonSess))

	// 1. 本机会话 + 已登录：补齐 agent 名、本机设备名、控制台 /chat/<id> 链接、owned+startedBy 与正文。
	before := len(getCalls())
	svc.PublishSessionEvent(ctx, localSess, pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-owned",
		TurnID:         "t-1",
		Body:           "检查完成",
	})
	require.Eventually(t, func() bool { return len(getCalls()) > before }, 5*time.Second, 25*time.Millisecond)
	var env1 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env1))
	require.Len(t, env1.Events, 1)
	ev1 := env1.Events[0]
	assert.True(t, ev1.Owned)
	assert.Equal(t, "tg:42", ev1.StartedBy)
	assert.Equal(t, "检查完成", ev1.Body)
	assert.Equal(t, "https://app.agentrehub.com/chat/conv-owned", ev1.URL)
	require.NotNil(t, ev1.Agent)
	assert.Equal(t, "ag-ops", ev1.Agent.SyncID)
	assert.Equal(t, "OpsBot", ev1.Agent.Name)
	require.NotNil(t, ev1.Device)
	assert.Equal(t, "sha256:self-mac", ev1.Device.Fingerprint)
	assert.Equal(t, "My-MacBook", ev1.Device.Name)

	// 2. 未登录账号的局域网 agentred + 桌面未登录：Device 取远端名、URL 必须为空（不造桌面 scheme）。
	consoleBase = ""
	before = len(getCalls())
	svc.PublishSessionEvent(ctx, lanSess, pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-lan",
		TurnID:         "t-2",
		Body:           "LAN done",
	})
	require.Eventually(t, func() bool { return len(getCalls()) > before }, 5*time.Second, 25*time.Millisecond)
	var env2 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env2))
	require.Len(t, env2.Events, 1)
	assert.Empty(t, env2.Events[0].URL)
	require.NotNil(t, env2.Events[0].Device)
	assert.Equal(t, "sha256:lan-box", env2.Events[0].Device.Fingerprint)
	assert.Equal(t, "LAN-Box", env2.Events[0].Device.Name)

	// 3. 已登录账号的 agentred：桌面端绝不重复发布。
	before = len(getCalls())
	svc.PublishSessionEvent(ctx, accountDaemonSess, pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-cloud",
		TurnID:         "t-3",
		Body:           "should skip",
	})
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, before, len(getCalls()))
}

// Given 插件运行在桌面端（设备 A），会话运行在另一台设备 B（远端事件到达桌面端时不带 owned/startedBy），
// When  设备 B 的事件经桌面端 Inbox 投递给插件，
// Then  桌面端按本机 app_sessions（SessionOrigin）与 TurnTracker（NotePluginTurn）补齐 owned / startedBy；
// 人工发起会话在插件轮次收口后，下一轮人工轮次不再 owned。
func TestService_CrossDeviceOwnershipCompletedInInbox(t *testing.T) {
	ctx := context.Background()
	mcpURL, getCalls := startFakeEventPluginServer(t)

	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plug-tg"},
		Key:      "telegram",
		Name:     "Telegram",
		Version:  "1.0.0",
		Enabled:  true,
	}
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Events:    []string{pluginevents.KindTurnEnded, pluginevents.KindSessionWaiting},
		EventBody: true,
		Callbacks: []string{"reply", "create"},
		Servers:   []syncwire.PluginManifestServer{{Name: "main", Type: "http", URL: mcpURL}},
	}))
	require.NoError(t, row.SetLink(&plugin_entity.Link{
		Events:      map[string]bool{pluginevents.KindTurnEnded: true, pluginevents.KindSessionWaiting: true},
		IncludeBody: true,
		Can:         plugin_entity.LinkCapabilities{Reply: true, Create: true},
		People:      []plugin_entity.BoundPerson{{ExternalID: "tg:42", Name: "Alice", BoundAt: 100}},
	}))
	require.NoError(t, repo.Create(ctx, row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		RemoteDevices: &stubRemoteDevicesWithList{self: "sha256:self-mac"},
		SessionOrigin: func(_ context.Context, convID string) *pluginevents.Origin {
			if convID == "conv-plugin-remote" {
				return &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:owner"}
			}
			return nil
		},
		DataDir: t.TempDir(),
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	require.NoError(t, svc.ApplyFromRepo(ctx))
	require.Eventually(t, func() bool { return len(getCalls()) >= 1 }, 5*time.Second, 25*time.Millisecond)

	// 1. 插件发起的远端会话：无 owned/startedBy 的远端事件到达桌面端 Inbox -> 补齐 owned + startedBy
	before := len(getCalls())
	_, err := svc.Inbox().Accept(ctx, "plug-tg", []pluginevents.Event{
		{ID: "ev-desk-remote-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-plugin-remote"},
	})
	require.NoError(t, err)
	require.Greater(t, len(getCalls()), before)
	var env1 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env1))
	require.Len(t, env1.Events, 1)
	assert.True(t, env1.Events[0].Owned)
	assert.Equal(t, "tg:owner", env1.Events[0].StartedBy)

	// 2. 人工发起的远端会话：插件触发本轮 -> waiting 和 turn.ended 均 owned；下一轮人工轮次不再 owned
	svc.NotePluginTurn("conv-human-remote", "plug-tg", "tg:alice")
	_, err = svc.Inbox().Accept(ctx, "plug-tg", []pluginevents.Event{
		{ID: "ev-desk-remote-wait", Kind: pluginevents.KindSessionWaiting, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	var env2 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env2))
	require.Len(t, env2.Events, 1)
	assert.True(t, env2.Events[0].Owned)
	assert.Equal(t, "tg:alice", env2.Events[0].StartedBy)

	_, err = svc.Inbox().Accept(ctx, "plug-tg", []pluginevents.Event{
		{ID: "ev-desk-remote-end-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	var env3 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env3))
	require.Len(t, env3.Events, 1)
	assert.True(t, env3.Events[0].Owned)
	assert.Equal(t, "tg:alice", env3.Events[0].StartedBy)

	// 下一轮由人类触发：不再 owned
	_, err = svc.Inbox().Accept(ctx, "plug-tg", []pluginevents.Event{
		{ID: "ev-desk-remote-end-2", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-human-remote"},
	})
	require.NoError(t, err)
	var env4 struct {
		Events []pluginevents.Event `json:"events"`
	}
	require.NoError(t, json.Unmarshal(getCalls()[len(getCalls())-1], &env4))
	require.Len(t, env4.Events, 1)
	assert.False(t, env4.Events[0].Owned)
	assert.Empty(t, env4.Events[0].StartedBy)
}
