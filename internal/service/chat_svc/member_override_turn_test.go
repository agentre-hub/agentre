package chat_svc

import (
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
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件锁住 spec 2026-12-10「会话」与「执行端 · 本机与 agentred / 派到另一台桌面端」：
// 每一轮按 会话 > 成员覆盖 > 引擎配置 解析供应商模型、CLI 模型与思考力度；成员覆盖只在会话用的
// 正是成员生效的那份引擎配置时才用（决策 4），不适用的那一项按引擎配置跑（决策 8）。

func overrideMember(o syncwire.MemberOverride) *agent_entity.Agent {
	a := &agent_entity.Agent{ID: 401}
	a.SetMemberOverride(o)
	return a
}

func cliOverride(bt engine_profile_entity.BackendType, model string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: string(bt), CLIModel: model}
}

func providerOverride(providerKey, modelKey string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: providerKey, ModelKey: modelKey}
}

// boundClaudeProfile 是一份绑了供应商 prov-x、固定模型 model-x 的 Claude Code 引擎配置。
func boundClaudeProfile(id int64) *engine_profile_entity.EngineProfile {
	p := claudeProfile(id)
	p.DefaultModel = ""
	p.LLMProviderKey, p.LLMModelKey = "prov-x", "model-x"
	return p
}

// installProviderX 让 prov-x 是一家可用的 Anthropic 供应商（Claude Code 校验时会查它），
// model-y 是它名下启用的固定模型。
func installProviderX(t *testing.T) {
	t.Helper()
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
	providers.EXPECT().FindByKey(gomock.Any(), "prov-x").Return(&llm_provider_entity.LLMProvider{
		ID: 9, ReachMode: llm_provider_entity.ReachAny, ProviderKey: "prov-x", Type: string(llm_provider_entity.TypeAnthropic),
		Status: consts.ACTIVE, Enabled: llm_provider_entity.EnabledOn,
	}, nil).AnyTimes()
	// 成员覆盖选的固定模型 model-y 在 prov-x 名下、已启用。
	providers.EXPECT().FindModelByKey(gomock.Any(), "model-y").Return(&llm_provider_model_entity.LLMProviderModel{
		ProviderID: 9, ModelKey: "model-y", Enabled: llm_provider_model_entity.EnabledOn,
	}, nil).AnyTimes()
	// 其余模型本机没有登记:派到别的机器时本机只顺便查一次上下文长度,查不到不影响派发。
	providers.EXPECT().FindModelByKey(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(providers)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
}

// ── 一轮解析出的后端 ─────────────────────────────────────────────────────────

func TestResolveTurn_MemberOverride(t *testing.T) {
	cliAndEffort := syncwire.MemberOverride{Model: cliOverride(engine_profile_entity.TypeClaudeCode, "sonnet"), ReasoningEffort: "max"}

	t.Run("Given 会话钉在成员生效的那份 CLI 配置上、成员覆盖了 CLI 模型与力度 When 续一轮 Then 跑成员的值", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(31))
		sess := &chat_entity.Session{ID: 950, AgentID: 401, EngineProfileID: 31}
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(cliAndEffort), nil)
		m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(claudeProfile(31), nil)

		_, be, _, err := svc.resolveBackend(ctx, sess, sess.AgentID, 0)
		require.NoError(t, err)
		assert.Equal(t, "sonnet", be.DefaultModel)
		assert.Equal(t, "max", be.ReasoningEffort)
		assert.Equal(t, "acceptEdits", be.DefaultPermissionMode, "其余设置仍是引擎配置的")
	})

	t.Run("Given 还没钉住的会话 When 第一轮派发成员生效的那份 Then 跑成员的值，钉住的仍是那份配置", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(31))
		m.dispatch.plan = chosenOn("", true)
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(cliAndEffort), nil)

		_, be, _, pin, err := svc.resolveTurn(ctx, &chat_entity.Session{ID: 951, AgentID: 401}, 401, 0, turnPick{})
		require.NoError(t, err)
		assert.Equal(t, "sonnet", be.DefaultModel)
		assert.Equal(t, "max", be.ReasoningEffort)
		assert.Equal(t, &turnPin{engineProfileID: 31}, pin)
	})

	t.Run("Given 新会话这次改用另一份配置 When 第一轮 Then 完全按那份配置跑，成员覆盖不用", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(31))
		other := claudeProfile(32)
		m.profiles.EXPECT().Find(ctx, int64(32)).Return(other, nil)
		m.dispatch.plan = chosenOn("", true)
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(cliAndEffort), nil)

		_, be, _, _, err := svc.resolveTurn(ctx, nil, 401, 0, turnPick{engineProfileID: 32})
		require.NoError(t, err)
		assert.Equal(t, "opus", be.DefaultModel)
		assert.Equal(t, "high", be.ReasoningEffort)
	})

	t.Run("Given 对端点名的正是成员生效的那份 When 接收方开第一轮 Then 照样用成员覆盖", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(31))
		m.profiles.EXPECT().Find(ctx, int64(31)).Return(claudeProfile(31), nil)
		m.dispatch.plan = chosenOn("", true)
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(cliAndEffort), nil)

		_, be, _, _, err := svc.resolveTurn(ctx, nil, 401, 0, turnPick{engineProfileID: 31})
		require.NoError(t, err)
		assert.Equal(t, "sonnet", be.DefaultModel)
		assert.Equal(t, "max", be.ReasoningEffort)
	})

	t.Run("Given 会话钉住的配置后来不再是成员生效的那份 When 续一轮 Then 按钉住的配置本身", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(32))
		sess := &chat_entity.Session{ID: 952, AgentID: 401, EngineProfileID: 31}
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(cliAndEffort), nil)
		m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(claudeProfile(31), nil)

		_, be, _, err := svc.resolveBackend(ctx, sess, sess.AgentID, 0)
		require.NoError(t, err)
		assert.Equal(t, "opus", be.DefaultModel)
		assert.Equal(t, "high", be.ReasoningEffort)
	})

	t.Run("Given Codex 走 CLI 登录、成员覆盖了 Codex 的 CLI 模型 When 续一轮 Then 跑成员的模型", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		codex := claudeProfile(31)
		codex.Type, codex.DefaultModel, codex.DefaultPermissionMode = string(engine_profile_entity.TypeCodex), "gpt-5", ""
		memberEffective(t, codex)
		sess := &chat_entity.Session{ID: 953, AgentID: 401, EngineProfileID: 31}
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(syncwire.MemberOverride{
			Model: cliOverride(engine_profile_entity.TypeCodex, "gpt-5-codex"),
		}), nil)
		m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(codex, nil)

		_, be, _, err := svc.resolveBackend(ctx, sess, sess.AgentID, 0)
		require.NoError(t, err)
		assert.Equal(t, "gpt-5-codex", be.DefaultModel)
	})

	t.Run("Given 成员的 CLI 覆盖是在 Codex 上选的、现在生效的是 Claude Code When 续一轮 Then 不适用，按引擎配置跑", func(t *testing.T) {
		ctx, m, svc := setupEnginePinTest(t)
		memberEffective(t, claudeProfile(31))
		sess := &chat_entity.Session{ID: 954, AgentID: 401, EngineProfileID: 31}
		m.agent.EXPECT().Find(ctx, int64(401)).Return(overrideMember(syncwire.MemberOverride{
			Model: cliOverride(engine_profile_entity.TypeCodex, "gpt-5-codex"),
		}), nil)
		m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(claudeProfile(31), nil)

		_, be, _, err := svc.resolveBackend(ctx, sess, sess.AgentID, 0)
		require.NoError(t, err)
		assert.Equal(t, "opus", be.DefaultModel)
	})
}

// ── 下发给 runtime 的请求 ───────────────────────────────────────────────────

// Given 本机 Claude Code（CLI 登录）跟随成员覆盖，When 组这一轮的请求，Then 交给 CLI 的模型与
// 力度是成员的；会话自己选了模型与力度时会话的优先。
func TestTurnRequest_GivenLocalClaudeCode_ThenCarriesTheMemberResolvedValues(t *testing.T) {
	cases := []struct {
		name       string
		sess       chat_entity.Session
		wantModel  string
		wantEffort string
	}{
		{name: "When 会话两项都跟随 Then 成员的", wantModel: "sonnet", wantEffort: "max"},
		{
			name:      "When 会话自己固定了 CLI 模型与力度 Then 会话的",
			sess:      chat_entity.Session{CLIModelMode: agentruntime.CLIModelModeFixed, CLIModel: "haiku", ReasoningEffort: "low"},
			wantModel: "haiku", wantEffort: "low",
		},
		{
			name:      "When 会话选了「CLI 默认」 Then 不下发模型，力度仍跟随成员",
			sess:      chat_entity.Session{CLIModelMode: agentruntime.CLIModelModeCLIDefault},
			wantModel: "", wantEffort: "max",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, m, svc := setupEnginePinTest(t)
			memberEffective(t, claudeProfile(31))
			a := overrideMember(syncwire.MemberOverride{
				Model: cliOverride(engine_profile_entity.TypeClaudeCode, "sonnet"), ReasoningEffort: "max",
			})
			sess := tc.sess
			sess.ID, sess.AgentID, sess.EngineProfileID = 960, 401, 31
			m.agent.EXPECT().Find(ctx, int64(401)).Return(a, nil)
			m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(claudeProfile(31), nil)
			_, be, _, err := svc.resolveBackend(ctx, &sess, sess.AgentID, 0)
			require.NoError(t, err)

			env := newMemoryTurnEnv(t)
			env.local(engine_profile_entity.TypeClaudeCode, capability.Capabilities{})
			req, err := env.turn(&sess, a, be, "")
			require.NoError(t, err)
			assert.Equal(t, tc.wantModel, req.CLIModelChoiceValue())
			assert.Equal(t, tc.wantEffort, req.Backend.ReasoningEffort)
		})
	}
}

// Given 会话钉在 agentred 设备 D 上、引擎配置绑了供应商 prov-x，When 组这一轮的请求，Then 过线的
// 模型 key（keys-only 目标）、引擎配置副本与力度都是 会话 > 成员 > 引擎配置 解析后的值。
func TestTurnRequest_GivenAgentredRun_ThenCarriesTheMemberResolvedValues(t *testing.T) {
	cases := []struct {
		name       string
		override   syncwire.MemberOverride
		sess       chat_entity.Session
		wantModel  string
		wantEffort string
	}{
		{
			name:      "When 成员在 prov-x 上选了固定模型并覆盖力度 Then 带成员的模型与力度",
			override:  syncwire.MemberOverride{Model: providerOverride("prov-x", "model-y"), ReasoningEffort: "max"},
			wantModel: "model-y", wantEffort: "max",
		},
		{
			name:      "When 成员选了 prov-x 的默认模型 Then 模型 key 为空（daemon 解析该供应商当前默认）",
			override:  syncwire.MemberOverride{Model: providerOverride("prov-x", "")},
			wantModel: "", wantEffort: "high",
		},
		{
			name:      "When 会话自己选了 prov-x 的固定模型与力度 Then 会话的优先",
			override:  syncwire.MemberOverride{Model: providerOverride("prov-x", "model-y"), ReasoningEffort: "max"},
			sess:      chat_entity.Session{ProviderKey: "prov-x", ModelKey: "model-z", ReasoningEffort: "low"},
			wantModel: "model-z", wantEffort: "low",
		},
		{
			name:      "When 成员的供应商覆盖选在另一家上 Then 不适用，带引擎配置的模型",
			override:  syncwire.MemberOverride{Model: providerOverride("prov-other", "model-y")},
			wantModel: "model-x", wantEffort: "high",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, m, svc := setupEnginePinTest(t)
			installProviderX(t)
			env := newMemoryTurnEnv(t)
			env.svc = svc
			env.remote(capability.Capabilities{})
			deviceD := testDeviceFingerprint(7)
			memberEffective(t, boundClaudeProfile(31))
			a := overrideMember(tc.override)
			sess := tc.sess
			sess.ID, sess.AgentID, sess.EngineProfileID = 961, 401, 31
			sess.ExecDeviceID, sess.ExecDeviceFingerprint = 7, deviceD
			m.agent.EXPECT().Find(ctx, int64(401)).Return(a, nil)
			m.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(boundClaudeProfile(31), nil)
			_, be, _, err := svc.resolveBackend(ctx, &sess, sess.AgentID, 0)
			require.NoError(t, err)
			require.Equal(t, deviceD, be.DeviceFingerprint)

			installCLIPathRepo(t, env.ctrl).EXPECT().
				Find(gomock.Any(), string(engine_profile_entity.TypeClaudeCode), deviceD).Return(nil, nil)
			req, err := env.turn(&sess, a, be, "")
			require.NoError(t, err)
			assert.Equal(t, "prov-x", req.LLMProviderKey)
			require.NotNil(t, req.Effective)
			assert.Equal(t, tc.wantModel, req.Effective.ModelKey, "remoteModelKey 过线的就是它")
			assert.Equal(t, tc.wantEffort, req.Backend.ReasoningEffort, "remoteReasoningEffort 过线的就是它")
			assert.Equal(t, int64(31), req.EngineProfileID)
		})
	}
}
