package usage_repo_test

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const ownUsageQuery = "SELECT MIN\\(createtime\\) AS createtime, agent_sync_id, backend_type, provider_key, model, project_sync_id, subagent, " +
	"COALESCE\\(SUM\\(input_tokens\\), 0\\) AS input_tokens, COALESCE\\(SUM\\(output_tokens\\), 0\\) AS output_tokens, " +
	"COALESCE\\(SUM\\(cache_read_tokens\\), 0\\) AS cache_read_tokens, COALESCE\\(SUM\\(cache_write_5m_tokens\\), 0\\) AS cache_write_5m_tokens, " +
	"COALESCE\\(SUM\\(cache_write_1h_tokens\\), 0\\) AS cache_write_1h_tokens " +
	"FROM `usage_records` WHERE device_fingerprint = \\? AND createtime >= \\? AND \\+id <= \\? " +
	"GROUP BY createtime / 900000, agent_sync_id, backend_type, provider_key, model, project_sync_id, subagent$"

// Given 账本里有别的机器上报的行, When 取本机该上报的用量, Then 只选 device_fingerprint 为空
// 的行、下界进 SQL,按一刻钟与维度预合并(任何时区的日界都落在一刻钟边上)。
func TestListOwnUsage_SelectsOnlyThisMachinesRowsFromTheBound(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(ownUsageQuery).WithArgs("", int64(1700), int64(9)).WillReturnRows(
		sqlmock.NewRows([]string{"createtime", "agent_sync_id", "backend_type", "provider_key", "model", "project_sync_id", "subagent",
			"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens"}).
			AddRow(1800, "a", "claudecode", "relay", "anthropic/claude-opus-5-6[1m]", "p", true, 1, 2, 3, 4, 5))

	got, err := usage_repo.NewReport().ListOwnUsage(ctx, 1700, 9)
	require.NoError(t, err)
	assert.Equal(t, []usagekit.Record{{
		At: 1800, AgentSyncID: "a", BackendType: "claudecode", ProviderKey: "relay", ModelKey: "anthropic/claude-opus-5-6[1m]",
		ProjectSyncID: "p", Subagent: true,
		Tokens: usagekit.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4, CacheWrite1h: 5},
	}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListOwnUsage_ReturnsTheDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(ownUsageQuery).WillReturnError(errors.New("locked"))
	_, err := usage_repo.NewReport().ListOwnUsage(ctx, 0, 9)
	require.ErrorContains(t, err, "locked")
}

const firstReportersQuery = "SELECT conversation_id, device_fingerprint, MIN\\(createtime\\) FROM `usage_records` " +
	"WHERE conversation_id IN \\(.*\\) GROUP BY `conversation_id`$"

// Given 一批会话, When 问它们各自第一笔记在谁名下, Then 按批查询,没有记录的会话不出现。
func TestFirstReporters_AnswersInBatchesAndOmitsSessionsWithoutUsage(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = "c"
	}
	columns := []string{"conversation_id", "device_fingerprint", "MIN(createtime)"}
	mock.ExpectQuery(firstReportersQuery).WillReturnRows(sqlmock.NewRows(columns).AddRow("c1", "", 1).AddRow("c2", "sha256:box", 2))
	mock.ExpectQuery(firstReportersQuery).WithArgs("c").WillReturnRows(sqlmock.NewRows(columns).AddRow("c3", "", 3))

	got, err := usage_repo.NewReport().FirstReporters(ctx, ids)
	require.NoError(t, err)
	assert.Equal(t, map[string]devicefp.Carrier{"c1": "", "c2": "sha256:box", "c3": ""}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFirstReporters_WithoutSessionsAsksNothingAndPassesErrorsOn(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	got, err := usage_repo.NewReport().FirstReporters(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	mock.ExpectQuery(firstReportersQuery).WillReturnError(errors.New("locked"))
	_, err = usage_repo.NewReport().FirstReporters(ctx, []string{"c"})
	require.ErrorContains(t, err, "locked")
}

// Given 账本, When 问最大主键与游标之后本机名下的最早时刻, Then 前者走主键,后者只扫
// 游标到快照之间的主键区间(时间列带一元 +,不让 SQLite 改走时间索引)。
func TestLastRecordIDAndEarliestOwnUsage_AreBoundedByThePrimaryKey(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := usage_repo.NewReport()
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM `usage_records`$").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	last, err := repo.LastRecordID(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(9), last)

	query := "SELECT COALESCE\\(MIN\\(\\+createtime\\), 0\\) FROM `usage_records` " +
		"WHERE id > \\? AND id <= \\? AND device_fingerprint = \\? AND \\+createtime >= \\?$"
	mock.ExpectQuery(query).WithArgs(int64(4), int64(9), "", int64(100)).
		WillReturnRows(sqlmock.NewRows([]string{"at"}).AddRow(1700))
	at, err := repo.EarliestOwnUsage(ctx, 4, 9, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1700), at)

	mock.ExpectQuery(query).WillReturnError(errors.New("locked"))
	_, err = repo.EarliestOwnUsage(ctx, 4, 9, 100)
	require.ErrorContains(t, err, "locked")
	assert.NoError(t, mock.ExpectationsWereMet())
}
