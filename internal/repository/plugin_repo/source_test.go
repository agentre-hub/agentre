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
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
)

func setupSourceRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, plugin_repo.PluginSourceRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, plugin_repo.NewPluginSource()
}

var sourceColumns = []string{"id", "name", "url", "ref", "status", "sync_id"}

func TestPluginSourceRepo_CRUD(t *testing.T) {
	ctx, mock, repo := setupSourceRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `plugin_sources`").WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectCommit()
	src := &plugin_entity.PluginSource{Name: "Team", URL: "https://example.com/index.json", Ref: "main", Status: consts.ACTIVE}
	require.NoError(t, repo.Create(ctx, src))
	assert.Equal(t, int64(3), src.ID)
	assert.NotEmpty(t, src.SyncID)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `plugin_sources` SET `name`=\\?,`ref`=\\?,`status`=\\?,`sync_id`=\\?,`updatetime`=\\?,`url`=\\? WHERE id = \\?").
		WithArgs("Team2", "v2", consts.ACTIVE, src.SyncID, sqlmock.AnyArg(), "https://example.com/v2.json", int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	src.Name = "Team2"
	src.URL = "https://example.com/v2.json"
	src.Ref = "v2"
	require.NoError(t, repo.Update(ctx, src))

	mock.ExpectQuery("SELECT \\* FROM `plugin_sources` WHERE id = \\? AND status = \\?").
		WithArgs(int64(3), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(sourceColumns).AddRow(3, "Team2", "https://example.com/v2.json", "v2", consts.ACTIVE, src.SyncID))
	got, err := repo.Find(ctx, 3)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "Team2", got.Name)

	mock.ExpectQuery("SELECT \\* FROM `plugin_sources` WHERE status = \\? ORDER BY id ASC").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows(sourceColumns).AddRow(3, "Team2", "https://example.com/v2.json", "v2", consts.ACTIVE, src.SyncID))
	rows, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `plugin_sources` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, sqlmock.AnyArg(), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Delete(ctx, 3))
	assert.NoError(t, mock.ExpectationsWereMet())
}
