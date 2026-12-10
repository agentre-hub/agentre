package chat_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestListAgents_FollowValuesIncludeTheMemberOverride(t *testing.T) {
	ctx := context.Background()

	t.Run("Given 成员在供应商配置上设了模型与力度覆盖 When ListAgents Then ChatAgentItem 透出成员生效的模型与力度与配置 id", func(t *testing.T) {
		m := setupChatTest(t)
		a := &agent_entity.Agent{ID: 70, Name: "A", EngineProfileID: 71, Status: consts.ACTIVE}
		a.SetMemberOverride(syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{
				Source:      syncwire.ModelOverrideSourceProvider,
				ProviderKey: "prov-x",
				ModelKey:    "model-y",
			},
			ReasoningEffort: "xhigh",
		})
		prof := &engine_profile_entity.EngineProfile{
			ID: 71, Type: string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "prov-x", LLMModelKey: "model-x",
			ReasoningEffort: "medium", Status: consts.ACTIVE,
		}
		m.agent.EXPECT().List(ctx).Return([]*agent_entity.Agent{a}, nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(71)).Return(prof, nil).AnyTimes()
		m.session.EXPECT().CountRunningByAgents(ctx, []int64{70}).Return(map[int64]int{}, nil)
		m.session.EXPECT().CountByAgents(ctx, []int64{70}).Return(map[int64]int64{}, nil)
		m.session.EXPECT().ListIDsByAgents(ctx, []int64{70}).Return(map[int64][]int64{}, nil)
		m.session.EXPECT().ListRecentByAgents(ctx, []int64{70}, 5).Return(map[int64][]*chat_entity.Session{}, nil)
		m.session.EXPECT().ListAttentionByAgents(ctx, []int64{70}, 20).Return(map[int64][]*chat_entity.Session{}, nil)

		resp, err := m.svc.ListAgents(ctx, &chat_svc.ListAgentsRequest{})
		require.NoError(t, err)
		require.Len(t, resp.Agents, 1)
		got := resp.Agents[0]
		assert.Equal(t, int64(71), got.EngineProfileID)
		assert.Equal(t, "prov-x", got.LLMProviderKey)
		assert.Equal(t, "model-y", got.LLMModelKey)
		assert.Equal(t, "xhigh", got.ReasoningEffort)
	})

	t.Run("Given 成员在 CLI 配置上设了 CLI 模型覆盖 When ListAgents Then AgentCLIModel 为成员覆盖值", func(t *testing.T) {
		m := setupChatTest(t)
		a := &agent_entity.Agent{ID: 70, Name: "A", EngineProfileID: 72, Status: consts.ACTIVE}
		a.SetMemberOverride(syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{
				Source:   syncwire.ModelOverrideSourceCLI,
				Runtime:  string(engine_profile_entity.TypeClaudeCode),
				CLIModel: "sonnet",
			},
		})
		prof := &engine_profile_entity.EngineProfile{
			ID: 72, Type: string(engine_profile_entity.TypeClaudeCode),
			DefaultModel: "opus", ReasoningEffort: "high", Status: consts.ACTIVE,
		}
		m.agent.EXPECT().List(ctx).Return([]*agent_entity.Agent{a}, nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(72)).Return(prof, nil).AnyTimes()
		m.session.EXPECT().CountRunningByAgents(ctx, []int64{70}).Return(map[int64]int{}, nil)
		m.session.EXPECT().CountByAgents(ctx, []int64{70}).Return(map[int64]int64{}, nil)
		m.session.EXPECT().ListIDsByAgents(ctx, []int64{70}).Return(map[int64][]int64{}, nil)
		m.session.EXPECT().ListRecentByAgents(ctx, []int64{70}, 5).Return(map[int64][]*chat_entity.Session{}, nil)
		m.session.EXPECT().ListAttentionByAgents(ctx, []int64{70}, 20).Return(map[int64][]*chat_entity.Session{}, nil)

		resp, err := m.svc.ListAgents(ctx, &chat_svc.ListAgentsRequest{})
		require.NoError(t, err)
		require.Len(t, resp.Agents, 1)
		got := resp.Agents[0]
		assert.Equal(t, "sonnet", got.AgentCLIModel)
		assert.Equal(t, "high", got.ReasoningEffort)
	})
}

func TestSend_FollowMemberDoesNotPersistSessionOverride(t *testing.T) {
	t.Run("Given 成员设了 CLI 模型与思考力度覆盖 When 新会话保持跟随发出首条消息 Then 这一轮跑成员值，但落库的 Session 覆盖字段全空", func(t *testing.T) {
		m := setupChatTest(t)
		runner := &cliSetterRunner{recordingRunner: recordingRunner{requests: make(chan agentruntime.RunRequest, 1)}}
		restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
		t.Cleanup(restore)

		a := newBuiltinAgent(7, 12)
		a.SetMemberOverride(syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{
				Source:   syncwire.ModelOverrideSourceCLI,
				Runtime:  string(engine_profile_entity.TypeClaudeCode),
				CLIModel: "sonnet",
			},
			ReasoningEffort: "max",
		})
		prof := &engine_profile_entity.EngineProfile{
			ID: 12, Type: string(engine_profile_entity.TypeClaudeCode),
			DefaultModel: "opus", ReasoningEffort: "high", Status: consts.ACTIVE,
		}
		m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(a, nil).AnyTimes()
		m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(prof, nil).AnyTimes()

		var created *chat_entity.Session
		m.session.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, sess *chat_entity.Session) error {
			cp := *sess
			created = &cp
			sess.ID = 200
			return nil
		})
		expectFirstTurnWrites(m, 200)

		resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{
			SessionID: 0,
			AgentID:   7,
			Text:      "hello",
		})
		require.NoError(t, err)
		chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

		require.NotNil(t, created)
		assert.Empty(t, created.ProviderKey)
		assert.Empty(t, created.ModelKey)
		assert.Empty(t, created.CLIModelMode)
		assert.Empty(t, created.CLIModel)
		assert.Empty(t, created.ReasoningEffort)

		select {
		case req := <-runner.requests:
			assert.Equal(t, "sonnet", req.Backend.DefaultModel)
			assert.Equal(t, "max", req.Backend.ReasoningEffort)
		default:
			t.Fatal("first turn was not started")
		}
	})
}
