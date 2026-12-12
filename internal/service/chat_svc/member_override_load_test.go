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
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// LoadSession 的「跟随」值（模型胶囊「跟随 Agent 绑定」、力度弹层「→ 跟随 Agent · <档位>」）
// 与这条会话下一轮真正会跑的一致：会话用的是成员生效的那份引擎配置时含成员覆盖（spec
// 2026-12-10「会话」），否则是那份配置本身。
func TestLoadSession_FollowValuesIncludeTheMemberOverride(t *testing.T) {
	ctx := context.Background()
	const memberProfile = 71 // 成员生效的那份（testmain 的 memberOwnProfile：Agent.EngineProfileID）

	cliClaude := func(id int64) *engine_profile_entity.EngineProfile {
		return &engine_profile_entity.EngineProfile{
			ID: id, Type: string(engine_profile_entity.TypeClaudeCode), DefaultModel: "opus",
			ReasoningEffort: "high", Status: consts.ACTIVE,
		}
	}
	load := func(t *testing.T, m *chatMocks, sess *chat_entity.Session, o syncwire.MemberOverride) chat_svc.ChatSessionDetail {
		t.Helper()
		chat_svc.RegisterCwdResolver(func(context.Context, *chat_entity.Session) (string, error) { return "", nil })
		t.Cleanup(func() { chat_svc.RegisterCwdResolver(nil) })
		a := &agent_entity.Agent{ID: 70, Name: "A", EngineProfileID: memberProfile, Status: consts.ACTIVE}
		a.SetMemberOverride(o)
		sess.AgentID, sess.Status = 70, consts.ACTIVE
		m.session.EXPECT().Find(ctx, sess.ID).Return(sess, nil)
		m.agent.EXPECT().Find(ctx, int64(70)).Return(a, nil)
		m.provider.EXPECT().FindByKey(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
		expectTranscriptWindowFilled(m)
		m.message.EXPECT().ListMeta(ctx, sess.ID).Return(nil, nil)
		resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: sess.ID})
		require.NoError(t, err)
		return resp.Session
	}
	cliAndEffort := syncwire.MemberOverride{
		Model:           &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: string(engine_profile_entity.TypeClaudeCode), CLIModel: "sonnet"},
		ReasoningEffort: "max",
	}

	t.Run("Given 会话钉在成员生效的那份上 When 打开会话 Then 跟随值是成员覆盖后的 CLI 模型与力度", func(t *testing.T) {
		m := setupChatTest(t)
		m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(memberProfile)).Return(cliClaude(memberProfile), nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(memberProfile)).Return(cliClaude(memberProfile), nil).AnyTimes()
		got := load(t, m, &chat_entity.Session{ID: 401, EngineProfileID: memberProfile}, cliAndEffort)
		assert.Equal(t, "sonnet", got.AgentCLIModel)
		assert.Equal(t, "max", got.AgentReasoningEffort)
	})

	t.Run("Given 还没跑第一轮 When 打开会话 Then 跟随值同样含成员覆盖", func(t *testing.T) {
		m := setupChatTest(t)
		m.engine.EXPECT().Find(gomock.Any(), int64(memberProfile)).Return(cliClaude(memberProfile), nil).AnyTimes()
		got := load(t, m, &chat_entity.Session{ID: 402}, cliAndEffort)
		assert.Equal(t, "sonnet", got.AgentCLIModel)
		assert.Equal(t, "max", got.AgentReasoningEffort)
	})

	t.Run("Given 成员在同一家供应商上覆盖了模型 When 打开会话 Then 跟随的模型 key 是成员的", func(t *testing.T) {
		m := setupChatTest(t)
		bound := func() *engine_profile_entity.EngineProfile {
			p := cliClaude(memberProfile)
			p.DefaultModel, p.LLMProviderKey, p.LLMModelKey = "", "prov-x", "model-x"
			return p
		}
		m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(memberProfile)).Return(bound(), nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(memberProfile)).Return(bound(), nil).AnyTimes()
		// 成员选的固定模型在 prov-x 名下、已启用（失效时回落见 sessionengine 的测试）。
		m.provider.EXPECT().FindModelByKey(gomock.Any(), "model-y").Return(&llm_provider_model_entity.LLMProviderModel{
			ProviderID: 9, ModelKey: "model-y", Enabled: llm_provider_model_entity.EnabledOn,
		}, nil).AnyTimes()
		m.provider.EXPECT().FindByKey(gomock.Any(), "prov-x").Return(&llm_provider_entity.LLMProvider{
			ID: 9, ProviderKey: "prov-x", Type: string(llm_provider_entity.TypeAnthropic),
			Status: consts.ACTIVE, Enabled: llm_provider_entity.EnabledOn,
		}, nil).AnyTimes()
		got := load(t, m, &chat_entity.Session{ID: 403, EngineProfileID: memberProfile}, syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-x", ModelKey: "model-y"},
		})
		assert.Equal(t, "prov-x", got.AgentProviderKey)
		assert.Equal(t, "model-y", got.AgentModelKey)
		assert.Equal(t, "high", got.AgentReasoningEffort)
	})

	t.Run("Given 会话钉住的配置不是成员生效的那份 When 打开会话 Then 跟随值是那份配置本身", func(t *testing.T) {
		m := setupChatTest(t)
		m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(72)).Return(cliClaude(72), nil)
		m.engine.EXPECT().Find(gomock.Any(), int64(memberProfile)).Return(cliClaude(memberProfile), nil).AnyTimes()
		got := load(t, m, &chat_entity.Session{ID: 404, EngineProfileID: 72}, cliAndEffort)
		assert.Equal(t, "opus", got.AgentCLIModel)
		assert.Equal(t, "high", got.AgentReasoningEffort)
	})
}
