package sessionengine_test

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
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件锁住 spec 2026-12-10 决策 3 / 4 与「不适用的判定」在桌面端这一层的落点：成员覆盖是
// 会话「跟随」与引擎配置之间的那一层，只在会话用的正是成员生效的那份配置时落到配置的副本上。

func memberWith(o syncwire.MemberOverride) *agent_entity.Agent {
	a := &agent_entity.Agent{ID: 5}
	a.SetMemberOverride(o)
	return a
}

func providerModel(providerKey, modelKey string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: providerKey, ModelKey: modelKey}
}

func cliModel(runtime engine_profile_entity.BackendType, model string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: string(runtime), CLIModel: model}
}

func cliProfile(id int64, bt engine_profile_entity.BackendType, defaultModel string) *engine_profile_entity.EngineProfile {
	return &engine_profile_entity.EngineProfile{
		ID: id, Type: string(bt), Name: "CLI", DefaultModel: defaultModel, ReasoningEffort: "high", Status: consts.ACTIVE,
	}
}

// memberEffectiveIs 让成员生效的引擎配置是 p。
func memberEffectiveIs(p *engine_profile_entity.EngineProfile) {
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return p, nil
	})
}

// catalogHas 让供应商目录里 prov-x（id 9）存在，models 是它名下的模型（key → 是否启用）；
// 目录里没有的 key 查出来是 nil。
func catalogHas(r repos, models map[string]*llm_provider_model_entity.LLMProviderModel) {
	r.providers.EXPECT().FindByKey(gomock.Any(), "prov-x").Return(&llm_provider_entity.LLMProvider{
		ID: 9, ProviderKey: "prov-x", Status: consts.ACTIVE, Enabled: llm_provider_entity.EnabledOn,
	}, nil).AnyTimes()
	r.providers.EXPECT().FindModelByKey(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key string) (*llm_provider_model_entity.LLMProviderModel, error) {
			return models[key], nil
		}).AnyTimes()
}

func catalogModel(providerID int64, key string, enabled bool) *llm_provider_model_entity.LLMProviderModel {
	m := &llm_provider_model_entity.LLMProviderModel{ProviderID: providerID, ModelKey: key, Enabled: llm_provider_model_entity.EnabledOff}
	if enabled {
		m.Enabled = llm_provider_model_entity.EnabledOn
	}
	return m
}

// Given 成员的覆盖指向的固定模型已被停用 / 删除 / 不再属于该供应商（规格「不适用的判定」末段：
// 「这一轮回落到跟随」），When 落到成员生效的那份配置上，Then 模型按引擎配置跑（不把失效的 key
// 交给这一轮去硬失败），力度覆盖照用；未钉住的展示口径同一结果。
func TestWithMemberOverride_GivenTheMembersFixedModelIsGone_ThenTheModelFollowsTheProfile(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		models map[string]*llm_provider_model_entity.LLMProviderModel
	}{
		{name: "When 模型已删除", models: map[string]*llm_provider_model_entity.LLMProviderModel{}},
		{name: "When 模型已停用", models: map[string]*llm_provider_model_entity.LLMProviderModel{
			"model-y": catalogModel(9, "model-y", false),
		}},
		{name: "When 模型属于另一家供应商", models: map[string]*llm_provider_model_entity.LLMProviderModel{
			"model-y": catalogModel(10, "model-y", true),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := setup(t)
			catalogHas(r, tc.models)
			memberEffectiveIs(codexProfile(consts.ACTIVE))
			a := memberWith(syncwire.MemberOverride{Model: providerModel("prov-x", "model-y"), ReasoningEffort: "max"})

			got, err := sessionengine.WithMemberOverride(ctx, a, codexProfile(consts.ACTIVE))
			require.NoError(t, err)
			assert.Equal(t, "model-x", got.LLMModelKey, "回落到引擎配置的模型")
			assert.Equal(t, "max", got.ReasoningEffort, "力度覆盖与模型无关，照样适用")

			got, err = sessionengine.ForSessionWithMember(ctx, &chat_entity.Session{ID: 17, AgentID: 5}, a)
			require.NoError(t, err)
			assert.Equal(t, "model-x", got.LLMModelKey, "LoadSession 的跟随值与这一轮一致")
		})
	}
}

func TestWithMemberOverride_GivenTheMembersEffectiveProfile(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		override syncwire.MemberOverride
		profile  *engine_profile_entity.EngineProfile
		check    func(t *testing.T, got *engine_profile_entity.EngineProfile)
	}{
		{
			name:     "When 成员在同一家供应商上选了固定模型 Then 模型换成它，供应商与其余设置不变",
			override: syncwire.MemberOverride{Model: providerModel("prov-x", "model-y")},
			profile:  codexProfile(consts.ACTIVE),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "prov-x", got.LLMProviderKey)
				assert.Equal(t, "model-y", got.LLMModelKey)
				assert.Equal(t, "high", got.ReasoningEffort, "没设力度覆盖")
				assert.Equal(t, "workspace-write", got.Sandbox)
			},
		},
		{
			name:     "When 成员选了该供应商的默认模型 Then 引擎配置的固定模型让位给供应商默认",
			override: syncwire.MemberOverride{Model: providerModel("prov-x", "")},
			profile:  codexProfile(consts.ACTIVE),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "prov-x", got.LLMProviderKey)
				assert.Empty(t, got.LLMModelKey)
			},
		},
		{
			name:     "When Claude Code 走 CLI 登录、成员选了 CLI 模型 Then 交给 CLI 的默认模型换成它",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeClaudeCode, "sonnet")},
			profile:  cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "sonnet", got.DefaultModel)
			},
		},
		{
			name:     "When Codex 走 CLI 登录、成员选了 CLI 模型 Then 交给 CLI 的默认模型换成它",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeCodex, "gpt-5-codex")},
			profile:  cliProfile(31, engine_profile_entity.TypeCodex, "gpt-5"),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "gpt-5-codex", got.DefaultModel)
			},
		},
		{
			name:     "When 成员选了「CLI 默认」 Then 不下发模型参数（默认模型为空）",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeClaudeCode, "")},
			profile:  cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Empty(t, got.DefaultModel)
			},
		},
		{
			name:     "When 成员只设了力度 Then 力度换成它，模型仍是引擎配置的",
			override: syncwire.MemberOverride{ReasoningEffort: "max"},
			profile:  cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "max", got.ReasoningEffort)
				assert.Equal(t, "opus", got.DefaultModel)
			},
		},
		{
			name:     "When 供应商覆盖选在另一家供应商上（引擎配置后来换了供应商） Then 不适用，按引擎配置跑",
			override: syncwire.MemberOverride{Model: providerModel("prov-other", "model-y"), ReasoningEffort: "max"},
			profile:  codexProfile(consts.ACTIVE),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "model-x", got.LLMModelKey)
				assert.Equal(t, "max", got.ReasoningEffort, "力度与来源无关，照样适用")
			},
		},
		{
			name:     "When CLI 覆盖是在另一种运行时上选的 Then 不适用（两家的模型目录互不通用）",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeCodex, "gpt-5-codex")},
			profile:  cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "opus", got.DefaultModel)
			},
		},
		{
			name:     "When 引擎配置改为绑供应商、成员的覆盖还是 CLI 来源 Then 不适用",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeCodex, "gpt-5-codex")},
			profile:  codexProfile(consts.ACTIVE),
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Equal(t, "model-x", got.LLMModelKey)
				assert.Empty(t, got.DefaultModel)
			},
		},
		{
			name:     "When 运行时不支持成员覆盖（OpenClaw） Then 两项都不适用",
			override: syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeOpenClaw, "x"), ReasoningEffort: "max"},
			profile: &engine_profile_entity.EngineProfile{
				ID: 31, Type: string(engine_profile_entity.TypeOpenClaw), ReasoningEffort: "", Status: consts.ACTIVE,
			},
			check: func(t *testing.T, got *engine_profile_entity.EngineProfile) {
				assert.Empty(t, got.DefaultModel)
				assert.Empty(t, got.ReasoningEffort)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			catalogHas(setup(t), map[string]*llm_provider_model_entity.LLMProviderModel{
				"model-y": catalogModel(9, "model-y", true),
			})
			memberEffectiveIs(tc.profile)
			before := *tc.profile

			got, err := sessionengine.WithMemberOverride(ctx, memberWith(tc.override), tc.profile)
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Equal(t, tc.profile.ID, got.ID, "仍是同一份引擎配置（钉住、派发看它的 id）")
			assert.Equal(t, before, *tc.profile, "覆盖落在副本上，不写脏读出来的配置")
			tc.check(t, got)
		})
	}
}

// Given 会话用的不是成员生效的那份配置（这次改用了别的 / 成员后来换了引擎），When 解析，
// Then 完全按那份配置跑，成员覆盖一项都不用。
func TestWithMemberOverride_GivenAnotherProfile_ThenNoOverride(t *testing.T) {
	setup(t)
	ctx := context.Background()
	memberEffectiveIs(cliProfile(32, engine_profile_entity.TypeClaudeCode, "haiku"))
	p := cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus")
	a := memberWith(syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeClaudeCode, "sonnet"), ReasoningEffort: "max"})

	got, err := sessionengine.WithMemberOverride(ctx, a, p)
	require.NoError(t, err)
	assert.Equal(t, "opus", got.DefaultModel)
	assert.Equal(t, "high", got.ReasoningEffort)
}

// Given 成员没设任何覆盖，Then 原样交回，且不去解析成员生效的配置（每轮不多一次继承链查询）。
func TestWithMemberOverride_GivenNoOverride_ThenUnchangedWithoutLookingUpTheMember(t *testing.T) {
	setup(t)
	ctx := context.Background()
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		t.Fatal("成员没有覆盖时不该解析成员生效的配置")
		return nil, nil
	})
	p := cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus")

	got, err := sessionengine.WithMemberOverride(ctx, &agent_entity.Agent{ID: 5}, p)
	require.NoError(t, err)
	assert.Same(t, p, got)

	got, err = sessionengine.WithMemberOverride(ctx, nil, p)
	require.NoError(t, err)
	assert.Same(t, p, got)
}

// Given 没有引擎配置（nil），Then 交回 nil、不报错；成员生效的配置读不出来时报出错。
func TestWithMemberOverride_Boundaries(t *testing.T) {
	setup(t)
	ctx := context.Background()
	a := memberWith(syncwire.MemberOverride{ReasoningEffort: "max"})

	got, err := sessionengine.WithMemberOverride(ctx, a, nil)
	require.NoError(t, err)
	assert.Nil(t, got)

	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return nil, assert.AnError
	})
	_, err = sessionengine.WithMemberOverride(ctx, a, cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"))
	require.ErrorIs(t, err, assert.AnError)

	// 成员此刻没有生效的配置（部门与账号默认都没有）：没有「成员生效的那份」可比，不用覆盖。
	memberEffectiveIs(nil)
	got, err = sessionengine.WithMemberOverride(ctx, a, cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"))
	require.NoError(t, err)
	assert.Equal(t, "high", got.ReasoningEffort)
}

// ForSessionWithMember 是展示与改会话模型用的口径：会话的引擎配置，成员覆盖落在上面。
func TestForSessionWithMember(t *testing.T) {
	ctx := context.Background()
	a := memberWith(syncwire.MemberOverride{Model: cliModel(engine_profile_entity.TypeClaudeCode, "sonnet"), ReasoningEffort: "max"})

	t.Run("Given 还没钉住的会话 Then 是成员生效的那份，覆盖落在上面", func(t *testing.T) {
		setup(t)
		memberEffectiveIs(cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"))
		got, err := sessionengine.ForSessionWithMember(ctx, &chat_entity.Session{ID: 13, AgentID: 5}, a)
		require.NoError(t, err)
		assert.Equal(t, int64(31), got.ID)
		assert.Equal(t, "sonnet", got.DefaultModel)
		assert.Equal(t, "max", got.ReasoningEffort)
	})

	t.Run("Given 钉在成员生效的那份上 Then 覆盖落在上面", func(t *testing.T) {
		r := setup(t)
		memberEffectiveIs(cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"))
		r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"), nil)
		got, err := sessionengine.ForSessionWithMember(ctx, &chat_entity.Session{ID: 14, AgentID: 5, EngineProfileID: 31}, a)
		require.NoError(t, err)
		assert.Equal(t, "sonnet", got.DefaultModel)
		assert.Equal(t, "max", got.ReasoningEffort)
	})

	t.Run("Given 钉住的配置已不是成员生效的那份 Then 按钉住的配置本身", func(t *testing.T) {
		r := setup(t)
		memberEffectiveIs(cliProfile(32, engine_profile_entity.TypeClaudeCode, "haiku"))
		r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(cliProfile(31, engine_profile_entity.TypeClaudeCode, "opus"), nil)
		got, err := sessionengine.ForSessionWithMember(ctx, &chat_entity.Session{ID: 15, AgentID: 5, EngineProfileID: 31}, a)
		require.NoError(t, err)
		assert.Equal(t, "opus", got.DefaultModel)
		assert.Equal(t, "high", got.ReasoningEffort)
	})

	t.Run("Given 成员没有生效配置、会话也没钉 Then nil", func(t *testing.T) {
		setup(t)
		got, err := sessionengine.ForSessionWithMember(ctx, &chat_entity.Session{ID: 16, AgentID: 5}, a)
		require.NoError(t, err)
		assert.Nil(t, got)
	})
}
