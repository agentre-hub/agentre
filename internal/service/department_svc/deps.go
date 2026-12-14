package department_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
)

//go:generate mockgen -source deps.go -destination mock_deps/mock_deps.go -package mock_deps

// AgentPort is department_svc's narrow view of agent_repo.AgentRepo (ISP): only the
// agent lookups/mutations this package needs to load the org summary and to
// move/reparent/delete departments, not the full ~19-method surface.
// agent_repo.Agent() satisfies it structurally.
type AgentPort interface {
	List(ctx context.Context) ([]*agent_entity.Agent, error)
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
	ListByDepartment(ctx context.Context, departmentID int64) ([]*agent_entity.Agent, error)
	FindSystem(ctx context.Context) (*agent_entity.Agent, error)
	UpdatePlacement(ctx context.Context, id, departmentID, parentAgentID int64, sortOrder int) error
	Delete(ctx context.Context, id int64) error
}

// EngineProfilePort is department_svc's narrow view of engine_profile_repo.EngineProfileRepo
// (ISP): the lookups the department engine chain needs (spec 2026-11-25 决策 3), plus the
// active listing LoadOrg resolves every member's effective profile against in one read.
// engine_profile_repo.EngineProfile() satisfies it structurally.
type EngineProfilePort interface {
	Find(ctx context.Context, id int64) (*engine_profile_entity.EngineProfile, error)
	FindAccountDefault(ctx context.Context) (*engine_profile_entity.EngineProfile, error)
	List(ctx context.Context) ([]*engine_profile_entity.EngineProfile, error)
}

// LLMProviderPort is department_svc's narrow view of llm_provider_repo.LLMProviderRepo (ISP):
// LoadOrg resolves the display name of every applicable member model override (spec
// 2026-12-10「组织索引」) in two batched reads. Both skip the keychain — only names are needed.
// llm_provider_repo.LLMProvider() satisfies it structurally.
type LLMProviderPort interface {
	ListByKeysAnyStatus(ctx context.Context, keys []string) (map[string]*llm_provider_entity.LLMProvider, error)
	BatchFindModelsByKey(ctx context.Context, keys []string) (map[string]*llm_provider_model_entity.LLMProviderModel, error)
}

// agentRepoDelegate / engineProfileRepoDelegate 生产实现:懒解析对应的仓储单例,兼容
// bootstrap 接线早于 Register 的时序。

type agentRepoDelegate struct{}

func (agentRepoDelegate) List(ctx context.Context) ([]*agent_entity.Agent, error) {
	return agent_repo.Agent().List(ctx)
}

func (agentRepoDelegate) Find(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	return agent_repo.Agent().Find(ctx, id)
}

func (agentRepoDelegate) ListByDepartment(ctx context.Context, departmentID int64) ([]*agent_entity.Agent, error) {
	return agent_repo.Agent().ListByDepartment(ctx, departmentID)
}

func (agentRepoDelegate) FindSystem(ctx context.Context) (*agent_entity.Agent, error) {
	return agent_repo.Agent().FindSystem(ctx)
}

func (agentRepoDelegate) UpdatePlacement(ctx context.Context, id, departmentID, parentAgentID int64, sortOrder int) error {
	return agent_repo.Agent().UpdatePlacement(ctx, id, departmentID, parentAgentID, sortOrder)
}

func (agentRepoDelegate) Delete(ctx context.Context, id int64) error {
	return agent_repo.Agent().Delete(ctx, id)
}

type engineProfileRepoDelegate struct{}

func (engineProfileRepoDelegate) Find(ctx context.Context, id int64) (*engine_profile_entity.EngineProfile, error) {
	return engine_profile_repo.EngineProfile().Find(ctx, id)
}

func (engineProfileRepoDelegate) FindAccountDefault(ctx context.Context) (*engine_profile_entity.EngineProfile, error) {
	return engine_profile_repo.EngineProfile().FindAccountDefault(ctx)
}

func (engineProfileRepoDelegate) List(ctx context.Context) ([]*engine_profile_entity.EngineProfile, error) {
	return engine_profile_repo.EngineProfile().List(ctx)
}

type llmProviderRepoDelegate struct{}

func (llmProviderRepoDelegate) ListByKeysAnyStatus(ctx context.Context, keys []string) (map[string]*llm_provider_entity.LLMProvider, error) {
	return llm_provider_repo.LLMProvider().ListByKeysAnyStatus(ctx, keys)
}

func (llmProviderRepoDelegate) BatchFindModelsByKey(ctx context.Context, keys []string) (map[string]*llm_provider_model_entity.LLMProviderModel, error) {
	return llm_provider_repo.LLMProvider().BatchFindModelsByKey(ctx, keys)
}
