package dispatch_svc

import (
	"context"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func (s *dispatchSvc) Plan(ctx context.Context, req *PlanRequest) (*Plan, error) {
	if req == nil || req.AgentID <= 0 || req.ProjectID < 0 || req.EngineProfileID < 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	return s.plan(ctx, *req)
}

func (s *dispatchSvc) Availability(ctx context.Context, agentID int64) (*Plan, error) {
	return s.Plan(ctx, &PlanRequest{AgentID: agentID})
}

func (s *dispatchSvc) ValidateManual(ctx context.Context, req *PlanRequest) error {
	if req == nil || strings.TrimSpace(string(req.ManualDevice)) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := s.Plan(ctx, req)
	if err != nil {
		return err
	}
	for _, d := range p.Devices {
		if d.Fingerprint == req.ManualDevice && d.Eligible {
			return nil
		}
	}
	return i18n.NewError(ctx, code.DispatchManualDeviceUnavailable)
}

// candidate 是拼 Input 时一台参与设备的全部已知：判定用的事实与界面用的身份。
type candidate struct {
	device   dispatch.Device
	name     string
	pairedID int64
	facts    *syncwire.DeviceFactsReport
}

func (s *dispatchSvc) plan(ctx context.Context, req PlanRequest) (*Plan, error) {
	agent, err := s.Engines.Agent(ctx, req.AgentID)
	if err != nil {
		return nil, operationFailed(ctx, err, zap.Int64("agentId", req.AgentID))
	}
	if agent == nil {
		return nil, i18n.NewError(ctx, code.AgentNotFound)
	}
	profile, err := s.engineFor(ctx, req)
	if err != nil {
		return nil, err
	}
	var project *project_entity.Project
	if req.ProjectID > 0 {
		if project, err = s.Projects.Find(ctx, req.ProjectID); err != nil {
			return nil, operationFailed(ctx, err, zap.Int64("projectId", req.ProjectID))
		}
		if project == nil {
			return nil, i18n.NewError(ctx, code.ProjectNotFound)
		}
	}

	return s.evaluate(ctx, req, syncwire.LeasePurposeTurn, agent, profile, project)
}

func (s *dispatchSvc) EngineProfileAvailability(ctx context.Context, engineProfileID int64) (*Plan, error) {
	if engineProfileID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	profile, err := s.engineFor(ctx, PlanRequest{EngineProfileID: engineProfileID})
	if err != nil {
		return nil, err
	}
	return s.evaluate(ctx, PlanRequest{EngineProfileID: engineProfileID}, syncwire.LeasePurposeTurn, nil, profile, nil)
}

func (s *dispatchSvc) TestDevice(ctx context.Context, profile *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
	if profile == nil {
		return "", i18n.NewError(ctx, code.InvalidParameter)
	}
	p, err := s.evaluate(ctx, PlanRequest{}, syncwire.LeasePurposeTest, nil, profile, nil)
	if err != nil {
		return "", err
	}
	var first devicefp.Carrier
	for _, d := range p.Devices {
		if !d.Eligible {
			continue
		}
		if d.IsSelf {
			return "", nil
		}
		// 本机只拨得到已配对的 agentred（测试走配对连接）；其它桌面端测不到。
		if first == "" && d.PairedID() > 0 {
			first = d.Fingerprint
		}
	}
	return first, nil
}

// evaluate 拼出 dispatch.Input 并调共享判定。agent 为 nil 时没有「在哪跑」约束，project
// 为 nil 时不检查项目路径——引擎配置「各设备上」就是这种只看配置本身的判定。purpose 是
// syncwire.LeasePurpose* 之一，决定停用的供应商算不算可用。
func (s *dispatchSvc) evaluate(
	ctx context.Context, req PlanRequest, purpose string, agent *agent_entity.Agent,
	profile *engine_profile_entity.EngineProfile, project *project_entity.Project,
) (*Plan, error) {
	self := s.self()
	cands, err := s.candidates(ctx, self)
	if err != nil {
		return nil, err
	}
	in, engine, err := s.input(ctx, req, agent, profile, project, self, cands)
	if err != nil {
		return nil, err
	}
	in.Purpose = purpose
	paths, err := s.projectPaths(ctx, project, self)
	if err != nil {
		return nil, err
	}
	for i := range in.Devices {
		if _, ok := paths[devicefp.Carrier(in.Devices[i].Fingerprint)]; ok {
			in.Devices[i].ProjectPaths = map[string]bool{in.ProjectID: true}
		}
	}

	res := dispatch.Evaluate(in)
	return s.view(res, req, engine, profile, self, cands, paths), nil
}

// engineFor 本会话换用的引擎配置（须是活的），否则成员生效的那份。
func (s *dispatchSvc) engineFor(ctx context.Context, req PlanRequest) (*engine_profile_entity.EngineProfile, error) {
	if req.EngineProfileID > 0 {
		p, err := s.Engines.Profile(ctx, req.EngineProfileID)
		if err != nil {
			return nil, operationFailed(ctx, err, zap.Int64("engineProfileId", req.EngineProfileID))
		}
		if !p.IsActive() {
			return nil, i18n.NewError(ctx, code.EngineProfileNotFound)
		}
		return p, nil
	}
	p, err := s.Engines.Effective(ctx, req.AgentID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, i18n.NewError(ctx, code.EngineProfileRequired)
	}
	return p, nil
}

// self 本机指纹；读不出（钥匙串缺失）时为空 —— 没有可识别的「自己」，本机不参与排序。
func (s *dispatchSvc) self() devicefp.Carrier {
	fp, err := s.Devices.Self()
	if err != nil {
		return ""
	}
	return fp
}

// candidates 参与派发的设备：本机、账号里的桌面端与 agentred、本机配对表里的 agentred。
// 从桌面端派发到 agentred 要求本机配对了它；已配对的以本机配对连接的在线态为准（派发走
// 的就是这条连接）。未登录账号时只有本机与已配对的 agentred。只靠账号存在、已离开账号
// 的配对行（PairedDevice.LeftAccount）不参与。
func (s *dispatchSvc) candidates(ctx context.Context, self devicefp.Carrier) ([]*candidate, error) {
	var out []*candidate
	byFP := map[devicefp.Carrier]*candidate{}
	add := func(c *candidate) {
		byFP[devicefp.Carrier(c.device.Fingerprint)] = c
		out = append(out, c)
	}
	if self != "" {
		add(&candidate{device: dispatch.Device{
			Fingerprint: string(self), Kind: dispatch.KindDesktop, Online: true, AppRunning: true,
		}})
	}
	if account, ok := s.Devices.Account(ctx); ok {
		for _, d := range account {
			if d.Fingerprint == "" {
				continue
			}
			if c := byFP[d.Fingerprint]; c != nil {
				if c.name == "" {
					c.name = d.Name
				}
				continue
			}
			switch d.Kind {
			case string(dispatch.KindDesktop):
				// 账号中继只登记 Agentre 进程：不在线就是那台电脑上的 Agentre 没开。
				add(&candidate{name: d.Name, device: dispatch.Device{
					Fingerprint: string(d.Fingerprint), Kind: dispatch.KindDesktop,
					Online: true, AppRunning: d.Online, LastSeen: millis(d.LastSeenAt),
				}})
			case string(dispatch.KindAgentred), "daemon":
				add(&candidate{name: d.Name, device: dispatch.Device{
					Fingerprint: string(d.Fingerprint), Kind: dispatch.KindAgentred,
					Online: d.Online, LastSeen: millis(d.LastSeenAt), RequiresPairing: true,
				}})
			}
		}
	}
	paired, err := s.Devices.Paired(ctx)
	if err != nil {
		return nil, operationFailed(ctx, err)
	}
	for _, p := range paired {
		// 已离开账号的行不再是一台可派的配对设备（账号清单里也没有它，所以整台不出现）。
		if p.Fingerprint == "" || p.Fingerprint == self || p.LeftAccount {
			continue
		}
		device := dispatch.Device{
			Fingerprint: string(p.Fingerprint), Kind: dispatch.KindAgentred,
			Online: p.Online, LastSeen: millis(p.LastSeenAt), RequiresPairing: true, Paired: true,
		}
		c := byFP[p.Fingerprint]
		if c == nil {
			c = &candidate{name: p.Name, device: device}
			add(c)
		}
		if c.name == "" {
			c.name = p.Name
		}
		c.pairedID, c.device = p.ID, device
	}
	return out, nil
}

// input 拼出 dispatch.Input（项目路径另行填）。
func (s *dispatchSvc) input(
	ctx context.Context, req PlanRequest, agent *agent_entity.Agent, profile *engine_profile_entity.EngineProfile,
	project *project_entity.Project, self devicefp.Carrier, cands []*candidate,
) (dispatch.Input, EngineView, error) {
	prefs, err := s.Prefs.Order(ctx)
	if err != nil {
		return dispatch.Input{}, EngineView{}, operationFailed(ctx, err)
	}
	localFirst, err := s.Prefs.LocalFirst(ctx)
	if err != nil {
		return dispatch.Input{}, EngineView{}, operationFailed(ctx, err)
	}
	labels := make(map[devicefp.Carrier][]string, len(prefs))
	order := make([]dispatch.DevicePlace, 0, len(prefs))
	for _, p := range prefs {
		labels[p.Fingerprint] = p.Labels
		order = append(order, dispatch.DevicePlace{Fingerprint: string(p.Fingerprint), SortOrder: p.SortOrder})
	}
	reports := s.Facts.Reports(ctx)

	in := dispatch.Input{
		AccountOrder:    order,
		LocalFirst:      localFirst,
		SelfFingerprint: string(self),
		ManualDevice:    string(req.ManualDevice),
		Constraint:      dispatch.ConstraintFrom(agent.GetExecConstraint().Payload()),
	}
	if project != nil {
		in.ProjectID = strconv.FormatInt(project.ID, 10)
		in.ProjectName = project.Name
		in.ProjectDefaultDevice = string(project.DefaultDeviceFingerprint)
	}
	for _, c := range cands {
		fp := devicefp.Carrier(c.device.Fingerprint)
		c.device.Labels = labels[fp]
		c.facts = reports[fp]
		c.device = dispatch.DeviceFromFacts(c.device, c.facts)
		in.Devices = append(in.Devices, c.device)
	}

	in.Engine = dispatch.EngineFrom(profile.SyncID, syncwire.EngineProfilePayload{
		Type: profile.Type, Name: profile.Name, ProviderKey: profile.LLMProviderKey,
		Config: profile.Config(),
	})
	modelKey, cliModel, effort, err := s.engineFollowValues(ctx, req, agent, profile)
	if err != nil {
		return dispatch.Input{}, EngineView{}, err
	}
	engine := EngineView{
		ID: profile.ID, Name: profile.Name, Runtime: profile.Type,
		ModelSource: string(in.Engine.ModelSource), ProviderKey: profile.LLMProviderKey,
		ModelKey: modelKey, CLIModel: cliModel, ReasoningEffort: effort,
	}
	if len(in.Engine.ProviderKeys) > 0 {
		rows, err := s.Providers.ListByKeysAnyStatus(ctx, in.Engine.ProviderKeys)
		if err != nil {
			return dispatch.Input{}, EngineView{}, operationFailed(ctx, err, zap.Strings("providerKeys", in.Engine.ProviderKeys))
		}
		in.Providers = llm_provider_entity.AllForDispatch(rows)
		// 主供应商排在最前。
		engine.ProviderName = in.Providers[in.Engine.ProviderKeys[0]].Name
	}
	return in, engine, nil
}

// engineFollowValues 算新会话草稿「跟随」应显示的模型与力度：用的是成员生效的那份引擎配置
// 时按共享规则叠上成员覆盖（spec 2026-12-10 决策 3/4）；改用别的配置或无成员时是配置本身的值。
func (s *dispatchSvc) engineFollowValues(
	ctx context.Context, req PlanRequest, agent *agent_entity.Agent, profile *engine_profile_entity.EngineProfile,
) (modelKey, cliModel, effort string, err error) {
	modelKey, cliModel, effort = profile.LLMModelKey, profile.DefaultModel, profile.ReasoningEffort
	if agent == nil {
		return modelKey, cliModel, effort, nil
	}
	o := agent.GetMemberOverride()
	if o.Model == nil && o.ReasoningEffort == "" {
		return modelKey, cliModel, effort, nil
	}
	usesMember := req.EngineProfileID == 0
	if !usesMember {
		member, err := s.Engines.Effective(ctx, agent.ID)
		if err != nil {
			return "", "", "", err
		}
		usesMember = member != nil && dispatch.SessionUsesMemberEngine(profile.ID, member.ID)
	}
	if !usesMember {
		return modelKey, cliModel, effort, nil
	}
	m := agent.MemberModelFor(dispatch.OverrideProfileFrom(syncwire.EngineProfilePayload{
		Type:            profile.Type,
		ProviderKey:     profile.LLMProviderKey,
		ModelKey:        profile.LLMModelKey,
		ReasoningEffort: profile.ReasoningEffort,
		Config:          profile.Config(),
	}))
	return m.ModelKey, m.CLIModel, m.ReasoningEffort, nil
}

// projectPaths 项目在每台设备上的路径：本机看项目自己的路径（判据是 LocalPathMissing 状态
// 位），其它设备看项目路径记录里活着的那一行。
func (s *dispatchSvc) projectPaths(ctx context.Context, project *project_entity.Project, self devicefp.Carrier) (map[devicefp.Carrier]string, error) {
	paths := map[devicefp.Carrier]string{}
	if project == nil {
		return paths, nil
	}
	if self != "" && !project.LocalPathMissing && strings.TrimSpace(project.Path) != "" {
		paths[self] = project.Path
	}
	locs, err := s.Projects.Locations(ctx, project.ID)
	if err != nil {
		return nil, operationFailed(ctx, err, zap.Int64("projectId", project.ID))
	}
	for _, l := range locs {
		if l == nil || !l.IsActive() || strings.TrimSpace(l.Path) == "" || l.DeviceFingerprint == self {
			continue
		}
		if _, dup := paths[l.DeviceFingerprint]; !dup {
			paths[l.DeviceFingerprint] = l.Path
		}
	}
	return paths, nil
}

func (s *dispatchSvc) view(
	res dispatch.Result, req PlanRequest, engine EngineView, profile *engine_profile_entity.EngineProfile,
	self devicefp.Carrier, cands []*candidate, paths map[devicefp.Carrier]string,
) *Plan {
	byFP := make(map[string]*candidate, len(cands))
	for _, c := range cands {
		byFP[c.device.Fingerprint] = c
	}
	p := &Plan{
		Found: res.Found, Chosen: devicefp.Carrier(res.Chosen), Engine: engine,
		Devices: make([]*DeviceResult, 0, len(res.Devices)),
	}
	if res.Found {
		p.ChosenBy = string(res.ChosenBy)
	}
	p.ManualUnavailable = req.ManualDevice != "" && (!res.Found || res.ChosenBy != dispatch.ByManual)
	for _, d := range res.Devices {
		fp := devicefp.Carrier(d.Fingerprint)
		c := byFP[d.Fingerprint]
		out := &DeviceResult{
			Fingerprint: fp, Kind: string(d.Kind), IsSelf: fp == self,
			Eligible: d.Eligible, Chosen: res.Found && d.Fingerprint == res.Chosen,
			ProjectPath: paths[fp],
		}
		if c != nil {
			out.Name, out.pairedID = c.name, c.pairedID
			out.skillPacks, out.skillPacksKnown = skillPacksFor(c.facts, profile.Type)
			out.Version = runtimeVersion(c.facts, profile.Type)
		}
		if !d.Eligible {
			view := d.Reason.View()
			out.Reason = &view
		}
		p.Devices = append(p.Devices, out)
	}
	return p
}

// runtimeVersion 设备上报的该运行时版本；没报或没找到时为空。
func runtimeVersion(r *syncwire.DeviceFactsReport, runtime string) string {
	if r == nil {
		return ""
	}
	for _, rt := range r.Runtimes {
		if rt.Runtime == runtime {
			return rt.Version
		}
	}
	return ""
}

func skillPacksFor(r *syncwire.DeviceFactsReport, runtime string) ([]string, bool) {
	if r == nil {
		return nil, false
	}
	for _, sp := range r.SkillPacks {
		if sp.Runtime == runtime {
			return sp.PackIDs, true
		}
	}
	return []string{}, true
}
