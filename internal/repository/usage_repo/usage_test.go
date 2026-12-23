package usage_repo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
)

const insertUsage = "INSERT INTO `usage_records` \\(`conversation_id`,`dedupe_id`,`agent_sync_id`,`project_sync_id`,`project_id`," +
	"`backend_type`,`provider_key`,`model`,`subagent`,`input_tokens`,`output_tokens`,`cache_read_tokens`,`cache_write_5m_tokens`,`cache_write_1h_tokens`," +
	"`device_fingerprint`,`createtime`\\) VALUES \\((\\?,?){16}\\) ON DUPLICATE KEY UPDATE `id`=`id`"

func sampleRow() *usage_entity.Record {
	return &usage_entity.Record{
		ConversationID: "conv-1", DedupeID: "msg-1", AgentSyncID: "agent-s", ProjectSyncID: "project-s", ProjectID: 4,
		BackendType: "claudecode", ProviderKey: "relay", Model: "claude-opus-5-6", Subagent: true,
		InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWrite5mTokens: 4, CacheWrite1hTokens: 5,
		DeviceFingerprint: "sha256:box", Createtime: 1700,
	}
}

// Given 一笔用量, When 入账, Then 每一列归属与五格都写出,且撞上已有的那一笔时跳过而不是覆盖。
func TestAppend_WritesEveryColumnAndSkipsRowsAlreadyBooked(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(insertUsage).
		WithArgs("conv-1", "msg-1", "agent-s", "project-s", int64(4), "claudecode", "relay", "claude-opus-5-6", true,
			int64(1), int64(2), int64(3), int64(4), int64(5), "sha256:box", int64(1700)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, usage_repo.NewUsage().Append(ctx, []*usage_entity.Record{sampleRow()}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 数据库写不进去, When 入账, Then 错误原样交回(由调用方决定只记日志)。
func TestAppend_ReturnsTheDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(insertUsage).WillReturnError(errors.New("disk full"))
	mock.ExpectRollback()

	require.ErrorContains(t, usage_repo.NewUsage().Append(ctx, []*usage_entity.Record{sampleRow()}), "disk full")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 没有要记的, When 入账, Then 一条 SQL 都不发。
func TestAppend_WithNothingToBookIsANoOp(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	require.NoError(t, usage_repo.NewUsage().Append(ctx, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

const sumColumns = "COALESCE\\(SUM\\(input_tokens\\), 0\\) AS input_tokens, COALESCE\\(SUM\\(output_tokens\\), 0\\) AS output_tokens, " +
	"COALESCE\\(SUM\\(cache_read_tokens\\), 0\\) AS cache_read_tokens, COALESCE\\(SUM\\(cache_write_5m_tokens\\), 0\\) AS cache_write_5m_tokens, " +
	"COALESCE\\(SUM\\(cache_write_1h_tokens\\), 0\\) AS cache_write_1h_tokens"

var sumRow = []string{"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens"}

func TestMainTotals_SumsOnlyTheMainLinePerModel(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT model, "+sumColumns+" FROM `usage_records` WHERE conversation_id = \\? AND backend_type = \\? AND subagent = \\? GROUP BY `model`").
		WithArgs("conv-1", "claudecode", false).
		WillReturnRows(sqlmock.NewRows(append([]string{"model"}, sumRow...)).
			AddRow("claude-opus-5-6", 1, 2, 3, 4, 5).AddRow("", 6, 0, 0, 0, 0))

	got, err := usage_repo.NewUsage().MainTotals(ctx, "conv-1", "claudecode")
	require.NoError(t, err)
	assert.Equal(t, map[string]usage.Tokens{
		"claude-opus-5-6": {Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5},
		"":                {Input: 6},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionTotals_SumsMainLineAndSubagentsOfOneConversation(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	query := "SELECT " + sumColumns + " FROM `usage_records` WHERE conversation_id = \\?$"
	mock.ExpectQuery(query).WithArgs("conv-1").WillReturnRows(sqlmock.NewRows(sumRow).AddRow(1, 2, 3, 4, 5))
	got, err := usage_repo.NewUsage().SessionTotals(ctx, "conv-1")
	require.NoError(t, err)
	assert.Equal(t, usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5}, got)

	mock.ExpectQuery(query).WillReturnError(errors.New("locked"))
	_, err = usage_repo.NewUsage().SessionTotals(ctx, "conv-1")
	require.ErrorContains(t, err, "locked")
}

func TestLastID_IsZeroForAConversationWithoutUsage(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	query := "SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM `usage_records` WHERE conversation_id = \\?$"
	mock.ExpectQuery(query).WithArgs("conv-1").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	got, err := usage_repo.NewUsage().LastID(ctx, "conv-1")
	require.NoError(t, err)
	assert.Equal(t, int64(9), got)

	mock.ExpectQuery(query).WithArgs("conv-2").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(0))
	got, err = usage_repo.NewUsage().LastID(ctx, "conv-2")
	require.NoError(t, err)
	assert.Zero(t, got)
}

func TestListAfter_ReturnsLaterRowsOfOneConversationInBookingOrder(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	query := "SELECT \\* FROM `usage_records` WHERE conversation_id = \\? AND id > \\? ORDER BY id ASC$"
	mock.ExpectQuery(query).WithArgs("conv-1", int64(4)).WillReturnRows(
		sqlmock.NewRows([]string{"id", "conversation_id", "dedupe_id", "cache_write_1h_tokens", "createtime"}).
			AddRow(5, "conv-1", "a", 3, 1700).AddRow(7, "conv-1", "b", 0, 1701))
	got, err := usage_repo.NewUsage().ListAfter(ctx, "conv-1", 4)
	require.NoError(t, err)
	assert.Equal(t, []*usage_entity.Record{
		{ID: 5, ConversationID: "conv-1", DedupeID: "a", CacheWrite1hTokens: 3, Createtime: 1700},
		{ID: 7, ConversationID: "conv-1", DedupeID: "b", Createtime: 1701},
	}, got)

	mock.ExpectQuery(query).WillReturnError(errors.New("locked"))
	_, err = usage_repo.NewUsage().ListAfter(ctx, "conv-1", 4)
	require.ErrorContains(t, err, "locked")
}

// Given 一次结算要推进基线又要入账, When 其中一步写不进去, Then 两样都不留下 —— 只留基线
// 就永远漏掉这一段,只留账就下次再算一遍。
func TestAtomically_AFailedStepUndoesTheBaselineAndTheRowsTogether(t *testing.T) {
	steps := func(ctx context.Context) error {
		if err := usage_repo.NewBaseline().Save(ctx, series, usage.Tokens{Input: 1}); err != nil {
			return err
		}
		return usage_repo.NewUsage().Append(ctx, []*usage_entity.Record{sampleRow()})
	}
	t.Run("入账失败", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectBegin()
		mock.ExpectExec(upsertBaseline).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(insertUsage).WillReturnError(errors.New("disk full"))
		mock.ExpectRollback()
		require.ErrorContains(t, usage_repo.NewUsage().Atomically(ctx, steps), "disk full")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
	t.Run("都成功:一次提交", func(t *testing.T) {
		ctx, _, mock := testutils.Database(t)
		mock.ExpectBegin()
		mock.ExpectExec(upsertBaseline).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(insertUsage).WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()
		require.NoError(t, usage_repo.NewUsage().Atomically(ctx, steps))
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}
