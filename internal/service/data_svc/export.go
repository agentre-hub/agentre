package data_svc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/internal/buildinfo"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/department_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/department_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo"
)

const (
	deptExportKeyPrefix  = "dept-"
	agentExportKeyPrefix = "ag-"
)

// Export 收集所选 scope 快照并返回 JSON bytes。
func (s *dataSvc) Export(ctx context.Context, req *ExportRequest) (*ExportResult, error) {
	if err := ValidateScopes(ctx, req.Scopes); err != nil {
		return nil, err
	}
	set := scopeSet(req.Scopes)

	bundle := BundleV1{
		Format:          BundleFormat,
		Version:         BundleVersion,
		ExportedAt:      time.UnixMilli(s.now()).Format(time.RFC3339),
		ExportedFrom:    BundleOrigin{Commit: buildinfo.CommitID},
		Scopes:          req.Scopes,
		SecretsIncluded: req.IncludeSecrets,
	}
	summary := map[string]int{}

	if _, ok := set[ScopeLLMProviders]; ok {
		rows, err := llm_provider_repo.LLMProvider().List(ctx)
		if err != nil {
			return nil, err
		}
		bundle.Items.LLMProviders = make([]BundleLLMProvider, 0, len(rows))
		for _, r := range rows {
			item, err := toBundleProvider(ctx, r, req.IncludeSecrets)
			if err != nil {
				return nil, err
			}
			bundle.Items.LLMProviders = append(bundle.Items.LLMProviders, item)
		}
		summary[string(ScopeLLMProviders)] = len(bundle.Items.LLMProviders)
	}
	if _, ok := set[ScopeRemoteDevices]; ok {
		rows, err := remote_device_repo.PairedAgentred().List(ctx)
		if err != nil {
			return nil, err
		}
		bundle.Items.RemoteDevices = make([]BundleRemoteDevice, 0, len(rows))
		for _, r := range rows {
			bundle.Items.RemoteDevices = append(bundle.Items.RemoteDevices, toBundleDevice(r, req.IncludeSecrets))
		}
		summary[string(ScopeRemoteDevices)] = len(bundle.Items.RemoteDevices)
	}

	// 引擎配置 exportKey：engine-profiles 与 organization 共用同一份。organization 里有
	// 引擎引用而没选 engine-profiles 时（见下）也要建，条目只在选了 scope 时才写进包。
	var engineKey map[int64]string
	if _, ok := set[ScopeEngineProfiles]; ok {
		profiles, keys, err := s.assignEngineKeys(ctx)
		if err != nil {
			return nil, err
		}
		engineKey = keys
		bundle.Items.EngineProfiles = make([]BundleEngineProfile, 0, len(profiles))
		for _, p := range profiles {
			bundle.Items.EngineProfiles = append(bundle.Items.EngineProfiles, toBundleEngineProfile(p, keys[p.ID]))
		}
		summary[string(ScopeEngineProfiles)] = len(bundle.Items.EngineProfiles)
	}
	if _, ok := set[ScopeDevicePrefs]; ok {
		if err := s.exportDevicePrefs(ctx, &bundle); err != nil {
			return nil, err
		}
		summary[string(ScopeDevicePrefs)] = len(bundle.Items.DevicePrefs) + len(bundle.Items.DeviceCLIPaths)
	}

	if _, ok := set[ScopeOrganization]; ok {
		// 先 list 全部 department + agent,再分配 exportKey,最后串好 parent / lead / 引擎 ref
		depts, err := department_repo.Department().List(ctx)
		if err != nil {
			return nil, err
		}
		agents, err := agent_repo.Agent().List(ctx)
		if err != nil {
			return nil, err
		}
		if engineKey == nil && orgReferencesEngine(depts, agents) {
			if _, engineKey, err = s.assignEngineKeys(ctx); err != nil {
				return nil, err
			}
		}

		deptKey := make(map[int64]string, len(depts))
		agentKey := make(map[int64]string, len(agents))
		for _, d := range depts {
			deptKey[d.ID] = deptExportKeyPrefix + s.newUUID()
		}
		for _, a := range agents {
			agentKey[a.ID] = agentExportKeyPrefix + s.newUUID()
		}

		bundle.Items.Departments = make([]BundleDepartment, 0, len(depts))
		for _, d := range depts {
			bundle.Items.Departments = append(bundle.Items.Departments, toBundleDept(d, deptKey, agentKey, engineKey))
		}
		bundle.Items.Agents = make([]BundleAgent, 0, len(agents))
		for _, a := range agents {
			bundle.Items.Agents = append(bundle.Items.Agents, toBundleAgent(a, deptKey, agentKey, engineKey))
		}
		summary[string(ScopeOrganization)] = len(bundle.Items.Departments) + len(bundle.Items.Agents)
	}

	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, i18n.NewError(ctx, code.DataExportEncodeFailed)
	}
	return &ExportResult{JSON: raw, Summary: summary}, nil
}

// toBundleProvider 把 Provider 行 + 其全部子模型合成为新 1→N bundle 形状。
// 单模型投影(provider.Model/MaxOutput/ContextWindow)已移除:连接配置留在
// Provider 层,稳定 ModelKey/ModelID 与 token 元数据逐条落到 Models,defaultModelKey
// 指回默认启用模型。APIKey 只在 includeSecrets 时带出。
func toBundleProvider(ctx context.Context, p *llm_provider_entity.LLMProvider, secrets bool) (BundleLLMProvider, error) {
	apiKey := ""
	if secrets {
		apiKey = p.APIKey
	}
	models, err := llm_provider_repo.LLMProvider().ListModels(ctx, p.ID)
	if err != nil {
		return BundleLLMProvider{}, err
	}
	out := BundleLLMProvider{
		ProviderKey:     p.ProviderKey,
		Type:            p.Type,
		Name:            p.Name,
		BaseURL:         p.BaseURL,
		Enabled:         p.IsEnabled(),
		DefaultModelKey: p.DefaultModelKey,
		APIKey:          apiKey,
		Models:          make([]BundleLLMProviderModel, 0, len(models)),
		Reach:           toBundleReach(p),
	}
	for _, m := range models {
		out.Models = append(out.Models, BundleLLMProviderModel{
			ModelKey:      m.ModelKey,
			ModelID:       m.ModelID,
			Name:          m.Name,
			ContextWindow: m.ContextWindow,
			MaxOutput:     m.MaxOutput,
			Enabled:       m.IsEnabled(),
		})
	}
	return out, nil
}

func toBundleDevice(d *paired_agentred_entity.PairedAgentred, secrets bool) BundleRemoteDevice {
	pem := ""
	if secrets {
		pem = d.TLSCertPEM
	}
	return BundleRemoteDevice{
		InstanceUUID: d.InstanceUUID, Name: d.Name, URL: d.URL,
		DaemonFingerprint: d.DaemonFingerprint, TLSMode: d.TLSMode, TLSCertPEM: pem,
		PairedAt: d.PairedAt,
	}
}

func toBundleDept(d *department_entity.Department, deptKey, agentKey, engineKey map[int64]string) BundleDepartment {
	out := BundleDepartment{
		ExportKey: deptKey[d.ID],
		Name:      d.Name, Description: d.Description, Icon: d.Icon, AccentColor: d.AccentColor,
		SortOrder: d.SortOrder,
	}
	if d.ParentID > 0 {
		out.ParentKey = deptKey[d.ParentID]
	}
	if d.LeadAgentID > 0 {
		out.LeadAgentKey = agentKey[d.LeadAgentID]
	}
	if d.DefaultEngineProfileID > 0 {
		out.DefaultEngineKey = engineKey[d.DefaultEngineProfileID]
	}
	return out
}

func toBundleAgent(a *agent_entity.Agent, deptKey, agentKey, engineKey map[int64]string) BundleAgent {
	out := BundleAgent{
		ExportKey: agentKey[a.ID],
		Name:      a.Name, Description: a.Description,
		AvatarColor: a.AvatarColor, AvatarIcon: a.AvatarIcon, AvatarDataURL: a.AvatarDataURL,
		SystemBadge: a.SystemBadge,
		SortOrder:   a.SortOrder, PromptJSON: a.PromptJSON,
	}
	if a.DepartmentID > 0 {
		out.DepartmentKey = deptKey[a.DepartmentID]
	}
	if a.ParentAgentID > 0 {
		out.ParentAgentKey = agentKey[a.ParentAgentID]
	}
	applyAgentEngineToBundle(&out, a, engineKey)
	return out
}

// orgReferencesEngine 报告部门或成员里有没有引擎配置引用：没有就不必为 organization
// scope 单独去读引擎配置。
func orgReferencesEngine(depts []*department_entity.Department, agents []*agent_entity.Agent) bool {
	for _, d := range depts {
		if d.DefaultEngineProfileID > 0 {
			return true
		}
	}
	for _, a := range agents {
		if a.EngineProfileID > 0 {
			return true
		}
	}
	return false
}
