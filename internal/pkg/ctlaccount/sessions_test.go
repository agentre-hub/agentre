package ctlaccount

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 一条没钉模型（跟随）的会话，get session 的 model 是它那位成员这一层之后实际跑的模型
// （spec 2026-12-10：会话 > 成员 > 引擎配置）：成员的覆盖适用时就是成员设定的那个，否则是
// 引擎配置的固定模型。提供方默认 / CLI 默认时不知道是哪个，交回空串 —— 不猜。
func TestSessionModel_GivenAFollowingSession_ThenTheAgentsEffectiveModelRunsOverTheEngines(t *testing.T) {
	agentDoc := func(a *agentrewire.CtlAgent) *agentrewire.CtlResource {
		return &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: a}}
	}
	catalog := func(a *agentrewire.CtlAgent) Catalog {
		return fixedCatalog(t, map[agentrewire.CtlKind][]*agentrewire.CtlResource{
			agentrewire.CtlKind_CTL_KIND_AGENT: {agentDoc(a)},
			agentrewire.CtlKind_CTL_KIND_ENGINE: {
				{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{Id: 5, Type: "codex", ProviderId: 7, ModelId: 21}}},
				{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{Id: 6, Type: "claudecode"}}},
			},
			agentrewire.CtlKind_CTL_KIND_MODEL: {
				{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{Id: 21, ProviderId: 7, ModelId: "openai/gpt-5.1"}}},
				{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{Id: 22, ProviderId: 7, ModelId: "openai/gpt-5.1-mini"}}},
			},
		})
	}
	providerOverride := func(model int64) *agentrewire.CtlModelOverride {
		return &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 7, ModelId: model}
	}

	cases := []struct {
		name    string
		agent   *agentrewire.CtlAgent
		backend string
		want    string
	}{
		{"member override applies → the member's model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(22), ModelOverrideApplicable: true, EffectiveModelId: 22}, "codex", "openai/gpt-5.1-mini"},
		{"member chose the provider default → unknown, not the engine's fixed model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(0), ModelOverrideApplicable: true}, "codex", ""},
		{"no override → the effective (engine's) model", &agentrewire.CtlAgent{EngineId: 5, EffectiveModelId: 21}, "codex", "openai/gpt-5.1"},
		{"no effective value reported → falls back to the engine's model", &agentrewire.CtlAgent{EngineId: 5}, "codex", "openai/gpt-5.1"},
		{"override does not apply → the engine's model", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 9, ModelId: 99}, EffectiveModelId: 21}, "codex", "openai/gpt-5.1"},
		{"CLI login with a member CLI model → that model", &agentrewire.CtlAgent{EngineId: 6,
			ModelOverride:           &agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"},
			ModelOverrideApplicable: true, EffectiveCliModel: "opus"}, "claudecode", "opus"},
		{"CLI login on the CLI default → unknown", &agentrewire.CtlAgent{EngineId: 6}, "claudecode", ""},
		{"the session runs another runtime than the agent's engine → unknown", &agentrewire.CtlAgent{EngineId: 5,
			ModelOverride: providerOverride(22), ModelOverrideApplicable: true, EffectiveModelId: 22}, "claudecode", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.agent.SyncId = "ag-1"
			a := &Client{cat: catalog(c.agent)}
			assert.Equal(t, c.want, a.sessionModel(modelChoice{}, "ag-1", c.backend))
		})
	}
}
