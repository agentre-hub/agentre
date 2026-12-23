package project_svc

import (
	"context"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_view_svc"
)

//go:generate mockgen -source deps.go -destination mock_project_svc/mock_deps.go

// SessionPort is project_svc's narrow view of chat_repo.SessionRepo (ISP): only the
// session bookkeeping this package needs when a project is deleted or merged away,
// not the full ~40-method surface. chat_repo.Session() satisfies it structurally.
type SessionPort interface {
	// CountActiveByProject 见 chat_repo.SessionRepo 同名方法：project_svc.Delete
	// 用它挡住「项目下还有 running/waiting 会话」。
	CountActiveByProject(ctx context.Context, projectID int64, agentStatuses []string) (int64, error)
	// ReassignProject 见 chat_repo.SessionRepo 同名方法：Delete/Merge 把幸存会话
	// 摘成自由会话或改挂到保留下来的项目。
	ReassignProject(ctx context.Context, fromProjectID, toProjectID int64) error
}

// AgentPort is project_svc's narrow view of agent_repo.AgentRepo (ISP): only the agent
// lookups this package needs to add members / aggregate project membership, not the
// full method surface. agent_repo.Agent() satisfies it structurally.
type AgentPort interface {
	Find(ctx context.Context, id int64) (*agent_entity.Agent, error)
	List(ctx context.Context) ([]*agent_entity.Agent, error)
}

// UsagePort is what Merge needs from the usage ledger: a merged-away project's usage counts
// under the project that was kept, on this machine's own page and in what it reports.
type UsagePort interface {
	// ReassignProject 见 usage_repo.StatsRepo 同名方法，在合并的事务里调用。
	ReassignProject(ctx context.Context, fromProjectID, toProjectID int64, toSyncID string) error
	// Reload 让用量页重新读账本。只能在提交之后调用：提交前重读到的还是旧归属。
	Reload()
}

// sessionRepoDelegate 生产实现:懒解析 chat_repo.Session(),兼容 bootstrap 接线早于
// RegisterSession 的时序。
type sessionRepoDelegate struct{}

func (sessionRepoDelegate) CountActiveByProject(ctx context.Context, projectID int64, agentStatuses []string) (int64, error) {
	return chat_repo.Session().CountActiveByProject(ctx, projectID, agentStatuses)
}

func (sessionRepoDelegate) ReassignProject(ctx context.Context, fromProjectID, toProjectID int64) error {
	return chat_repo.Session().ReassignProject(ctx, fromProjectID, toProjectID)
}

// agentRepoDelegate 生产实现:懒解析 agent_repo.Agent()。
type agentRepoDelegate struct{}

func (agentRepoDelegate) Find(ctx context.Context, id int64) (*agent_entity.Agent, error) {
	return agent_repo.Agent().Find(ctx, id)
}

func (agentRepoDelegate) List(ctx context.Context) ([]*agent_entity.Agent, error) {
	return agent_repo.Agent().List(ctx)
}

// usageDelegate 生产实现:懒解析 usage_repo.Stats() 与 usage_view_svc.Default()。
type usageDelegate struct{}

func (usageDelegate) ReassignProject(ctx context.Context, fromProjectID, toProjectID int64, toSyncID string) error {
	return usage_repo.Stats().ReassignProject(ctx, fromProjectID, toProjectID, toSyncID)
}

func (usageDelegate) Reload() { usage_view_svc.Default().Reload() }
