package plugin_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
)

func setupPluginRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, plugin_repo.PluginRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, plugin_repo.NewPlugin()
}

var pluginColumns = []string{"id", "key", "name", "version", "enabled", "local_only", "local_dir", "status", "sync_id"}

func TestPluginRepo_CreateStampsTimesAndSyncID(t *testing.T) {
	ctx, mock, repo := setupPluginRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `plugins`").WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectCommit()

	p := &plugin_entity.Plugin{
		Key: "github-mcp", Name: "GitHub", Enabled: false, Status: consts.ACTIVE,
	}
	require.NoError(t, repo.Create(ctx, p))
	assert.Equal(t, int64(5), p.ID)
	assert.NotZero(t, p.Createtime)
	assert.NotZero(t, p.Updatetime)
	assert.NotEmpty(t, p.SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPluginRepo_UpdateWritesMutableColumnsByID(t *testing.T) {
	ctx, mock, repo := setupPluginRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `plugins` SET `agent_sync_ids_json`=\\?,`auto_grant`=\\?,`claimed_at`=\\?,`config_json`=\\?,`description`=\\?,`device_state_json`=\\?,`enabled`=\\?,`excluded_agent_sync_ids_json`=\\?,`icon`=\\?,`key`=\\?,`link_json`=\\?,`local_dir`=\\?,`local_only`=\\?,`manifest_json`=\\?,`name`=\\?,`placement_json`=\\?,`source_json`=\\?,`status`=\\?,`sync_id`=\\?,`tool_modes_json`=\\?,`updatetime`=\\?,`version`=\\? WHERE id = \\?").
		WithArgs(
			`["agent-1"]`, true, int64(1700), `{"HOST":"a"}`, "desc", `{"carry_from":"plg-0"}`, false, `["agent-2"]`, "icon", "github-mcp", "", "", false,
			"{}", "GitHub", `{"mode":"session"}`, `{"type":"index"}`, consts.ACTIVE, "plg-1",
			`{"t":"allow"}`, sqlmock.AnyArg(), "1.2.0", int64(5),
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	p := &plugin_entity.Plugin{
		ID: 5, Key: "github-mcp", Name: "GitHub", Version: "1.2.0", Description: "desc", Icon: "icon",
		Enabled: false, ClaimedAt: 1700, SourceJSON: `{"type":"index"}`, ManifestJSON: "{}", ConfigJSON: `{"HOST":"a"}`,
		PlacementJSON: `{"mode":"session"}`, ToolModesJSON: `{"t":"allow"}`,
		AgentSyncIDsJSON: `["agent-1"]`, AutoGrant: true, ExcludedAgentSyncIDsJSON: `["agent-2"]`, Status: consts.ACTIVE,
		DeviceStateJSON: `{"carry_from":"plg-0"}`,
	}
	p.SyncID = "plg-1"
	require.NoError(t, repo.Update(ctx, p))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPluginRepo_FindByKeyAndSyncIDAndListAndDelete(t *testing.T) {
	ctx, mock, repo := setupPluginRepo(t)

	mock.ExpectQuery("SELECT \\* FROM `plugins` WHERE id = \\? AND status = \\?").
		WithArgs(int64(5), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(pluginColumns).AddRow(5, "gh", "GH", "1.0", true, false, "", consts.ACTIVE, "plg-1"))
	got, err := repo.Find(ctx, 5)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "gh", got.Key)

	mock.ExpectQuery("SELECT \\* FROM `plugins` WHERE `key` = \\? AND status = \\?").
		WithArgs("gh", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(pluginColumns).AddRow(5, "gh", "GH", "1.0", true, false, "", consts.ACTIVE, "plg-1"))
	got, err = repo.FindByKey(ctx, "gh")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(5), got.ID)

	mock.ExpectQuery("SELECT \\* FROM `plugins` WHERE sync_id = \\? AND sync_id != '' AND status = \\?").
		WithArgs("plg-1", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(pluginColumns))
	got, err = repo.FindBySyncID(ctx, "plg-1")
	require.NoError(t, err)
	assert.Nil(t, got)

	mock.ExpectQuery("SELECT \\* FROM `plugins` WHERE status = \\? ORDER BY id ASC").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows(pluginColumns).AddRow(5, "gh", "GH", "1.0", true, false, "", consts.ACTIVE, "plg-1"))
	list, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `plugins` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, sqlmock.AnyArg(), int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Delete(ctx, 5))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPluginRepo_UpdateDeviceState_WritesOnlyThatColumn(t *testing.T) {
	ctx, mock, repo := setupPluginRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `plugins` SET `device_state_json`=\\? WHERE id = \\?$").
		WithArgs(`{"carry_from":"plg-0"}`, int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateDeviceState(ctx, &plugin_entity.Plugin{ID: 5, Name: "stale", DeviceStateJSON: `{"carry_from":"plg-0"}`}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPluginRepo_UpdateOutsideAccount_LeavesARowTheAccountHasTaken(t *testing.T) {
	for _, tc := range []struct {
		name     string
		affected int64
		saved    bool
	}{
		{"still outside the account", 1, true},
		{"landed from the account meanwhile", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, mock, repo := setupPluginRepo(t)
			mock.ExpectBegin()
			mock.ExpectExec("UPDATE `plugins` SET `device_state_json`=\\?,`local_only`=\\?,`status`=\\?,`updatetime`=\\? "+
				"WHERE id = \\? AND sync_id = \\? AND sync_version = 0 AND status = \\?$").
				WithArgs(`{"withdrawn":true}`, true, consts.ACTIVE, sqlmock.AnyArg(), int64(5), "plg-1", consts.ACTIVE).
				WillReturnResult(sqlmock.NewResult(0, tc.affected))
			mock.ExpectCommit()

			saved, err := repo.UpdateOutsideAccount(ctx, &plugin_entity.Plugin{
				ID: 5, LocalOnly: true, Status: consts.ACTIVE, DeviceStateJSON: `{"withdrawn":true}`,
				SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-1"},
			})
			require.NoError(t, err)
			assert.Equal(t, tc.saved, saved)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
