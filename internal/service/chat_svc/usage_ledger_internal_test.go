package chat_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

// 自主续轮跑在用户轮起的那个进程里,花的是那个进程的供应商:用户随后给会话换了供应商、
// 或 Agent 被删了,都不改变它。换成新进程、或原进程已退出,才按会话此刻的配置算。
func TestProcessAttribution_FollowsTheProcessNotTheSessionsLatestChoice(t *testing.T) {
	agents := mock_agent_repo.NewMockAgentRepo(gomock.NewController(t))
	old := agent_repo.Agent()
	agent_repo.RegisterAgent(agents)
	t.Cleanup(func() { agent_repo.RegisterAgent(old) })
	agents.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "agent-now"},
	}, nil).Times(2)

	ctx := context.Background()
	svc := &chatSvc{}
	be := &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{Type: "claudecode"}}
	sess := &chat_entity.Session{ID: 1, ConversationID: "c", AgentID: 7}
	svc.userTurnUsage(sess, be, 5, agentruntime.RunRequest{
		AgentSyncID: "agent-then", Effective: &agentruntime.EffectiveLLMConfig{ProviderKey: "provider-then"},
	})
	sess.ProviderKey = "provider-now"

	then := usage_svc.Attribution{ConversationID: "c", AgentSyncID: "agent-then", BackendType: "claudecode", ProviderKey: "provider-then"}
	now := usage_svc.Attribution{ConversationID: "c", AgentSyncID: "agent-now", BackendType: "claudecode", ProviderKey: "provider-now"}
	assert.Equal(t, then, svc.processAttribution(ctx, sess, be, 5))
	assert.Equal(t, now, svc.processAttribution(ctx, sess, be, 6), "另一个进程")
	assert.Equal(t, now, svc.processAttribution(ctx, sess, be, 0), "runner 不报进程")
}
