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
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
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
		providerCatalogHas(m, map[string]bool{"model-y": true})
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

	// 「跟随」显示的是下一轮会跑的值：覆盖指向的固定模型已停用 / 删除时这一轮回落到引擎配置的
	// 模型（sessionengine 同一条判定），看板与新会话的跟随值不能还写着那个失效的模型。
	for name, models := range map[string]map[string]bool{
		"已停用": {"model-y": false},
		"已删除": {},
	} {
		t.Run("Given 成员覆盖的固定模型"+name+" When ListAgents Then 模型回落到引擎配置，力度覆盖照用", func(t *testing.T) {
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
			providerCatalogHas(m, models)
			m.session.EXPECT().CountRunningByAgents(ctx, []int64{70}).Return(map[int64]int{}, nil)
			m.session.EXPECT().CountByAgents(ctx, []int64{70}).Return(map[int64]int64{}, nil)
			m.session.EXPECT().ListIDsByAgents(ctx, []int64{70}).Return(map[int64][]int64{}, nil)
			m.session.EXPECT().ListRecentByAgents(ctx, []int64{70}, 5).Return(map[int64][]*chat_entity.Session{}, nil)
			m.session.EXPECT().ListAttentionByAgents(ctx, []int64{70}, 20).Return(map[int64][]*chat_entity.Session{}, nil)

			resp, err := m.svc.ListAgents(ctx, &chat_svc.ListAgentsRequest{})
			require.NoError(t, err)
			require.Len(t, resp.Agents, 1)
			assert.Equal(t, "model-x", resp.Agents[0].LLMModelKey)
			assert.Equal(t, "xhigh", resp.Agents[0].ReasoningEffort)
		})
	}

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

	// 侧栏成员列表的 SQL 条数与成员数无关（与 EffectiveAll 同一条）：每名成员的固定模型覆盖不
	// 逐个回仓储核对目录，而是一批交给批量口（生产由 department_svc.MemberModels 接上）。
	t.Run("Given 两名成员都覆盖了固定模型 When ListAgents Then 覆盖之后的值一次批量解析，不逐成员读供应商目录", func(t *testing.T) {
		m := setupChatTest(t)
		override := syncwire.MemberOverride{Model: &syncwire.ModelOverride{
			Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-x", ModelKey: "model-y",
		}}
		a := &agent_entity.Agent{ID: 70, Name: "A", EngineProfileID: 71, Status: consts.ACTIVE}
		b := &agent_entity.Agent{ID: 80, Name: "B", EngineProfileID: 71, Status: consts.ACTIVE}
		a.SetMemberOverride(override)
		b.SetMemberOverride(override)
		prof := &engine_profile_entity.EngineProfile{
			ID: 71, Type: string(engine_profile_entity.TypeClaudeCode),
			LLMProviderKey: "prov-x", LLMModelKey: "model-x", Status: consts.ACTIVE,
		}
		m.agent.EXPECT().List(ctx).Return([]*agent_entity.Agent{a, b}, nil)
		expectEffectiveEngines(t, map[int64]*engine_profile_entity.EngineProfile{70: prof, 80: prof})
		calls := 0
		sessionengine.RegisterMemberModelsBatch(func(
			_ context.Context, agents []*agent_entity.Agent, profiles map[int64]*engine_profile_entity.EngineProfile,
		) (map[int64]dispatch.MemberModel, error) {
			calls++
			assert.Len(t, agents, 2)
			assert.Same(t, prof, profiles[80])
			return map[int64]dispatch.MemberModel{
				70: {ModelOverridden: true, ProviderKey: "prov-x", ModelKey: "model-y"},
				80: {ModelTargetUnavailable: true, ProviderKey: "prov-x", ModelKey: "model-x"},
			}, nil
		})
		t.Cleanup(func() { sessionengine.RegisterMemberModelsBatch(nil) })
		ids := []int64{70, 80}
		m.session.EXPECT().CountRunningByAgents(ctx, ids).Return(map[int64]int{}, nil)
		m.session.EXPECT().CountByAgents(ctx, ids).Return(map[int64]int64{}, nil)
		m.session.EXPECT().ListIDsByAgents(ctx, ids).Return(map[int64][]int64{}, nil)
		m.session.EXPECT().ListRecentByAgents(ctx, ids, 5).Return(map[int64][]*chat_entity.Session{}, nil)
		m.session.EXPECT().ListAttentionByAgents(ctx, ids, 20).Return(map[int64][]*chat_entity.Session{}, nil)

		resp, err := m.svc.ListAgents(ctx, &chat_svc.ListAgentsRequest{})
		require.NoError(t, err)
		require.Len(t, resp.Agents, 2)
		assert.Equal(t, 1, calls, "一批成员只解析一次")
		assert.Equal(t, "model-y", resp.Agents[0].LLMModelKey)
		assert.Equal(t, "model-x", resp.Agents[1].LLMModelKey, "失效目标按批量口的回落值显示")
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

// providerCatalogHas 让供应商 prov-x（id 9）存在，models 是它名下的模型（key → 是否启用）；
// 不在表里的 key 查出来是 nil（已删除）。
func providerCatalogHas(m *chatMocks, models map[string]bool) {
	m.provider.EXPECT().FindByKey(gomock.Any(), "prov-x").Return(&llm_provider_entity.LLMProvider{
		ID: 9, ProviderKey: "prov-x", Status: consts.ACTIVE, Enabled: llm_provider_entity.EnabledOn,
	}, nil).AnyTimes()
	m.provider.EXPECT().FindModelByKey(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key string) (*llm_provider_model_entity.LLMProviderModel, error) {
			enabled, ok := models[key]
			if !ok {
				return nil, nil
			}
			row := &llm_provider_model_entity.LLMProviderModel{ProviderID: 9, ModelKey: key, Enabled: llm_provider_model_entity.EnabledOff}
			if enabled {
				row.Enabled = llm_provider_model_entity.EnabledOn
			}
			return row, nil
		}).AnyTimes()
}
