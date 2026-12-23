package usage_repo_test

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
)

const (
	selectBaseline = "SELECT \\* FROM `usage_baselines` WHERE conversation_id = \\? AND name = \\? ORDER BY `usage_baselines`.`id` LIMIT \\?"
	upsertBaseline = "INSERT INTO `usage_baselines` \\(`conversation_id`,`name`,`input_tokens`,`output_tokens`,`cache_read_tokens`," +
		"`cache_write_5m_tokens`,`cache_write_1h_tokens`,`updatetime`\\) VALUES \\((\\?,?){8}\\) ON DUPLICATE KEY UPDATE " +
		"`input_tokens`=VALUES\\(`input_tokens`\\),`output_tokens`=VALUES\\(`output_tokens`\\),`cache_read_tokens`=VALUES\\(`cache_read_tokens`\\)," +
		"`cache_write_5m_tokens`=VALUES\\(`cache_write_5m_tokens`\\),`cache_write_1h_tokens`=VALUES\\(`cache_write_1h_tokens`\\),`updatetime`=VALUES\\(`updatetime`\\)"
)

var series = usage.Series{Session: "conv-1", Name: "total/claude-opus-5-6"}

func TestBaselineLoad_ReturnsEveryBucket(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(selectBaseline).WithArgs("conv-1", "total/claude-opus-5-6", 1).WillReturnRows(
		sqlmock.NewRows([]string{"id", "conversation_id", "name", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens"}).
			AddRow(9, "conv-1", "total/claude-opus-5-6", 1, 2, 3, 4, 5))

	got, known, err := usage_repo.NewBaseline().Load(ctx, series)
	require.NoError(t, err)
	assert.True(t, known)
	assert.Equal(t, usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 「没记过」与「读不出来」必须分开:后者当成前者会把历史总量算成新花的。
func TestBaselineLoad_TellsUnknownFromUnreadable(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(selectBaseline).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	_, known, err := usage_repo.NewBaseline().Load(ctx, series)
	require.NoError(t, err)
	assert.False(t, known)

	mock.ExpectQuery(selectBaseline).WillReturnError(errors.New("locked"))
	_, _, err = usage_repo.NewBaseline().Load(ctx, series)
	require.ErrorContains(t, err, "locked")
}

func TestBaselineSave_ReplacesThePreviousValue(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(upsertBaseline).
		WithArgs("conv-1", "total/claude-opus-5-6", int64(1), int64(2), int64(3), int64(4), int64(5), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	require.NoError(t, usage_repo.NewBaseline().Save(ctx, series, usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}))
	assert.NoError(t, mock.ExpectationsWereMet())
}
