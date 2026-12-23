package ctl_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/memory_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/agent_svc"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/department_svc"
	"github.com/agentre-hub/agentre/internal/service/device_pref_svc"
	"github.com/agentre-hub/agentre/internal/service/engine_profile_svc"
	"github.com/agentre-hub/agentre/internal/service/llm_provider_svc"
	"github.com/agentre-hub/agentre/internal/service/memory_svc"
	"github.com/agentre-hub/agentre/internal/service/project_location_svc"
	"github.com/agentre-hub/agentre/internal/service/project_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// 生产用资源网关：每次调用现取服务单例（不在构造期钉死），只读服务层已有的读模型，
// 所以密钥在这里就已经只剩服务层的掩码 / 布尔。

// ProductionResources 返回接到现有服务层上的资源网关。
func ProductionResources() Resources {
	ports := productionPorts()
	devices := productionDevices{}
	return Resources{
		Org:         orgSvcResources{},
		Projects:    projectSvcResources{},
		Providers:   providerSvcResources{},
		Engines:     engineSvcResources{},
		Automations: automationSvcResources{devices: devices},
		Runs:        automationSvcRuns{},
		Devices:     devices,
		Writers:     productionWriters(ports),
		Cascade:     departmentWriter{ports},
		Memory:      liveMemory{},
		Probes:      liveProbes{providers: ports.providers},
		CLIModels:   liveCLIModels{},
		Reviews:     liveReviews{},
		Attachments: liveAttachments{},
	}
}

// automationSvcRuns 立即运行 / 试运行自动化：运行只有执行设备能直接触发，其余交给 server
// 收件箱（服务层分流）；试运行只在执行设备上跑一次脚本。
type automationSvcRuns struct{}

func (automationSvcRuns) Run(ctx context.Context, automationID int64) (*automation_svc.TriggerResult, error) {
	svc, err := automationService(ctx)
	if err != nil {
		return nil, err
	}
	return svc.RunNow(ctx, automationID)
}

func (automationSvcRuns) DryRun(ctx context.Context, automationID int64) (*automation_svc.DryRunResult, error) {
	svc, err := automationService(ctx)
	if err != nil {
		return nil, err
	}
	item, err := svc.Get(ctx, automationID)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, i18n.NewError(ctx, code.AutomationNotFound)
	}
	return svc.DryRun(ctx, &automation_svc.DryRunRequest{AutomationID: automationID, Draft: automationDraftOf(item)})
}

// automationDraftOf 把已保存的定义折成保存请求同形的草稿：试运行只认草稿，占位密钥由服务层
// 按已存的值保留，state 与去重都不落库。
func automationDraftOf(item *automation_svc.AutomationItem) *automation_svc.SaveAutomationRequest {
	req := &automation_svc.SaveAutomationRequest{
		ID: item.ID, Name: item.Name, Enabled: item.Enabled,
		Schedule: item.Schedule, WebhookEnabled: item.WebhookEnabled,
		Source: item.Source, Action: item.Action,
	}
	if item.ExecutionDevice != nil {
		req.ExecutionDeviceFingerprint = item.ExecutionDevice.Fingerprint
	}
	return req
}

// productionDevices 是两张设备清单：会话设备来自派发视图（本机、账号里的桌面端、已配对的
// agentred），执行设备来自自动化服务的账号桌面端列表（未登录时为空，那台就是本机）。
type productionDevices struct{}

func (productionDevices) SessionDevices(ctx context.Context) ([]ctldoc.DeviceRef, error) {
	resp, err := device_pref_svc.Default().ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]ctldoc.DeviceRef, 0, len(resp.Items))
	for _, it := range resp.Items {
		if it == nil || it.Fingerprint == "" {
			continue
		}
		ref := ctldoc.DeviceRef{
			Fingerprint: string(it.Fingerprint),
			Label:       strings.TrimSpace(it.Name),
			Names:       append([]string{strings.TrimSpace(it.Name)}, it.Labels...),
		}
		if it.IsSelf {
			ref.Label = cmp.Or(ref.Label, "this desktop")
			ref.Reserved = []string{"this desktop", "local", "本机"}
		}
		ref.Label = cmp.Or(ref.Label, string(it.Fingerprint)) // 名字总是有的：真没有就写指纹
		refs = append(refs, ref)
	}
	return refs, nil
}

func (productionDevices) ExecutionDevices(ctx context.Context) ([]ctldoc.DeviceRef, error) {
	svc := automation_svc.Automation()
	if svc == nil {
		return nil, nil
	}
	devices, err := svc.ListExecDevices(ctx)
	if err != nil {
		return nil, err
	}
	refs := make([]ctldoc.DeviceRef, 0, len(devices))
	for _, d := range devices {
		if d == nil || d.Fingerprint == "" {
			continue
		}
		ref := ctldoc.DeviceRef{
			Fingerprint: string(d.Fingerprint),
			Label:       cmp.Or(strings.TrimSpace(d.Name), string(d.Fingerprint)),
			Names:       []string{strings.TrimSpace(d.Name)},
		}
		if d.IsCurrent {
			ref.Reserved = []string{"this desktop", "local", "本机"}
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// liveCLIModels 每次调用现取引擎配置的设备服务单例。
type liveCLIModels struct{}

func (liveCLIModels) ListEngineProfileCLIModels(ctx context.Context, req *engine_profile_svc.ListEngineProfileCLIModelsRequest) (*engine_profile_svc.ListCLIModelsResponse, error) {
	return engine_profile_svc.EngineDevice().ListEngineProfileCLIModels(ctx, req)
}

// liveMemory 每次调用现取 memory_svc 单例。
type liveMemory struct{}

func (liveMemory) SessionOwners(ctx context.Context, actor memory_entity.Actor) ([]memory_entity.Owner, error) {
	return memory_svc.Memory().SessionOwners(ctx, actor)
}

func (liveMemory) SessionVisible(ctx context.Context, actor memory_entity.Actor) (*memory_svc.VisibleMemory, error) {
	return memory_svc.Memory().SessionVisible(ctx, actor)
}

func (liveMemory) AllLayers(ctx context.Context) (*memory_svc.VisibleMemory, error) {
	return memory_svc.Memory().AllLayers(ctx)
}

func (liveMemory) Create(ctx context.Context, req *memory_svc.CreateRequest) (*memory_svc.CreateResult, error) {
	return memory_svc.Memory().Create(ctx, req)
}

func (liveMemory) Update(ctx context.Context, req *memory_svc.UpdateRequest) (*memory_svc.MemoryItem, error) {
	return memory_svc.Memory().Update(ctx, req)
}

func (liveMemory) Archive(ctx context.Context, id int64, actor memory_entity.Actor) (*memory_svc.MemoryItem, error) {
	return memory_svc.Memory().Archive(ctx, id, actor)
}

func (liveMemory) ListByOwner(ctx context.Context, owner memory_entity.Owner) (*memory_svc.OwnerList, error) {
	return memory_svc.Memory().ListByOwner(ctx, owner)
}

// ---- agents / departments ----

type orgSvcResources struct{}

func (orgSvcResources) ListAgents(ctx context.Context) ([]*agentrewire.CtlAgent, error) {
	org, err := department_svc.Department().Load(ctx, &department_svc.LoadOrgRequest{})
	if err != nil {
		return nil, err
	}
	ids, err := loadKeyIndex(ctx)
	if err != nil {
		return nil, err
	}
	// 一批取完全部成员的覆盖视图：不逐成员取整份执行设置。
	models, err := agent_svc.Agent().ListMemberModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlAgent, 0, len(org.Agents))
	for _, a := range org.Agents {
		doc := agentDocFrom(a)
		if m := models[a.ID]; m != nil {
			applyMemberEngine(doc, m, ids)
		}
		out = append(out, doc)
	}
	return out, nil
}

// applyMemberEngine 把成员服务的覆盖视图投影到文档上：存着的覆盖、它们对生效引擎配置适不
// 适用、这一层之后实际跑的值。引用换成 ctl 的数字 id；生效模型只写这一轮真用的那个来源。
func applyMemberEngine(doc *agentrewire.CtlAgent, v *agent_svc.MemberModelState, ids keyIndex) {
	if o := v.ModelOverride; o != nil {
		doc.ModelOverride = &agentrewire.CtlModelOverride{
			Source: o.Source, ProviderId: ids.providers[o.ProviderKey], ModelId: ids.models[o.ModelKey],
			Runtime: o.Runtime, CliModel: o.CLIModel,
		}
	}
	doc.ReasoningEffortOverride = v.ReasoningEffortOverride
	doc.ModelOverrideApplicable = v.ModelOverrideApplicable
	doc.ModelOverrideUnavailable = v.ModelOverrideUnavailable
	doc.ReasoningEffortOverrideApplicable = v.ReasoningEffortOverrideApplicable
	if v.EffectiveModel.ProviderKey != "" {
		doc.EffectiveModelId = ids.models[v.EffectiveModel.ModelKey]
	} else {
		doc.EffectiveCliModel = v.EffectiveModel.CLIModel
	}
	doc.EffectiveReasoningEffort = v.EffectiveReasoningEffort
}

func (orgSvcResources) ListDepartments(ctx context.Context) ([]*agentrewire.CtlDepartment, error) {
	org, err := department_svc.Department().Load(ctx, &department_svc.LoadOrgRequest{})
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlDepartment, 0, len(org.Departments))
	for _, d := range org.Departments {
		out = append(out, departmentDocFrom(d))
	}
	return out, nil
}

// agentDocFrom 投影一位成员；engineId 是它生效的引擎配置（与 CtlEngine.id 同一套 id），
// engineFollows = 那份配置是继承来的（部门链或账号默认）。
func agentDocFrom(a *department_svc.AgentItem) *agentrewire.CtlAgent {
	doc := &agentrewire.CtlAgent{
		Id:           a.ID,
		SyncId:       a.SyncID,
		Name:         a.Name,
		Description:  a.Description,
		DepartmentId: a.DepartmentID,
		Pinned:       a.Pinned,
		AvatarColor:  a.AvatarColor,
		AvatarIcon:   a.AvatarIcon,
		SystemBadge:  a.SystemBadge,
	}
	if e := a.EffectiveEngine; e != nil {
		doc.EngineId = e.EngineProfileID
		doc.EngineFollows = e.Source != department_svc.EngineSourceMember
	}
	return doc
}

func departmentDocFrom(d *department_svc.DepartmentItem) *agentrewire.CtlDepartment {
	return &agentrewire.CtlDepartment{
		Id:          d.ID,
		Name:        d.Name,
		Description: d.Description,
		Icon:        d.Icon,
		AccentColor: d.AccentColor,
		ParentId:    d.ParentID,
		LeadAgentId: d.LeadAgentID,
	}
}

// ---- projects ----

type projectSvcResources struct{}

func (projectSvcResources) ListProjects(ctx context.Context) ([]*agentrewire.CtlProject, error) {
	tree, err := project_svc.Default().ListTree(ctx)
	if err != nil {
		return nil, err
	}
	var out []*agentrewire.CtlProject
	var walk func(nodes []*project_svc.ProjectNode) error
	walk = func(nodes []*project_svc.ProjectNode) error {
		for _, n := range nodes {
			if n == nil || n.Project == nil {
				continue
			}
			detail, err := project_svc.Default().Get(ctx, n.Project.ID)
			if err != nil {
				return err
			}
			locs, err := project_location_svc.Default().ListByProject(ctx, n.Project.ID)
			if err != nil {
				return err
			}
			out = append(out, projectDocFrom(n.Project, detail.DirectMembers, locs))
			if err := walk(n.Children); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(tree); err != nil {
		return nil, err
	}
	return out, nil
}

// projectDocFrom：成员只取直接成员（增减成员改的就是它们）；设备用指纹标识。
func projectDocFrom(
	p *project_entity.Project,
	members []*project_svc.ProjectAgentMember,
	locs []*project_location_svc.ProjectLocationView,
) *agentrewire.CtlProject {
	doc := &agentrewire.CtlProject{
		Id:          p.ID,
		ParentId:    p.ParentID,
		Name:        p.Name,
		Icon:        p.Icon,
		Color:       p.Color,
		Description: p.Description,
		Path:        p.Path,
		SyncId:      p.SyncID,
	}
	for _, m := range members {
		doc.MemberAgentIds = append(doc.MemberAgentIds, m.AgentID)
	}
	for _, l := range locs {
		doc.Locations = append(doc.Locations, &agentrewire.CtlProjectLocation{
			DeviceId:   string(l.DeviceFingerprint),
			DeviceName: l.DeviceName,
			Path:       l.Path,
		})
	}
	return doc
}

// ---- providers / models ----

type providerSvcResources struct{}

func (providerSvcResources) ListProviders(ctx context.Context) ([]*agentrewire.CtlProvider, error) {
	svc := llm_provider_svc.LLMProvider()
	resp, err := svc.List(ctx, &llm_provider_svc.ListProvidersRequest{})
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlProvider, 0, len(resp.Items))
	for _, p := range resp.Items {
		refs, err := svc.ProviderRefCounts(ctx, &llm_provider_svc.ProviderRefCountsRequest{ProviderKey: p.ProviderKey})
		if err != nil {
			return nil, err
		}
		out = append(out, providerDocFrom(p, refs.Counts.EngineProfiles))
	}
	return out, nil
}

func (providerSvcResources) ListModels(ctx context.Context) ([]*agentrewire.CtlModel, error) {
	svc := llm_provider_svc.LLMProvider()
	models, err := listAllModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlModel, 0, len(models))
	for _, m := range models {
		refs, err := svc.ModelRefCounts(ctx, &llm_provider_svc.ModelRefCountsRequest{ModelKey: m.ModelKey})
		if err != nil {
			return nil, err
		}
		out = append(out, modelDocFrom(m, refs.Counts.EngineProfiles))
	}
	return out, nil
}

// listAllModels 按提供方逐个列出全部模型。
func listAllModels(ctx context.Context) ([]*llm_provider_svc.ModelItem, error) {
	svc := llm_provider_svc.LLMProvider()
	providers, err := svc.List(ctx, &llm_provider_svc.ListProvidersRequest{})
	if err != nil {
		return nil, err
	}
	var out []*llm_provider_svc.ModelItem
	for _, p := range providers.Items {
		models, err := svc.ListModels(ctx, &llm_provider_svc.ListModelsRequest{ID: p.ID})
		if err != nil {
			return nil, err
		}
		out = append(out, models.Items...)
	}
	return out, nil
}

// providerDocFrom：API key 用服务层的掩码，明文从不经过这里。
func providerDocFrom(p *llm_provider_svc.ProviderItem, engineProfileRefs int64) *agentrewire.CtlProvider {
	return &agentrewire.CtlProvider{
		Id:              p.ID,
		Name:            p.Name,
		Type:            p.Type,
		BaseUrl:         p.BaseURL,
		Enabled:         p.Enabled,
		ApiKey:          p.MaskedAPIKey,
		ApiKeySet:       p.HasAPIKey,
		DefaultModelKey: p.DefaultModelKey,
		BackendRefs:     int32(engineProfileRefs),
		SyncId:          p.ProviderKey,
	}
}

func modelDocFrom(m *llm_provider_svc.ModelItem, engineProfileRefs int64) *agentrewire.CtlModel {
	return &agentrewire.CtlModel{
		Id:            m.ID,
		ProviderId:    m.ProviderID,
		Key:           m.ModelKey,
		ModelId:       m.ModelID,
		Name:          m.Name,
		ContextWindow: int64(m.ContextWindow),
		// 填了就用填的,留空跟随模型资料;都没有时为 0。
		EffectiveContextWindow: int64(cmp.Or(m.ContextWindow, m.CatalogContextWindow)),
		MaxOutput:              int64(m.MaxOutput),
		Enabled:                m.Enabled,
		IsDefault:              m.IsDefault,
		TextOnly:               m.TextOnly,
		BackendRefs:            int32(engineProfileRefs),
	}
}

// keyIndex 把引擎配置上的提供方 / 模型 key 换成 ctl 契约里的数字 id。
type keyIndex struct {
	providers map[string]int64
	models    map[string]int64
}

func loadKeyIndex(ctx context.Context) (keyIndex, error) {
	ids := keyIndex{providers: map[string]int64{}, models: map[string]int64{}}
	providers, err := llm_provider_svc.LLMProvider().List(ctx, &llm_provider_svc.ListProvidersRequest{})
	if err != nil {
		return ids, err
	}
	for _, p := range providers.Items {
		ids.providers[p.ProviderKey] = p.ID
	}
	models, err := listAllModels(ctx)
	if err != nil {
		return ids, err
	}
	for _, m := range models {
		ids.models[m.ModelKey] = m.ID
	}
	return ids, nil
}

// ---- engines ----

type engineSvcResources struct{}

func (engineSvcResources) ListEngines(ctx context.Context) ([]*agentrewire.CtlEngine, error) {
	resp, err := engine_profile_svc.EngineProfile().List(ctx, &engine_profile_svc.ListEngineProfilesRequest{})
	if err != nil {
		return nil, err
	}
	ids, err := loadKeyIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlEngine, 0, len(resp.Items))
	for _, e := range resp.Items {
		doc, err := engineDocFrom(e, ids)
		if err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, nil
}

// engineDocFrom：类型独占设置按同步契约的形状收进 config_json；引擎配置没有设备、CLI 路径
// 与任何凭据，所以文档里也没有。
func engineDocFrom(e *engine_profile_svc.EngineProfileItem, ids keyIndex) (*agentrewire.CtlEngine, error) {
	env, err := engine_profile_entity.ParseEnvJSON(e.EnvJSON)
	if err != nil {
		return nil, fmt.Errorf("engine %d: parse env_json: %w", e.ID, err)
	}
	cfg := syncwire.EngineProfileConfig{
		Sandbox:               e.Sandbox,
		Approval:              e.Approval,
		DefaultPermissionMode: e.DefaultPermissionMode,
		DefaultModel:          e.DefaultModel,
		OpenClawGatewayURL:    e.OpenClawGatewayURL,
		OpenClawAgentID:       e.OpenClawAgentID,
		OpenClawDefaultModel:  e.OpenClawDefaultModel,
		OpenClawSessionMode:   e.OpenClawSessionMode,
		HermesURL:             e.HermesURL,
		HermesAuthProvider:    e.HermesAuthProvider,
		HermesUserID:          e.HermesUserID,
		ACPCommand:            e.ACPCommand,
		ACPArgs:               e.ACPArgs,
	}
	if len(e.ModelRoutes) > 0 {
		routes, err := json.Marshal(e.ModelRoutes)
		if err != nil {
			return nil, fmt.Errorf("engine %d: encode model routes: %w", e.ID, err)
		}
		cfg.ModelRoutes = routes
	}
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("engine %d: encode config: %w", e.ID, err)
	}
	return &agentrewire.CtlEngine{
		Id: e.ID, Name: e.Name, Type: e.Type, ProviderId: ids.providers[e.LLMProviderKey], ModelId: ids.models[e.LLMModelKey],
		ReasoningEffort: e.ReasoningEffort, Env: env, ConfigJson: string(configJSON), SyncId: e.SyncID,
	}, nil
}
