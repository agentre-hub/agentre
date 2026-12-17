// Package department_svc 部门相关业务服务。
package department_svc

import (
	"context"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/treecycle"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

const (
	StrategyReparent = "reparent"
	StrategyCascade  = "cascade"
)

// DepartmentSvc 部门应用服务。
type DepartmentSvc interface {
	Load(ctx context.Context, req *LoadOrgRequest) (*LoadOrgResponse, error)
	Create(ctx context.Context, req *CreateDepartmentRequest) (*CreateDepartmentResponse, error)
	Update(ctx context.Context, req *UpdateDepartmentRequest) (*UpdateDepartmentResponse, error)
	Move(ctx context.Context, req *MoveDepartmentRequest) (*MoveDepartmentResponse, error)
	Delete(ctx context.Context, req *DeleteDepartmentRequest) (*DeleteDepartmentResponse, error)
	Reorder(ctx context.Context, req *ReorderDepartmentsRequest) error
	// CascadeImpact 统计级联删除 departmentID 会连带删掉的子部门数（不含它自己）与 Agent 数，
	// 与 Delete 的 StrategyCascade 同一口径（审批卡据此报数）。
	CascadeImpact(ctx context.Context, departmentID int64) (departments, agents int, err error)
	// GetDepartmentEngine 部门的成员默认引擎、它跟随时继承到的那份、以及生效的那份。
	GetDepartmentEngine(ctx context.Context, req *GetDepartmentEngineRequest) (*DepartmentEngineView, error)
	// SetDepartmentEngine 设部门的成员默认引擎；0 = 跟随上级（顶层跟随账号默认）。
	SetDepartmentEngine(ctx context.Context, req *SetDepartmentEngineRequest) (*DepartmentEngineView, error)
	// ResolveEngine 按共享规则（dispatch.ResolveEngine）解析一名成员生效的引擎配置及其来源，
	// 都没有时为 nil。只填部门即「跟随」会落到的那份。
	ResolveEngine(ctx context.Context, refs dispatch.MemberRefs[int64]) (*EffectiveEngine, error)
	// ResolveEngineWithInherited 另外给出「跟随」会落到的那份，两份共用读到的数据。
	ResolveEngineWithInherited(ctx context.Context, refs dispatch.MemberRefs[int64]) (effective, inherited *EffectiveEngine, err error)
	// EffectiveEngines 一批成员各自生效的引擎配置（与 ResolveEngine 同一条规则），按成员 id
	// 索引；无处可用的成员不在结果里。读取次数与成员数无关。
	EffectiveEngines(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*engine_profile_entity.EngineProfile, error)
	// MemberModels 一批成员的覆盖落到各自生效配置（profiles，EffectiveEngines 的结果）之后这一层
	// 实际跑的值，与这一轮同一口径：模型覆盖指向的固定模型已停用 / 删除 / 不再属于所选供应商时，
	// 模型回落到引擎配置、ModelTargetUnavailable 为 true（dispatch.MemberModel.WithUnavailableModelTarget）。
	// 没有生效配置的成员不在结果里。目录读取次数与成员数无关。
	MemberModels(ctx context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile) (map[int64]dispatch.MemberModel, error)
}

type departmentSvc struct {
	now func() int64

	// 非属主仓储的窄端口(ISP,决策 5):本包只调这几个方法,不该整包依赖
	// agent_repo.AgentRepo / llm_provider_repo.LLMProviderRepo 等胖接口。
	agents         AgentPort
	engineProfiles EngineProfilePort
	llmProviders   LLMProviderPort
	tx             TxRunner
}

var defaultDepartment DepartmentSvc = &departmentSvc{
	now:            func() int64 { return time.Now().UnixMilli() },
	agents:         agentRepoDelegate{},
	engineProfiles: engineProfileRepoDelegate{},
	llmProviders:   llmProviderRepoDelegate{},
	tx:             dbTxRunner{},
}

// Department 取默认服务单例。
func Department() DepartmentSvc { return defaultDepartment }

// Load 一次性聚合部门 + Agent + 各成员生效的引擎配置，给前端首屏使用。
func (s *departmentSvc) Load(ctx context.Context, _ *LoadOrgRequest) (*LoadOrgResponse, error) {
	depts, err := department_repo.Department().List(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := s.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := s.engineProfiles.List(ctx)
	if err != nil {
		return nil, err
	}

	deptByID := make(map[int64]*department_entity.Department)
	for _, d := range depts {
		deptByID[d.ID] = d
	}
	engines := newOrgEngines(profiles, depts)
	agentByID := make(map[int64]*agent_entity.Agent)
	directAgents := make(map[int64]int)
	for _, a := range agents {
		agentByID[a.ID] = a
		if a.ParentAgentID == 0 {
			directAgents[a.DepartmentID]++
		}
	}
	subdepts := make(map[int64]int)
	for _, d := range depts {
		if d.ParentID != d.ID {
			subdepts[d.ParentID]++
		}
	}
	// 成员数按「归属部门」累加：每个 Agent 至多归属一个部门（见 agentHomes），一个部门
	// 的成员数是它与全部可达子部门里的 Agent 数。部门成环时也各自算得出，同一项统计里
	// 每个部门、每个 Agent 只算一次。
	agentsByHome := make(map[int64]int, len(depts))
	for _, departmentID := range agentHomes(agents) {
		agentsByHome[departmentID]++
	}
	children := childDepartments(depts)
	memberCount := make(map[int64]int, len(depts))
	for _, d := range depts {
		total := 0
		for _, id := range descendants(children, d.ID) {
			total += agentsByHome[id]
		}
		memberCount[d.ID] = total
	}

	resp := &LoadOrgResponse{
		Departments: make([]*DepartmentItem, 0, len(depts)),
		Agents:      make([]*AgentItem, 0, len(agents)),
	}
	for _, d := range depts {
		lead := agentByID[d.LeadAgentID]
		resp.Departments = append(resp.Departments, toDepartmentItem(
			d, lead,
			directAgents[d.ID], subdepts[d.ID], memberCount[d.ID],
		))
	}
	effective := make(map[int64]*EffectiveEngine, len(agents))
	effectiveProfiles := make(map[int64]*engine_profile_entity.EngineProfile, len(agents))
	for _, a := range agents {
		if eff := engines.member(a); eff != nil {
			effective[a.ID], effectiveProfiles[a.ID] = eff, eff.Profile
		}
	}
	models, catalog, err := s.memberModels(ctx, agents, effectiveProfiles, true)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		item := &AgentItem{
			ID:            a.ID,
			SyncID:        a.SyncID,
			Name:          a.Name,
			Description:   a.Description,
			AvatarColor:   a.AvatarColor,
			AvatarIcon:    a.AvatarIcon,
			AvatarDataURL: a.AvatarDataURL,
			SystemBadge:   a.SystemBadge,
			DepartmentID:  a.DepartmentID,
			ParentAgentID: a.ParentAgentID,
			SortOrder:     a.SortOrder,
			Pinned:        a.Pinned,
			UIEnabled:     a.UIEnabled,
			Prompt:        a.GetPrompt(),
			Tools:         toAgentToolDTO(a.GetTools()),
			Createtime:    a.Createtime,
			Updatetime:    a.Updatetime,

			EngineProfileID: a.EngineProfileID,
			EffectiveEngine: effective[a.ID].View(),
			ModelOverride:   catalog.overrideView(a, models[a.ID]),
		}
		if d := deptByID[a.DepartmentID]; d != nil {
			item.DepartmentName = d.Name
		}
		if p := agentByID[a.ParentAgentID]; p != nil {
			item.ParentAgentName = p.Name
		}
		resp.Agents = append(resp.Agents, item)
	}
	resp.AvailableTools = agenttool.Keys()
	return resp, nil
}

func toAgentToolDTO(items []agent_entity.AgentToolItem) []AgentToolDTO {
	out := make([]AgentToolDTO, 0, len(items))
	for _, t := range items {
		out = append(out, AgentToolDTO{Key: t.Key, Enabled: t.Enabled})
	}
	return out
}

// Create 新建部门。
func (s *departmentSvc) Create(ctx context.Context, req *CreateDepartmentRequest) (*CreateDepartmentResponse, error) {
	now := s.now()
	d := &department_entity.Department{
		Name:        strings.TrimSpace(req.Name),
		Description: strings.TrimSpace(req.Description),
		Icon:        strings.TrimSpace(req.Icon),
		AccentColor: strings.TrimSpace(req.AccentColor),
		ParentID:    req.ParentID,
		Status:      consts.ACTIVE,
		Createtime:  now,
		Updatetime:  now,
	}
	if err := d.Check(ctx); err != nil {
		return nil, err
	}
	if d.ParentID > 0 {
		parent, err := department_repo.Department().Find(ctx, d.ParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, i18n.NewError(ctx, code.DepartmentParentNotFound)
		}
		if !parent.IsActive() {
			return nil, i18n.NewError(ctx, code.DepartmentParentInactive)
		}
	}
	dup, err := department_repo.Department().FindByName(ctx, d.Name, d.ParentID)
	if err != nil {
		return nil, err
	}
	if dup != nil {
		return nil, i18n.NewError(ctx, code.DepartmentNameDuplicated)
	}
	next, err := department_repo.Department().NextSortOrder(ctx, d.ParentID)
	if err != nil {
		return nil, err
	}
	d.SortOrder = next
	if err := department_repo.Department().Create(ctx, d); err != nil {
		return nil, err
	}
	sync_svc.NotifyCreate(ctx, syncwire.KindDepartment, d.ID, d.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindDepartment)
	return &CreateDepartmentResponse{Item: toDepartmentItem(d, nil, 0, 0, 0)}, nil
}

// Update 更新部门基本信息（不含 parent_id，那走 Move）。
func (s *departmentSvc) Update(ctx context.Context, req *UpdateDepartmentRequest) (*UpdateDepartmentResponse, error) {
	existing, err := department_repo.Department().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.DepartmentNotFound)
	}
	newName := strings.TrimSpace(req.Name)
	if newName != existing.Name {
		dup, err := department_repo.Department().FindByName(ctx, newName, existing.ParentID)
		if err != nil {
			return nil, err
		}
		if dup != nil && dup.ID != existing.ID {
			return nil, i18n.NewError(ctx, code.DepartmentNameDuplicated)
		}
	}
	existing.Name = newName
	existing.Description = strings.TrimSpace(req.Description)
	existing.Icon = strings.TrimSpace(req.Icon)
	existing.AccentColor = strings.TrimSpace(req.AccentColor)
	existing.LeadAgentID = req.LeadAgentID
	existing.Updatetime = s.now()
	if err := existing.Check(ctx); err != nil {
		return nil, err
	}
	if existing.LeadAgentID > 0 {
		lead, err := s.agents.Find(ctx, existing.LeadAgentID)
		if err != nil {
			return nil, err
		}
		if lead == nil || lead.DepartmentID != existing.ID {
			return nil, i18n.NewError(ctx, code.DepartmentLeadNotInDepartment)
		}
	}
	if err := department_repo.Department().Update(ctx, existing); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindDepartment, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindDepartment)
	return &UpdateDepartmentResponse{Item: toDepartmentItem(existing, nil, 0, 0, 0)}, nil
}

// Move 改父部门 + 同级排序，含环检测。
func (s *departmentSvc) Move(ctx context.Context, req *MoveDepartmentRequest) (*MoveDepartmentResponse, error) {
	existing, err := department_repo.Department().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.DepartmentNotFound)
	}
	if req.NewParentID > 0 {
		parent, err := department_repo.Department().Find(ctx, req.NewParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, i18n.NewError(ctx, code.DepartmentParentNotFound)
		}
		if !parent.IsActive() {
			return nil, i18n.NewError(ctx, code.DepartmentParentInactive)
		}
		all, err := department_repo.Department().List(ctx)
		if err != nil {
			return nil, err
		}
		if hasCycle(all, req.NewParentID, existing.ID) {
			return nil, i18n.NewError(ctx, code.DepartmentCircularReference)
		}
	}
	sortOrder := req.NewSortOrder
	if sortOrder <= 0 {
		next, err := department_repo.Department().NextSortOrder(ctx, req.NewParentID)
		if err != nil {
			return nil, err
		}
		sortOrder = next
	}
	existing.ParentID = req.NewParentID
	existing.SortOrder = sortOrder
	existing.Updatetime = s.now()
	if err := department_repo.Department().Update(ctx, existing); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindDepartment, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindDepartment)
	return &MoveDepartmentResponse{Item: toDepartmentItem(existing, nil, 0, 0, 0)}, nil
}

// Reorder 同级密集重排：orderedIds 必须是该父级下的完整集合。
func (s *departmentSvc) Reorder(ctx context.Context, req *ReorderDepartmentsRequest) error {
	if req == nil || req.ParentID < 0 || len(req.OrderedIDs) == 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	siblings, err := department_repo.Department().ListByParent(ctx, req.ParentID)
	if err != nil {
		return err
	}
	if len(siblings) != len(req.OrderedIDs) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	allowed := make(map[int64]struct{}, len(siblings))
	for _, d := range siblings {
		allowed[d.ID] = struct{}{}
	}
	seen := make(map[int64]struct{}, len(req.OrderedIDs))
	for _, id := range req.OrderedIDs {
		if id <= 0 {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if _, ok := allowed[id]; !ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if _, ok := seen[id]; ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		seen[id] = struct{}{}
	}
	if err := department_repo.Department().ReorderSiblings(ctx, req.ParentID, req.OrderedIDs); err != nil {
		return err
	}
	for _, sibling := range siblings {
		sync_svc.NotifyUpdate(ctx, syncwire.KindDepartment, sibling.ID, sibling.SyncMeta)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindDepartment)
	return nil
}

// Delete 软删部门，支持 reparent / cascade。
func (s *departmentSvc) Delete(ctx context.Context, req *DeleteDepartmentRequest) (*DeleteDepartmentResponse, error) {
	existing, err := department_repo.Department().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.DepartmentNotFound)
	}
	strategy := req.Strategy
	if strategy == "" {
		strategy = StrategyReparent
	}
	var (
		movedAgents   []*agent_entity.Agent
		deletedAgents []*agent_entity.Agent
		deletedDepts  []*department_entity.Department
		// memoryOwners 随这次删除一并消失的归属；它们名下的记忆在同一个事务里删。
		memoryOwners     []memory_entity.Owner
		memoryTombstones []sync_svc.LocalChange
	)
	err = s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		switch strategy {
		case StrategyReparent:
			if err := department_repo.Department().ReparentChildren(txCtx, existing.ID, existing.ParentID); err != nil {
				return err
			}
			agents, err := s.agents.ListByDepartment(txCtx, existing.ID)
			if err != nil {
				return err
			}
			var rootAgentID int64
			if existing.ParentID == 0 && len(agents) > 0 {
				rootAgent, err := s.agents.FindSystem(txCtx)
				if err != nil {
					return err
				}
				if rootAgent == nil {
					return i18n.NewError(ctx, code.AgentParentNotFound)
				}
				rootAgentID = rootAgent.ID
			}
			for _, a := range agents {
				if existing.ParentID == 0 {
					if err := s.agents.UpdatePlacement(txCtx, a.ID, 0, rootAgentID, a.SortOrder); err != nil {
						return err
					}
					continue
				}
				if err := s.agents.UpdatePlacement(txCtx, a.ID, existing.ParentID, 0, a.SortOrder); err != nil {
					return err
				}
			}
			movedAgents = agents
		case StrategyCascade:
			all, err := department_repo.Department().List(txCtx)
			if err != nil {
				return err
			}
			subtree := collectSubtree(all, existing.ID)
			allAgents, err := s.agents.List(txCtx)
			if err != nil {
				return err
			}
			inSubtree := collectAgentsInDepartments(allAgents, subtree)
			byID := make(map[int64]*agent_entity.Agent, len(allAgents))
			for _, a := range allAgents {
				byID[a.ID] = a
			}
			for _, agentID := range inSubtree {
				if err := s.agents.Delete(txCtx, agentID); err != nil {
					return err
				}
				if a := byID[agentID]; a != nil {
					deletedAgents = append(deletedAgents, a)
				}
				memoryOwners = append(memoryOwners, memory_entity.Owner{Kind: memory_entity.OwnerAgent, ID: agentID})
			}
			deptByID := make(map[int64]*department_entity.Department, len(all))
			for _, d := range all {
				deptByID[d.ID] = d
			}
			for _, id := range subtree {
				if err := department_repo.Department().Delete(txCtx, id); err != nil {
					return err
				}
				if d := deptByID[id]; d != nil {
					deletedDepts = append(deletedDepts, d)
				}
				memoryOwners = append(memoryOwners, memory_entity.Owner{Kind: memory_entity.OwnerDepartment, ID: id})
			}
			memoryTombstones, err = memory_svc.DeleteOwned(txCtx, memoryOwners...)
			return err
		default:
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		var err error
		memoryTombstones, err = memory_svc.DeleteOwned(txCtx, memory_entity.Owner{Kind: memory_entity.OwnerDepartment, ID: existing.ID})
		if err != nil {
			return err
		}
		return department_repo.Department().Delete(txCtx, existing.ID)
	})
	if err != nil {
		return nil, err
	}
	// 记忆是硬删，墓碑凭删前读到的元数据，提交成功之后才发。
	for _, ch := range memoryTombstones {
		sync_svc.Notify(ctx, ch)
	}
	for _, a := range movedAgents {
		sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, a.ID, a.SyncMeta)
	}
	for _, a := range deletedAgents {
		sync_svc.NotifyDelete(ctx, syncwire.KindAgent, a.ID, a.SyncMeta)
	}
	for _, d := range deletedDepts {
		sync_svc.NotifyDelete(ctx, syncwire.KindDepartment, d.ID, d.SyncMeta)
	}
	if !containsDepartment(deletedDepts, existing.ID) {
		sync_svc.NotifyDelete(ctx, syncwire.KindDepartment, existing.ID, existing.SyncMeta)
	}
	// 一次删除只刷一次界面：订阅方按次重拉，不能按搬走 / 删掉的条数刷 N 遍。
	kinds := []string{syncwire.KindDepartment}
	if len(movedAgents) > 0 || len(deletedAgents) > 0 {
		kinds = append(kinds, syncwire.KindAgent)
	}
	sync_svc.NotifyConfigChanged(kinds...)
	return &DeleteDepartmentResponse{}, nil
}

func (s *departmentSvc) CascadeImpact(ctx context.Context, departmentID int64) (int, int, error) {
	all, err := department_repo.Department().List(ctx)
	if err != nil {
		return 0, 0, err
	}
	allAgents, err := s.agents.List(ctx)
	if err != nil {
		return 0, 0, err
	}
	subtree := collectSubtree(all, departmentID)
	return len(subtree) - 1, len(collectAgentsInDepartments(allAgents, subtree)), nil
}

// hasCycle 从 startParentID 沿 parent 链向上爬，若命中 selfID 则形成环。
// 现有数据里已经有环、而环不经过 selfID 时，爬到重复的部门就停（不会再走回自己）。
func hasCycle(all []*department_entity.Department, startParentID, selfID int64) bool {
	return treecycle.Has(all, func(d *department_entity.Department) int64 { return d.ID },
		func(d *department_entity.Department) int64 { return d.ParentID }, startParentID, selfID)
}

// childDepartments 按上级分组，父链成环时也不会漏掉任何一条。
func childDepartments(all []*department_entity.Department) map[int64][]int64 {
	children := make(map[int64][]int64, len(all))
	for _, d := range all {
		children[d.ParentID] = append(children[d.ParentID], d.ID)
	}
	return children
}

// descendants 返回 rootID 自身 + 它的全部可达后代，每个只出现一次（父链成环也会结束）。
// 部门与 Agent 的上下级都用它。
func descendants(children map[int64][]int64, rootID int64) []int64 {
	seen := make(map[int64]struct{})
	out := make([]int64, 0, 8)
	var walk func(id int64)
	walk = func(id int64) {
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
		for _, child := range children[id] {
			walk(child)
		}
	}
	walk(rootID)
	return out
}

// collectSubtree 收集 rootID 自身 + 全部可达后代 ID（深度优先，每个一次）。
func collectSubtree(all []*department_entity.Department, rootID int64) []int64 {
	return descendants(childDepartments(all), rootID)
}

// agentHomes 给出每个 Agent 归属的部门：顶层 Agent（没有上级）归属自己的部门，下属跟着
// 它。上级链成环、或上级已不在的走不到顶层，不归属任何部门——不计入成员数，也不随任何
// 部门级联删除。统计、删除与删除前的报数都用这一份。
func agentHomes(agents []*agent_entity.Agent) map[int64]int64 {
	children := make(map[int64][]int64)
	for _, a := range agents {
		children[a.ParentAgentID] = append(children[a.ParentAgentID], a.ID)
	}
	home := make(map[int64]int64, len(agents))
	for _, a := range agents {
		if a.ParentAgentID != 0 {
			continue
		}
		for _, id := range descendants(children, a.ID) {
			home[id] = a.DepartmentID
		}
	}
	return home
}

func collectAgentsInDepartments(all []*agent_entity.Agent, departmentIDs []int64) []int64 {
	inScopeDepartment := make(map[int64]struct{}, len(departmentIDs))
	for _, id := range departmentIDs {
		inScopeDepartment[id] = struct{}{}
	}
	home := agentHomes(all)
	out := make([]int64, 0, len(all))
	for _, a := range all {
		if departmentID, ok := home[a.ID]; ok {
			if _, in := inScopeDepartment[departmentID]; in {
				out = append(out, a.ID)
			}
		}
	}
	return out
}

// toDepartmentItem 把 entity + lead 摘要 + 计数打平成 DTO。
func toDepartmentItem(
	d *department_entity.Department,
	lead *agent_entity.Agent,
	directAgentCount, subdepartmentCount, memberCount int,
) *DepartmentItem {
	item := &DepartmentItem{
		ID:                 d.ID,
		Name:               d.Name,
		Description:        d.Description,
		Icon:               d.Icon,
		AccentColor:        d.AccentColor,
		ParentID:           d.ParentID,
		LeadAgentID:        d.LeadAgentID,
		SortOrder:          d.SortOrder,
		DirectAgentCount:   directAgentCount,
		SubdepartmentCount: subdepartmentCount,
		MemberCount:        memberCount,
		Createtime:         d.Createtime,
		Updatetime:         d.Updatetime,

		DefaultEngineProfileID: d.DefaultEngineProfileID,
	}
	if lead != nil {
		item.LeadAgentName = lead.Name
	}
	return item
}

// containsDepartment 报告某个部门是否已经在列表里（级联删除时它自己也在 subtree 中，
// 避免同一行入两次队）。
func containsDepartment(rows []*department_entity.Department, id int64) bool {
	for _, row := range rows {
		if row != nil && row.ID == id {
			return true
		}
	}
	return false
}
