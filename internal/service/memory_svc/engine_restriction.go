package memory_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// 一个引擎配置的会话带多少记忆。取值与 chat_svc.MemoryLevel 一致，由宿主注入的
// TierFunc 给出；memory_svc 不能 import chat_svc（chat_svc 依赖 memory_svc），
// 判档因此走函数端口。
const (
	TierFull      = "full"
	TierSummaries = "summaries"
	TierNone      = "none"
)

// 受限原因（spec 2026-11-11「让用户知道哪里不带」）。判档只看生效引擎配置的运行时，
// 不再逐台设备看，所以没有「那台设备需要升级」这一种。
const (
	ReasonBuiltinSummaries   = "builtin_summaries"   // 内置运行时只能读摘要
	ReasonUnsupportedBackend = "unsupported_backend" // 这个运行时不支持
)

// TierFunc 按引擎配置的运行时能力集与运行时类型判档，返回 TierFull / TierSummaries / TierNone。
type TierFunc func(caps capability.Capabilities, runtimeType string) string

// EffectiveEngine 是成员生效的引擎配置及判档所需的事实。
type EffectiveEngine struct {
	ID          int64
	Name        string
	RuntimeType string
	Caps        capability.Capabilities
}

// EngineRestriction 生效的引擎配置不带记忆或只读摘要时的说明。
type EngineRestriction struct {
	EngineID   int64  `json:"engineId"`
	EngineName string `json:"engineName"`
	Level      string `json:"level"`
	Reason     string `json:"reason"`
}

// EngineAdvisor 判定一个 agent 生效的引擎配置是否带不全记忆。
type EngineAdvisor struct {
	source EngineSource
	tier   TierFunc
}

func NewEngineAdvisor(source EngineSource, tier TierFunc) *EngineAdvisor {
	return &EngineAdvisor{source: source, tier: tier}
}

// Restriction 返回那一条限制；完整支持或没有生效的引擎配置时返回 nil。
func (a *EngineAdvisor) Restriction(ctx context.Context, agentID int64) (*EngineRestriction, error) {
	engine, err := a.source.EffectiveEngine(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if engine == nil {
		return nil, nil
	}
	level := a.tier(engine.Caps, engine.RuntimeType)
	if level == TierFull {
		return nil, nil
	}
	return &EngineRestriction{
		EngineID: engine.ID, EngineName: engine.Name,
		Level: level, Reason: reasonFor(level),
	}, nil
}

func reasonFor(level string) string {
	if level == TierSummaries {
		return ReasonBuiltinSummaries
	}
	return ReasonUnsupportedBackend
}
