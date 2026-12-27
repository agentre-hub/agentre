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
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func setupWebAppRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, app_repo.WebAppRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, app_repo.NewWebApp()
}

var webAppColumns = []string{"id", "name", "icon", "html", "origin_conversation_id", "status", "sync_id"}

func TestWebAppRepo_CRUD(t *testing.T) {
	ctx, mock, repo := setupWebAppRepo(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `web_apps`").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()
	w := &app_entity.WebApp{
		Name: "Calculator", Icon: "calc", HTML: "<main/>", OriginConversationID: "conv-1", Status: consts.ACTIVE,
	}
	require.NoError(t, repo.Create(ctx, w))
	assert.Equal(t, int64(9), w.ID)
	assert.NotEmpty(t, w.SyncID)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `web_apps` SET `html`=\\?,`icon`=\\?,`name`=\\?,`origin_conversation_id`=\\?,`panel_json`=\\?,`shareable`=\\?,`status`=\\?,`sync_id`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs("<main>v2</main>", "calc2", "Calc v2", "conv-1", w.PanelJSON, false, consts.ACTIVE, w.SyncID, sqlmock.AnyArg(), int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	w.Name, w.Icon, w.HTML = "Calc v2", "calc2", "<main>v2</main>"
	require.NoError(t, repo.Update(ctx, w))

	mock.ExpectQuery("SELECT \\* FROM `web_apps` WHERE id = \\? AND status = \\?").
		WithArgs(int64(9), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(webAppColumns).AddRow(9, "Calc v2", "calc2", "<main>v2</main>", "conv-1", consts.ACTIVE, w.SyncID))
	got, err := repo.Find(ctx, 9)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "Calc v2", got.Name)

	mock.ExpectQuery("SELECT \\* FROM `web_apps` WHERE status = \\? ORDER BY id ASC").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows(webAppColumns).AddRow(9, "Calc v2", "calc2", "<main>v2</main>", "conv-1", consts.ACTIVE, w.SyncID))
	rows, err := repo.List(ctx)
	require.NoError(t, err)
	assert.Len(t, rows, 1)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `web_apps` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, sqlmock.AnyArg(), int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Delete(ctx, 9))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestWebAppRepo_FindBySyncIDIncludeDeleted(t *testing.T) {
	ctx, mock, repo := setupWebAppRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `web_apps` WHERE sync_id = \\? AND sync_id != ''").
		WithArgs("calc-web", 1).
		WillReturnRows(sqlmock.NewRows(webAppColumns).AddRow(9, "Calc", "calc", "<main/>", "", consts.DELETE, "calc-web"))

	got, err := repo.FindBySyncIDIncludeDeleted(ctx, "calc-web")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, consts.DELETE, got.Status)
	assert.Equal(t, "calc-web", got.SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 不能分享的网页应用新建时必须把 false 写进 INSERT：漏掉这一列就会落成库里的默认值「可以分享」。
func TestWebAppRepo_CreateWritesShareableFalse(t *testing.T) {
	ctx, mock, repo := setupWebAppRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `web_apps` \\(`name`,`icon`,`html`,`origin_conversation_id`,`panel_json`,`shareable`,").
		WithArgs("Desk", "", "", "", `{"default_slot":"rightTop","follow":true}`, false,
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()
	w := &app_entity.WebApp{Name: "Desk"}
	require.NoError(t, w.SetPanel(syncwire.DefaultAppPanel()))
	require.NoError(t, repo.Create(ctx, w))
	assert.NoError(t, mock.ExpectationsWereMet())
}
