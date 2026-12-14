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
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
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
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: `{"accepted_ids":[]}`}},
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

	svc := plugin_svc.New(plugin_svc.Deps{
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
