package department_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// MemberModels 见接口注释。
func (s *departmentSvc) MemberModels(
	ctx context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile,
) (map[int64]dispatch.MemberModel, error) {
	models, _, err := s.memberModels(ctx, agents, profiles, false)
	return models, err
}

// memberModels 一批成员的覆盖落到各自生效配置上之后的结果，供应商来源的固定模型按目录核对一次
// （两次批量读）。withLabels 时目录还带上组织索引写型号名要的那几项（「该供应商默认」的供应商
// 与它的默认模型），LoadOrg 用同一份读完的目录写型号名，不再读第二遍。
func (s *departmentSvc) memberModels(
	ctx context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile, withLabels bool,
) (map[int64]dispatch.MemberModel, *overrideCatalog, error) {
	out := make(map[int64]dispatch.MemberModel, len(agents))
	var lookups []*syncwire.ModelOverride
	for _, a := range agents {
		p := profiles[a.ID]
		if p == nil {
			continue
		}
		m := a.MemberModelFor(p.OverrideProfile())
		out[a.ID] = m
		o := a.GetMemberOverride().Model
		if m.ModelOverridden && (dispatch.HasModelTarget(o) || withLabels && o.Source == syncwire.ModelOverrideSourceProvider) {
			lookups = append(lookups, o)
		}
	}
	catalog, err := s.loadOverrideCatalog(ctx, lookups)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range agents {
		m, ok := out[a.ID]
		if !ok || !m.ModelOverridden {
			continue
		}
		if o := a.GetMemberOverride().Model; dispatch.HasModelTarget(o) && !catalog.targetUsable(o) {
			out[a.ID] = m.WithUnavailableModelTarget(profiles[a.ID].OverrideProfile())
		}
	}
	return out, catalog, nil
}

// overrideCatalog 是核对 / 命名一批供应商覆盖读到的供应商（任意状态）与模型（未删除）。
type overrideCatalog struct {
	providers map[string]*llm_provider_entity.LLMProvider
	models    map[string]*llm_provider_model_entity.LLMProviderModel
}

// loadOverrideCatalog 两次批量读：覆盖涉及的供应商，固定模型与「该供应商默认」那家的默认模型。
// 没有要读的就不读。
func (s *departmentSvc) loadOverrideCatalog(ctx context.Context, overrides []*syncwire.ModelOverride) (*overrideCatalog, error) {
	c := &overrideCatalog{}
	if len(overrides) == 0 {
		return c, nil
	}
	var err error
	c.providers, err = s.llmProviders.ListByKeysAnyStatus(ctx, distinct(overrides, func(o *syncwire.ModelOverride) string {
		return o.ProviderKey
	}))
	if err != nil {
		return nil, err
	}
	modelKeys := distinct(overrides, c.modelKeyOf)
	if len(modelKeys) > 0 {
		if c.models, err = s.llmProviders.BatchFindModelsByKey(ctx, modelKeys); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func distinct(overrides []*syncwire.ModelOverride, key func(*syncwire.ModelOverride) string) []string {
	out := make([]string, 0, len(overrides))
	seen := map[string]bool{}
	for _, o := range overrides {
		if k := key(o); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

// modelKeyOf 一条覆盖要查的模型：固定模型是它自己，「该供应商默认」是供应商当前的默认模型。
func (c *overrideCatalog) modelKeyOf(o *syncwire.ModelOverride) string {
	if o.ModelKey != "" {
		return o.ModelKey
	}
	if prov := c.providers[o.ProviderKey]; prov != nil {
		return prov.DefaultModelKey
	}
	return ""
}

// targetUsable 固定模型还能不能跑：模型在、已启用、属于所选供应商（与这一轮的
// chat_svc/sessionengine 同一口径）。
func (c *overrideCatalog) targetUsable(o *syncwire.ModelOverride) bool {
	model := c.models[o.ModelKey]
	if !model.IsEnabled() {
		return false
	}
	prov := c.providers[o.ProviderKey]
	return prov != nil && prov.ID == model.ProviderID
}

// overrideView 组织索引行尾那一点模型覆盖（判定只有共享规则一份，固定模型已核对过目录）；
// 没设、不适用、目标失效或没有生效配置时为 nil。型号名的口径见 AgentModelOverrideView。
func (c *overrideCatalog) overrideView(a *agent_entity.Agent, m dispatch.MemberModel) *AgentModelOverrideView {
	o := a.GetMemberOverride().Model
	if o == nil || !m.ModelOverridden {
		return nil
	}
	view := &AgentModelOverrideView{Source: o.Source}
	if o.Source == syncwire.ModelOverrideSourceCLI {
		view.Label = o.CLIModel
		return view
	}
	if model := c.models[c.modelKeyOf(o)]; model != nil {
		view.Label = model.DisplayName()
		return view
	}
	if prov := c.providers[o.ProviderKey]; prov != nil && prov.Name != "" {
		view.Label = prov.Name
	} else {
		view.Label = o.ProviderKey
	}
	return view
}
