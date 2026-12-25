package sync_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/memory_repo"
	"github.com/agentre-hub/agentre/internal/repository/memory_repo/mock_memory_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo/mock_plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo/mock_syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo/mock_syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 同步墓碑删掉 Agent 时，从所有插件的 agent_sync_ids 与 link.create_agent_sync_ids 中
// 摘除该 Agent，并只给受影响且已归属账号的非 local_only 插件排一条上行更新。
func TestRemoveAgent_StripsAgentFromPluginsAndQueuesUpdatesForSyncedRows(t *testing.T) {
	ctrl := gomock.NewController(t)
	state := mock_syncstate_repo.NewMockSyncStateRepo(ctrl)
	state.EXPECT().FindLocalID(gomock.Any(), syncwire.KindAgent, "agent-gone").Return(int64(5), nil)
	syncstate_repo.RegisterSyncState(state)

	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Delete(gomock.Any(), int64(5)).Return(nil)
	agent_repo.RegisterAgent(agents)

	mems := mock_memory_repo.NewMockMemoryRepo(ctrl)
	mems.EXPECT().ListByOwners(gomock.Any(), []memory_entity.Owner{{Kind: memory_entity.OwnerAgent, ID: 5}}).Return(nil, nil)
	memory_repo.RegisterMemory(mems)

	syncedPlugin := &plugin_entity.Plugin{
		ID: 1, Key: "tg", Name: "TG", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-synced", SyncAccountID: 7, SyncVersion: 3},
	}
	require.NoError(t, syncedPlugin.SetAgentSyncIDs([]string{"agent-gone", "agent-keep"}))
	require.NoError(t, syncedPlugin.SetLink(&plugin_entity.Link{
		Can:                plugin_entity.LinkCapabilities{Create: true},
		CreateAgentSyncIDs: []string{"agent-gone"},
	}))

	localOnlyPlugin := &plugin_entity.Plugin{
		ID: 2, Key: "local-dev", Name: "Local", Enabled: true, LocalOnly: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-local"},
	}
	require.NoError(t, localOnlyPlugin.SetAgentSyncIDs([]string{"agent-gone"}))

	untouchedPlugin := &plugin_entity.Plugin{
		ID: 3, Key: "gh", Name: "GH", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-gh", SyncAccountID: 7, SyncVersion: 2},
	}
	require.NoError(t, untouchedPlugin.SetAgentSyncIDs([]string{"agent-keep"}))

	autoGrantPlugin := &plugin_entity.Plugin{
		ID: 4, Key: "auto-plg", Name: "Auto", Enabled: true, AutoGrant: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-auto", SyncAccountID: 7, SyncVersion: 5},
	}
	require.NoError(t, autoGrantPlugin.SetExcludedAgentSyncIDs([]string{"agent-gone", "agent-keep"}))

	plugins := mock_plugin_repo.NewMockPluginRepo(ctrl)
	plugins.EXPECT().List(gomock.Any()).Return([]*plugin_entity.Plugin{syncedPlugin, localOnlyPlugin, untouchedPlugin, autoGrantPlugin}, nil)
	var updated []*plugin_entity.Plugin
	plugins.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *plugin_entity.Plugin) error {
		updated = append(updated, p)
		return nil
	}).Times(3)
	plugin_repo.RegisterPlugin(plugins)

	var queued []*syncqueue_entity.OutboundQueueItem
	queue := mock_syncqueue_repo.NewMockOutboundQueueRepo(ctrl)
	queue.EXPECT().CreateMany(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rows []*syncqueue_entity.OutboundQueueItem) error {
		queued = rows
		return nil
	})
	syncqueue_repo.RegisterOutboundQueue(queue)

	require.NoError(t, (&agentAdapter{}).remove(context.Background(), &inbound{Kind: syncwire.KindAgent, SyncID: "agent-gone"}))

	require.Len(t, updated, 3)
	gotAgents, err := syncedPlugin.GetAgentSyncIDs()
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-keep"}, gotAgents)
	gotLink, err := syncedPlugin.GetLink()
	require.NoError(t, err)
	assert.Empty(t, gotLink.CreateAgentSyncIDs)

	localAgents, err := localOnlyPlugin.GetAgentSyncIDs()
	require.NoError(t, err)
	assert.Empty(t, localAgents)

	autoExcluded, err := autoGrantPlugin.GetExcludedAgentSyncIDs()
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-keep"}, autoExcluded)

	require.Len(t, queued, 2, "只为已归属账号的非 local_only 插件排上行更新")
	assert.Equal(t, syncwire.KindPlugin, queued[0].EntityType)
	assert.Equal(t, "plg-synced", queued[0].EntitySyncID)
	assert.Equal(t, OpUpdate, queued[0].Op)
	assert.Equal(t, int64(3), queued[0].BaseVersion)
	assert.Equal(t, int64(7), queued[0].SyncAccountID)
	assert.Equal(t, "plg-auto", queued[1].EntitySyncID)
	assert.Equal(t, int64(5), queued[1].BaseVersion)
}
