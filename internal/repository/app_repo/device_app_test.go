package app_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func setupDeviceAppRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, app_repo.DeviceAppRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, app_repo.NewDeviceApp()
}

var deviceAppColumns = []string{"id", "app_id", "name", "kind", "state", "dir", "managed", "autostart"}

func TestDeviceAppRepo_CRUD(t *testing.T) {
	ctx, mock, repo := setupDeviceAppRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `device_apps`").WillReturnResult(sqlmock.NewResult(4, 1))
	mock.ExpectCommit()
	d := &app_entity.DeviceApp{
		AppID: "status-panel", Name: "Status Panel", Kind: syncwire.AppKindProgram,
		State: syncwire.AppStateStopped, Dir: "/apps/status-panel", Managed: true, Autostart: true,
	}
	require.NoError(t, repo.Create(ctx, d))
	assert.Equal(t, int64(4), d.ID)
	assert.NotZero(t, d.Createtime)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `device_apps` SET").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	d.Autostart = false
	require.NoError(t, repo.Update(ctx, d))

	mock.ExpectQuery("SELECT \\* FROM `device_apps` WHERE app_id = \\?").
		WithArgs("status-panel", 1).
		WillReturnRows(sqlmock.NewRows(deviceAppColumns).AddRow(4, "status-panel", "Status Panel", "program", "stopped", "/apps/status-panel", true, false))
	got, err := repo.FindByAppID(ctx, "status-panel")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(4), got.ID)

	mock.ExpectQuery("SELECT \\* FROM `device_apps` ORDER BY id ASC").
		WillReturnRows(sqlmock.NewRows(deviceAppColumns).AddRow(4, "status-panel", "Status Panel", "program", "stopped", "/apps/status-panel", true, false))
	rows, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `device_apps` WHERE app_id = \\?").
		WithArgs("status-panel").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Delete(ctx, "status-panel"))
	assert.NoError(t, mock.ExpectationsWereMet())
}
