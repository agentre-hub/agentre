package app_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/app_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_repo"
)

func setupAppSessionRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, app_repo.AppSessionRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, app_repo.NewAppSession()
}

var appSessionColumns = []string{"id", "conversation_id", "subject_kind", "subject_id", "kind", "person", "created_at"}

func TestAppSessionRepo_RecordHasListAndDelete(t *testing.T) {
	ctx, mock, repo := setupAppSessionRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT .*INTO `app_sessions`").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	rec := &app_entity.AppSession{
		ConversationID: "conv-1",
		SubjectKind:    app_entity.SubjectKindApp,
		SubjectID:      "status-panel",
		Kind:           app_entity.SessionKindStarted,
	}
	require.NoError(t, repo.Record(ctx, rec))
	assert.NotZero(t, rec.CreatedAt)

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `app_sessions` WHERE conversation_id = \\? AND subject_kind = \\? AND subject_id = \\?").
		WithArgs("conv-1", app_entity.SubjectKindApp, "status-panel").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	has, err := repo.Has(ctx, "conv-1", app_entity.SubjectKindApp, "status-panel")
	require.NoError(t, err)
	assert.True(t, has)

	mock.ExpectQuery("SELECT \\* FROM `app_sessions` WHERE subject_kind = \\? AND subject_id = \\? ORDER BY created_at DESC, id DESC").
		WithArgs(app_entity.SubjectKindApp, "status-panel").
		WillReturnRows(sqlmock.NewRows(appSessionColumns).AddRow(1, "conv-1", "app", "status-panel", "started", "", 1700))
	rows, err := repo.ListBySubject(ctx, app_entity.SubjectKindApp, "status-panel")
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	mock.ExpectQuery("SELECT \\* FROM `app_sessions` WHERE conversation_id = \\? ORDER BY created_at DESC, id DESC").
		WithArgs("conv-1").
		WillReturnRows(sqlmock.NewRows(appSessionColumns).AddRow(1, "conv-1", "app", "status-panel", "started", "", 1700))
	rows, err = repo.ListByConversation(ctx, "conv-1")
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `app_sessions` WHERE subject_kind = \\? AND subject_id = \\?").
		WithArgs(app_entity.SubjectKindApp, "status-panel").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.DeleteBySubject(ctx, app_entity.SubjectKindApp, "status-panel"))

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `app_sessions` WHERE conversation_id = \\?").
		WithArgs("conv-1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.DeleteByConversation(ctx, "conv-1"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAppSessionRepo_CountRunningBySubject(t *testing.T) {
	ctx, mock, repo := setupAppSessionRepo(t)

	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `app_sessions` INNER JOIN chat_sessions ON chat_sessions\\.conversation_id = app_sessions\\.conversation_id WHERE").
		WithArgs(app_entity.SubjectKindApp, "status-panel", app_entity.SessionKindStarted, consts.ACTIVE, "running", "waiting").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))

	n, err := repo.CountRunningBySubject(ctx, app_entity.SubjectKindApp, "status-panel")
	require.NoError(t, err)
	assert.Equal(t, int64(3), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}
