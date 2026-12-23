package usage_repo_test

import (
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/usage_entity"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
)

var statsColumns = []string{
	"id", "agent_sync_id", "project_id", "provider_key", "model", "subagent",
	"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "createtime",
}

// device_fingerprint 不在条件里:「本机」含派到 agentred 上执行的会话(spec「设置 · 用量」)。
const selectForStats = "^SELECT id, agent_sync_id, project_id, provider_key, model, subagent, " +
	"input_tokens, output_tokens, cache_read_tokens, cache_write_5m_tokens, cache_write_1h_tokens, createtime " +
	"FROM `usage_records` WHERE id > \\? ORDER BY id ASC LIMIT \\?$"

// Given 上次读到第 7 笔, When 取接下来的一页, Then 按主键次序交回之后的各笔,归属、五格与时刻齐全。
func TestListForStats_ReadsTheNextPageByID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(selectForStats).WithArgs(int64(7), 500).WillReturnRows(sqlmock.NewRows(statsColumns).
		AddRow(8, "agent-s", 4, "relay", "claude-opus-5-6", true, 1, 2, 3, 4, 5, 1700).
		AddRow(9, "", 0, "", "", false, 6, 7, 8, 9, 10, 1800))

	rows, err := usage_repo.NewStats().ListForStats(ctx, 7, 500)

	require.NoError(t, err)
	assert.Equal(t, []usage_entity.Record{
		{
			ID: 8, AgentSyncID: "agent-s", ProjectID: 4, ProviderKey: "relay", Model: "claude-opus-5-6", Subagent: true,
			InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWrite5mTokens: 4, CacheWrite1hTokens: 5, Createtime: 1700,
		},
		{ID: 9, InputTokens: 6, OutputTokens: 7, CacheReadTokens: 8, CacheWrite5mTokens: 9, CacheWrite1hTokens: 10, Createtime: 1800},
	}, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 读到一半数据库出错, When 取一页, Then 交回错误,不把半页当成一页。
func TestListForStats_ReturnsErrorsFromTheQueryAndFromIteration(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(selectForStats).WillReturnError(errors.New("disk I/O error"))
	_, err := usage_repo.NewStats().ListForStats(ctx, 0, 2)
	require.ErrorContains(t, err, "disk I/O error")

	mock.ExpectQuery(selectForStats).WillReturnRows(sqlmock.NewRows(statsColumns).
		AddRow(1, "a", 0, "", "m", false, 1, 1, 1, 1, 1, 1).
		AddRow(2, "a", 0, "", "m", false, 1, 1, 1, 1, 1, 1).
		RowError(1, errors.New("malformed page")))
	rows, err := usage_repo.NewStats().ListForStats(ctx, 0, 2)
	require.ErrorContains(t, err, "malformed page")
	assert.Nil(t, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 两个项目合并, When 改记归属, Then 本机主键与上报账号用的同步标识一起改到保留的项目。
func TestReassignProject_MovesTheLocalAndTheAccountProject(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("^UPDATE `usage_records` SET `project_id`=\\?,`project_sync_id`=\\? WHERE project_id = \\?$").
		WithArgs(int64(9), "sync-9", int64(4)).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, usage_repo.NewStats().ReassignProject(ctx, 4, 9, "sync-9"))
	assert.NoError(t, mock.ExpectationsWereMet())
}
