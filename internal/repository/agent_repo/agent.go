// Package agent_repo 提供 Agent 的持久化访问。
package agent_repo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
)

//go:generate mockgen -source agent.go -destination mock_agent_repo/mock_agent.go

type AgentRepo interface {
	Create(ctx context.Context, a *agent_entity.Agent) error
	// UpdateRow 整行落 Agent，但不写执行设置四列（engineSettingsColumns），那几列只由
	// UpdateEngineSettings 写。
	UpdateRow(ctx context.Context, a *agent_entity.Agent) error
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
	FindByName(ctx context.Context, name string) (*agent_entity.Agent, error)
	FindSystem(ctx context.Context) (*agent_entity.Agent, error)
	List(ctx context.Context) ([]*agent_entity.Agent, error)
	ListByDepartment(ctx context.Context, departmentID int64) ([]*agent_entity.Agent, error)
	ListByParent(ctx context.Context, parentAgentID int64) ([]*agent_entity.Agent, error)
	NextSortOrder(ctx context.Context, departmentID int64) (int, error)
	NextSortOrderByParent(ctx context.Context, parentAgentID int64) (int, error)
	UpdatePlacement(ctx context.Context, id, departmentID, parentAgentID int64, sortOrder int) error
	UpdateAvatar(ctx context.Context, id int64, avatarDataURL string, updatetime int64) error
	SetPinned(ctx context.Context, id int64, pinned bool) error
	SetMemoryEnabled(ctx context.Context, id int64, enabled bool) error
	SetUIEnabled(ctx context.Context, id int64, enabled bool) error
	ReparentChildren(ctx context.Context, fromParentAgentID, toDepartmentID, toParentAgentID int64) error
	ClearLeadOfDepartment(ctx context.Context, agentID int64) error
	Delete(ctx context.Context, id int64) error
	ReorderSiblings(ctx context.Context, departmentID, parentAgentID int64, orderedIDs []int64) error
	// UpdateEngineSettings 只写成员的执行设置：引擎配置引用、「在哪跑」约束、技能授权
	// 及其运行时、模型 / 力度覆盖（+ updatetime）。见 engine.go。
	UpdateEngineSettings(ctx context.Context, a *agent_entity.Agent) error
	// ListByEngineProfile 列出直接引用这份引擎配置的活成员（删除确认要列出受影响者）。
	ListByEngineProfile(ctx context.Context, engineProfileID int64) ([]*agent_entity.Agent, error)
	// ClearEngineProfile 把引用这份配置的成员一律改回跟随部门（配置被删时）。
	ClearEngineProfile(ctx context.Context, engineProfileID int64) error
	// CountByEngineProfiles 统计每份配置被多少个活成员直接引用。
	CountByEngineProfiles(ctx context.Context, engineProfileIDs []int64) (map[int64]int64, error)
}

var defaultAgent AgentRepo

func Agent() AgentRepo             { return defaultAgent }
func RegisterAgent(impl AgentRepo) { defaultAgent = impl }
func NewAgent() AgentRepo          { return &agentRepo{} }

type agentRepo struct{}

// Create 落 Agent 行。
func (r *agentRepo) Create(ctx context.Context, a *agent_entity.Agent) error {
	// 同步标识在行创建时就地生成，未登录期间也照常写入（R1/R12a）。
	a.EnsureSyncID()
	return db.Ctx(ctx).Create(a).Error
}

// UpdateRow 见 AgentRepo 接口注释。还没有标识的行在下一次落库时
// 补齐（JIT），已有标识的行原样保留（R1：终身不变）。
func (r *agentRepo) UpdateRow(ctx context.Context, a *agent_entity.Agent) error {
	a.EnsureSyncID()
	return db.Ctx(ctx).Omit(engineSettingsColumns...).Save(a).Error
}

func (r *agentRepo) Find(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	out := &agent_entity.Agent{}
	err := db.Ctx(ctx).Where("id = ? AND status = ?", id, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *agentRepo) FindByName(ctx context.Context, name string) (*agent_entity.Agent, error) {
	out := &agent_entity.Agent{}
	err := db.Ctx(ctx).Where("name = ? AND status = ?", name, consts.ACTIVE).First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *agentRepo) FindSystem(ctx context.Context) (*agent_entity.Agent, error) {
	out := &agent_entity.Agent{}
	err := db.Ctx(ctx).
		Where("system_badge = ? AND status = ?", agent_entity.SystemBadgeDefault, consts.ACTIVE).
		First(out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *agentRepo) List(ctx context.Context) ([]*agent_entity.Agent, error) {
	var rows []*agent_entity.Agent
	err := db.Ctx(ctx).
		Where("status = ?", consts.ACTIVE).
		Order("department_id ASC, parent_agent_id ASC, sort_order ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return rows, err
	}
	return rows, nil
}

func (r *agentRepo) ListByDepartment(ctx context.Context, departmentID int64) ([]*agent_entity.Agent, error) {
	var rows []*agent_entity.Agent
	err := db.Ctx(ctx).
		Where("department_id = ? AND parent_agent_id = ? AND status = ?", departmentID, int64(0), consts.ACTIVE).
		Order("sort_order ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return rows, err
	}
	return rows, nil
}

func (r *agentRepo) ListByParent(ctx context.Context, parentAgentID int64) ([]*agent_entity.Agent, error) {
	var rows []*agent_entity.Agent
	err := db.Ctx(ctx).
		Where("parent_agent_id = ? AND status = ?", parentAgentID, consts.ACTIVE).
		Order("sort_order ASC, id ASC").
		Find(&rows).Error
	if err != nil {
		return rows, err
	}
	return rows, nil
}

func (r *agentRepo) NextSortOrder(ctx context.Context, departmentID int64) (int, error) {
	var maxOrder int
	err := db.Ctx(ctx).Table("agents").
		Where("department_id = ? AND parent_agent_id = ? AND status = ?", departmentID, int64(0), consts.ACTIVE).
		Select("COALESCE(MAX(sort_order), 0)").Row().Scan(&maxOrder)
	if err != nil {
		return 0, err
	}
	return maxOrder + 1, nil
}

func (r *agentRepo) NextSortOrderByParent(ctx context.Context, parentAgentID int64) (int, error) {
	var maxOrder int
	err := db.Ctx(ctx).Table("agents").
		Where("parent_agent_id = ? AND status = ?", parentAgentID, consts.ACTIVE).
		Select("COALESCE(MAX(sort_order), 0)").Row().Scan(&maxOrder)
	if err != nil {
		return 0, err
	}
	return maxOrder + 1, nil
}

func (r *agentRepo) UpdatePlacement(ctx context.Context, id, departmentID, parentAgentID int64, sortOrder int) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"department_id":   departmentID,
			"parent_agent_id": parentAgentID,
			"sort_order":      sortOrder,
		}).Error
}

func (r *agentRepo) ReorderSiblings(ctx context.Context, departmentID, parentAgentID int64, orderedIDs []int64) error {
	now := time.Now().UnixMilli()
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		for idx, id := range orderedIDs {
			sortOrder := idx + 1
			result := tx.Exec(
				"UPDATE agents SET sort_order = ?, updatetime = ? WHERE id = ? AND department_id = ? AND parent_agent_id = ? AND status = ?",
				sortOrder, now, id, departmentID, parentAgentID, consts.ACTIVE,
			)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return fmt.Errorf("agent reorder affected %d rows for id %d", result.RowsAffected, id)
			}
		}
		return nil
	})
}

func (r *agentRepo) UpdateAvatar(ctx context.Context, id int64, avatarDataURL string, updatetime int64) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"avatar_data_url": avatarDataURL,
			"updatetime":      updatetime,
		}).Error
}

func (r *agentRepo) SetPinned(ctx context.Context, id int64, pinned bool) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Update("pinned", pinned).Error
}

func (r *agentRepo) SetMemoryEnabled(ctx context.Context, id int64, enabled bool) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"memory_enabled": enabled,
			"updatetime":     time.Now().UnixMilli(),
		}).Error
}

func (r *agentRepo) SetUIEnabled(ctx context.Context, id int64, enabled bool) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"ui_enabled": enabled,
			"updatetime": time.Now().UnixMilli(),
		}).Error
}

func (r *agentRepo) ReparentChildren(ctx context.Context, fromParentAgentID, toDepartmentID, toParentAgentID int64) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("parent_agent_id = ? AND status = ?", fromParentAgentID, consts.ACTIVE).
		Updates(map[string]any{
			"department_id":   toDepartmentID,
			"parent_agent_id": toParentAgentID,
		}).Error
}

func (r *agentRepo) ClearLeadOfDepartment(ctx context.Context, agentID int64) error {
	return db.Ctx(ctx).Table("departments").
		Where("lead_agent_id = ?", agentID).
		Update("lead_agent_id", 0).Error
}

func (r *agentRepo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&agent_entity.Agent{}).
		Where("id = ?", id).
		Update("status", consts.DELETE).Error
}
