package session_issue_link_repo_test

import (
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/session_issue_link_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/session_issue_link_repo"
)

var linkCols = []string{"id", "conversation_id", "issue_id", "status", "createtime", "sync_id", "sync_account_id", "sync_version", "session_id"}

// nonEmpty 匹配任何非空字符串(现铸的同步标识)。
type nonEmpty struct{}

func (nonEmpty) Match(v driver.Value) bool { s, ok := v.(string); return ok && s != "" }

const conv = "0194f3a2-7b1c-7d2e-8f30-1a2b3c4d5e6f"

// Given 一对未关联的(会话,任务), When 关联, Then 写出一行存活的、带同步标识的关联并交回它。
func TestSessionIssueLink_LinkInsertsALiveRowWithASyncID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_issue_links` \\(`conversation_id`,`issue_id`,`status`,`createtime`,.*(ON CONFLICT DO NOTHING|ON DUPLICATE KEY)").
		WithArgs(conv, int64(8), consts.ACTIVE, sqlmock.AnyArg(), nonEmpty{}, 0, 0, 0, "", 0).
		WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectCommit()

	got, err := session_issue_link_repo.NewSessionIssueLink().Link(ctx, conv, 8)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, conv, got.ConversationID)
	assert.NotEmpty(t, got.SyncID)
	assert.False(t, got.IsClaimed(), "归不归账号由同步层决定")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 已经关联着时不报错、不多写一行,也不交回一行「新」的(调用方据此不再通知同步)。
func TestSessionIssueLink_LinkIsIdempotent(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_issue_links`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	got, err := session_issue_link_repo.NewSessionIssueLink().Link(ctx, conv, 8)
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestSessionIssueLink_LinkReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_issue_links`").WillReturnError(errors.New("disk full"))
	mock.ExpectRollback()

	_, err := session_issue_link_repo.NewSessionIssueLink().Link(ctx, conv, 8)
	assert.Error(t, err)
}

const pairQuery = "SELECT \\* FROM `session_issue_links` WHERE conversation_id = \\(SELECT conversation_id FROM chat_sessions WHERE id = \\?\\) AND issue_id = \\? AND status = \\?"

// 取消关联是软删(删除要先送到账号),并交回那一行供调用方落墓碑。
func TestSessionIssueLink_UnlinkSoftDeletesThePairAndReturnsIt(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(pairQuery).
		WithArgs(int64(3), int64(8), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows(linkCols[:8]).AddRow(5, conv, 8, 1, 100, "l-1", 7, 4))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `status`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	got, err := session_issue_link_repo.NewSessionIssueLink().Unlink(ctx, 3, 8)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "l-1", got.SyncID)
	assert.EqualValues(t, 4, got.SyncVersion)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 本来就没有关联时不是错误,也不写库。
func TestSessionIssueLink_UnlinkWithoutALinkWritesNothing(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(pairQuery).WillReturnRows(sqlmock.NewRows(linkCols[:8]))

	got, err := session_issue_link_repo.NewSessionIssueLink().Unlink(ctx, 3, 8)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_UnlinkReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(pairQuery).
		WillReturnRows(sqlmock.NewRows(linkCols[:8]).AddRow(5, conv, 8, 1, 100, "l-1", 7, 4))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links`").WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	_, err := session_issue_link_repo.NewSessionIssueLink().Unlink(ctx, 3, 8)
	assert.Error(t, err)
}

// 会话按对话标识联出:本机没有(或已删)的会话,它的关联不出现;以后有了就出现。
const visibleFrom = "FROM `session_issue_links` JOIN chat_sessions ON chat_sessions.conversation_id = session_issue_links.conversation_id AND chat_sessions.status = \\? WHERE session_issue_links.status = \\? AND "

const visibleSelect = "SELECT session_issue_links\\.\\*, chat_sessions\\.id AS session_id " + visibleFrom

// 按会话列:只取这个会话的行,先关联的在前。
func TestSessionIssueLink_ListBySessionReturnsThatSessionsLinksOldestFirst(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(visibleSelect+"chat_sessions.id = \\? ORDER BY session_issue_links.id ASC").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(3)).
		WillReturnRows(sqlmock.NewRows(linkCols).
			AddRow(1, conv, 8, 1, 100, "l-1", 0, 0, 3).AddRow(2, conv, 9, 1, 200, "l-2", 0, 0, 3))

	got, err := session_issue_link_repo.NewSessionIssueLink().ListBySession(ctx, 3)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.EqualValues(t, 8, got[0].IssueID)
	assert.EqualValues(t, 9, got[1].IssueID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_ListBySessionReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("FROM `session_issue_links`").WillReturnError(errors.New("boom"))

	_, err := session_issue_link_repo.NewSessionIssueLink().ListBySession(ctx, 3)
	assert.Error(t, err)
}

// 按任务列:一个任务关联的多个会话。
// 看板一次取全部卡片的关联:一条 IN 查询,先关联的在前。
func TestSessionIssueLink_ListByIssuesReturnsTheirLinksOldestFirstInOneQuery(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(visibleSelect+"session_issue_links.issue_id IN \\(\\?,\\?\\) ORDER BY session_issue_links.id ASC").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(8), int64(9)).
		WillReturnRows(sqlmock.NewRows(linkCols).
			AddRow(1, "c-3", 8, 1, 100, "l-1", 0, 0, 3).
			AddRow(2, "c-6", 9, 1, 200, "l-2", 0, 0, 6).
			AddRow(4, "c-5", 8, 1, 300, "l-4", 0, 0, 5))

	got, err := session_issue_link_repo.NewSessionIssueLink().ListByIssues(ctx, []int64{8, 9})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.EqualValues(t, 3, got[0].SessionID)
	assert.EqualValues(t, 6, got[1].SessionID)
	assert.EqualValues(t, 5, got[2].SessionID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有任务 → 不查库。
func TestSessionIssueLink_ListByIssuesEmptyDoesNotQuery(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	got, err := session_issue_link_repo.NewSessionIssueLink().ListByIssues(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_ListByIssuesReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("FROM `session_issue_links`").WillReturnError(errors.New("boom"))

	_, err := session_issue_link_repo.NewSessionIssueLink().ListByIssues(ctx, []int64{8})
	assert.Error(t, err)
}

// 批量数每个任务的关联会话数(「另有 N 个会话」的分母):一次分组查询,没有关联的任务不在结果里。
func TestSessionIssueLink_CountByIssuesGroupsInOneQuery(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT issue_id, COUNT\\(\\*\\) AS n "+visibleFrom+"session_issue_links.issue_id IN \\(\\?,\\?\\) GROUP BY `issue_id`").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(8), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"issue_id", "n"}).AddRow(8, 3))

	got, err := session_issue_link_repo.NewSessionIssueLink().CountByIssues(ctx, []int64{8, 9})
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{8: 3}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 空入参不发 SQL。
func TestSessionIssueLink_CountByIssuesEmptyInputSkipsTheQuery(t *testing.T) {
	ctx, _, mock := testutils.Database(t)

	got, err := session_issue_link_repo.NewSessionIssueLink().CountByIssues(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_CountByIssuesReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT issue_id, COUNT").WillReturnError(errors.New("boom"))

	_, err := session_issue_link_repo.NewSessionIssueLink().CountByIssues(ctx, []int64{8})
	assert.Error(t, err)
}

// 会话被删除:软删它的全部关联,别的会话的不动。会话行此时已经软删,所以按主键找对话标识时
// 不看它的状态。
func TestSessionIssueLink_DeleteBySessionRemovesAllOfThatSession(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `status`=\\? WHERE conversation_id = \\(SELECT conversation_id FROM chat_sessions WHERE id = \\?\\) AND status = \\?").
		WithArgs(consts.DELETE, int64(3), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, session_issue_link_repo.NewSessionIssueLink().DeleteBySession(ctx, 3))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_DeleteBySessionReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links`").WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	assert.Error(t, session_issue_link_repo.NewSessionIssueLink().DeleteBySession(ctx, 3))
}

// 任务被删除:软删它的全部关联,含会话不在本机的那些。
func TestSessionIssueLink_DeleteByIssueRemovesAllOfThatIssue(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `status`=\\? WHERE issue_id = \\? AND status = \\?").
		WithArgs(consts.DELETE, int64(8), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, session_issue_link_repo.NewSessionIssueLink().DeleteByIssue(ctx, 8))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_DeleteByIssueReturnsDatabaseError(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links`").WillReturnError(errors.New("locked"))
	mock.ExpectRollback()

	assert.Error(t, session_issue_link_repo.NewSessionIssueLink().DeleteByIssue(ctx, 8))
}

func inboundLink() *session_issue_link_entity.SessionIssueLink {
	return &session_issue_link_entity.SessionIssueLink{
		ConversationID: conv, IssueID: 8, Createtime: 100, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "l-remote"},
	}
}

// 下行落地、本机没有这一对:照原样插一行,会话在不在本机都一样。
func TestSessionIssueLink_UpsertFromSyncInsertsAMissingPair(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `sync_id`=\\? WHERE conversation_id = \\? AND issue_id = \\? AND status = \\?").
		WithArgs("l-remote", conv, int64(8), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `session_issue_links`").
		WithArgs(conv, int64(8), consts.ACTIVE, int64(100), "l-remote", 0, 0, 0, "", 0).
		WillReturnResult(sqlmock.NewResult(6, 1))
	mock.ExpectCommit()

	require.NoError(t, session_issue_link_repo.NewSessionIssueLink().UpsertFromSync(ctx, inboundLink()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 本机已经自己关联了同一对:那一行改用账号里的同步标识,不插第二行。
func TestSessionIssueLink_UpsertFromSyncAdoptsTheLocalPair(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `sync_id`=\\?").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, session_issue_link_repo.NewSessionIssueLink().UpsertFromSync(ctx, inboundLink()))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSessionIssueLink_DeleteBySyncIDSoftDeletesThatRow(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `status`=\\? WHERE sync_id = \\? AND sync_id != ''").
		WithArgs(consts.DELETE, "l-1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := session_issue_link_repo.NewSessionIssueLink()
	require.NoError(t, repo.DeleteBySyncID(ctx, "l-1"))
	require.NoError(t, repo.DeleteBySyncID(ctx, ""), "空标识不查库")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 待上传的 = 存活、没落过墓碑、还不属于这个账号(含别的账号名下的)。
func TestSessionIssueLink_ListUnclaimedReturnsLiveRowsOutsideTheAccount(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery("SELECT \\* FROM `session_issue_links` WHERE sync_account_id <> \\? AND status = \\? AND sync_deleted_at = 0 ORDER BY id ASC").
		WithArgs(int64(7), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows(linkCols[:8]).AddRow(5, conv, 8, 1, 100, "l-1", 2, 40))

	got, err := session_issue_link_repo.NewSessionIssueLink().ListUnclaimed(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, conv, got[0].ConversationID)
}

// 归入账号时版本号清零:别的账号那套序列里的版本号不能当基版本。没有行时不发语句。
func TestSessionIssueLink_ClaimMovesRowsIntoTheAccountInBatches(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	ids := make([]int64, 501)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `sync_account_id`=\\?,`sync_version`=\\? WHERE id IN").
		WillReturnResult(sqlmock.NewResult(0, 500))
	mock.ExpectExec("UPDATE `session_issue_links` SET `sync_account_id`=\\?,`sync_version`=\\? WHERE id IN \\(\\?\\)").
		WithArgs(int64(7), 0, int64(501)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := session_issue_link_repo.NewSessionIssueLink()
	require.NoError(t, repo.Claim(ctx, 7, ids))
	require.NoError(t, repo.Claim(ctx, 7, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号里没有的那些(没有版本号)退回未归属,等会话在账号里再出现时重新上传。
func TestSessionIssueLink_ReleaseUnversionedDropsTheAccount(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `session_issue_links` SET `sync_account_id`=\\? WHERE sync_account_id = \\? AND sync_version = 0 AND status = \\? AND sync_deleted_at = 0").
		WithArgs(0, int64(7), consts.ACTIVE).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, session_issue_link_repo.NewSessionIssueLink().ReleaseUnversioned(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}
