package agent_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 成员的执行设置（spec 2026-11-25「成员详情『执行』栏」）：引用一份引擎配置（不引用 =
// 跟随部门链）、「在哪跑」约束、按运行时校验的技能授权。三块各自自动保存，各有一个写口，
// 都落到 agent_repo.UpdateEngineSettings 这一个窄写上。

// EffectiveEngine 解析成员生效的引擎配置（规则见 dispatch.ResolveEngine）。没有部门的成员
// （CEO、挂在上级成员下的成员）直接跟随账号默认。都没有时为 nil。给派发等 Go 侧调用方用；
// 界面走 GetMemberEngine。
func (s *agentSvc) EffectiveEngine(ctx context.Context, agentID int64) (*department_svc.EffectiveEngine, error) {
	a, err := s.requireAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	return s.effectiveEngine(ctx, a)
}

func (s *agentSvc) GetMemberEngine(ctx context.Context, req *GetMemberEngineRequest) (*MemberEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	return s.memberEngineView(ctx, a)
}

// SetMemberEngine 换引用的引擎配置；0 = 跟随部门。技能授权原样保留：换到另一种运行时后
// 它们显示为失效、由用户一键移除，而不是被这里静默清掉。
//
// 模型覆盖随新引擎的模型来源走（spec 2026-12-10 决策 7）：新生效的配置与覆盖来源对不上，
// 就清掉模型覆盖；对得上则保留。力度覆盖与来源无关，一律保留。
func (s *agentSvc) SetMemberEngine(ctx context.Context, req *SetMemberEngineRequest) (*MemberEngineView, error) {
	if req == nil || req.EngineProfileID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	if req.EngineProfileID > 0 {
		p, err := engine_profile_repo.EngineProfile().Find(ctx, req.EngineProfileID)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
	}
	a.EngineProfileID = req.EngineProfileID
	if err := s.dropInapplicableModelOverride(ctx, a); err != nil {
		return nil, err
	}
	return s.saveEngineSettings(ctx, a)
}

// dropInapplicableModelOverride 在换引擎后清掉来源已对不上的模型覆盖。判定用的是同一套
// 共享规则（dispatch.ApplyMemberOverride）：它说这一项适用就留，说不适用就清。没有生效配置
// 时无从比较，不在这里静默删数据。
func (s *agentSvc) dropInapplicableModelOverride(ctx context.Context, a *agent_entity.Agent) error {
	o := a.GetMemberOverride()
	if o.Model == nil {
		return nil
	}
	eff, err := s.effectiveEngine(ctx, a)
	if err != nil {
		return err
	}
	if eff == nil {
		return nil
	}
	if a.MemberModelFor(eff.Profile.OverrideProfile()).ModelOverridden {
		return nil
	}
	o.Model = nil
	a.SetMemberOverride(o)
	return nil
}

// SetMemberModelOverride 设 / 清成员的模型覆盖（spec 2026-12-10）。Model 为 nil = 跟随
// 引擎配置。覆盖只能在生效配置的同一个模型来源里选：来源对不上、运行时不支持覆盖、固定
// 模型不存在 / 已停用 / 不属于该供应商都拒绝；清掉不收任何条件（不改数据来源）。
func (s *agentSvc) SetMemberModelOverride(ctx context.Context, req *SetMemberModelOverrideRequest) (*MemberEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	o := a.GetMemberOverride()
	if req.Model == nil {
		o.Model = nil
		a.SetMemberOverride(o)
		return s.saveEngineSettings(ctx, a)
	}
	eff, err := s.effectiveEngine(ctx, a)
	if err != nil {
		return nil, err
	}
	if eff == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	m := req.Model.toEntity()
	p := eff.Profile.OverrideProfile()
	// 来源一致性（供应商同 key / CLI 同运行时且该配置不绑供应商）与运行时是否支持覆盖
	// 都只有共享规则一份；这里不重写一遍。
	if !dispatch.ApplyMemberOverride(syncwire.MemberOverride{Model: m}, p).ModelOverridden {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := s.validateMemberOverrideModel(ctx, m); err != nil {
		return nil, err
	}
	o.Model = m
	a.SetMemberOverride(o)
	return s.saveEngineSettings(ctx, a)
}

// SetMemberReasoningEffortOverride 设 / 清成员的力度覆盖；空 = 跟随引擎配置。
func (s *agentSvc) SetMemberReasoningEffortOverride(ctx context.Context, req *SetMemberReasoningEffortOverrideRequest) (*MemberEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	o := a.GetMemberOverride()
	effort := strings.TrimSpace(req.ReasoningEffort)
	if effort == "" {
		o.ReasoningEffort = ""
		a.SetMemberOverride(o)
		return s.saveEngineSettings(ctx, a)
	}
	if !engine_profile_entity.IsValidReasoningEffort(effort) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	eff, err := s.effectiveEngine(ctx, a)
	if err != nil {
		return nil, err
	}
	if eff == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	// 运行时不下发力度（antigravity）时存了也永远不会生效，直接拒绝。
	if !dispatch.ReasoningEffortSupported(eff.Profile.Type) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	o.ReasoningEffort = effort
	a.SetMemberOverride(o)
	return s.saveEngineSettings(ctx, a)
}

func (s *agentSvc) SetMemberExecConstraint(ctx context.Context, req *SetMemberExecConstraintRequest) (*MemberEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	if err := a.SetExecConstraint(ctx, req.Constraint.toEntity()); err != nil {
		return nil, err
	}
	return s.saveEngineSettings(ctx, a)
}

// SetMemberSkillGrants 整份替换技能授权，并记下它们是对当前生效运行时做的授权。没有生效
// 的引擎配置时无从判断技能包属于哪种运行时，拒绝。
func (s *agentSvc) SetMemberSkillGrants(ctx context.Context, req *SetMemberSkillGrantsRequest) (*MemberEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := s.requireAgent(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	eff, err := s.effectiveEngine(ctx, a)
	if err != nil {
		return nil, err
	}
	if eff == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	a.SetSkillGrants(eff.Profile.Type, skillsFromDTO(req.Skills))
	return s.saveEngineSettings(ctx, a)
}

func (s *agentSvc) saveEngineSettings(ctx context.Context, a *agent_entity.Agent) (*MemberEngineView, error) {
	a.Updatetime = s.now()
	if err := agent_repo.Agent().UpdateEngineSettings(ctx, a); err != nil {
		return nil, err
	}
	// 引擎引用 / 约束 / 技能授权都走这一条窄写口：落库成功后统一排进上行。
	sync_svc.NotifyUpdate(ctx, syncwire.KindAgent, a.ID, a.SyncMeta)
	return s.memberEngineView(ctx, a)
}

func (s *agentSvc) requireAgent(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	a, err := agent_repo.Agent().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	return a, nil
}

func (s *agentSvc) effectiveEngine(ctx context.Context, a *agent_entity.Agent) (*department_svc.EffectiveEngine, error) {
	return department_svc.Department().ResolveEngine(ctx, engineRefs(a))
}

func engineRefs(a *agent_entity.Agent) dispatch.MemberRefs[int64] {
	return dispatch.MemberRefs[int64]{Profile: a.EngineProfileID, Department: a.DepartmentID}
}

func (s *agentSvc) memberEngineView(ctx context.Context, a *agent_entity.Agent) (*MemberEngineView, error) {
	effective, inherited, err := department_svc.Department().ResolveEngineWithInherited(ctx, engineRefs(a))
	if err != nil {
		return nil, err
	}
	var valid, invalid []agent_entity.AgentSkillItem
	if effective != nil {
		valid, invalid = a.SkillGrantsFor(effective.Profile.Type)
	} else {
		valid = a.GetSkillGrants()
	}
	profiles := map[int64]*engine_profile_entity.EngineProfile{}
	if effective != nil {
		profiles[a.ID] = effective.Profile
	}
	models, err := department_svc.Department().MemberModels(ctx, []*agent_entity.Agent{a}, profiles)
	if err != nil {
		return nil, err
	}
	model := memberModelState(a, profiles[a.ID], models[a.ID])
	return &MemberEngineView{
		AgentID:            a.ID,
		EngineProfileID:    a.EngineProfileID,
		Constraint:         execConstraintDTO(a.GetExecConstraint()),
		SkillGrants:        skillsToDTO(valid),
		InvalidSkillGrants: skillsToDTO(invalid),
		Inherited:          inherited.View(),
		Effective:          effective.View(),

		ModelOverride:                     model.ModelOverride,
		ReasoningEffortOverride:           model.ReasoningEffortOverride,
		ModelOverrideApplicable:           model.ModelOverrideApplicable,
		ReasoningEffortOverrideApplicable: model.ReasoningEffortOverrideApplicable,
		EffectiveModel:                    model.EffectiveModel,
		EffectiveReasoningEffort:          model.EffectiveReasoningEffort,
		ModelOverrideUnavailable:          model.ModelOverrideUnavailable,
		ModelOverrideSupported:            model.ModelOverrideSupported,
		ReasoningEffortOverrideSupported:  model.ReasoningEffortOverrideSupported,
	}, nil
}

func (c ExecConstraintDTO) toEntity() agent_entity.ExecConstraint {
	devices := make([]devicefp.Carrier, 0, len(c.Devices))
	for _, d := range c.Devices {
		devices = append(devices, devicefp.Carrier(d))
	}
	return agent_entity.ExecConstraint{Mode: c.Mode, Labels: c.Labels, Devices: devices}
}

func execConstraintDTO(c agent_entity.ExecConstraint) ExecConstraintDTO {
	out := ExecConstraintDTO{Mode: c.Mode, Labels: []string{}, Devices: []string{}}
	out.Labels = append(out.Labels, c.Labels...)
	for _, d := range c.Devices {
		out.Devices = append(out.Devices, string(d))
	}
	return out
}

func skillsToDTO(items []agent_entity.AgentSkillItem) []department_svc.AgentSkillDTO {
	out := make([]department_svc.AgentSkillDTO, 0, len(items))
	for _, it := range items {
		out = append(out, department_svc.AgentSkillDTO{ID: it.ID, Enabled: it.Enabled})
	}
	return out
}

// memberModelState 成员覆盖落到它生效的那份引擎配置 profile 上的视图；model 是
// department_svc.MemberModels 给出的结果（两项各自判定，固定模型已核对过目录）。没有生效配置
// 时无处可落，两项都不适用、不支持、没有生效值，存着的覆盖照带。
func memberModelState(a *agent_entity.Agent, profile *engine_profile_entity.EngineProfile, model dispatch.MemberModel) MemberModelState {
	o := a.GetMemberOverride()
	st := MemberModelState{
		ModelOverride:                     memberModelOverrideDTO(o.Model),
		ModelOverrideApplicable:           model.ModelOverridden,
		ModelOverrideUnavailable:          model.ModelTargetUnavailable,
		ReasoningEffortOverride:           o.ReasoningEffort,
		ReasoningEffortOverrideApplicable: model.EffortOverridden,
		EffectiveModel:                    MemberModelView{ProviderKey: model.ProviderKey, ModelKey: model.ModelKey, CLIModel: model.CLIModel},
		EffectiveReasoningEffort:          model.ReasoningEffort,
	}
	if profile != nil {
		st.ModelOverrideSupported = dispatch.MemberOverrideSupported(profile.Type)
		st.ReasoningEffortOverrideSupported = dispatch.ReasoningEffortSupported(profile.Type)
	}
	return st
}

// ListMemberModels 见接口注释。
func (s *agentSvc) ListMemberModels(ctx context.Context) (map[int64]*MemberModelState, error) {
	agents, err := agent_repo.Agent().List(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := department_svc.Department().EffectiveEngines(ctx, agents)
	if err != nil {
		return nil, err
	}
	models, err := department_svc.Department().MemberModels(ctx, agents, profiles)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*MemberModelState, len(agents))
	for _, a := range agents {
		st := memberModelState(a, profiles[a.ID], models[a.ID])
		out[a.ID] = &st
	}
	return out, nil
}

func (m *MemberModelOverrideDTO) toEntity() *syncwire.ModelOverride {
	out := &syncwire.ModelOverride{
		Source:      strings.TrimSpace(m.Source),
		ProviderKey: strings.TrimSpace(m.ProviderKey),
		ModelKey:    strings.TrimSpace(m.ModelKey),
		Runtime:     strings.TrimSpace(m.Runtime),
		CLIModel:    strings.TrimSpace(m.CLIModel),
	}
	return out
}

func memberModelOverrideDTO(m *syncwire.ModelOverride) *MemberModelOverrideDTO {
	if m == nil {
		return nil
	}
	return &MemberModelOverrideDTO{
		Source:      m.Source,
		ProviderKey: m.ProviderKey,
		ModelKey:    m.ModelKey,
		Runtime:     m.Runtime,
		CLIModel:    m.CLIModel,
	}
}

// validateMemberOverrideModel 校验供应商来源的固定模型（spec 2026-12-10「不适用的判定」
// 末段与会话模型选择同一套处理）：模型要存在、启用、并且属于引擎配置绑的那家供应商。
// 「该供应商默认」（ModelKey 空）与 CLI 来源（自由文本，目录只在界面上）不在这里查。
func (s *agentSvc) validateMemberOverrideModel(ctx context.Context, m *syncwire.ModelOverride) error {
	if m.Source != syncwire.ModelOverrideSourceProvider || m.ModelKey == "" {
		return nil
	}
	prov, err := llm_provider_repo.LLMProvider().FindByKey(ctx, m.ProviderKey)
	if err != nil {
		return err
	}
	if prov == nil {
		return i18n.NewError(ctx, code.LLMProviderNotFound)
	}
	model, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, m.ModelKey)
	if err != nil {
		return err
	}
	if model == nil {
		return i18n.NewError(ctx, code.LLMProviderModelNotFound)
	}
	if !model.IsEnabled() {
		return i18n.NewError(ctx, code.LLMProviderModelDisabled)
	}
	if model.ProviderID != prov.ID {
		return i18n.NewError(ctx, code.LLMProviderModelNotOwned)
	}
	return nil
}
