package enginesnapshot

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 快照带插件一节，
// When  拉取快照并查询 Plugins / ResolvePlugin，随后更新或移除插件、登出或切换账号，
// Then  返回按 SyncID 排序的深拷贝副本，改动返回值不污染快照；登出或移除后不再交出旧定义。
func TestManager_GivenSnapshotWithPlugins_WhenPulledUpdatedOrLoggedOut_ThenResolvesLatestIsolatedDefinitions(t *testing.T) {
	st := loggedInState(t)
	plugins := []syncwire.SnapshotPlugin{
		{
			SyncID: "plg-b",
			PluginPayload: syncwire.PluginPayload{
				Key:                  "github",
				Name:                 "GitHub",
				Version:              "1.0.0",
				Enabled:              true,
				Config:               map[string]string{"ORG": "agentre"},
				Placement:            syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
				ToolModes:            map[string]string{"list_prs": "allow"},
				AgentSyncIDs:         []string{"agent-1"},
				AutoGrant:            true,
				ExcludedAgentSyncIDs: []string{"agent-2"},
				Link: &syncwire.PluginLink{
					Events:             map[string]bool{"turn.ended": true},
					IncludeBody:        true,
					Can:                syncwire.PluginLinkCapabilities{Reply: true, Approve: true, Create: true},
					CreateAgentSyncIDs: []string{"agent-1"},
					DefaultAgentSyncID: "agent-1",
					People:             []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 100}},
				},
			},
		},
		{
			SyncID: "plg-a",
			PluginPayload: syncwire.PluginPayload{
				Key:     "db",
				Name:    "DB",
				Enabled: false,
			},
		},
	}

	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{Plugins: plugins})
	})
	manager := newManager(st, server)
	require.NoError(t, manager.Pull(context.Background()))

	// Plugins() 按 SyncID 排序且为深拷贝
	list, ok := manager.Plugins()
	require.True(t, ok)
	require.Len(t, list, 2)
	assert.Equal(t, "plg-a", list[0].SyncID)
	assert.Equal(t, "plg-b", list[1].SyncID)

	got, ok := manager.ResolvePlugin("plg-b")
	require.True(t, ok)
	assert.Equal(t, "github", got.Key)
	assert.Equal(t, "agentre", got.Config["ORG"])
	require.NotNil(t, got.Link)
	assert.Equal(t, "Alice", got.Link.People[0].Name)

	// 修改调用方副本不得影响快照
	got.Config["ORG"] = "tampered"
	got.ToolModes["list_prs"] = "off"
	got.AgentSyncIDs[0] = "tampered"
	got.ExcludedAgentSyncIDs[0] = "tampered"
	got.Link.People[0].Name = "Tampered"
	got.Link.Events["turn.ended"] = false

	again, ok := manager.ResolvePlugin("plg-b")
	require.True(t, ok)
	assert.Equal(t, "agentre", again.Config["ORG"])
	assert.Equal(t, "allow", again.ToolModes["list_prs"])
	assert.Equal(t, "agent-1", again.AgentSyncIDs[0])
	assert.True(t, again.AutoGrant)
	assert.Equal(t, "agent-2", again.ExcludedAgentSyncIDs[0])
	assert.Equal(t, "Alice", again.Link.People[0].Name)
	assert.True(t, again.Link.Events["turn.ended"])

	// 下一份快照移除了 plg-b
	plugins = plugins[1:]
	require.NoError(t, manager.Pull(context.Background()))
	_, ok = manager.ResolvePlugin("plg-b")
	assert.False(t, ok)
	list, ok = manager.Plugins()
	assert.True(t, ok)
	assert.Len(t, list, 1)

	// 权威空列表：快照明确返回空插件集合时 ok=true
	plugins = nil
	require.NoError(t, manager.Pull(context.Background()))
	list, ok = manager.Plugins()
	assert.True(t, ok)
	assert.Empty(t, list)

	// 登出后不再交出任何插件定义且不再权威
	st.Logout()
	list, ok = manager.Plugins()
	assert.False(t, ok)
	assert.Nil(t, list)
	_, ok = manager.ResolvePlugin("plg-a")
	assert.False(t, ok)
}

func TestManager_GivenLoggedOutDaemon_WhenResolvingPlugin_ThenNoneIsFound(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	manager := New(Options{State: st})

	list, ok := manager.Plugins()
	assert.False(t, ok)
	assert.Nil(t, list)
	_, ok = manager.ResolvePlugin("plg-1")
	assert.False(t, ok)
	_, ok = manager.ResolvePlugin("")
	assert.False(t, ok)
}

// Given 快照里的插件带界面部分，When 查询它的定义，
// Then 界面声明完整交出，且改动返回值不影响快照里的那一份。
func TestManager_GivenAPluginWithAUI_WhenResolved_ThenTheUIIsWholeAndIsolated(t *testing.T) {
	ui := func() *syncwire.PluginManifestUI {
		return &syncwire.PluginManifestUI{
			API:                   1,
			Entry:                 syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "aa", Size: 1},
			Assets:                []syncwire.PluginUIFile{{Path: "ui/engine.js", SHA256: "bb", Size: 2}},
			Claims:                []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
			Actions:               []string{syncwire.PluginUIActionMessage},
			Domains:               []string{"https://tiles.example.com"},
			UnsupportedPlacements: []string{"sidebar"},
		}
	}
	server := serve(t, func() string {
		return encodeSnapshot(syncwire.EngineSnapshot{Plugins: []syncwire.SnapshotPlugin{{
			SyncID:        "plg-1",
			PluginPayload: syncwire.PluginPayload{Key: "quill", Manifest: syncwire.PluginManifest{UI: ui()}},
		}}})
	})
	manager := newManager(loggedInState(t), server)
	require.NoError(t, manager.Pull(context.Background()))

	got, ok := manager.ResolvePlugin("plg-1")
	require.True(t, ok)
	require.Equal(t, ui(), got.Manifest.UI)

	got.Manifest.UI.API = 9
	got.Manifest.UI.Claims[0].Name = "tampered"
	got.Manifest.UI.Assets[0].SHA256 = "tampered"

	again, ok := manager.ResolvePlugin("plg-1")
	require.True(t, ok)
	assert.Equal(t, ui(), again.Manifest.UI)
}
