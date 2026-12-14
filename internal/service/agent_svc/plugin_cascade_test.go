package agent_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo/mock_plugin_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func registerPluginMock(t *testing.T) *mock_plugin_repo.MockPluginRepo {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	m := mock_plugin_repo.NewMockPluginRepo(ctrl)
	plugin_repo.RegisterPlugin(m)
	return m
}

func TestDeleteAgent_StripsAgentFromPluginsAndMarksSyncedPluginsDirty(t *testing.T) {
	ctx, agentMock, _, _, svc := setupSvc(t)
	plugins := registerPluginMock(t)
	rec := registerRecordingSync(t)
	changedKinds := registerConfigChangeSpy(t)

	syncedPlugin := &plugin_entity.Plugin{
		ID: 11, Key: "tg", Name: "TG", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-11", SyncAccountID: 7, SyncVersion: 2},
	}
	require.NoError(t, syncedPlugin.SetAgentSyncIDs([]string{"agent-5", "agent-6"}))
	require.NoError(t, syncedPlugin.SetLink(&plugin_entity.Link{
		Can:                plugin_entity.LinkCapabilities{Create: true},
		CreateAgentSyncIDs: []string{"agent-5"},
	}))

	localPlugin := &plugin_entity.Plugin{
		ID: 12, Key: "local-tool", Name: "Local", Enabled: true, LocalOnly: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-12"},
	}
	require.NoError(t, localPlugin.SetAgentSyncIDs([]string{"agent-5"}))

	unrelatedPlugin := &plugin_entity.Plugin{
		ID: 13, Key: "gh", Name: "GH", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-13", SyncAccountID: 7, SyncVersion: 1},
	}
	require.NoError(t, unrelatedPlugin.SetAgentSyncIDs([]string{"agent-6"}))

	agentMock.EXPECT().Find(gomock.Any(), int64(5)).Return(&agent_entity.Agent{
		ID: 5, DepartmentID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-5"},
	}, nil)
	agentMock.EXPECT().ClearLeadOfDepartment(gomock.Any(), int64(5)).Return(nil)
	agentMock.EXPECT().ReparentChildren(gomock.Any(), int64(5), int64(2), int64(0)).Return(nil)
	plugins.EXPECT().List(gomock.Any()).Return([]*plugin_entity.Plugin{syncedPlugin, localPlugin, unrelatedPlugin}, nil)
	var updated []*plugin_entity.Plugin
	plugins.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p *plugin_entity.Plugin) error {
		updated = append(updated, p)
		return nil
	}).Times(2)
	agentMock.EXPECT().Delete(gomock.Any(), int64(5)).Return(nil)

	_, err := svc.Delete(ctx, &DeleteAgentRequest{ID: 5})
	require.NoError(t, err)

	require.Len(t, updated, 2)
	gotAgents, err := syncedPlugin.GetAgentSyncIDs()
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-6"}, gotAgents)
	gotLink, err := syncedPlugin.GetLink()
	require.NoError(t, err)
	assert.Empty(t, gotLink.CreateAgentSyncIDs)

	var pluginChanges []string
	for _, ch := range rec.changes {
		if ch.Kind == syncwire.KindPlugin {
			pluginChanges = append(pluginChanges, ch.Op+"/"+ch.Meta.SyncID)
		}
	}
	assert.Equal(t, []string{"update/plg-11"}, pluginChanges, "仅非 local_only 的受影响插件入同步队列")
	assert.Contains(t, *changedKinds, []string{syncwire.KindPlugin})
}

func TestDeleteAgent_GivenTxFails_EmitsNoPluginSyncChanges(t *testing.T) {
	ctx, agentMock, _, _, svc := setupSvc(t)
	plugins := registerPluginMock(t)
	rec := registerRecordingSync(t)

	syncedPlugin := &plugin_entity.Plugin{
		ID: 11, Key: "tg", Name: "TG", Enabled: true, Status: consts.ACTIVE,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-11", SyncAccountID: 7, SyncVersion: 2},
	}
	require.NoError(t, syncedPlugin.SetAgentSyncIDs([]string{"agent-5"}))

	agentMock.EXPECT().Find(gomock.Any(), int64(5)).Return(&agent_entity.Agent{
		ID: 5, DepartmentID: 2, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-5"},
	}, nil)
	agentMock.EXPECT().ClearLeadOfDepartment(gomock.Any(), int64(5)).Return(nil)
	agentMock.EXPECT().ReparentChildren(gomock.Any(), int64(5), int64(2), int64(0)).Return(nil)
	plugins.EXPECT().List(gomock.Any()).Return([]*plugin_entity.Plugin{syncedPlugin}, nil)
	plugins.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	agentMock.EXPECT().Delete(gomock.Any(), int64(5)).Return(errors.New("db down"))

	_, err := svc.Delete(ctx, &DeleteAgentRequest{ID: 5})
	assert.Error(t, err)
	assert.Empty(t, rec.changes)
}
