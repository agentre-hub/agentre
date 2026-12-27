package session_dispatch_repo_test

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
)

// nonEmpty 匹配任何非空字符串(现铸的同步标识)。
type nonEmpty struct{}

func (nonEmpty) Match(v driver.Value) bool { s, ok := v.(string); return ok && s != "" }

// 读口带出的列:两端会话的本机主键由联表给出。
var visibleCols = []string{"id", "method", "task", "isolated", "run_status", "reply_message_id",
	"createtime", "finishtime", "dispatcher_session_id", "dispatched_session_id"}

const visibleQuery = "SELECT session_dispatches\\.\\*, dispatcher\\.id AS dispatcher_session_id, dispatched\\.id AS dispatched_session_id FROM `session_dispatches` " +
	"JOIN chat_sessions AS dispatcher ON dispatcher.conversation_id = session_dispatches.dispatcher_conversation_id AND dispatcher.status = \\? " +
	"JOIN chat_sessions AS dispatched ON dispatched.conversation_id = session_dispatches.dispatched_conversation_id AND dispatched.status = \\? " +
	"WHERE session_dispatches.status = \\? AND "

// Given 一次新派发, When 记下它, Then 写出两端的对话标识 / 方式 / 任务 / 隔离 / 状态,带着自己的
// 同步标识、等着上传,并回填主键与建行时间。
func TestSessionDispatch_CreateWritesARowWaitingToUpload(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_dispatches` \\(`dispatcher_conversation_id`,`dispatched_conversation_id`,`method`,`task`,`isolated`,`run_status`,`reply_message_id`,`createtime`,`finishtime`,`remote`,`dispatcher_saved`,`dispatched_saved`,`sync_pending`,`status`,`sync_id`,").
		WithArgs("c-1", "c-2", "agrctl_send", "写测试", true, "queued", int64(0), sqlmock.AnyArg(), int64(0),
			false, false, false, true, consts.ACTIVE, nonEmpty{}, 0, 0, 0, "", 0).
		WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: "c-1", DispatchedConversationID: "c-2", Method: session_dispatch_entity.MethodAgrctlSend,
		Task: "写测试", Isolated: true, Status: session_dispatch_entity.StatusQueued,
	}
	require.NoError(t, session_dispatch_repo.NewSessionDispatch().Create(ctx, row))
	assert.EqualValues(t, 9, row.ID)
	assert.NotZero(t, row.Createtime)
	assert.NotEmpty(t, row.SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_CreateReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_dispatches`").WillReturnError(errors.New("disk full"))
	mock.ExpectRollback()

	assert.Error(t, session_dispatch_repo.NewSessionDispatch().Create(ctx, &session_dispatch_entity.SessionDispatch{}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

const updateState = "UPDATE `session_dispatches` SET .*WHERE id = \\? AND finishtime = 0 AND status = \\?"

// UpdateState 只改还没进入终态、也没删掉的行:终态之后的迟到写入不能把它改回去。改到了就交回
// 那一行,并标成等着上传。
func TestSessionDispatch_UpdateStateOnlyTouchesUnfinishedRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `finishtime`=\\?,`reply_message_id`=\\?,`run_status`=\\?,`sync_pending`=\\? WHERE id = \\? AND finishtime = 0 AND status = \\?").
		WithArgs(int64(5000), int64(77), "completed", true, int64(9), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery("SELECT \\* FROM `session_dispatches` WHERE id = \\?").
		WithArgs(int64(9), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "run_status", "sync_id"}).AddRow(9, "completed", "d-9"))

	row, err := session_dispatch_repo.NewSessionDispatch().UpdateState(ctx, 9,
		session_dispatch_repo.StateChange{Status: "completed", Finishtime: 5000, ReplyMessageID: 77})
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, "d-9", row.SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 转入「运行中」不写完成时间与回复。没改到行时什么都不交回,也不再读一次。
func TestSessionDispatch_UpdateStateOnAFinishedRowChangesNothing(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `run_status`=\\?,`sync_pending`=\\? WHERE").
		WithArgs("running", true, int64(9), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	row, err := session_dispatch_repo.NewSessionDispatch().UpdateState(ctx, 9, session_dispatch_repo.StateChange{Status: "running"})
	require.NoError(t, err)
	assert.Nil(t, row)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_UpdateStateReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(updateState).WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	_, err := session_dispatch_repo.NewSessionDispatch().UpdateState(ctx, 9, session_dispatch_repo.StateChange{Status: "running"})
	assert.Error(t, err)
}

// ListByDispatcher 取本会话派发出去的,最早的在前;两端都在本机才出现。
func TestSessionDispatch_ListByDispatcherOldestFirst(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery(visibleQuery+"dispatcher.id = \\? ORDER BY session_dispatches.id ASC").
		WithArgs(consts.ACTIVE, consts.ACTIVE, consts.ACTIVE, int64(1)).
		WillReturnRows(sqlmock.NewRows(visibleCols).
			AddRow(1, "agrctl_send", "a", 0, "completed", 5, 100, 200, 1, 2).
			AddRow(2, "agent_call", "b", 1, "running", 0, 300, 0, 1, 3))

	rows, err := session_dispatch_repo.NewSessionDispatch().ListByDispatcher(ctx, 1)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 2, rows[0].DispatchedSessionID)
	assert.Equal(t, "completed", rows[0].Status)
	assert.True(t, rows[1].Isolated)
	assert.EqualValues(t, 200, rows[0].Finishtime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_ListByDispatcherReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("FROM `session_dispatches`").WillReturnError(errors.New("locked"))

	_, err := session_dispatch_repo.NewSessionDispatch().ListByDispatcher(ctx, 1)
	assert.Error(t, err)
}

// ListByDispatched 取派发了本会话的记录。
func TestSessionDispatch_ListByDispatchedOldestFirst(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectQuery(visibleQuery+"dispatched.id = \\? ORDER BY session_dispatches.id ASC").
		WithArgs(consts.ACTIVE, consts.ACTIVE, consts.ACTIVE, int64(2)).
		WillReturnRows(sqlmock.NewRows(visibleCols).AddRow(1, "agrctl_send", "a", 0, "running", 0, 100, 0, 1, 2))

	rows, err := session_dispatch_repo.NewSessionDispatch().ListByDispatched(ctx, 2)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, rows[0].DispatcherSessionID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// DeleteBySession 两个方向都删。删除是软删(要先送到账号),但任务原文与最后回复当场清掉:会话
// 删了,它的内容不能留在库里。会话行此时已经软删,所以按主键找对话标识时不看它的状态。
func TestSessionDispatch_DeleteBySessionClearsTheContentOfBothDirections(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	const ofSession = "\\(SELECT conversation_id FROM chat_sessions WHERE id = \\?\\)"
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `reply_message_id`=\\?,`status`=\\?,`task`=\\? WHERE \\(dispatcher_conversation_id = "+ofSession+" OR dispatched_conversation_id = "+ofSession+"\\) AND status = \\?").
		WithArgs(0, consts.DELETE, "", int64(7), int64(7), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	require.NoError(t, session_dispatch_repo.NewSessionDispatch().DeleteBySession(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_DeleteBySessionReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches`").WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	assert.Error(t, session_dispatch_repo.NewSessionDispatch().DeleteBySession(ctx, 7))
}

// FinishUnfinished 把本机派发、还没进入终态的行一次收成给定终态(进程重启后没人再跟踪它们),并
// 标成等着上传。别的设备派发的不动:它们还在那台设备上跑。
func TestSessionDispatch_FinishUnfinishedClosesOnlyThisDevicesOpenRows(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `finishtime`=\\?,`run_status`=\\?,`sync_pending`=\\? WHERE finishtime = 0 AND remote = \\? AND status = \\?").
		WithArgs(int64(5000), "canceled", true, false, consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	n, err := session_dispatch_repo.NewSessionDispatch().FinishUnfinished(ctx, "canceled", 5000)
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_FinishUnfinishedReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches`").WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	_, err := session_dispatch_repo.NewSessionDispatch().FinishUnfinished(ctx, "canceled", 5000)
	assert.Error(t, err)
}

// 账号里来的一条:本机没有就插一行,标明是别的设备写的;已有就只更新随账号走的那几列。
func TestSessionDispatch_SaveFromSyncInsertsThenUpdates(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	repo := session_dispatch_repo.NewSessionDispatch()
	row := &session_dispatch_entity.SessionDispatch{
		DispatcherConversationID: "c-1", Method: "agent_call", Isolated: true, Status: "running", Createtime: 100,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "d-1"},
	}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_dispatches`").
		WithArgs("c-1", "", "agent_call", "", true, "running", int64(0), int64(100), int64(0),
			true, false, false, false, consts.ACTIVE, "d-1", 0, 0, 0, "", 0).
		WillReturnResult(sqlmock.NewResult(4, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.SaveFromSync(ctx, row))

	row.DispatchedConversationID, row.Status, row.Finishtime = "c-2", "completed", 900
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `createtime`=\\?,`dispatched_conversation_id`=\\?,`dispatcher_conversation_id`=\\?,`finishtime`=\\?,`isolated`=\\?,`method`=\\?,`run_status`=\\? WHERE id = \\?").
		WithArgs(int64(100), "c-2", "c-1", int64(900), true, "agent_call", "completed", int64(4)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.SaveFromSync(ctx, row))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_DeleteBySyncIDSoftDeletesThatRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `reply_message_id`=\\?,`status`=\\?,`task`=\\? WHERE sync_id = \\? AND sync_id != ''").
		WithArgs(0, consts.DELETE, "", "d-1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := session_dispatch_repo.NewSessionDispatch()
	require.NoError(t, repo.DeleteBySyncID(ctx, "d-1"))
	require.NoError(t, repo.DeleteBySyncID(ctx, ""), "空标识不查库")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 等着上传的 = 本机派发、有同步标识(没有的是升级前的历史)、存活,并且还不属于这个账号、或有
// 没推的变化、或还有一端没补上。
func TestSessionDispatch_ListPendingReturnsThisDevicesRowsWithSomethingToUpload(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT \\* FROM `session_dispatches` WHERE \\(remote = \\? AND status = \\? AND sync_deleted_at = 0 AND sync_id != ''\\) AND \\(sync_account_id <> \\? OR sync_pending = \\? OR dispatcher_saved = \\? OR dispatched_saved = \\?\\) ORDER BY id ASC").
		WithArgs(false, consts.ACTIVE, int64(7), true, false, false).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(3, "d-3"))

	rows, err := session_dispatch_repo.NewSessionDispatch().ListPending(ctx, 7)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "d-3", rows[0].SyncID)
}

// 新归入账号的行版本号清零;已经在账号里的只记下新保存的一端,版本号是下一次上行的基版本,不动。
func TestSessionDispatch_ClaimRecordsWhichEndsAreSaved(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `dispatched_saved`=\\?,`dispatcher_saved`=\\?,`sync_account_id`=\\?,`sync_pending`=\\?,`sync_version`=\\? WHERE id = \\?").
		WithArgs(false, true, int64(7), false, 0, int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `session_dispatches` SET `dispatched_saved`=\\?,`dispatcher_saved`=\\?,`sync_pending`=\\? WHERE id = \\?").
		WithArgs(true, true, false, int64(4)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := session_dispatch_repo.NewSessionDispatch()
	require.NoError(t, repo.Claim(ctx, 7, []session_dispatch_repo.UploadClaim{
		{ID: 3, New: true, DispatcherSaved: true},
		{ID: 4, DispatcherSaved: true, DispatchedSaved: true},
	}))
	require.NoError(t, repo.Claim(ctx, 7, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionDispatch_ReleaseUnversionedDropsTheAccount(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_dispatches` SET `sync_account_id`=\\? WHERE sync_account_id = \\? AND sync_version = 0 AND status = \\? AND sync_deleted_at = 0").
		WithArgs(0, int64(7), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, session_dispatch_repo.NewSessionDispatch().ReleaseUnversioned(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}
