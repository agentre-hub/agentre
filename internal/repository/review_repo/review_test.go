package review_repo_test

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/review_entity"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	sharedreview "github.com/agentre-hub/agentre/pkg/syncwire/review"
)

func setupReviewRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, review_repo.ReviewRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, review_repo.NewReview()
}

// TestReviewCreate_StampsLocalClockAndSyncID 普通本地创建由本机时钟写 createtime/updatetime，
// 就地生成同步标识；本机编号 #N 直接用行自增 id，不再单占 number 列。
func TestReviewCreate_StampsLocalClockAndSyncID(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `reviews`").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := &review_entity.Review{
		Title: "审阅标题", SourceBranch: "feat/x", BaseBranch: "main",
		ReviewStatus: sharedreview.StatusPending, Round: 1,
	}
	require.NoError(t, repo.Create(ctx, row))
	assert.NotEmpty(t, row.SyncID, "创建时就地生成同步标识")
	assert.Equal(t, consts.ACTIVE, row.Status)
	assert.NotZero(t, row.Createtime)
	assert.NotZero(t, row.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewCreateFromSync_PreservesPayloadTimestamps 同步落地必须原样保留载荷的
// createtime / updatetime，不能用本机当前时钟覆盖。
func TestReviewCreateFromSync_PreservesPayloadTimestamps(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `reviews`").WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	row := &review_entity.Review{
		Title: "t", SourceBranch: "a", BaseBranch: "b",
		Createtime: 1700000001000, Updatetime: 1700000099000,
	}
	require.NoError(t, repo.CreateFromSync(ctx, row))
	assert.Equal(t, int64(1700000001000), row.Createtime)
	assert.Equal(t, int64(1700000099000), row.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewUpdate 钉住写下的列：普通更新不覆盖 createtime，且三个「可能解析不出」的
// 引用两侧都在（本地 ID + 原样保留的同步标识）。
func TestReviewUpdate(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `reviews` SET " +
		"`approved_head`=\\?,`base_branch`=\\?,`head_sha`=\\?," +
		"`host_device_fingerprint`=\\?,`host_kind`=\\?,`host_path`=\\?,`human_verdict`=\\?,`human_verdict_round`=\\?," +
		"`issue_id`=\\?,`issue_sync_id`=\\?,`merge_method`=\\?,`merged_sha`=\\?," +
		"`origin_agent_id`=\\?,`origin_agent_sync_id`=\\?,`origin_conversation`=\\?," +
		"`origin_device_fingerprint`=\\?,`origin_kind`=\\?,`origin_title`=\\?," +
		"`project_id`=\\?,`review_status`=\\?,`reviewers_json`=\\?,`round`=\\?," +
		"`source_branch`=\\?,`sync_id`=\\?,`title`=\\?,`updatetime`=\\?," +
		"`upstream_error`=\\?,`upstream_state`=\\? WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Update(ctx, &review_entity.Review{
		ID: 3, Title: "新标题", ReviewStatus: sharedreview.StatusApproved,
		IssueID: 8, IssueSyncID: "issue-remote",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewUpdateFromSync_PreservesPayloadTimestamps 同步更新原样写下载荷的
// createtime / updatetime，不盖成本机当前时间。
func TestReviewUpdateFromSync_PreservesPayloadTimestamps(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `reviews` SET .*`createtime`=\\?.*`updatetime`=\\?.* WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	row := &review_entity.Review{
		ID: 3, Title: "远端标题", Createtime: 1700000001000, Updatetime: 1700000099000,
	}
	require.NoError(t, repo.UpdateFromSync(ctx, row))
	assert.Equal(t, int64(1700000001000), row.Createtime)
	assert.Equal(t, int64(1700000099000), row.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewFind(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE id = \\? AND status = \\? ORDER BY `reviews`.`id` LIMIT \\?").
		WithArgs(int64(7), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "title", "review_status"}).
			AddRow(int64(7), "demo", sharedreview.StatusPending))

	got, err := repo.Find(ctx, 7)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(7), got.ID)
	assert.Equal(t, sharedreview.StatusPending, got.ReviewStatus)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewFindGivenMissingReturnsNil(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE id = \\?").
		WithArgs(int64(99), consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := repo.Find(ctx, 99)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewFindBySyncID(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE sync_id = \\? AND sync_id != '' AND status = \\?").
		WithArgs("review-1", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7)))

	got, err := repo.FindBySyncID(ctx, "review-1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(7), got.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewList_ProjectAndStatusNewestFirst 列表按更新时间倒序；项目与状态集合
// 两个筛选同时生效。
func TestReviewList_ProjectAndStatusNewestFirst(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND project_id = \\? AND review_status IN \\(\\?,\\?\\) ORDER BY updatetime DESC, id DESC").
		WithArgs(consts.ACTIVE, int64(4), sharedreview.StatusPending, sharedreview.StatusChanges).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(7)))

	rows, err := repo.List(ctx, review_repo.ListFilter{
		ProjectID: 4,
		Statuses:  []string{sharedreview.StatusPending, sharedreview.StatusChanges},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(7), rows[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewList_ProjectScopeWins 项目的 id 集合优先于单项目筛选（与看板同一条规矩）。
func TestReviewList_ProjectScopeWins(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND project_id IN \\(\\?,\\?\\) ORDER BY updatetime DESC, id DESC").
		WithArgs(consts.ACTIVE, int64(4), int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	_, err := repo.List(ctx, review_repo.ListFilter{ProjectID: 9, ProjectIDs: []int64{4, 5}})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewStatusCounts(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT review_status, count\\(\\*\\) as cnt FROM `reviews` WHERE status = \\? AND project_id = \\? GROUP BY `review_status`").
		WithArgs(consts.ACTIVE, int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"review_status", "cnt"}).
			AddRow(sharedreview.StatusPending, int64(2)).
			AddRow(sharedreview.StatusMerged, int64(5)))

	got, err := repo.StatusCounts(ctx, review_repo.ListFilter{ProjectID: 4})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{
		sharedreview.StatusPending: 2,
		sharedreview.StatusMerged:  5,
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewListByIssues 看板胶囊展示全部状态（含已合并 / 已关闭），最新在前，
// 且单条查询同时命中 issue_id 已解析的行与任务晚到时 issue_id 仍为 0、靠 issue_sync_id 匹配的行。
func TestReviewListByIssues(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND \\(issue_id IN \\(\\?,\\?\\) OR \\(issue_id = 0 AND issue_sync_id != '' AND issue_sync_id IN \\(SELECT sync_id FROM `issues` WHERE id IN \\(\\?,\\?\\) AND sync_id != ''\\)\\)\\) ORDER BY updatetime DESC, id DESC").
		WithArgs(consts.ACTIVE, int64(8), int64(9), int64(8), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "issue_id", "issue_sync_id", "review_status"}).
			AddRow(int64(2), int64(0), "issue-late", sharedreview.StatusMerged).
			AddRow(int64(1), int64(8), "issue-8", sharedreview.StatusPending))

	rows, err := repo.ListByIssues(ctx, []int64{8, 9})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, sharedreview.StatusMerged, rows[0].ReviewStatus)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewResolveAgentIDs 迟到 Agent 引用批量单次解析：去重、忽略空串，空输入不查库。
func TestReviewResolveAgentIDs(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	got, err := repo.ResolveAgentIDs(ctx, []string{"", ""})
	require.NoError(t, err)
	assert.Empty(t, got)

	mock.ExpectQuery("SELECT id, sync_id FROM `agents` WHERE status = \\? AND sync_id IN \\(\\?,\\?\\) AND sync_id != ''").
		WithArgs(consts.ACTIVE, "agent-a", "agent-b").
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).
			AddRow(int64(5), "agent-a").
			AddRow(int64(6), "agent-b"))

	got, err = repo.ResolveAgentIDs(ctx, []string{"agent-a", "", "agent-b", "agent-a"})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"agent-a": 5, "agent-b": 6}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewListByOriginConversation(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND origin_conversation = \\? ORDER BY id DESC").
		WithArgs(consts.ACTIVE, "conv-1").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(3)))

	rows, err := repo.ListByOriginConversation(ctx, "conv-1")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewListUntombstonedByProject 删项目时要拿到它名下全部审阅，含本机已经软删、
// 墓碑却还没送达的那些——按可见性过滤会让它们的墓碑永远发不出去。
func TestReviewListUntombstonedByProject(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE project_id = \\? AND sync_deleted_at = 0").
		WithArgs(int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(3), "review-1"))

	rows, err := repo.ListUntombstonedByProject(ctx, 4)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "review-1", rows[0].SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewDelete_CascadesToChildren 删审阅：审阅与它的动态、对话串、评论、清单标记在本机
// 一起软删（墓碑凭它们各自的同步标识上行）。
func TestReviewDelete_CascadesToChildren(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	for _, table := range []string{"`reviews`", "`review_activities`", "`review_threads`", "`review_comments`", "`review_marks`"} {
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE " + table + " SET `status`=\\?,`updatetime`=\\? WHERE ").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
	}

	require.NoError(t, repo.Delete(ctx, 3))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewDeleteByProject_IsBounded 删项目是 5 条语句（不是每篇审阅若干条）：
// 子表按 review_id 的子查询一次改完。
func TestReviewDeleteByProject_IsBounded(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `reviews` SET `status`=\\?,`updatetime`=\\? WHERE project_id = \\?").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	for _, table := range []string{"`review_activities`", "`review_threads`", "`review_comments`", "`review_marks`"} {
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE " + table + " SET `status`=\\?,`updatetime`=\\? WHERE review_id IN \\(SELECT `id` FROM `reviews` WHERE project_id = \\?\\)").
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectCommit()
	}

	require.NoError(t, repo.DeleteByProject(ctx, 4))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewClearIssueLink 任务被删时清掉审阅上的关联、但保留审阅本身，并返回被改动的
// 审阅行供本机删除路径排入出站更新：本地 ID 与原样保留的同步标识两侧都要覆盖。
func TestReviewClearIssueLink(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT id, sync_id, sync_version FROM `reviews` WHERE status = \\? AND \\(issue_sync_id = \\? OR issue_id = \\?\\)").
		WithArgs(consts.ACTIVE, "issue-remote", int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id", "sync_version"}).
			AddRow(int64(3), "review-1", int64(5)))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `reviews` SET `issue_id`=\\?,`issue_sync_id`=\\?,`updatetime`=\\? WHERE status = \\? AND \\(issue_sync_id = \\? OR issue_id = \\?\\)").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	affected, err := repo.ClearIssueLink(ctx, 8, "issue-remote")
	require.NoError(t, err)
	require.Len(t, affected, 1)
	assert.Equal(t, int64(3), affected[0].ID)
	assert.Equal(t, "review-1", affected[0].SyncID)
	assert.Equal(t, int64(5), affected[0].SyncVersion)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewClearIssueLinkGivenNoMatchesSkipsUpdate 没有审阅指向该任务时不发无意义的 UPDATE。
func TestReviewClearIssueLinkGivenNoMatchesSkipsUpdate(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT id, sync_id, sync_version FROM `reviews` WHERE status = \\? AND \\(issue_sync_id = \\? OR issue_id = \\?\\)").
		WithArgs(consts.ACTIVE, "issue-none", int64(8)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id", "sync_version"}))

	affected, err := repo.ClearIssueLink(ctx, 8, "issue-none")
	require.NoError(t, err)
	assert.Empty(t, affected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// TestReviewClearIssueLinkGivenNoKeyTouchesNothing 两个键都空时绝不发一条无 WHERE
// 的 UPDATE——那会把所有审阅的关联一起清掉。
func TestReviewClearIssueLinkGivenNoKeyTouchesNothing(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	affected, err := repo.ClearIssueLink(ctx, 0, "")
	require.NoError(t, err)
	assert.Empty(t, affected)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewList_HasCodeAndOriginKindFilters(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	hasCode := false
	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND source_branch = '' AND origin_kind = \\? ORDER BY updatetime DESC, id DESC").
		WithArgs(consts.ACTIVE, sharedreview.OriginSession).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)))

	rows, err := repo.List(ctx, review_repo.ListFilter{
		HasCode:    &hasCode,
		OriginKind: sharedreview.OriginSession,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewListByConversation(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	rows, err := repo.ListByConversation(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, rows)

	mock.ExpectQuery("SELECT \\* FROM `reviews` WHERE status = \\? AND \\(origin_conversation = \\? OR \\(reviewers_json != '' AND EXISTS \\(SELECT 1 FROM json_each\\(reviews\\.reviewers_json\\) WHERE json_extract\\(value, '\\$\\.conversation'\\) = \\?\\)\\)\\) ORDER BY updatetime DESC, id DESC").
		WithArgs(consts.ACTIVE, "conv-9", "conv-9").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(4)))

	rows, err = repo.ListByConversation(ctx, "conv-9")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(4), rows[0].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewUserParticipatedReviewIDs(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	got, err := repo.UserParticipatedReviewIDs(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)

	mock.ExpectQuery("SELECT review_id FROM review_activities WHERE status = \\? AND actor_kind = \\? AND review_id IN \\(\\?,\\?\\) UNION SELECT review_id FROM review_comments WHERE status = \\? AND actor_kind = \\? AND review_id IN \\(\\?,\\?\\) UNION SELECT review_id FROM review_marks WHERE status = \\? AND actor_kind = \\? AND review_id IN \\(\\?,\\?\\)").
		WithArgs(
			consts.ACTIVE, sharedreview.ActorUser, int64(3), int64(4),
			consts.ACTIVE, sharedreview.ActorUser, int64(3), int64(4),
			consts.ACTIVE, sharedreview.ActorUser, int64(3), int64(4),
		).
		WillReturnRows(sqlmock.NewRows([]string{"review_id"}).AddRow(int64(3)))

	got, err = repo.UserParticipatedReviewIDs(ctx, []int64{3, 4})
	require.NoError(t, err)
	assert.Equal(t, map[int64]bool{3: true}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewUnseenChecklistCounts(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	empty, err := repo.UnseenChecklistCounts(ctx, nil, sharedreview.Actor{Kind: sharedreview.ActorUser})
	require.NoError(t, err)
	assert.Empty(t, empty)

	// 审阅 3：第 1 轮两项，用户认可了 i1；第 2 轮 i1 未变（沿用认可），i2 未标 -> 1 条未看。
	// 审阅 4：第 1 轮两项，无标记 -> 2 条未看。
	mock.ExpectQuery("SELECT review_id, round, checklist_json FROM `review_activities` WHERE status = \\? AND kind IN \\(\\?,\\?\\) AND review_id IN \\(\\?,\\?\\) AND checklist_json != '' ORDER BY review_id ASC, round ASC, at ASC, id ASC").
		WithArgs(consts.ACTIVE, sharedreview.ActivityCreated, sharedreview.ActivityPushed, int64(3), int64(4)).
		WillReturnRows(sqlmock.NewRows([]string{"review_id", "round", "checklist_json"}).
			AddRow(int64(3), 1, `[{"id":"i1","title":"A","state":"done"},{"id":"i2","title":"B","state":"done"}]`).
			AddRow(int64(3), 2, `[{"id":"i1","title":"A","state":"done"},{"id":"i2","title":"B","state":"done"}]`).
			AddRow(int64(4), 1, `[{"id":"j1","title":"C","state":"done"},{"id":"j2","title":"D","state":"done"}]`))

	mock.ExpectQuery("SELECT \\* FROM `review_marks` WHERE status = \\? AND review_id IN \\(\\?,\\?\\) AND actor_kind = \\? AND actor_agent_sync_id = \\? ORDER BY review_id ASC, createtime ASC, id ASC").
		WithArgs(consts.ACTIVE, int64(3), int64(4), sharedreview.ActorUser, "").
		WillReturnRows(sqlmock.NewRows([]string{"review_id", "round", "item_id", "actor_kind", "actor_agent_sync_id", "mark", "draft"}).
			AddRow(int64(3), 1, "i1", sharedreview.ActorUser, "", sharedreview.MarkApproved, false))

	counts, err := repo.UnseenChecklistCounts(ctx, []int64{3, 4}, sharedreview.Actor{Kind: sharedreview.ActorUser})
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{3: 1, 4: 2}, counts)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewUnseenChecklistCounts_MalformedJSONReturnsError(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT review_id, round, checklist_json FROM `review_activities`").
		WillReturnRows(sqlmock.NewRows([]string{"review_id", "round", "checklist_json"}).
			AddRow(int64(3), 1, `{bad`))

	_, err := repo.UnseenChecklistCounts(ctx, []int64{3}, sharedreview.Actor{Kind: sharedreview.ActorUser})
	assert.Error(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReviewReferencedAttachmentHashes(t *testing.T) {
	ctx, mock, repo := setupReviewRepo(t)
	mock.ExpectQuery("SELECT `attachments_json` FROM `review_activities` WHERE status = \\? AND attachments_json != ''").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"attachments_json"}).
			AddRow(`[{"sha256":"AABB","name":"a.md","size":10}]`))
	mock.ExpectQuery("SELECT `attachments_json` FROM `review_comments` WHERE status = \\? AND attachments_json != ''").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"attachments_json"}).
			AddRow(`[{"sha256":"aabb","name":"a.md","size":10},{"sha256":"ccdd","name":"b.png","size":20}]`))
	mock.ExpectQuery("SELECT DISTINCT `attachment_sha256` FROM `review_threads` WHERE status = \\? AND attachment_sha256 != ''").
		WithArgs(consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"attachment_sha256"}).AddRow("EEFF"))

	got, err := repo.ReferencedAttachmentHashes(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{
		"aabb": {},
		"ccdd": {},
		"eeff": {},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
