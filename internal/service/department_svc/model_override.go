package department_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// pendingOverrideLabel 一名成员适用的供应商覆盖，型号名等整批读完供应商与模型再填。
type pendingOverrideLabel struct {
	view        *AgentModelOverrideView
	providerKey string
	modelKey    string
}

// memberModelOverride 成员在生效配置上适用的模型覆盖（判定只有共享规则一份）；没设、不适用
// 或没有生效配置时为 nil。供应商来源的型号名留给 resolveOverrideLabels 批量填。
func memberModelOverride(a *agent_entity.Agent, eff *EffectiveEngine) (*AgentModelOverrideView, *pendingOverrideLabel) {
	o := a.GetMemberOverride().Model
	if o == nil || eff == nil || eff.Profile == nil {
		return nil, nil
	}
	if !a.MemberModelFor(overrideProfileOf(eff.Profile)).ModelOverridden {
		return nil, nil
	}
	view := &AgentModelOverrideView{Source: o.Source}
	if o.Source == syncwire.ModelOverrideSourceCLI {
		view.Label = o.CLIModel
		return view, nil
	}
	return view, &pendingOverrideLabel{view: view, providerKey: o.ProviderKey, modelKey: o.ModelKey}
}

// overrideProfileOf 把一份引擎配置换成共享判定要的那几项（与 agent_svc / agentred / server
// 走同一条 dispatch.OverrideProfileFrom，字段口径不会分叉）。
func overrideProfileOf(p *engine_profile_entity.EngineProfile) dispatch.OverrideProfile {
	return dispatch.OverrideProfileFrom(syncwire.EngineProfilePayload{
		Type:            p.Type,
		ProviderKey:     p.LLMProviderKey,
		ModelKey:        p.LLMModelKey,
		ReasoningEffort: p.ReasoningEffort,
		Config:          p.Config(),
	})
}

// resolveOverrideLabels 两次批量读（供应商、模型）填出供应商覆盖的型号名，口径见
// AgentModelOverrideView。没有待填的就不读。
func (s *departmentSvc) resolveOverrideLabels(ctx context.Context, pending []*pendingOverrideLabel) error {
	if len(pending) == 0 {
		return nil
	}
	providerKeys := make([]string, 0, len(pending))
	seen := map[string]bool{}
	for _, p := range pending {
		if !seen[p.providerKey] {
			seen[p.providerKey] = true
			providerKeys = append(providerKeys, p.providerKey)
		}
	}
	providers, err := s.llmProviders.ListByKeysAnyStatus(ctx, providerKeys)
	if err != nil {
		return err
	}
	// 每条要查的模型：固定模型是它自己，「该供应商默认」是供应商当前的默认模型。
	modelKeyOf := func(p *pendingOverrideLabel) string {
		if p.modelKey != "" {
			return p.modelKey
		}
		if prov := providers[p.providerKey]; prov != nil {
			return prov.DefaultModelKey
		}
		return ""
	}
	modelKeys := make([]string, 0, len(pending))
	seen = map[string]bool{}
	for _, p := range pending {
		if k := modelKeyOf(p); k != "" && !seen[k] {
			seen[k] = true
			modelKeys = append(modelKeys, k)
		}
	}
	if len(modelKeys) > 0 {
		models, err := s.llmProviders.BatchFindModelsByKey(ctx, modelKeys)
		if err != nil {
			return err
		}
		for _, p := range pending {
			if m := models[modelKeyOf(p)]; m != nil {
				p.view.Label = m.Name
				if p.view.Label == "" {
					p.view.Label = m.ModelID
				}
			}
		}
	}
	for _, p := range pending {
		if p.view.Label != "" {
			continue
		}
		switch prov := providers[p.providerKey]; {
		case p.modelKey != "":
			p.view.Label = p.modelKey
		case prov != nil && prov.Name != "":
			p.view.Label = prov.Name
		default:
			p.view.Label = p.providerKey
		}
	}
	return nil
}
