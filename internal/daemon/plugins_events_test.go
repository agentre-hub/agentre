package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

type testProtoCaller struct{ conn *protorpc.Conn }

func (c testProtoCaller) Conn() *protorpc.Conn { return c.conn }

// Given 带有 owned / startedBy / pending / app / agent / device / body 等完整字段的 pluginevents.Event，
// When  经 pluginEventToHost → Protobuf 往返 → pluginEventFromHost 转换，
// Then  所有字段无损保留。
func TestPluginEventMapping_PreservesOwnedStartedByPendingAndApp(t *testing.T) {
	orig := pluginevents.Event{
		ID:             "ev_123",
		Kind:           pluginevents.KindSessionWaiting,
		At:             1700000123456,
		ConversationID: "conv-1",
		Title:          "Deploy PR",
		Agent:          &pluginevents.AgentRef{SyncID: "ag-1", Name: "Reviewer"},
		Device:         &pluginevents.DeviceRef{Fingerprint: "fp-a", Name: "Box A"},
		URL:            "https://app.example/c/conv-1",
		Pending: &pluginevents.PendingInfo{
			RequestID: "req-9",
			Type:      pluginevents.PendingTypeApproval,
			Tool:      "create_pr",
			Summary:   `{"title":"fix"}`,
			Options:   []string{"once", "session", "always", "deny"},
		},
		Error:     "boom",
		Body:      "waiting for approval",
		App:       &pluginevents.AppRef{ID: "app-7", Name: "Status Panel"},
		Owned:     true,
		StartedBy: "tg-user-42",
	}

	hostEv, err := pluginEventToHost(orig)
	require.NoError(t, err)
	assert.Equal(t, orig.ID, hostEv.ID)
	assert.Equal(t, orig.Kind, hostEv.Kind)
	assert.Equal(t, orig.At, hostEv.At)
	assert.True(t, hostEv.Owned)
	assert.Equal(t, "tg-user-42", hostEv.StartedBy)

	// 经过 wire Protobuf 往返后再还原回 pluginevents.Event
	pbEvents := pluginrpc.PluginEventsToProto([]pluginhost.Event{hostEv})
	roundTripHost := pluginrpc.PluginEventsFromProto(pbEvents)
	require.Len(t, roundTripHost, 1)

	got, err := pluginEventFromHost(roundTripHost[0])
	require.NoError(t, err)
	assert.Equal(t, orig, got)
}

// Given 固定在另一台设备上的插件，
// When  通过 pluginDeviceRouter 查询状态与调用工具、以及通过 remotePluginDeliver 投递事件，
// Then  走 pluginrpc.DeviceClient 正常转发并透传页面与 accepted_ids；对端离线时映射为 DeviceOfflineError。
func TestPluginRemoteAdapters_RouterAndRemoteDeliver(t *testing.T) {
	reg := protorpc.NewRegistry()
	var gotEvents []pluginhost.Event
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
		func() *agentrewire.DeviceFactsRequest { return &agentrewire.DeviceFactsRequest{} },
		func(_ context.Context, _ *agentrewire.DeviceFactsRequest) (*agentrewire.DeviceFactsResponse, error) {
			return &agentrewire.DeviceFactsResponse{
				Plugins: []*agentrewire.DevicePluginState{{
					SyncId: "plg-remote",
					Key:    "feishu",
					State:  syncwire.PluginStateReady,
					Tools: []*agentrewire.DevicePluginTool{{
						Name: "send_msg", Title: "Send", ReadOnly: false,
					}},
				}},
			}, nil
		})
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_CALL_TOOL),
		func() *agentrewire.PluginCallToolRequest { return &agentrewire.PluginCallToolRequest{} },
		func(_ context.Context, req *agentrewire.PluginCallToolRequest) (*agentrewire.PluginCallToolResponse, error) {
			assert.Equal(t, "plg-remote", req.PluginSyncId)
			assert.Equal(t, "send_msg", req.Tool)
			raw, _ := json.Marshal(&pluginhost.Result{
				Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"sent"}`)},
			})
			return &agentrewire.PluginCallToolResponse{
				ResultJson:  raw,
				PageHtml:    "<div>ok</div>",
				PageDomains: []string{"cdn.example.com"},
			}, nil
		})
	protorpc.RegisterMethod(reg, uint32(agentrewire.RpcMethod_RPC_METHOD_PLUGIN_EVENTS),
		func() *agentrewire.PluginEventsRequest { return &agentrewire.PluginEventsRequest{} },
		func(_ context.Context, req *agentrewire.PluginEventsRequest) (*agentrewire.PluginEventsResponse, error) {
			gotEvents = pluginrpc.PluginEventsFromProto(req.Events)
			return &agentrewire.PluginEventsResponse{AcceptedIds: []string{"ev-remote-1"}}, nil
		})

	dialer := pluginrpc.DialerFunc(func(ctx context.Context, fp string) (pluginrpc.ConnLease, error) {
		if fp == "fp-offline" {
			return pluginrpc.ConnLease{}, relaypeer.ErrTargetOffline
		}
		clientCh, serverCh := relaypeer.Pipe()
		srv := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverCh), reg.Clone())
		cli := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientCh), protorpc.NewRegistry())
		go srv.Serve(ctx)
		go cli.Serve(ctx)
		return pluginrpc.ConnLease{
			Caller: testProtoCaller{conn: cli},
			Release: func() {
				_ = cli.Close()
				_ = srv.Close()
			},
		}, nil
	})

	router := newPluginDeviceRouter(dialer)

	// 在线设备 Status 与 Call
	st, err := router.Status(context.Background(), "fp-online", "plg-remote")
	require.NoError(t, err)
	assert.True(t, st.Online)
	assert.Equal(t, pluginhost.StateReady, st.Status.State)
	require.Len(t, st.Status.Tools, 1)
	assert.Equal(t, "send_msg", st.Status.Tools[0].Name)

	callRes, err := router.Call(context.Background(), "fp-online", plugingate.RouteCallRequest{
		PluginSyncID:   "plg-remote",
		Tool:           "send_msg",
		Arguments:      json.RawMessage(`{"text":"hi"}`),
		ConversationID: "conv-1",
		AgentSyncID:    "ag-1",
	})
	require.NoError(t, err)
	require.NotNil(t, callRes.Result)
	require.NotNil(t, callRes.Page)
	assert.Equal(t, "<div>ok</div>", callRes.Page.HTML)
	assert.Equal(t, []string{"cdn.example.com"}, callRes.Page.CSPDomains)

	// 离线设备映射为 Online=false 与 ErrDeviceOffline
	offSt, err := router.Status(context.Background(), "fp-offline", "plg-remote")
	require.NoError(t, err)
	assert.False(t, offSt.Online)

	_, err = router.Call(context.Background(), "fp-offline", plugingate.RouteCallRequest{
		PluginSyncID: "plg-remote", Tool: "send_msg", AgentSyncID: "ag-1",
	})
	require.ErrorIs(t, err, plugingate.ErrDeviceOffline)

	// 远端事件投递保留 owned / startedBy / pending
	deliver := newRemotePluginDeliver(pluginrpc.NewDeviceClient(dialer))
	accepted, err := deliver(context.Background(), "fp-online", "plg-remote", []pluginevents.Event{{
		ID:        "ev-remote-1",
		Kind:      pluginevents.KindTurnEnded,
		At:        1700000000000,
		Owned:     true,
		StartedBy: "fs-u1",
		Body:      "done",
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-remote-1"}, accepted)
	require.Len(t, gotEvents, 1)
	restored, err := pluginEventFromHost(gotEvents[0])
	require.NoError(t, err)
	assert.True(t, restored.Owned)
	assert.Equal(t, "fs-u1", restored.StartedBy)
	assert.Equal(t, "done", restored.Body)
}

// Given 已登录账号的 agentred 配置了 AccountServerURL，
// When  发布会话事件与应用停止事件，
// Then  会话事件自动带上控制台会话链接（/chat/<conversationId>），应用事件不编造链接。
func TestDaemonPlugins_PublishEventPopulatesConsoleSessionURL(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Mutate(func(s *state.State) {
		s.AccountID = "acct-1"
		s.AccountServerURL = "https://app.agentrehub.com/"
	})

	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{
		{
			SyncID:  "plg-tg",
			Key:     "telegram",
			Name:    "Telegram",
			Enabled: true,
			Placement: syncwire.PluginPlacement{
				Mode:              syncwire.PluginPlacementDevice,
				DeviceFingerprint: "fp-self",
			},
			Manifest: syncwire.PluginManifest{
				Events:    []string{pluginevents.KindTurnEnded, pluginevents.KindAppStopped},
				EventBody: true,
			},
			Link: &syncwire.PluginLink{
				Events: map[string]bool{
					pluginevents.KindTurnEnded:  true,
					pluginevents.KindAppStopped: true,
				},
				IncludeBody: true,
			},
		},
	})

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         t.TempDir(),
		SelfFingerprint: "fp-self",
		DeviceName:      func() string { return "box-1" },
		State:           st,
		Snapshot:        snap,
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	var (
		mu        sync.Mutex
		delivered []pluginevents.Event
	)
	dp.inbox = pluginevents.NewInbox(pluginevents.InboxOptions{
		Deliver: func(_ context.Context, _ string, env pluginevents.Envelope) ([]string, error) {
			mu.Lock()
			delivered = append(delivered, env.Events...)
			mu.Unlock()
			ids := make([]string, len(env.Events))
			for i, ev := range env.Events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})
	dp.publisher.Close()
	dp.publisher = pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: dp.selfFingerprint,
		Subscriptions:          dp.currentSubscriptions,
		LocalDeliver:           dp.inbox.Accept,
	})

	dp.PublishEvent(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv/abc 123",
		TurnID:         "turn-url-1",
		Body:           "hello",
	})
	dp.PublishEvent(pluginevents.Event{
		Kind: pluginevents.KindAppStopped,
		App:  &pluginevents.AppRef{ID: "status-panel", Name: "状态面板"},
	})

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2
	}, 2*time.Second, 10*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, "https://app.agentrehub.com/chat/conv%2Fabc%20123", delivered[0].URL)
	assert.Empty(t, delivered[1].URL)
}
