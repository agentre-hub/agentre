package agent_svc

import (
	"context"
	"encoding/base64"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/treecycle"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	// avatarMaxBytes 头像上传字节上限（解码后）。
	avatarMaxBytes = 2 * 1024 * 1024
)

// avatarDataURLPrefixes 允许的 data URL 前缀。
var avatarDataURLPrefixes = []string{
	"data:image/png;base64,",
	"data:image/jpeg;base64,",
	"data:image/webp;base64,",
}

// AgentSvc Agent 应用服务。
type AgentSvc interface {
	Create(ctx context.Context, req *CreateAgentRequest) (*CreateAgentResponse, error)
	Update(ctx context.Context, req *UpdateAgentRequest) (*UpdateAgentResponse, error)
	Move(ctx context.Context, req *MoveAgentRequest) (*MoveAgentResponse, error)
	Delete(ctx context.Context, req *DeleteAgentRequest) (*DeleteAgentResponse, error)
	UploadAvatar(ctx context.Context, req *UploadAvatarRequest) (*UploadAvatarResponse, error)
	DeleteAvatar(ctx context.Context, req *DeleteAvatarRequest) (*DeleteAvatarResponse, error)
	SetPinned(ctx context.Context, req *SetPinnedRequest) (*SetPinnedResponse, error)
	SetMemoryEnabled(ctx context.Context, req *SetMemoryEnabledRequest) (*SetMemoryEnabledResponse, error)
	SetUIEnabled(ctx context.Context, req *SetUIEnabledRequest) (*SetUIEnabledResponse, error)
	Reorder(ctx context.Context, req *ReorderAgentsRequest) error
	// 成员的执行设置（spec 2026-11-25），见 engine.go。
	GetMemberEngine(ctx context.Context, req *GetMemberEngineRequest) (*MemberEngineView, error)
	SetMemberEngine(ctx context.Context, req *SetMemberEngineRequest) (*MemberEngineView, error)
	SetMemberExecConstraint(ctx context.Context, req *SetMemberExecConstraintRequest) (*MemberEngineView, error)
	SetMemberSkillGrants(ctx context.Context, req *SetMemberSkillGrantsRequest) (*MemberEngineView, error)
	// SetMemberModelOverride / SetMemberReasoningEffortOverride 设 / 清成员在引擎配置之上的
	// 模型与力度覆盖（spec 2026-12-10）。
	SetMemberModelOverride(ctx context.Context, req *SetMemberModelOverrideRequest) (*MemberEngineView, error)
	SetMemberReasoningEffortOverride(ctx context.Context, req *SetMemberReasoningEffortOverrideRequest) (*MemberEngineView, error)
	// ListMemberModels 全部成员的模型 / 力度覆盖视图，按成员 id；生效引擎配置一次批量解析，
	// 读库次数与成员数无关。
	ListMemberModels(ctx context.Context) (map[int64]*MemberModelState, error)
	// EffectiveEngine 成员生效的引擎配置实体及来源（Go 侧调用方用）；无处可用时为 nil。
	EffectiveEngine(ctx context.Context, agentID int64) (*department_svc.EffectiveEngine, error)
}

type agentSvc struct {
	now func() int64
	tx  TxRunner
}

var defaultAgent AgentSvc = &agentSvc{now: func() int64 { return time.Now().UnixMilli() }, tx: dbTxRunner{}}

func Agent() AgentSvc { return defaultAgent }

func (s *agentSvc) Create(ctx context.Context, req *CreateAgentRequest) (*CreateAgentResponse, error) {
	now := s.now()
	a := &agent_entity.Agent{
		Name:          strings.TrimSpace(req.Name),
		Description:   strings.TrimSpace(req.Description),
		AvatarColor:   strings.TrimSpace(req.AvatarColor),
		AvatarIcon:    strings.TrimSpace(req.AvatarIcon),
		DepartmentID:  req.DepartmentID,
		ParentAgentID: req.ParentAgentID,
		Status:        consts.ACTIVE,
		MemoryEnabled: true,
		UIEnabled:     true,
		Createtime:    now,
		Updatetime:    now,
	}
	a.SetPrompt(req.Prompt)
	a.SetTools(toolsFromDTO(req.Tools))
	if err := a.Check(ctx); err != nil {
		return nil, err
	}
	if err := s.requireActivePlacement(ctx, a.DepartmentID, a.ParentAgentID, 0); err != nil {
		return nil, err
	}
	dup, err := agent_repo.Agent().FindByName(ctx, a.Name)
	if err != nil {
		return nil, err
	}
	if dup != nil {
		return nil, i18n.NewError(ctx, code.AgentNameDuplicated)
	}
	next, err := s.nextSortOrder(ctx, a.DepartmentID, a.ParentAgentID)
	if err != nil {
		return nil, err
	}
	a.SortOrder = next
	if err := agent_repo.Agent().Create(ctx, a); err != nil {
		return nil, err
	}
	sync_svc.NotifyCreate(ctx, syncwire.KindAgent, a.ID, a.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &CreateAgentResponse{Item: toItem(a)}, nil
}

func (s *agentSvc) Update(ctx context.Context, req *UpdateAgentRequest) (*UpdateAgentResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	newName := strings.TrimSpace(req.Name)
	if newName != existing.Name {
		dup, err := agent_repo.Agent().FindByName(ctx, newName)
		if err != nil {
			return nil, err
		}
		if dup != nil && dup.ID != existing.ID {
			return nil, i18n.NewError(ctx, code.AgentNameDuplicated)
		}
	}
	// 成员只要它（或继承到的）引擎配置存在即可保存（spec 2026-11-25「成员与部门」）。
	eff, err := s.effectiveEngine(ctx, existing)
	if err != nil {
		return nil, err
	}
	if eff == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	existing.Name = newName
	existing.Description = strings.TrimSpace(req.Description)
	existing.AvatarColor = strings.TrimSpace(req.AvatarColor)
	existing.AvatarIcon = strings.TrimSpace(req.AvatarIcon)
	existing.SetPrompt(req.Prompt)
	existing.SetTools(toolsFromDTO(req.Tools))
	if req.UIEnabled != nil {
		existing.UIEnabled = *req.UIEnabled
	}
	existing.Updatetime = s.now()
	if err := existing.Check(ctx); err != nil {
		return nil, err
	}
	if err := agent_repo.Agent().UpdateRow(ctx, existing); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &UpdateAgentResponse{Item: toItem(existing)}, nil
}

func (s *agentSvc) Move(ctx context.Context, req *MoveAgentRequest) (*MoveAgentResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if existing.IsSystem() {
		return nil, i18n.NewError(ctx, code.AgentSystemImmutable)
	}
	if err := s.requireActivePlacement(ctx, req.NewDepartmentID, req.NewParentAgentID, existing.ID); err != nil {
		return nil, err
	}
	sortOrder := req.NewSortOrder
	if sortOrder <= 0 {
		next, err := s.nextSortOrder(ctx, req.NewDepartmentID, req.NewParentAgentID)
		if err != nil {
			return nil, err
		}
		sortOrder = next
	}
	if err := agent_repo.Agent().UpdatePlacement(ctx, existing.ID, req.NewDepartmentID, req.NewParentAgentID, sortOrder); err != nil {
		return nil, err
	}
	existing.DepartmentID = req.NewDepartmentID
	existing.ParentAgentID = req.NewParentAgentID
	existing.SortOrder = sortOrder
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &MoveAgentResponse{Item: toItem(existing)}, nil
}

func (s *agentSvc) Reorder(ctx context.Context, req *ReorderAgentsRequest) error {
	if req == nil || len(req.OrderedIDs) == 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	// 与实体 Check 一致:恰好挂在部门或上级之一。
	if (req.DepartmentID > 0) == (req.ParentAgentID > 0) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	var siblings []*agent_entity.Agent
	var err error
	if req.ParentAgentID > 0 {
		siblings, err = agent_repo.Agent().ListByParent(ctx, req.ParentAgentID)
	} else {
		siblings, err = agent_repo.Agent().ListByDepartment(ctx, req.DepartmentID)
	}
	if err != nil {
		return err
	}
	if len(siblings) != len(req.OrderedIDs) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	allowed := make(map[int64]struct{}, len(siblings))
	for _, a := range siblings {
		allowed[a.ID] = struct{}{}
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
	if err := agent_repo.Agent().ReorderSiblings(ctx, req.DepartmentID, req.ParentAgentID, req.OrderedIDs); err != nil {
		return err
	}
	for _, sibling := range siblings {
		sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, sibling.ID, sibling.SyncMeta)
	}
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return nil
}

func (s *agentSvc) Delete(ctx context.Context, req *DeleteAgentRequest) (*DeleteAgentResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if existing.IsSystem() {
		return nil, i18n.NewError(ctx, code.AgentSystemImmutable)
	}
	var memoryTombstones []sync_svc.LocalChange
	var updatedPlugins []*plugin_entity.Plugin
	err = s.tx.RunInTx(ctx, func(txCtx context.Context) error {
		if err := agent_repo.Agent().ClearLeadOfDepartment(txCtx, existing.ID); err != nil {
			return err
		}
		if err := agent_repo.Agent().ReparentChildren(txCtx, existing.ID, existing.DepartmentID, existing.ParentAgentID); err != nil {
			return err
		}
		// 名下的记忆随它一并删，与 agent 行同一个事务。
		var err error
		memoryTombstones, err = memory_svc.DeleteOwned(txCtx, memory_entity.Owner{Kind: memory_entity.OwnerAgent, ID: existing.ID})
		if err != nil {
			return err
		}
		// 从插件的授权列表与 link.create_agent_sync_ids 中摘除该 Agent，与删除同事务落库。
		updatedPlugins, err = removeAgentFromPlugins(txCtx, existing.SyncID)
		if err != nil {
			return err
		}
		return agent_repo.Agent().Delete(txCtx, existing.ID)
	})
	if err != nil {
		return nil, err
	}
	// 记忆是硬删，墓碑只能凭删前读到的元数据，提交成功之后才发。
	for _, ch := range memoryTombstones {
		sync_svc.Notify(ctx, ch)
	}
	for _, p := range updatedPlugins {
		if !p.LocalOnly {
			sync_svc.NotifyUpdate(ctx, syncwire.KindPlugin, p.ID, p.SyncMeta)
		}
	}
	if len(updatedPlugins) > 0 {
		sync_svc.NotifyConfigChanged(syncwire.KindPlugin)
	}
	// 成员关系随它一并落墓碑，级联在同步层展开（R6）。
	sync_svc.NotifyDelete(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &DeleteAgentResponse{}, nil
}

func (s *agentSvc) UploadAvatar(ctx context.Context, req *UploadAvatarRequest) (*UploadAvatarResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if err := validateAvatarDataURL(ctx, req.DataURL); err != nil {
		return nil, err
	}
	existing.AvatarDataURL = req.DataURL
	existing.Updatetime = s.now()
	if err := agent_repo.Agent().UpdateAvatar(ctx, existing.ID, req.DataURL, existing.Updatetime); err != nil {
		return nil, err
	}
	// R16a：头像正文按内容哈希单独传，但「换了头像」本身是 Agent 行的一次普通修改，
	// 必须照常触发上行 —— 不发这条通知，新头像要等用户碰巧改了别的字段才到对端。
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &UploadAvatarResponse{Item: toItem(existing)}, nil
}

func (s *agentSvc) DeleteAvatar(ctx context.Context, req *DeleteAvatarRequest) (*DeleteAvatarResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	existing.AvatarDataURL = ""
	existing.Updatetime = s.now()
	if err := agent_repo.Agent().UpdateAvatar(ctx, existing.ID, "", existing.Updatetime); err != nil {
		return nil, err
	}
	// 同 UploadAvatar：清掉自定义头像也是一次内容变化（R16a）。
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &DeleteAvatarResponse{Item: toItem(existing)}, nil
}

// SetPinned 切换 Agent 用户置顶。系统 agent 与普通 Agent 同一条路径，不特判：
// 置顶与否完全由 DB 的 pinned 列承载，侧栏读口不按 IsSystem() 浮顶（R: ceo-unpin）。
func (s *agentSvc) SetPinned(ctx context.Context, req *SetPinnedRequest) (*SetPinnedResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if err := agent_repo.Agent().SetPinned(ctx, existing.ID, req.Pinned); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &SetPinnedResponse{ID: existing.ID, Pinned: req.Pinned}, nil
}

// SetMemoryEnabled 切换 Agent 的记忆开关（记忆页 agent 头部）。
func (s *agentSvc) SetMemoryEnabled(ctx context.Context, req *SetMemoryEnabledRequest) (*SetMemoryEnabledResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if err := agent_repo.Agent().SetMemoryEnabled(ctx, existing.ID, req.Enabled); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &SetMemoryEnabledResponse{ID: existing.ID, Enabled: req.Enabled}, nil
}

// SetUIEnabled 切换 Agent 的画界面开关。
func (s *agentSvc) SetUIEnabled(ctx context.Context, req *SetUIEnabledRequest) (*SetUIEnabledResponse, error) {
	existing, err := agent_repo.Agent().Find(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	if err := agent_repo.Agent().SetUIEnabled(ctx, existing.ID, req.Enabled); err != nil {
		return nil, err
	}
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, existing.ID, existing.SyncMeta)
	sync_svc.NotifyConfigChanged(syncwire.KindAgent)
	return &SetUIEnabledResponse{ID: existing.ID, Enabled: req.Enabled}, nil
}

func removeAgentFromPlugins(ctx context.Context, agentSyncID string) ([]*plugin_entity.Plugin, error) {
	if agentSyncID == "" {
		return nil, nil
	}
	plugins, err := plugin_repo.Plugin().List(ctx)
	if err != nil || len(plugins) == 0 {
		return nil, err
	}
	var updated []*plugin_entity.Plugin
	for _, p := range plugins {
		changed, err := p.RemoveAgentSyncID(agentSyncID)
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		if err := plugin_repo.Plugin().Update(ctx, p); err != nil {
			return nil, err
		}
		updated = append(updated, p)
	}
	return updated, nil
}

func validateAvatarDataURL(ctx context.Context, dataURL string) error {
	if dataURL == "" {
		return i18n.NewError(ctx, code.AgentAvatarInvalid)
	}
	var payload string
	matched := false
	for _, prefix := range avatarDataURLPrefixes {
		if strings.HasPrefix(dataURL, prefix) {
			payload = dataURL[len(prefix):]
			matched = true
			break
		}
	}
	if !matched {
		return i18n.NewError(ctx, code.AgentAvatarInvalid)
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return i18n.NewError(ctx, code.AgentAvatarInvalid)
	}
	if len(decoded) > avatarMaxBytes {
		return i18n.NewError(ctx, code.AgentAvatarTooLarge)
	}
	return nil
}

func (s *agentSvc) requireActiveDepartment(ctx context.Context, id int64) error {
	if id <= 0 {
		return i18n.NewError(ctx, code.AgentDepartmentRequired)
	}
	d, err := department_repo.Department().Find(ctx, id)
	if err != nil {
		return err
	}
	if d == nil {
		return i18n.NewError(ctx, code.AgentDepartmentNotFound)
	}
	if !d.IsActive() {
		return i18n.NewError(ctx, code.AgentDepartmentInactive)
	}
	return nil
}

func (s *agentSvc) requireActivePlacement(ctx context.Context, departmentID, parentAgentID, movingAgentID int64) error {
	hasDepartment := departmentID > 0
	hasParentAgent := parentAgentID > 0
	if !hasDepartment && !hasParentAgent {
		return i18n.NewError(ctx, code.AgentDepartmentRequired)
	}
	if hasDepartment && hasParentAgent {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if hasDepartment {
		return s.requireActiveDepartment(ctx, departmentID)
	}

	parent, err := agent_repo.Agent().Find(ctx, parentAgentID)
	if err != nil {
		return err
	}
	if parent == nil || !parent.IsActive() {
		return i18n.NewError(ctx, code.AgentParentNotFound)
	}
	if movingAgentID > 0 {
		if parentAgentID == movingAgentID {
			return i18n.NewError(ctx, code.AgentCircularReference)
		}
		all, err := agent_repo.Agent().List(ctx)
		if err != nil {
			return err
		}
		if hasAgentCycle(all, parentAgentID, movingAgentID) {
			return i18n.NewError(ctx, code.AgentCircularReference)
		}
	}
	return nil
}

func (s *agentSvc) nextSortOrder(ctx context.Context, departmentID, parentAgentID int64) (int, error) {
	if parentAgentID > 0 {
		return agent_repo.Agent().NextSortOrderByParent(ctx, parentAgentID)
	}
	return agent_repo.Agent().NextSortOrder(ctx, departmentID)
}

func hasAgentCycle(all []*agent_entity.Agent, startParentID, selfID int64) bool {
	return treecycle.Has(all, func(a *agent_entity.Agent) int64 { return a.ID },
		func(a *agent_entity.Agent) int64 { return a.ParentAgentID }, startParentID, selfID)
}

func skillsFromDTO(items []department_svc.AgentSkillDTO) []agent_entity.AgentSkillItem {
	out := make([]agent_entity.AgentSkillItem, 0, len(items))
	for _, s := range items {
		out = append(out, agent_entity.AgentSkillItem{ID: s.ID, Enabled: s.Enabled})
	}
	return out
}

func toolsFromDTO(items []department_svc.AgentToolDTO) []agent_entity.AgentToolItem {
	out := make([]agent_entity.AgentToolItem, 0, len(items))
	for _, t := range items {
		out = append(out, agent_entity.AgentToolItem{Key: t.Key, Enabled: t.Enabled})
	}
	return out
}

// toItem 把 Agent 行打平成前端 DTO。
func toItem(a *agent_entity.Agent) *AgentItem {
	rawTools := a.GetTools()
	tools := make([]department_svc.AgentToolDTO, 0, len(rawTools))
	for _, t := range rawTools {
		tools = append(tools, department_svc.AgentToolDTO{Key: t.Key, Enabled: t.Enabled})
	}
	return &AgentItem{
		ID:            a.ID,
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
		Tools:         tools,
		Createtime:    a.Createtime,
		Updatetime:    a.Updatetime,
	}
}
