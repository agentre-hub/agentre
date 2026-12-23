package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	daemonmigrations "github.com/agentre-hub/agentre/internal/daemon/migrations"
	"github.com/agentre-hub/agentre/internal/daemon/repository/session_repo"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost/pluginhosttest"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Given 会话在 agentred 上空闲、它的 agent 没有获得授权，
// When  界面点击后打开保持打开的调用，随后快照里关闭这个工具，
// Then  调用在 agentred 上直接执行，并立即以「工具已关闭」结束。
func TestDaemonPlugins_SurfaceCallRunsOnAnIdleSessionAndEndsWhenTheToolIsTurnedOff(t *testing.T) {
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

	plugin, srv := pluginhosttest.NewCallPlugin(t.TempDir())
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	t.Cleanup(plugin.Stop)

	withModes := func(modes map[string]string) syncwire.SnapshotPlugin {
		sp := remoteHTTPPlugin("plg-ui", "quill-ui", ts.URL, nil, modes, false)
		sp.Manifest.UI = &syncwire.PluginManifestUI{
			API: syncwire.PluginUIAPIVersion, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa"},
			Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
		}
		return sp
	}
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{withModes(nil)})
	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir: dir, SelfFingerprint: "fp-self", State: st, Snapshot: snap, DB: gormDB,
		GatewayURL: func() string { return "http://127.0.0.1:19999" },
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	dp.ReconcileSnapshot(ctx)
	require.NoError(t, dp.host.WaitSettled(ctx))

	args, _ := json.Marshal(pluginhosttest.CallArgs{Mode: "echo", Key: "k"})
	request := func(id, conversation string) plugingate.OpenCallRequest {
		return plugingate.OpenCallRequest{
			ConnectionID: "peer", CallID: id, ConversationID: conversation, PluginSyncID: "plg-ui", Tool: "live", Arguments: args,
			Surface: &plugingate.CallSurface{
				Claim:     syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "quill"},
				ContentID: "c", UserActivated: true,
			},
		}
	}
	call, err := dp.gate.OpenCall(ctx, request("c1", "conv-idle"))
	require.NoError(t, err)
	require.NoError(t, call.Send(ctx, plugingate.CallMessage{Type: plugingate.CallMessageText, Data: "hi"}))
	ev, err := call.Next(ctx)
	require.NoError(t, err)
	assert.Equal(t, "echo:hi", ev.Message.Data)

	var refused *plugingate.CallError
	_, err = dp.gate.OpenCall(ctx, request("c2", "conv-deleted"))
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, plugingate.CallSessionReadOnly, refused.Code)

	snap.Set([]syncwire.SnapshotPlugin{withModes(map[string]string{"live": "off"})})
	dp.ReconcileSnapshot(ctx)
	ev, err = call.Next(ctx)
	require.NoError(t, err)
	require.NotNil(t, ev.End)
	assert.Equal(t, plugingate.CallToolOff, ev.End.Reason)
}

func TestDevicePluginProtoToHostStatus_CarriesHoldOpen(t *testing.T) {
	st := devicePluginProtoToHostStatus(&agentrewire.DevicePluginState{
		Tools: []*agentrewire.DevicePluginTool{{Name: "live", HoldOpen: true}, {Name: "plain"}},
	})
	require.Len(t, st.Tools, 2)
	assert.True(t, st.Tools[0].HoldOpen)
	assert.False(t, st.Tools[1].HoldOpen)
}
