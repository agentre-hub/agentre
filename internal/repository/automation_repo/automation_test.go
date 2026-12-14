package automation_repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
)

func setupAutomationRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, automation_repo.AutomationRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, automation_repo.NewAutomation()
}

func setupRunRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, automation_repo.AutomationRunRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, automation_repo.NewAutomationRun()
}

func setupSeenKeyRepo(t *testing.T) (context.Context, sqlmock.Sqlmock, automation_repo.AutomationSeenKeyRepo) {
	t.Helper()
	ctx, _, mock := testutils.Database(t)
	return ctx, mock, automation_repo.NewAutomationSeenKey()
}

// 同步标识在创建时就地生成（R1/R12a），未登录期间也照常写入。
func TestAutomationRepoCreate_GivenBlankSyncID_ThenIdentityIsGenerated(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `automations`").WillReturnResult(sqlmock.NewResult(7, 1))
	mock.ExpectCommit()

	a := &automation_entity.Automation{Name: "daily", AgentID: 1, Prompt: "hi", Status: consts.ACTIVE}
	require.NoError(t, repo.Create(ctx, a))
	assert.NotEmpty(t, a.SyncID, "创建时必须生成同步标识")
	assert.NotZero(t, a.Createtime)
	assert.NotZero(t, a.Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 运行期状态只走窄写入：不碰用户编辑的列，也不碰 updatetime（它属同步可见状态）。
func TestAutomationRepoUpdateRuntimeState_ThenOnlyRuntimeColumnsChange(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automations` SET `last_checked_at`=\\?,`next_run_at`=\\?,`state_json`=\\? WHERE id = \\?").
		WithArgs(int64(2000), int64(3000), `{"cursor":9}`, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateRuntimeState(ctx, 7, 3000, 2000, `{"cursor":9}`))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 定义变更引起的重算只写 next_run_at：state 与上次检查时间是另一条窄写入的。
func TestAutomationRepoUpdateNextRunAt_ThenOnlyNextRunAtChanges(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automations` SET `next_run_at`=\\? WHERE id = \\?").
		WithArgs(int64(3000), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateNextRunAt(ctx, 7, 3000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 到期查询只挑启用且开着定时的行；next_run_at=0（还没排过）不算到期。
func TestAutomationRepoListDue_GivenDisabledOrUnscheduled_ThenExcludedByQuery(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `automations` WHERE schedule_enabled = \\? AND enabled = \\? AND next_run_at > \\? AND next_run_at <= \\? AND status = \\? ORDER BY next_run_at ASC, id ASC").
		WithArgs(1, 1, 0, int64(5000), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "schedule_enabled", "enabled", "next_run_at", "status"}).
			AddRow(int64(3), "due", 1, 1, int64(4000), consts.ACTIVE))

	got, err := repo.ListDue(ctx, 5000)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "due", got[0].Name)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAutomationRepoFindByName_GivenMissing_ThenNil(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `automations` WHERE name = \\? AND status = \\? ORDER BY `automations`.`id` LIMIT \\?").
		WithArgs("missing", consts.ACTIVE, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := repo.FindByName(ctx, "missing")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAutomationRepoDelete_ThenSoftDeleted(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automations` SET `status`=\\?,`updatetime`=\\? WHERE id = \\?").
		WithArgs(consts.DELETE, sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Delete(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 按 id 读运行记录同样要求自动化仍然存活；未找到返回 nil,nil。
func TestAutomationRunRepoFind_GivenMissing_ThenNil(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectQuery("SELECT automation_runs\\.\\* FROM `automation_runs` JOIN automations ON automations\\.id = automation_runs\\.automation_id WHERE automation_runs\\.status = \\? AND automations\\.status = \\? AND automation_runs\\.id = \\? ORDER BY `automation_runs`\\.`id` LIMIT \\?").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(11), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := repo.Find(ctx, 11)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 运行 uid 是上报 server 的稳定标识：创建时生成，revision 从 1 开始（rev > last_reported
// 即待上报）。
func TestAutomationRunRepoCreate_GivenBlankUID_ThenStableIdentityAndFirstRevision(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `automation_runs`").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	run := &automation_entity.AutomationRun{
		AutomationID: 7, RunStatus: automation_entity.RunStatusRunning,
		TriggerSource: automation_entity.TriggerManual, Status: consts.ACTIVE,
	}
	require.NoError(t, repo.Create(ctx, run))
	assert.NotEmpty(t, run.RunUID, "运行记录必须有稳定的上报标识")
	assert.Equal(t, int64(1), run.Revision)
	assert.Zero(t, run.LastReportedRevision)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 每次状态变化推进 revision，上报层据此知道这一行还要发；上报游标不由 Update 改。
func TestAutomationRunRepoUpdate_GivenStateChange_ThenRevisionAdvances(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automation_runs` SET `conversation_id`=\\?.*`revision`=\\?,`run_status`=\\?,.* WHERE id = \\? AND status = \\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	run := &automation_entity.AutomationRun{
		ID: 11, AutomationID: 7, RunUID: "01ARZ3NDEKTSV4RRFFQ69G5FAV",
		RunStatus: automation_entity.RunStatusCompleted, TriggerSource: automation_entity.TriggerSchedule,
		FinishedAt: time.Now().UnixMilli(), Revision: 1, Status: consts.ACTIVE,
	}
	require.NoError(t, repo.Update(ctx, run))
	assert.Equal(t, int64(2), run.Revision, "一次更新推进一版")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 删掉自动化后它的运行记录不再可见：读运行必须连到仍存活的自动化。
func TestAutomationRunRepoListByAutomation_GivenDeletedAutomation_ThenJoinsActiveAutomation(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectQuery("SELECT automation_runs\\.\\* FROM `automation_runs` JOIN automations ON automations\\.id = automation_runs\\.automation_id WHERE automation_runs\\.status = \\? AND automations\\.status = \\? AND automation_runs\\.automation_id = \\? ORDER BY automation_runs\\.fired_at DESC, automation_runs\\.id DESC LIMIT \\?").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(7), 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "automation_id", "run_status"}))

	got, err := repo.ListByAutomation(ctx, 7, 20)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAutomationRunRepoListNeedingReport_GivenUnreportedRevision(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectQuery("SELECT automation_runs\\.\\* FROM `automation_runs` JOIN automations ON automations\\.id = automation_runs\\.automation_id WHERE automation_runs\\.status = \\? AND automations\\.status = \\? AND automations\\.sync_account_id = \\? AND automations\\.sync_id <> '' AND automation_runs\\.revision > automation_runs\\.last_reported_revision ORDER BY automation_runs\\.revision ASC, automation_runs\\.id ASC LIMIT \\?").
		WithArgs(consts.ACTIVE, consts.ACTIVE, int64(7), 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "run_uid", "revision", "last_reported_revision"}).
			AddRow(int64(11), "uid-1", int64(3), int64(2)))

	got, err := repo.ListNeedingReport(ctx, 7, 50)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "uid-1", got[0].RunUID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 不属于任何账号（未登录 / 从未同步）时一条都不查：没有可上报的账号就没有待上报行。
func TestAutomationRunRepoListNeedingReport_GivenNoAccount_ThenNoQuery(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	got, err := repo.ListNeedingReport(ctx, 0, 50)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 最近一次运行按自动化批量取：列表页不能为每条自动化各查一次；同一 fired_at 取 id 大的那条。
func TestAutomationRunRepoLatestByAutomationIDs_GivenTies_ThenOneRowPerAutomation(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)

	empty, err := repo.LatestByAutomationIDs(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, empty, "空批量不查库")

	mock.ExpectQuery("SELECT automation_runs\\.\\* FROM `automation_runs` JOIN automations ON automations\\.id = automation_runs\\.automation_id JOIN \\(SELECT automation_id, MAX\\(fired_at\\) AS max_fired_at FROM automation_runs WHERE status = \\? AND automation_id IN \\(\\?,\\?\\) GROUP BY automation_id\\) latest_run ON latest_run\\.automation_id = automation_runs\\.automation_id AND latest_run\\.max_fired_at = automation_runs\\.fired_at WHERE automation_runs\\.status = \\? AND automations\\.status = \\? ORDER BY automation_runs\\.automation_id ASC, automation_runs\\.id DESC").
		WithArgs(consts.ACTIVE, int64(1), int64(2), consts.ACTIVE, consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"id", "automation_id", "run_status", "fired_at"}).
			AddRow(int64(9), int64(1), "completed", int64(1000)).
			AddRow(int64(8), int64(1), "running", int64(1000)).
			AddRow(int64(5), int64(2), "no_items", int64(900)))

	got, err := repo.LatestByAutomationIDs(ctx, []int64{1, 2})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, int64(9), got[1].ID, "同一时刻取 id 最大的那条")
	assert.Equal(t, "no_items", got[2].RunStatus)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 上报成功只推进游标；revision 已变（又更新过）时不覆盖，下一次仍会重发。
func TestAutomationRunRepoMarkReported_GivenSameRevision_ThenCursorAdvances(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automation_runs` SET `last_reported_revision`=\\? WHERE id = \\? AND revision = \\?").
		WithArgs(int64(3), int64(11), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.MarkReported(ctx, 11, 3))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAutomationRunRepoMarkReported_GivenError_ThenPropagates(t *testing.T) {
	ctx, mock, repo := setupRunRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automation_runs` SET").WillReturnError(errors.New("disk I/O error"))
	mock.ExpectRollback()

	assert.Error(t, repo.MarkReported(ctx, 11, 3))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 去重：空批量不查库；有批量时一次 IN 查询取回已处理过的键。
func TestAutomationSeenKeyRepoExistingKeys_GivenBatch_ThenReturnsOnlyKnown(t *testing.T) {
	ctx, mock, repo := setupSeenKeyRepo(t)

	empty, err := repo.ExistingKeys(ctx, 7, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	mock.ExpectQuery("SELECT `dedupe_key` FROM `automation_seen_keys` WHERE automation_id = \\? AND dedupe_key IN \\(\\?,\\?\\) AND status = \\?").
		WithArgs(int64(7), "k1", "k2", consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"dedupe_key"}).AddRow("k1"))

	got, err := repo.ExistingKeys(ctx, 7, []string{"k1", "k2"})
	require.NoError(t, err)
	assert.Equal(t, map[string]struct{}{"k1": {}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 批量写入靠唯一索引 + 冲突忽略：并发 / 重复投递不算错误。
func TestAutomationSeenKeyRepoInsertIgnore_GivenBatch_ThenSingleConflictIgnoringInsert(t *testing.T) {
	ctx, mock, repo := setupSeenKeyRepo(t)

	require.NoError(t, repo.InsertIgnore(ctx, 7, nil), "空批量不写库")

	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `automation_seen_keys` .* ON DUPLICATE KEY UPDATE").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, repo.InsertIgnore(ctx, 7, []string{"k1", "k2"}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有新条目时只推进上次检查时间：state 与下次运行时间都不动。
func TestAutomationRepoTouchLastChecked_ThenOnlyLastCheckedChanges(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automations` SET `last_checked_at`=\\? WHERE id = \\?").
		WithArgs(int64(3000), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.TouchLastChecked(ctx, 7, 3000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 派发成功后写 state 与上次检查时间：下次运行时间由调度器单独推进。
func TestAutomationRepoUpdateSourceState_ThenNextRunAtIsUntouched(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `automations` SET `last_checked_at`=\\?,`state_json`=\\? WHERE id = \\?").
		WithArgs(int64(3000), `{"cursor":2}`, int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.UpdateSourceState(ctx, 7, 3000, `{"cursor":2}`))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 按同步标识读定义（含软删的行）：删除通知要按那一行记着的同步元数据排墓碑。
func TestAutomationRepoFindBySyncIDAnyStatus_GivenRow_ThenReturnsItWhateverItsStatus(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `automations` WHERE sync_id = \\? AND sync_id != '' ORDER BY `automations`.`id` LIMIT \\?").
		WithArgs("sync-7", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "sync_id", "status"}).
			AddRow(int64(7), "daily", "sync-7", consts.DELETE))

	got, err := repo.FindBySyncIDAnyStatus(ctx, "sync-7")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(7), got.ID)
	assert.Equal(t, consts.DELETE, got.Status, "软删的行也要读得到")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有这一行时返回 nil,nil（调用方据此排一条墓碑或忽略）。
func TestAutomationRepoFindBySyncIDAnyStatus_GivenMissing_ThenNil(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `automations` WHERE sync_id = \\? AND sync_id != '' ORDER BY `automations`.`id` LIMIT \\?").
		WithArgs("sync-missing", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := repo.FindBySyncIDAnyStatus(ctx, "sync-missing")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 空同步标识不配任何行：客户端还没生成同步标识时交上来的空串不能撞上本地同样空着的那一批。
func TestAutomationRepoFindBySyncIDAnyStatus_GivenEmptySyncID_ThenMatchesNothing(t *testing.T) {
	ctx, mock, repo := setupAutomationRepo(t)
	mock.ExpectQuery("SELECT \\* FROM `automations` WHERE sync_id = \\? AND sync_id != '' ORDER BY `automations`.`id` LIMIT \\?").
		WithArgs("", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := repo.FindBySyncIDAnyStatus(ctx, "")
	require.NoError(t, err)
	assert.Nil(t, got, "空同步标识不能配上没有同步标识的行")
	assert.NoError(t, mock.ExpectationsWereMet())
}
