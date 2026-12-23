package model_price_repo_test

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func priceRow(t *testing.T) *model_price_entity.ModelPrice {
	t.Helper()
	in, out, read := 4.5, 22.5, 0.45
	row, err := model_price_entity.New("relay", "Claude-Opus*", usagekit.PriceDraft{Input: &in, Output: &out, CacheRead: &read})
	require.NoError(t, err)
	return row
}

func TestList_ReturnsActivePricesWithEmptyCacheCells(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT \\* FROM `model_prices` WHERE status = \\? ORDER BY provider_key ASC, name_key ASC").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "provider_key", "name", "input_rate", "output_rate", "cache_read_rate", "cache_write_5m_rate", "cache_write_1h_rate"}).
			AddRow(1, "", "glm-5", 0, 2, nil, 0, 7))

	rows, err := model_price_repo.NewModelPrice().List(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	price := rows[0].Custom().Price
	assert.Nil(t, price.CacheRead, "留空与 0 元是两回事")
	require.NotNil(t, price.CacheWrite5m)
	assert.Zero(t, *price.CacheWrite5m)
	assert.Equal(t, usagekit.Rate(7), *price.CacheWrite1h)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindByKey_MatchesOnlyTheActiveRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	query := "SELECT \\* FROM `model_prices` WHERE provider_key = \\? AND name_key = \\? AND status = \\? ORDER BY `model_prices`.`id` LIMIT \\?"
	mock.ExpectQuery(query).WithArgs("relay", "glm-5", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(3, "mp-3"))
	mock.ExpectQuery(query).WithArgs("", "glm-5", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := model_price_repo.NewModelPrice().FindByKey(ctx, "relay", "glm-5")
	require.NoError(t, err)
	assert.Equal(t, "mp-3", got.SyncID)
	got, err = model_price_repo.NewModelPrice().FindByKey(ctx, "", "glm-5")
	require.NoError(t, err)
	assert.Nil(t, got, "未命中不是错误")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreate_AssignsASyncID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `model_prices`").
		WithArgs("relay", "Claude-Opus*", "claude-opus*", 4_500_000, 22_500_000, 450_000, nil, nil, consts.ACTIVE,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 0, 0, 0, "", 0).
		WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := priceRow(t)
	require.NoError(t, model_price_repo.NewModelPrice().Create(ctx, row))
	assert.Equal(t, int64(9), row.ID)
	assert.NotEmpty(t, row.SyncID, "未登录时也要有同步标识")
	assert.NotZero(t, row.Createtime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 只写业务列：同步元数据由同步层写，一份读得早的旧行不能把它拍回去。留空的缓存格写成 NULL。
func TestUpdate_WritesOnlyBusinessColumns(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	update := "UPDATE `model_prices` SET `cache_read_rate`=\\?,`cache_write_1h_rate`=\\?,`cache_write_5m_rate`=\\?,`input_rate`=\\?," +
		"`name`=\\?,`output_rate`=\\?,`updatetime`=\\? WHERE id = \\? AND status = \\?"
	args := func(e *sqlmock.ExpectedExec) *sqlmock.ExpectedExec {
		return e.WithArgs(450_000, nil, nil, 4_500_000, "Claude-Opus*", 22_500_000, sqlmock.AnyArg(), int64(4), consts.ACTIVE)
	}
	mock.ExpectBegin()
	args(mock.ExpectExec(update)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	args(mock.ExpectExec(update)).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	row := priceRow(t)
	row.ID = 4
	require.NoError(t, model_price_repo.NewModelPrice().Update(ctx, row))
	// 读到之后刚好被删掉：不能当作保存成功。
	require.ErrorIs(t, model_price_repo.NewModelPrice().Update(ctx, row), gorm.ErrRecordNotFound)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSetSyncID_ChangesOnlyTheIdentity(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `model_prices` SET `sync_id`=\\? WHERE id = \\?").WithArgs("mp-account", int64(4)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, model_price_repo.NewModelPrice().SetSyncID(ctx, 4, "mp-account"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 软删：删除要先送到账号，行得留着；它也不再占住这个名字。
func TestDelete_KeepsTheRowAsDeleted(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `model_prices` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, sqlmock.AnyArg(), int64(4)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, model_price_repo.NewModelPrice().Delete(ctx, 4))
	assert.NoError(t, mock.ExpectationsWereMet())
}
