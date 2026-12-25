package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	daemonmigrations "github.com/agentre-hub/agentre/internal/daemon/migrations"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/internal/pkg/wireinbound"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// uiDaemon 是一台带界面插件的 agentred：会话 conv-idle 在它上面空闲，agent 没有获得授权。
type uiDaemon struct {
	dp   *daemonPlugins
	snap *fakePluginSnapshot
	url  string
}

func newUIDaemon(ctx context.Context, t *testing.T, self string, dialer pluginrpc.Dialer) *uiDaemon {
	t.Helper()
	dir := t.TempDir()
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	gormDB, err := openDB(dir)
	require.NoError(t, err)
	require.NoError(t, daemonmigrations.RunMigrations(gormDB))
	t.Cleanup(func() { closeDB(gormDB) })
	session_repo.RegisterSession(session_repo.NewSession())
	require.NoError(t, session_repo.Session().Upsert(dbpkg.WithContextDB(context.Background(), gormDB), &session_repo.DaemonSession{
		ConversationID: "conv-idle", PeerFingerprint: devicefp.Initiator("fp-desktop"), AgentID: 1, AgentSyncID: "ag-stranger",
		BackendType: "claudecode", LifecycleState: "idle",
	}))

	d := &uiDaemon{snap: &fakePluginSnapshot{}}
	plugin, srv := pluginhosttest.NewCallPlugin(t.TempDir())
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	t.Cleanup(plugin.Stop)
	d.url = ts.URL

	d.dp = newDaemonPlugins(daemonPluginsOptions{
		DataDir: dir, SelfFingerprint: self, State: st, Snapshot: d.snap, DB: gormDB, Dialer: dialer,
		GatewayURL: func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = d.dp.Close(context.Background()) })
	d.apply(ctx, t, nil)
	return d
}

func (d *uiDaemon) apply(ctx context.Context, t *testing.T, edit func(*syncwire.SnapshotPlugin)) {
	t.Helper()
	sp := remoteHTTPPlugin("plg-ui", "quill-ui", d.url, nil, nil, false)
	sp.Manifest.UI = &syncwire.PluginManifestUI{
		API: syncwire.PluginUIAPIVersion, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"},
		Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
	}
	if edit != nil {
		edit(&sp)
	}
	d.snap.Set([]syncwire.SnapshotPlugin{sp})
	d.dp.ReconcileSnapshot(ctx)
	require.NoError(t, d.dp.host.WaitSettled(ctx))
}

type pluginFacts struct{ dp *daemonPlugins }

func (f pluginFacts) Current(context.Context) (syncwire.DeviceFactsReport, error) {
	return syncwire.DeviceFactsReport{Plugins: f.dp.DeviceFactsPlugins()}, nil
}

func (f pluginFacts) Refresh(ctx context.Context) (syncwire.DeviceFactsReport, error) {
	return f.Current(ctx)
}

// dialer 让拨号方经真实的设备协议连到这台 agentred。
func (d *uiDaemon) dialer(kind string) pluginrpc.Dialer {
	registry := protorpc.NewRegistry()
	wireinbound.RegisterPeripheralMethods(registry, wireinbound.PeripheralDeps{Plugins: d.dp.PluginPort()})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_DEVICE_FACTS),
		func() *agentrewire.DeviceFactsRequest { return &agentrewire.DeviceFactsRequest{} },
		handlers.NewDeviceFactsHandlers(pluginFacts{d.dp}).Facts)
	return pluginrpc.DialerFunc(func(ctx context.Context, _ string) (pluginrpc.ConnLease, error) {
		ctx = context.WithoutCancel(ctx)
		near, far := relaypeer.Pipe()
		serving := protorpc.NewConn(protorpc.NewPayloadFrameConn(far), registry.Clone())
		serving.SetAuth(protorpc.AuthState{Authenticated: true, Kind: kind})
		calling := protorpc.NewConn(protorpc.NewPayloadFrameConn(near), protorpc.NewRegistry())
		go serving.Serve(ctx)
		go calling.Serve(ctx)
		return pluginrpc.ConnLease{Caller: testProtoCaller{conn: calling}, Release: func() {
			_ = calling.Close()
			_ = serving.Close()
		}}, nil
	})
}

func daemonCall(id, conversation, tool string, args pluginhosttest.CallArgs) plugingate.OpenCallRequest {
	raw, _ := json.Marshal(args)
	return plugingate.OpenCallRequest{
		ConnectionID: "peer", CallID: id, ConversationID: conversation, PluginSyncID: "plg-ui", Tool: tool, Arguments: raw,
		Surface: &plugingate.CallSurface{
			Claim:     syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"},
			ContentID: "c", UserActivated: true,
		},
	}
}

func daemonCallRefusal(t *testing.T, err error) plugingate.CallCode {
	t.Helper()
	var refused *plugingate.CallError
	require.ErrorAs(t, err, &refused)
	return refused.Code
}

// Given 会话在 agentred 上空闲、它的 agent 没有获得授权，
// When  界面点击后经设备连接打开保持打开的调用，随后快照里关闭这个工具，
// Then  调用在 agentred 上直接执行，并立即以「工具已关闭」结束；对方怎么说都绕不过这里的核对。
func TestDaemonPlugins_SurfaceCallRunsOnAnIdleSessionAndEndsWhenTheToolIsTurnedOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	d := newUIDaemon(ctx, t, "fp-self", nil)
	client := pluginrpc.NewDeviceClient(d.dialer("relay_client"))
	echo := pluginhosttest.CallArgs{Mode: "echo", Key: "k"}

	call, err := client.OpenCall(ctx, "fp-self", daemonCall("c1", "conv-idle", "live", echo))
	require.NoError(t, err)
	require.NoError(t, call.Send(ctx, plugingate.CallMessage{Type: plugingate.CallMessageText, Data: "hi"}))
	ev, err := call.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, "echo:hi", ev.Message.Data)

	_, err = client.OpenCall(ctx, "fp-self", daemonCall("c2", "conv-deleted", "live", echo))
	assert.Equal(t, plugingate.CallSessionReadOnly, daemonCallRefusal(t, err))
	unclaimed := daemonCall("c3", "conv-idle", "live", echo)
	unclaimed.Surface.Claim.Name = "other"
	_, err = client.OpenCall(ctx, "fp-self", unclaimed)
	assert.Equal(t, plugingate.CallNotClaimed, daemonCallRefusal(t, err))
	_, err = client.OpenPinnedCall(ctx, "fp-self", plugingate.RouteOpenCallRequest{
		PluginSyncID: "plg-ui", Tool: "live", Arguments: json.RawMessage(`{}`), ConversationID: "conv-idle", UserActivated: true,
	})
	require.ErrorIs(t, err, pluginrpc.ErrExecutorOnly, "控制台不能自称是执行设备转来的")

	d.apply(ctx, t, func(sp *syncwire.SnapshotPlugin) { sp.ToolModes = map[string]string{"live": "off"} })
	ev, err = call.Next(ctx)
	require.NoError(t, err)
	require.NotNil(t, ev.End)
	assert.Equal(t, plugingate.CallToolOff, ev.End.Reason)
}

// Given 会话在一台 agentred 上，插件固定在另一台 agentred，
// When  界面经前者打开调用，
// Then  调用在固定设备上执行，双向消息与结束经两跳到达；固定设备够不着时立即告知。
func TestDaemonPlugins_SurfaceCallRunsOnThePinnedDevice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	toPin := func(sp *syncwire.SnapshotPlugin) {
		sp.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-pin"}
	}
	pin := newUIDaemon(ctx, t, "fp-pin", nil)
	pin.apply(ctx, t, toPin)
	var offline atomic.Bool
	reach := pin.dialer("agentred")
	box := newUIDaemon(ctx, t, "fp-self", pluginrpc.DialerFunc(func(ctx context.Context, fp string) (pluginrpc.ConnLease, error) {
		if fp != "fp-pin" || offline.Load() {
			return pluginrpc.ConnLease{}, relaypeer.ErrTargetOffline
		}
		return reach.DialDevice(ctx, fp)
	}))
	box.apply(ctx, t, toPin)
	client := pluginrpc.NewDeviceClient(box.dialer("relay_client"))

	call, err := client.OpenCall(ctx, "fp-self", daemonCall("c1", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "k"}))
	require.NoError(t, err)
	assert.True(t, call.HeldOpen())
	require.NoError(t, call.Send(ctx, plugingate.CallMessage{Type: plugingate.CallMessageText, Data: "hi"}))
	ev, err := call.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, "echo:hi", ev.Message.Data)

	// 会话所在的 agentred 停用插件，原因一路传到两端。
	box.apply(ctx, t, func(sp *syncwire.SnapshotPlugin) { toPin(sp); sp.Enabled = false })
	ev, err = call.Next(ctx)
	require.NoError(t, err)
	require.NotNil(t, ev.End)
	assert.Equal(t, plugingate.CallDisabled, ev.End.Reason)
	box.apply(ctx, t, toPin)

	offline.Store(true)
	_, err = client.OpenCall(ctx, "fp-self", daemonCall("c2", "conv-idle", "live", pluginhosttest.CallArgs{Mode: "echo", Key: "k2"}))
	assert.Equal(t, plugingate.CallDeviceOffline, daemonCallRefusal(t, err))
}

func TestDevicePluginProtoToHostStatus_CarriesHoldOpen(t *testing.T) {
	st := devicePluginProtoToHostStatus(&agentrewire.DevicePluginState{
		Tools: []*agentrewire.DevicePluginTool{{Name: "live", HoldOpen: true}, {Name: "plain"}},
	})
	require.Len(t, st.Tools, 2)
	assert.True(t, st.Tools[0].HoldOpen)
	assert.False(t, st.Tools[1].HoldOpen)
}
