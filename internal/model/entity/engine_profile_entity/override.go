package engine_profile_entity

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// OverrideProfile 是判定成员模型 / 力度覆盖（dispatch.ApplyMemberOverride）要看的那几项
// （spec 2026-12-10）。与 agentred / server 手里的载荷走同一条 dispatch.OverrideProfileFrom；
// 桌面端各处判定都从这里取，字段口径只有这一份。
func (p *EngineProfile) OverrideProfile() dispatch.OverrideProfile {
	return dispatch.OverrideProfileFrom(syncwire.EngineProfilePayload{
		Type:            p.Type,
		ProviderKey:     p.LLMProviderKey,
		ModelKey:        p.LLMModelKey,
		ReasoningEffort: p.ReasoningEffort,
		Config:          p.Config(),
	})
}
