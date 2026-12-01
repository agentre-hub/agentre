package department_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// 生效引擎配置的来源。取值与规则都在共享的 dispatch 包里，这里只换成视图用的字符串。
const (
	EngineSourceMember         = string(dispatch.EngineSourceMember)
	EngineSourceDepartment     = string(dispatch.EngineSourceDepartment)
	EngineSourceAccountDefault = string(dispatch.EngineSourceAccountDefault)
)

// EffectiveEngine 一次继承链解析的结果：生效的配置，以及它是从哪一级来的。
type EffectiveEngine struct {
	Profile *engine_profile_entity.EngineProfile
	Source  string
	// Department 是 Source == department 时提供这份配置的部门，其余为 nil。
	Department *department_entity.Department
}

// View 把解析结果投影成界面用的 DTO；nil 结果投影成 nil（无处可用）。
func (e *EffectiveEngine) View() *EffectiveEngineView {
	if e == nil || e.Profile == nil {
		return nil
	}
	v := &EffectiveEngineView{
		EngineProfileID:   e.Profile.ID,
		EngineProfileName: e.Profile.Name,
		RuntimeType:       e.Profile.Type,
		Source:            e.Source,
	}
	if e.Department != nil {
		v.SourceDepartmentID = e.Department.ID
		v.SourceDepartmentName = e.Department.Name
	}
	return v
}

func (s *departmentSvc) ResolveEngine(ctx context.Context, refs dispatch.MemberRefs[int64]) (*EffectiveEngine, error) {
	return s.newEngineLookup(ctx).resolve(refs)
}

func (s *departmentSvc) ResolveEngineWithInherited(
	ctx context.Context, refs dispatch.MemberRefs[int64],
) (effective, inherited *EffectiveEngine, err error) {
	lookup := s.newEngineLookup(ctx)
	if inherited, err = lookup.resolve(dispatch.MemberRefs[int64]{Department: refs.Department}); err != nil {
		return nil, nil, err
	}
	if effective, err = lookup.resolve(refs); err != nil {
		return nil, nil, err
	}
	return effective, inherited, nil
}

func (s *departmentSvc) GetDepartmentEngine(ctx context.Context, req *GetDepartmentEngineRequest) (*DepartmentEngineView, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	d, err := s.requireDepartment(ctx, req.DepartmentID)
	if err != nil {
		return nil, err
	}
	return s.engineView(ctx, d)
}

func (s *departmentSvc) SetDepartmentEngine(ctx context.Context, req *SetDepartmentEngineRequest) (*DepartmentEngineView, error) {
	if req == nil || req.EngineProfileID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	d, err := s.requireDepartment(ctx, req.DepartmentID)
	if err != nil {
		return nil, err
	}
	if req.EngineProfileID > 0 {
		p, err := s.engineProfiles.Find(ctx, req.EngineProfileID)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
	}
	if err := department_repo.Department().UpdateDefaultEngineProfile(ctx, d.ID, req.EngineProfileID); err != nil {
		return nil, err
	}
	d.DefaultEngineProfileID = req.EngineProfileID
	sync_svc.NotifyUpdate(ctx, syncwire.KindDepartment, d.ID, d.SyncMeta)
	return s.engineView(ctx, d)
}

func (s *departmentSvc) requireDepartment(ctx context.Context, id int64) (*department_entity.Department, error) {
	d, err := department_repo.Department().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, i18n.NewError(ctx, code.DepartmentNotFound)
	}
	return d, nil
}

// engineView：Inherited 是「跟随上级」那一项会落到的配置（顶层部门即账号默认），
// Effective 是部门自己的设置生效时的那份，否则就是 Inherited。
func (s *departmentSvc) engineView(ctx context.Context, d *department_entity.Department) (*DepartmentEngineView, error) {
	lookup := s.newEngineLookup(ctx)
	// 「跟随」就是这个部门自己没设。仍从它自己走起：部门循环引用时它也只算一次，不会绕回来
	// 把它自己的设置当成上级的。
	following := *d
	following.DefaultEngineProfileID = 0
	lookup.departments[d.ID] = &following
	inherited, err := lookup.resolve(dispatch.MemberRefs[int64]{Department: d.ID})
	if err != nil {
		return nil, err
	}
	lookup.departments[d.ID] = d
	effective, err := lookup.resolve(dispatch.MemberRefs[int64]{Department: d.ID})
	if err != nil {
		return nil, err
	}
	return &DepartmentEngineView{
		DepartmentID:    d.ID,
		EngineProfileID: d.DefaultEngineProfileID,
		Inherited:       inherited.View(),
		Effective:       effective.View(),
	}, nil
}

// engineLookup 给共享的生效引擎规则逐条查库；同一个 lookup 读过的不再读，一次请求里连着
// 解析两次（生效的与跟随会落到的）因此不会重复查。
type engineLookup struct {
	ctx            context.Context
	svc            *departmentSvc
	profiles       map[int64]*engine_profile_entity.EngineProfile
	departments    map[int64]*department_entity.Department
	accountDefault *engine_profile_entity.EngineProfile
	defaultRead    bool
}

var _ dispatch.EngineLookup[int64, engine_profile_entity.EngineProfile] = (*engineLookup)(nil)

func (s *departmentSvc) newEngineLookup(ctx context.Context) *engineLookup {
	return &engineLookup{
		ctx: ctx, svc: s,
		profiles:    map[int64]*engine_profile_entity.EngineProfile{},
		departments: map[int64]*department_entity.Department{},
	}
}

func (l *engineLookup) resolve(refs dispatch.MemberRefs[int64]) (*EffectiveEngine, error) {
	eff, err := dispatch.ResolveEngine(l, refs)
	if err != nil {
		return nil, err
	}
	return newEffectiveEngine(eff, l.departments), nil
}

func (l *engineLookup) Profile(id int64) (*engine_profile_entity.EngineProfile, error) {
	if p, read := l.profiles[id]; read {
		return p, nil
	}
	p, err := l.svc.engineProfiles.Find(l.ctx, id)
	if err != nil {
		return nil, err
	}
	l.profiles[id] = p
	return p, nil
}

func (l *engineLookup) Department(id int64) (*dispatch.DepartmentRefs[int64], error) {
	d, read := l.departments[id]
	if !read {
		var err error
		if d, err = department_repo.Department().Find(l.ctx, id); err != nil {
			return nil, err
		}
		l.departments[id] = d
	}
	if d == nil {
		return nil, nil
	}
	refs := departmentRefs(d)
	return &refs, nil
}

func (l *engineLookup) AccountDefault() (*engine_profile_entity.EngineProfile, error) {
	if l.defaultRead {
		return l.accountDefault, nil
	}
	p, err := l.svc.engineProfiles.FindAccountDefault(l.ctx)
	if err != nil {
		return nil, err
	}
	l.accountDefault, l.defaultRead = p, true
	return p, nil
}

func departmentRefs(d *department_entity.Department) dispatch.DepartmentRefs[int64] {
	return dispatch.DepartmentRefs[int64]{Parent: d.ParentID, Profile: d.DefaultEngineProfileID}
}

// newEffectiveEngine 给共享规则的结果补上部门实体（视图要写部门名）；哪一级都没有时为 nil。
func newEffectiveEngine(
	eff dispatch.EffectiveEngine[int64, engine_profile_entity.EngineProfile],
	departments map[int64]*department_entity.Department,
) *EffectiveEngine {
	if eff.Source == dispatch.EngineSourceNone {
		return nil
	}
	return &EffectiveEngine{Profile: eff.Profile, Source: string(eff.Source), Department: departments[eff.Department]}
}

func (s *departmentSvc) EffectiveEngines(ctx context.Context, agents []*agent_entity.Agent) (map[int64]*engine_profile_entity.EngineProfile, error) {
	out := make(map[int64]*engine_profile_entity.EngineProfile, len(agents))
	if len(agents) == 0 {
		return out, nil
	}
	depts, err := department_repo.Department().List(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := s.engineProfiles.List(ctx)
	if err != nil {
		return nil, err
	}
	engines := newOrgEngines(profiles, depts)
	for _, a := range agents {
		if eff := engines.member(a); eff != nil {
			out[a.ID] = eff.Profile
		}
	}
	return out, nil
}

// orgEngines 是一次读出的部门与活引擎配置，给一批成员解析生效的配置而不逐成员查库。
type orgEngines struct {
	account     dispatch.AccountEngines[int64, engine_profile_entity.EngineProfile]
	departments map[int64]*department_entity.Department
}

func newOrgEngines(active []*engine_profile_entity.EngineProfile, departments []*department_entity.Department) orgEngines {
	e := orgEngines{
		account: dispatch.AccountEngines[int64, engine_profile_entity.EngineProfile]{
			Profiles:    make(map[int64]*engine_profile_entity.EngineProfile, len(active)),
			Departments: make(map[int64]dispatch.DepartmentRefs[int64], len(departments)),
		},
		departments: make(map[int64]*department_entity.Department, len(departments)),
	}
	for _, p := range active {
		e.account.Profiles[p.ID] = p
		// 多份账号默认并存时取 id 最小的一份,与 FindAccountDefault 同一判据。
		if p.IsAccountDefault && (e.account.Default == nil || p.ID < e.account.Default.ID) {
			e.account.Default = p
		}
	}
	for _, d := range departments {
		e.departments[d.ID] = d
		e.account.Departments[d.ID] = departmentRefs(d)
	}
	return e
}

func (e orgEngines) member(a *agent_entity.Agent) *EffectiveEngine {
	eff := e.account.Resolve(dispatch.MemberRefs[int64]{Profile: a.EngineProfileID, Department: a.DepartmentID})
	return newEffectiveEngine(eff, e.departments)
}
