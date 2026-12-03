package memory_svc

import "context"

//go:generate mockgen -source deps.go -destination mock_memory_svc/mock_deps.go -package mock_memory_svc

// EngineSource 是 EngineAdvisor 读 agent 生效引擎配置的窄端口：宿主（internal/app）
// 按成员生效的引擎配置的运行时能力实现它。能力未知的运行时由实现直接略去 —— 不知道
// 就不下结论。
type EngineSource interface {
	EffectiveEngine(ctx context.Context, agentID int64) (*EffectiveEngine, error)
}
