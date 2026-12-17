package review_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func setupActivityRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, review_repo.ReviewActivityRepo) {
	t.Helper()
	ctx, _, mock := testutilsDatabase(t)
	return ctx, mock, review_repo.NewReviewActivity()
}

// TestReviewActivityAppend 动态是仅追加的：Append 落一行、写下提交列表与它的同步
// 标识，任何本地路径都没有「改一条动态」的入口。
func TestReviewActivityAppend(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_activities`").WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectCommit()

	row := &review_entity.Activity{
		ReviewID: 3, Kind: sharedreview.ActivityCreated, ActorKind: sharedreview.ActorUser, Round: 1,
		HeadSHA: "h1",
	}
	require.NoError(t, row.SetCommits([]sharedreview.CommitInfo{{SHA: "c1", Subject: "一刀"}}))
	require.NoError(t, repo.Append(ctx, row))
	assert.NotEmpty(t, row.SyncID)
	assert.NotZero(t, row.Createtime)
	commits, err := row.Commits()
	require.NoError(t, err)
	assert.Len(t, commits, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewActivityListByReview(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_activities` WHERE review_id = \\? AND status = \\? ORDER BY at ASC, id ASC").
		WithArgs(int64(3), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "commits_json"}).
			AddRow(int64(5), sharedreview.ActivityCreated, `[{"sha":"c1","subject":"一刀"}]`))

	rows, err := repo.ListByReview(ctx, 3)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	commits, err := rows[0].Commits()
	require.NoError(t, err)
	assert.Len(t, commits, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewActivityUpsertFromSync_GivenNoRow_Inserts 同步落地是唯一能写一条已存在
// 动态的地方（对端可能先记下结果、本机再收到同一版本）。
func TestReviewActivityUpsertFromSync_GivenNoRow_Inserts(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_activities` WHERE sync_id = \\? AND sync_id != '' ORDER BY `review_activities`.`id` LIMIT \\?").
		WithArgs("act-1", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_activities`").WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpsertFromSync(ctx, &review_entity.Activity{
		SyncMeta: syncmetaFor("act-1"), ReviewID: 3, Kind: sharedreview.ActivityMerged,
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewActivityUpsertFromSync_GivenTheRow_Updates(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_activities` WHERE sync_id = \\?").
		WithArgs("act-1", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(5), "act-1"))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_activities` SET .*`merged_sha`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpsertFromSync(ctx, &review_entity.Activity{
		SyncMeta: syncmetaFor("act-1"), ReviewID: 3, Kind: sharedreview.ActivityMerged, MergedSHA: "m1",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewActivityListUntombstonedByProject(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_activities` WHERE review_id IN \\(SELECT `id` FROM `reviews` WHERE project_id = \\?\\) AND sync_deleted_at = 0").
		WithArgs(int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(5), "act-1"))

	rows, err := repo.ListUntombstonedByProject(ctx, 4)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewThreadCreateAndUpdate(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_threads`").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := &review_entity.Thread{
		ReviewID: 3, Round: 1, Path: "a.go", Side: sharedreview.SideSource,
		StartLine: 3, EndLine: 5, Snippet: "原代码", Draft: true,
	}
	require.NoError(t, repo.Create(ctx, row))
	assert.NotEmpty(t, row.SyncID)
	assert.NotZero(t, row.Createtime)
	assert.NoError(t, mock.ExpectationsWereMet())

	mockDb := mock
	mockDb.ExpectBegin()
	mockDb.ExpectExec("UPDATE `review_threads` SET .*`resolved`.*`snippet`.* WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mockDb.ExpectCommit()
	row.Resolved = true
	row.Snippet = "改后"
	require.NoError(t, repo.Update(ctx, row))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewThreadSyncWritePreservesTimestamps(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_threads`").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := &review_entity.Thread{
		ReviewID: 3, Round: 1, Path: "a.go", Side: sharedreview.SideSource,
		StartLine: 3, EndLine: 5, Createtime: 1700000001000, Updatetime: 1700000055000,
	}
	require.NoError(t, repo.CreateFromSync(ctx, row))
	assert.Equal(t, int64(1700000001000), row.Createtime)
	assert.Equal(t, int64(1700000055000), row.Updatetime)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_threads` SET .*`createtime`=\\?.*`updatetime`=\\?.* WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	row.ID = 9
	row.Updatetime = 1700000088000
	require.NoError(t, repo.UpdateFromSync(ctx, row))
	assert.Equal(t, int64(1700000088000), row.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewThreadListByReview(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_threads` WHERE review_id = \\? AND status = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(int64(3), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "path"}).AddRow(int64(9), "a.go"))

	rows, err := repo.ListByReview(ctx, 3)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewThreadListDrafts 未提交的评论只有本机看得见：列表按审阅过滤（0 = 全部
// 审阅，用于「有多少条还没提交」这类汇总）。
func TestReviewThreadListDrafts(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_threads` WHERE status = \\? AND draft = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(consts.ACTIVE, true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))

	rows, err := repo.ListDrafts(ctx, 0)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT \\* FROM `review_threads` WHERE status = \\? AND review_id = \\? AND draft = \\?").
		WithArgs(consts.ACTIVE, int64(3), true).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, err = repo.ListDrafts(ctx, 3)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewThreadUnresolvedCounts 一组审阅的未解决对话串数是一次聚合：列表页每行
// 一个计数，逐篇查就是 N+1。已解决与草稿都不算。
func TestReviewThreadUnresolvedCounts(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectQuery("SELECT review_id, count\\(\\*\\) as cnt FROM `review_threads` WHERE \\(status = \\? AND draft = \\? AND resolved = \\?\\) AND review_id IN \\(\\?,\\?\\) GROUP BY `review_id`").
		WithArgs(consts.ACTIVE, false, false, int64(3), int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"review_id", "cnt"}).AddRow(int64(3), int64(2)))

	got, err := repo.UnresolvedCounts(ctx, []int64{3, 4})
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{3: 2}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewThreadUnresolvedCountsGivenNoReviewsTouchesNothing(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	got, err := repo.UnresolvedCounts(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewThreadDelete_RemovesItsComments 删对话串（草稿）连同它的评论一起软删：
// 留着评论就是一批指向已消失对话串的孤儿行。
func TestReviewThreadDelete_RemovesItsComments(t *testing.T) {
	ctx, mock, repo := setupThreadRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_threads` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_comments` SET `status`=\\?,`updatetime`=\\? WHERE thread_id = \\?").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, repo.Delete(ctx, 9))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewCommentCreateAndList(t *testing.T) {
	ctx, mock, repo := setupCommentRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_comments`").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	row := &review_entity.Comment{
		ReviewID: 3, ThreadID: 9, ActorKind: sharedreview.ActorUser, Body: "这里要改",
	}
	require.NoError(t, repo.Create(ctx, row))
	assert.NotEmpty(t, row.SyncID)
	assert.NotZero(t, row.Createtime)
	assert.NotZero(t, row.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_comments` SET `body`=\\?,`updatetime`=\\? WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.UpdateBody(ctx, 11, "改后的正文"))
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_comments`").WillReturnResult(sqlmock.NewResult(12, 1))
	mock.ExpectCommit()
	synced := &review_entity.Comment{
		ReviewID: 3, ThreadID: 9, ActorKind: sharedreview.ActorUser, Body: "远端正文",
		Createtime: 1700000002000,
	}
	require.NoError(t, repo.CreateFromSync(ctx, synced))
	assert.Equal(t, int64(1700000002000), synced.Createtime)
	assert.Equal(t, int64(1700000002000), synced.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT \\* FROM `review_comments` WHERE review_id = \\? AND status = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(int64(3), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "body"}).AddRow(int64(11), "这里要改"))

	rows, err := repo.ListByReview(ctx, 3)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewCommentListUntombstonedByThread(t *testing.T) {
	ctx, mock, repo := setupCommentRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_comments` WHERE thread_id = \\? AND sync_deleted_at = 0").
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(11), "comment-1"))

	rows, err := repo.ListUntombstonedByThread(ctx, 9)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewCommentPlainAndDelivery(t *testing.T) {
	ctx, mock, repo := setupCommentRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `review_comments` WHERE review_id = \\? AND thread_id = 0 AND status = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(int64(3), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "body"}).AddRow(int64(21), "普通评论"))

	plain, err := repo.ListPlainByReview(ctx, 3)
	require.NoError(t, err)
	require.Len(t, plain, 1)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT \\* FROM `review_comments` WHERE thread_id = \\? AND status = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(int64(9), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "body"}).AddRow(int64(22), "串内回复"))
	replies, err := repo.ListByThread(ctx, 9)
	require.NoError(t, err)
	require.Len(t, replies, 1)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_comments` SET `delivered_conversation`=\\?,`delivered_queue_id`=\\?,`updatetime`=\\? WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.UpdateDelivery(ctx, 21, "conv-1", "q-1"))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewActivityListRoundsByReviews(t *testing.T) {
	ctx, mock, repo := setupActivityRepo(t)
	empty, err := repo.ListRoundsByReviews(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	mock.ExpectQuery("SELECT \\* FROM `review_activities` WHERE status = \\? AND kind IN \\(\\?,\\?\\) AND review_id IN \\(\\?,\\?\\) ORDER BY review_id ASC, round ASC, at ASC, id ASC").
		WithArgs(consts.ACTIVE, sharedreview.ActivityCreated, sharedreview.ActivityPushed, int64(3), int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "review_id", "round", "kind"}).
			AddRow(int64(1), int64(3), 1, sharedreview.ActivityCreated))

	rows, err := repo.ListRoundsByReviews(ctx, []int64{3, 4})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewMarkCRUDAndQueries(t *testing.T) {
	ctx, mock, repo := setupMarkRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `review_marks`").WillReturnResult(sqlmock.NewResult(15, 1))
	mock.ExpectCommit()

	row := &review_entity.Mark{
		ReviewID: 3, Round: 1, ItemID: "chk-1", ActorKind: sharedreview.ActorUser,
		Mark: sharedreview.MarkApproved, Draft: true,
	}
	require.NoError(t, repo.Create(ctx, row))
	assert.NotEmpty(t, row.SyncID)
	assert.NotZero(t, row.Createtime)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_marks` SET .*`draft`=\\?.*`mark`=\\?.* WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	row.ID = 15
	row.Draft = false
	require.NoError(t, repo.Update(ctx, row))
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT \\* FROM `review_marks` WHERE review_id = \\? AND round = \\? AND status = \\? ORDER BY createtime ASC, id ASC").
		WithArgs(int64(3), 1, consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "item_id", "mark"}).AddRow(int64(15), "chk-1", sharedreview.MarkApproved))
	byRound, err := repo.ListByRound(ctx, 3, 1)
	require.NoError(t, err)
	require.Len(t, byRound, 1)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery("SELECT \\* FROM `review_marks` WHERE review_id = \\? AND round = \\? AND item_id = \\? AND actor_kind = \\? AND actor_agent_sync_id = \\? AND draft = \\? AND status = \\? ORDER BY `review_marks`.`id` LIMIT \\?").
		WithArgs(int64(3), 1, "chk-1", sharedreview.ActorUser, "", false, consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "item_id"}).AddRow(int64(15), "chk-1"))
	found, err := repo.FindByKey(ctx, 3, 1, "chk-1", sharedreview.ActorUser, "", false)
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `review_marks` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, repo.Delete(ctx, 15))
	assert.NoError(t, mock.ExpectationsWereMet())
}
