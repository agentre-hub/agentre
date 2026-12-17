// Package automation_repo 提供自动化定义、运行记录与去重记录的持久化访问。
package automation_repo

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
)

//go:generate mockgen -source automation.go -destination mock_automation_repo/mock_automation.go

// AutomationRepo 自动化定义的仓储接口。
type AutomationRepo interface {
	Create(ctx context.Context, a *automation_entity.Automation) error
	Update(ctx context.Context, a *automation_entity.Automation) error
	Find(ctx context.Context, id int64) (*automation_entity.Automation, error)
	FindByName(ctx context.Context, name string) (*automation_entity.Automation, error)
	// FindBySyncID 供同步适配器把载荷里的同步标识解析成本地行。
	FindBySyncID(ctx context.Context, syncID string) (*automation_entity.Automation, error)
	// FindBySyncIDAnyStatus 与 FindBySyncID 相同，但不按软删状态过滤：删除之后那一行还在，
	// 删除通知要按它记着的同步元数据排一条墓碑。
	FindBySyncIDAnyStatus(ctx context.Context, syncID string) (*automation_entity.Automation, error)
	List(ctx context.Context) ([]*automation_entity.Automation, error)
	// ListDue 返回到点的自动化：启用、开着定时、next_run_at 落在 (0, now]。
	ListDue(ctx context.Context, now int64) ([]*automation_entity.Automation, error)
	// UpdateNextRunAt 只写下次运行时间：定义的变更（启用 / 定时 / 时区 / 执行设备）
	// 引起重算时用它，不碰 state 与上次检查时间。
	UpdateNextRunAt(ctx context.Context, id int64, nextRunAt int64) error
	// UpdateRuntimeState 只写运行期三列（下次 / 上次检查时间与数据源 state），
	// 不碰用户编辑的列，也不推 updatetime —— state 与这两个时间不参与同步。
	UpdateRuntimeState(ctx context.Context, id int64, nextRunAt, lastCheckedAt int64, stateJSON string) error
	// TouchLastChecked 只写上次检查时间：没有新条目时不该动 state，也不该碰下次运行时间。
	TouchLastChecked(ctx context.Context, id int64, lastCheckedAt int64) error
	// UpdateSourceState 写数据源 state 与上次检查时间（派发成功之后），不碰下次运行时间。
	UpdateSourceState(ctx context.Context, id int64, lastCheckedAt int64, stateJSON string) error
	Delete(ctx context.Context, id int64) error
}

// AutomationRunRepo 运行记录的仓储接口。运行记录只由执行设备产生，不参与同步。
type AutomationRunRepo interface {
	Create(ctx context.Context, r *automation_entity.AutomationRun) error
	// Update 写运行状态与结果列并推进 revision；LastReportedRevision 只由
	// MarkReported 推进。
	Update(ctx context.Context, r *automation_entity.AutomationRun) error
	Find(ctx context.Context, id int64) (*automation_entity.AutomationRun, error)
	ListByAutomation(ctx context.Context, automationID int64, limit int) ([]*automation_entity.AutomationRun, error)
	// LatestByAutomationIDs 一次取回这批自动化各自最近一条运行记录（fired_at 最大，
	// 同一时刻取 id 大的）：列表页展示「上次运行」不能为每条自动化各查一次。
	LatestByAutomationIDs(ctx context.Context, automationIDs []int64) (map[int64]*automation_entity.AutomationRun, error)
	// ListUnfinished 返回排队中 / 运行中 / 等你处理的记录，供启动恢复与状态跟踪。
	ListUnfinished(ctx context.Context) ([]*automation_entity.AutomationRun, error)
	// ListNeedingReport 返回**当前账号**的、自动化仍存活且已同步的、revision >
	// last_reported_revision 的记录（尚未上报 server）。账号过滤在查询里做：先取前 N 行再
	// 在 Go 里过滤，会让不属于当前账号的行永远占住这个窗口，上报彻底饿死。
	ListNeedingReport(ctx context.Context, accountID int64, limit int) ([]*automation_entity.AutomationRun, error)
	// MarkReported 把上报游标推进到 revision；若这期间 revision 又变了，这一次更新
	// 不命中（影响 0 行），下一次仍会重发。
	MarkReported(ctx context.Context, id, revision int64) error
}

// AutomationSeenKeyRepo 数据源条目去重记录的仓储接口。
type AutomationSeenKeyRepo interface {
	// ExistingKeys 返回这批 dedupeKey 里已经交给过 Agent 的那些。
	ExistingKeys(ctx context.Context, automationID int64, keys []string) (map[string]struct{}, error)
	// InsertIgnore 批量写入；撞上 (automation_id, dedupe_key) 唯一索引的行静默跳过。
	InsertIgnore(ctx context.Context, automationID int64, keys []string) error
}

var (
	defaultAutomation AutomationRepo
	defaultRun        AutomationRunRepo
	defaultSeenKey    AutomationSeenKeyRepo
)

func Automation() AutomationRepo               { return defaultAutomation }
func AutomationRun() AutomationRunRepo         { return defaultRun }
func AutomationSeenKey() AutomationSeenKeyRepo { return defaultSeenKey }

func RegisterAutomation(impl AutomationRepo)               { defaultAutomation = impl }
func RegisterAutomationRun(impl AutomationRunRepo)         { defaultRun = impl }
func RegisterAutomationSeenKey(impl AutomationSeenKeyRepo) { defaultSeenKey = impl }

func NewAutomation() AutomationRepo               { return &automationRepo{} }
func NewAutomationRun() AutomationRunRepo         { return &automationRunRepo{} }
func NewAutomationSeenKey() AutomationSeenKeyRepo { return &automationSeenKeyRepo{} }

type automationRepo struct{}
type automationRunRepo struct{}
type automationSeenKeyRepo struct{}

func (r *automationRepo) Create(ctx context.Context, a *automation_entity.Automation) error {
	now := time.Now().UnixMilli()
	if a.Createtime == 0 {
		a.Createtime = now
	}
	a.Updatetime = now
	// 同步标识在行创建时就地生成，未登录期间也照常写入（R1/R12a）。
	a.EnsureSyncID()
	return db.Ctx(ctx).Create(a).Error
}

func (r *automationRepo) Update(ctx context.Context, a *automation_entity.Automation) error {
	a.Updatetime = time.Now().UnixMilli()
	// 还没有标识的行在下一次落库时补齐（JIT），已有标识原样保留（R1）。
	a.EnsureSyncID()
	// 运行期列（next_run_at / last_checked_at / state_json）只由 UpdateRuntimeState
	// 写：整行回写一份读得早的实体或同步下行出来的实体会把调度状态拍回旧值。
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ? AND status = ?", a.ID, consts.ACTIVE).
		Updates(map[string]any{
			"name":                         a.Name,
			"enabled":                      a.Enabled,
			"execution_device_fingerprint": a.ExecutionDeviceFingerprint,
			"schedule_enabled":             a.ScheduleEnabled,
			"schedule_cron":                a.ScheduleCron,
			"schedule_timezone":            a.ScheduleTimezone,
			"webhook_enabled":              a.WebhookEnabled,
			"source_enabled":               a.SourceEnabled,
			"source_interpreter":           a.SourceInterpreter,
			"source_interpreter_path":      a.SourceInterpreterPath,
			"source_script":                a.SourceScript,
			"source_env_json":              a.SourceEnvJSON,
			"project_id":                   a.ProjectID,
			"agent_id":                     a.AgentID,
			"engine_profile_id":            a.EngineProfileID,
			"llm_provider_key":             a.LLMProviderKey,
			"llm_model_key":                a.LLMModelKey,
			"session_device_fingerprint":   a.SessionDeviceFingerprint,
			"permission_mode":              a.PermissionMode,
			"prompt":                       a.Prompt,
			"sync_id":                      a.SyncID,
			"updatetime":                   a.Updatetime,
		}).Error
}

func (r *automationRepo) Find(ctx context.Context, id int64) (*automation_entity.Automation, error) {
	out := &automation_entity.Automation{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *automationRepo) FindByName(ctx context.Context, name string) (*automation_entity.Automation, error) {
	out := &automation_entity.Automation{}
	err := db.Ctx(ctx).Where("name = ? AND status = ?", name, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *automationRepo) FindBySyncID(ctx context.Context, syncID string) (*automation_entity.Automation, error) {
	out := &automation_entity.Automation{}
	err := db.Ctx(ctx).Where("sync_id = ? AND status = ?", syncID, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *automationRepo) FindBySyncIDAnyStatus(ctx context.Context, syncID string) (*automation_entity.Automation, error) {
	out := &automation_entity.Automation{}
	err := db.Ctx(ctx).Where("sync_id = ? AND sync_id != ''", syncID).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *automationRepo) List(ctx context.Context) ([]*automation_entity.Automation, error) {
	var rows []*automation_entity.Automation
	if err := db.Ctx(ctx).Where("status = ?", consts.ACTIVE).Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *automationRepo) ListDue(ctx context.Context, now int64) ([]*automation_entity.Automation, error) {
	var rows []*automation_entity.Automation
	if err := db.Ctx(ctx).
		Where("schedule_enabled = ?", 1).
		Where("enabled = ?", 1).
		Where("next_run_at > ?", 0).
		Where("next_run_at <= ?", now).
		Where("status = ?", consts.ACTIVE).
		Order("next_run_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *automationRepo) UpdateNextRunAt(ctx context.Context, id int64, nextRunAt int64) error {
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ?", id).
		Update("next_run_at", nextRunAt).Error
}

func (r *automationRepo) UpdateRuntimeState(ctx context.Context, id int64, nextRunAt, lastCheckedAt int64, stateJSON string) error {
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"next_run_at":     nextRunAt,
			"last_checked_at": lastCheckedAt,
			"state_json":      stateJSON,
		}).Error
}

func (r *automationRepo) TouchLastChecked(ctx context.Context, id int64, lastCheckedAt int64) error {
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ?", id).
		Update("last_checked_at", lastCheckedAt).Error
}

func (r *automationRepo) UpdateSourceState(ctx context.Context, id int64, lastCheckedAt int64, stateJSON string) error {
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"last_checked_at": lastCheckedAt,
			"state_json":      stateJSON,
		}).Error
}

func (r *automationRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&automation_entity.Automation{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status":     consts.DELETE,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func (r *automationRunRepo) Create(ctx context.Context, run *automation_entity.AutomationRun) error {
	now := time.Now().UnixMilli()
	if run.Createtime == 0 {
		run.Createtime = now
	}
	run.Updatetime = now
	if run.RunUID == "" {
		run.RunUID = automation_entity.NewRunUID()
	}
	if run.Revision == 0 {
		run.Revision = 1
	}
	return db.Ctx(ctx).Create(run).Error
}

func (r *automationRunRepo) Update(ctx context.Context, run *automation_entity.AutomationRun) error {
	run.Updatetime = time.Now().UnixMilli()
	// 一次变化推进一版：上报层按 revision > last_reported_revision 判断是否还要发。
	run.Revision++
	return db.Ctx(ctx).Model(&automation_entity.AutomationRun{}).
		Where("id = ? AND status = ?", run.ID, consts.ACTIVE).
		Updates(map[string]any{
			"conversation_id":            run.ConversationID,
			"duration_ms":                run.DurationMs,
			"fired_at":                   run.FiredAt,
			"finished_at":                run.FinishedAt,
			"item_count":                 run.ItemCount,
			"items_json":                 run.ItemsJSON,
			"pending_events_json":        run.PendingEventsJSON,
			"prompt":                     run.Prompt,
			"reason":                     run.Reason,
			"revision":                   run.Revision,
			"run_status":                 run.RunStatus,
			"session_device_fingerprint": run.SessionDeviceFingerprint,
			"session_device_name":        run.SessionDeviceName,
			"session_id":                 run.SessionID,
			"session_title":              run.SessionTitle,
			"started_at":                 run.StartedAt,
			"trigger_source":             run.TriggerSource,
			"updatetime":                 run.Updatetime,
		}).Error
}

// runVisible 是「运行记录跟随自动化可见性」的 JOIN：自动化被软删后它的运行记录也
// 不再出现在任何读路径里，但行与会话本身保留。
func runVisible(ctx context.Context) *gorm.DB {
	return db.Ctx(ctx).Table("automation_runs").
		Select("automation_runs.*").
		Joins("JOIN automations ON automations.id = automation_runs.automation_id").
		Where("automation_runs.status = ?", consts.ACTIVE).
		Where("automations.status = ?", consts.ACTIVE)
}

func (r *automationRunRepo) Find(ctx context.Context, id int64) (*automation_entity.AutomationRun, error) {
	out := &automation_entity.AutomationRun{}
	err := runVisible(ctx).Where("automation_runs.id = ?", id).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *automationRunRepo) ListByAutomation(ctx context.Context, automationID int64, limit int) ([]*automation_entity.AutomationRun, error) {
	q := runVisible(ctx).
		Where("automation_runs.automation_id = ?", automationID).
		Order("automation_runs.fired_at DESC, automation_runs.id DESC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	var rows []*automation_entity.AutomationRun
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *automationRunRepo) LatestByAutomationIDs(ctx context.Context, automationIDs []int64) (map[int64]*automation_entity.AutomationRun, error) {
	out := make(map[int64]*automation_entity.AutomationRun, len(automationIDs))
	if len(automationIDs) == 0 {
		return out, nil
	}
	// 先用派生表把每条自动化的最大 fired_at 求出来再回连，只取回同刻那几行；
	// 同刻多行在 Go 侧按 id 取最大（排序已经把它摆在前面）。
	var rows []*automation_entity.AutomationRun
	err := db.Ctx(ctx).Table("automation_runs").
		Select("automation_runs.*").
		Joins("JOIN automations ON automations.id = automation_runs.automation_id").
		Joins("JOIN (SELECT automation_id, MAX(fired_at) AS max_fired_at FROM automation_runs"+
			" WHERE status = ? AND automation_id IN ? GROUP BY automation_id) latest_run"+
			" ON latest_run.automation_id = automation_runs.automation_id"+
			" AND latest_run.max_fired_at = automation_runs.fired_at", consts.ACTIVE, automationIDs).
		Where("automation_runs.status = ?", consts.ACTIVE).
		Where("automations.status = ?", consts.ACTIVE).
		Order("automation_runs.automation_id ASC, automation_runs.id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if _, ok := out[row.AutomationID]; !ok {
			out[row.AutomationID] = row
		}
	}
	return out, nil
}

func (r *automationRunRepo) ListUnfinished(ctx context.Context) ([]*automation_entity.AutomationRun, error) {
	var rows []*automation_entity.AutomationRun
	err := runVisible(ctx).
		Where("automation_runs.run_status IN ?", []string{
			automation_entity.RunStatusQueued,
			automation_entity.RunStatusRunning,
			automation_entity.RunStatusWaiting,
		}).
		Order("automation_runs.id ASC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *automationRunRepo) ListNeedingReport(ctx context.Context, accountID int64, limit int) ([]*automation_entity.AutomationRun, error) {
	if accountID == 0 {
		return nil, nil
	}
	var rows []*automation_entity.AutomationRun
	q := db.Ctx(ctx).Table("automation_runs").
		Select("automation_runs.*").
		Joins("JOIN automations ON automations.id = automation_runs.automation_id").
		Where("automation_runs.status = ?", consts.ACTIVE).
		Where("automations.status = ?", consts.ACTIVE).
		Where("automations.sync_account_id = ?", accountID).
		Where("automations.sync_id <> ''").
		Where("automation_runs.revision > automation_runs.last_reported_revision").
		Order("automation_runs.revision ASC, automation_runs.id ASC")
	if limit > 0 {
		q = q.Limit(limit)
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *automationRunRepo) MarkReported(ctx context.Context, id, revision int64) error {
	return db.Ctx(ctx).Model(&automation_entity.AutomationRun{}).
		Where("id = ? AND revision = ?", id, revision).
		Update("last_reported_revision", revision).Error
}

func (r *automationSeenKeyRepo) ExistingKeys(ctx context.Context, automationID int64, keys []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	var found []string
	if err := db.Ctx(ctx).Model(&automation_entity.AutomationSeenKey{}).
		Where("automation_id = ?", automationID).
		Where("dedupe_key IN ?", keys).
		Where("status = ?", consts.ACTIVE).
		Pluck("dedupe_key", &found).Error; err != nil {
		return nil, err
	}
	for _, key := range found {
		out[key] = struct{}{}
	}
	return out, nil
}

func (r *automationSeenKeyRepo) InsertIgnore(ctx context.Context, automationID int64, keys []string) error {
	now := time.Now().UnixMilli()
	rows := make([]*automation_entity.AutomationSeenKey, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		rows = append(rows, &automation_entity.AutomationSeenKey{
			AutomationID: automationID,
			DedupeKey:    key,
			Status:       consts.ACTIVE,
			Createtime:   now,
			Updatetime:   now,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return db.Ctx(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}
