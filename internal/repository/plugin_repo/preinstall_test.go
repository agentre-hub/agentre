package plugin_repo_test

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
)

func TestPreinstallRepo_ExistsLooksUpByKey(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := plugin_repo.NewPreinstall()
	const query = "SELECT count\\(\\*\\) FROM `plugin_preinstalls` WHERE plugin_key = \\?"

	mock.ExpectQuery(query).WithArgs("demo").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	done, err := repo.Exists(ctx, "demo")
	require.NoError(t, err)
	assert.True(t, done)

	mock.ExpectQuery(query).WithArgs("other").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	done, err = repo.Exists(ctx, "other")
	require.NoError(t, err)
	assert.False(t, done)

	mock.ExpectQuery(query).WithArgs("broken").WillReturnError(assert.AnError)
	_, err = repo.Exists(ctx, "broken")
	require.ErrorIs(t, err, assert.AnError, "读不出时不能当成没有预装过")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 重复记录不报错，也不改动第一次的时间。
func TestPreinstallRepo_CreateKeepsTheFirstRecord(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `plugin_preinstalls` \\(`plugin_key`,`createtime`\\) VALUES \\(\\?,\\?\\) (ON CONFLICT DO NOTHING|ON DUPLICATE KEY UPDATE `id`=`id`)").
		WithArgs("demo", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	require.NoError(t, plugin_repo.NewPreinstall().Create(ctx, "demo"))
	assert.NoError(t, mock.ExpectationsWereMet())
}
