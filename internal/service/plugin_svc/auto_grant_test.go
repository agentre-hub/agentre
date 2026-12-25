package plugin_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/pluginrpc"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// Given 用户新安装一个插件，
// When  切换 auto_grant 开关（关→开→关）并针对单个 agent 增删排除列表，
// Then  默认 auto_grant=false；切换开关不改变任何现有 agent 的可用状态；之后新建的 agent 跟随当前开关。
func TestPluginSvc_AutoGrantToggleAndDefault(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	agentsMock := mock_agent_repo.NewMockAgentRepo(ctrl)
	repo := newMemPluginRepo()

	existingAgents := []*agent_entity.Agent{
		{ID: 1, Name: "A1", Status: consts.ACTIVE, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}},
		{ID: 2, Name: "A2", Status: consts.ACTIVE, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-2"}},
		{ID: 3, Name: "A3", Status: consts.ACTIVE, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-3"}},
	}
	agentsMock.EXPECT().List(gomock.Any()).Return(existingAgents, nil).AnyTimes()

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Agents:        agentsMock,
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 用户手动安装默认 auto_grant=false。
	installed, err := svc.AddPlugin(ctx, plugin_svc.AddPluginInput{
		Type: "remote",
		Name: "My Tool",
		URL:  "https://mcp.example.com",
	})
	require.NoError(t, err)
	assert.False(t, installed.AutoGrant)
	assert.Empty(t, installed.AgentSyncIDs)
	assert.Empty(t, installed.ExcludedAgentSyncIDs)

	// 先只授权给 ag-1。
	onlyOne := []string{"ag-1"}
	v, err := svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{
		AgentSyncIDs: &onlyOne,
	})
	require.NoError(t, err)
	assert.False(t, v.AutoGrant)
	assert.Equal(t, []string{"ag-1"}, v.AgentSyncIDs)

	// 打开 auto_grant（不传列表）：自动把未授权的 ag-2、ag-3 写入 excluded，现有 agent 状态不变。
	on := true
	v, err = svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{
		AutoGrant: &on,
	})
	require.NoError(t, err)
	assert.True(t, v.AutoGrant)
	assert.Empty(t, v.AgentSyncIDs)
	assert.Equal(t, []string{"ag-2", "ag-3"}, v.ExcludedAgentSyncIDs)
	assert.True(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-1"))
	assert.False(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-2"))
	assert.False(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-3"))
	assert.True(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-future"))

	// 在开启状态下把 ag-2 移出排除表，现在 ag-1 和 ag-2 可用，ag-3 仍排除。
	onlyThreeExcluded := []string{"ag-3"}
	v, err = svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{
		ExcludedAgentSyncIDs: &onlyThreeExcluded,
	})
	require.NoError(t, err)
	assert.True(t, v.AutoGrant)
	assert.Equal(t, []string{"ag-3"}, v.ExcludedAgentSyncIDs)

	// 关闭 auto_grant（不传列表）：把当前可用的现有 agent（ag-1、ag-2）落到 agent_sync_ids 并清空 excluded。
	off := false
	v, err = svc.PatchPlugin(ctx, installed.SyncID, plugin_svc.PluginPatchInput{
		AutoGrant: &off,
	})
	require.NoError(t, err)
	assert.False(t, v.AutoGrant)
	assert.Equal(t, []string{"ag-1", "ag-2"}, v.AgentSyncIDs)
	assert.Empty(t, v.ExcludedAgentSyncIDs)
	assert.True(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-1"))
	assert.True(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-2"))
	assert.False(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-3"))
	assert.False(t, syncwire.IsPluginGrantedToAgent(v.AutoGrant, v.AgentSyncIDs, v.ExcludedAgentSyncIDs, "ag-future"))
}

// Given 仓储中存在 auto_grant=true 且排除了 ag-excluded 的固定设备插件，
// When  经 InboundPluginPort().CallTool 分别以被排除 agent 与新 agent 发起调用，
// Then  被排除 agent 明确返回 ErrPluginAgentNotGranted，新 agent 通过授权检查（不被授权拒掉）。
func TestPluginSvc_InboundLookupPropagatesAutoGrantAndExclusions(t *testing.T) {
	ctx := context.Background()
	repo := newMemPluginRepo()
	row := &plugin_entity.Plugin{
		Key:       "auto-pinned",
		Name:      "Auto Pinned",
		Version:   "1.0.0",
		Enabled:   true,
		AutoGrant: true,
		Status:    consts.ACTIVE,
		SyncMeta:  syncmeta_entity.SyncMeta{SyncID: "plg-auto-pinned"},
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: syncwire.PluginSourceRemote, URL: "http://127.0.0.1:1"}))
	require.NoError(t, row.SetManifest(syncwire.PluginManifest{
		Servers: []syncwire.PluginManifestServer{{Name: "s", Type: "http", URL: "http://127.0.0.1:1"}},
	}))
	require.NoError(t, row.SetPlacement(plugin_entity.Placement{
		Mode:              syncwire.PluginPlacementDevice,
		DeviceFingerprint: "sha256:self",
	}))
	require.NoError(t, row.SetToolModes(plugin_entity.ToolModes{"ping": plugin_entity.ToolModeAllow}))
	require.NoError(t, row.SetAgentSyncIDs([]string{}))
	require.NoError(t, row.SetExcludedAgentSyncIDs([]string{"ag-excluded"}))
	require.NoError(t, repo.Create(ctx, row))

	svc := newTestPluginSvc(plugin_svc.Deps{
		Plugins:       repo,
		Keychain:      keychain.NewMemory(),
		DataDir:       t.TempDir(),
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	defer func() { _ = svc.Close(ctx) }()

	// 被排除的 agent 必须被授权守卫拒绝。
	_, err := svc.InboundPluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
		PluginSyncId: "plg-auto-pinned",
		Tool:         "ping",
		AgentSyncId:  "ag-excluded",
	})
	require.Error(t, err)
	assert.ErrorIs(t, pluginrpc.FromRPCError(err), pluginrpc.ErrPluginAgentNotGranted)

	// 未被排除的新 agent 通过授权检查（因本机插件未连接返回非授权类错误）。
	_, err = svc.InboundPluginPort().CallTool(ctx, &agentrewire.PluginCallToolRequest{
		PluginSyncId: "plg-auto-pinned",
		Tool:         "ping",
		AgentSyncId:  "ag-brand-new",
	})
	require.Error(t, err)
	assert.NotErrorIs(t, pluginrpc.FromRPCError(err), pluginrpc.ErrPluginAgentNotGranted)
}
