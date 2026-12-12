package dispatch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func providerOverride(providerKey, modelKey string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: providerKey, ModelKey: modelKey}
}

func cliOverride(runtime, model string) *syncwire.ModelOverride {
	return &syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: runtime, CLIModel: model}
}

// 成员覆盖只在引擎配置的同一个模型来源里适用(规格「不适用」的判定):供应商覆盖要同一个
// 供应商,CLI 覆盖要走 CLI 自身登录且运行时类型相同,力度覆盖要运行时支持思考力度;
// openclaw / hermes / acp 一项都不适用。不适用的那一项按引擎配置的值跑。
func TestApplyMemberOverride(t *testing.T) {
	providerProfile := dispatch.OverrideProfile{
		Runtime: "claudecode", ProviderKey: "pk-1", ModelKey: "mk-1", CLIDefaultModel: "sonnet", ReasoningEffort: "medium",
	}
	cliProfile := dispatch.OverrideProfile{Runtime: "claudecode", CLIDefaultModel: "sonnet", ReasoningEffort: "medium"}
	fromProfile := func(p dispatch.OverrideProfile) dispatch.MemberModel {
		return dispatch.MemberModel{ProviderKey: p.ProviderKey, ModelKey: p.ModelKey, CLIModel: p.CLIDefaultModel, ReasoningEffort: p.ReasoningEffort}
	}

	cases := []struct {
		name     string
		override syncwire.MemberOverride
		profile  dispatch.OverrideProfile
		want     dispatch.MemberModel
	}{
		{
			name:    "Given no override, Then the profile's values run",
			profile: providerProfile,
			want:    fromProfile(providerProfile),
		},
		{
			name:     "Given a provider override on a profile bound to that provider, Then its fixed model runs",
			override: syncwire.MemberOverride{Model: providerOverride("pk-1", "mk-2")},
			profile:  providerProfile,
			want:     dispatch.MemberModel{ModelOverridden: true, ProviderKey: "pk-1", ModelKey: "mk-2", CLIModel: "sonnet", ReasoningEffort: "medium"},
		},
		{
			name:     "Given a provider-default override on that provider, Then the provider default runs instead of the profile's model",
			override: syncwire.MemberOverride{Model: providerOverride(" pk-1 ", "")},
			profile:  providerProfile,
			want:     dispatch.MemberModel{ModelOverridden: true, ProviderKey: "pk-1", ModelKey: "", CLIModel: "sonnet", ReasoningEffort: "medium"},
		},
		{
			name:     "Given a provider override for another provider, Then it does not apply",
			override: syncwire.MemberOverride{Model: providerOverride("pk-2", "mk-9")},
			profile:  providerProfile,
			want:     fromProfile(providerProfile),
		},
		{
			name:     "Given a provider override on a profile that switched to CLI login, Then it does not apply",
			override: syncwire.MemberOverride{Model: providerOverride("pk-1", "mk-2")},
			profile:  cliProfile,
			want:     fromProfile(cliProfile),
		},
		{
			name:     "Given a CLI override on a CLI-login profile of the same runtime, Then its model runs",
			override: syncwire.MemberOverride{Model: cliOverride("claudecode", "opus")},
			profile:  cliProfile,
			want:     dispatch.MemberModel{ModelOverridden: true, CLIModel: "opus", ReasoningEffort: "medium"},
		},
		{
			name:     "Given a CLI-default override, Then the CLI default (empty) runs instead of the profile's default model",
			override: syncwire.MemberOverride{Model: cliOverride("claudecode", "")},
			profile:  cliProfile,
			want:     dispatch.MemberModel{ModelOverridden: true, CLIModel: "", ReasoningEffort: "medium"},
		},
		{
			name:     "Given a CLI override chosen for another runtime, Then it does not apply",
			override: syncwire.MemberOverride{Model: cliOverride("codex", "gpt-5")},
			profile:  cliProfile,
			want:     fromProfile(cliProfile),
		},
		{
			name:     "Given a CLI override on a profile that now binds a provider, Then it does not apply",
			override: syncwire.MemberOverride{Model: cliOverride("claudecode", "opus")},
			profile:  providerProfile,
			want:     fromProfile(providerProfile),
		},
		{
			name:     "Given a model override with an unknown source, Then it does not apply",
			override: syncwire.MemberOverride{Model: &syncwire.ModelOverride{Source: "gateway", ProviderKey: "pk-1", ModelKey: "mk-2"}},
			profile:  providerProfile,
			want:     fromProfile(providerProfile),
		},
		{
			name:     "Given an effort override on a runtime with reasoning effort, Then it runs and the model follows the profile",
			override: syncwire.MemberOverride{ReasoningEffort: "high"},
			profile:  providerProfile,
			want:     dispatch.MemberModel{ProviderKey: "pk-1", ModelKey: "mk-1", CLIModel: "sonnet", EffortOverridden: true, ReasoningEffort: "high"},
		},
		{
			name:     "Given both overrides where only the effort applies, Then each item is judged on its own",
			override: syncwire.MemberOverride{Model: providerOverride("pk-2", "mk-9"), ReasoningEffort: "high"},
			profile:  providerProfile,
			want:     dispatch.MemberModel{ProviderKey: "pk-1", ModelKey: "mk-1", CLIModel: "sonnet", EffortOverridden: true, ReasoningEffort: "high"},
		},
		{
			name:     "Given an antigravity profile bound to the override's provider, Then the model applies but the effort does not",
			override: syncwire.MemberOverride{Model: providerOverride("pk-g", "mk-2"), ReasoningEffort: "high"},
			profile:  dispatch.OverrideProfile{Runtime: "antigravity", ProviderKey: "pk-g", ModelKey: "mk-1"},
			want:     dispatch.MemberModel{ModelOverridden: true, ProviderKey: "pk-g", ModelKey: "mk-2"},
		},
		{
			name:     "Given an unknown runtime, Then neither item applies",
			override: syncwire.MemberOverride{Model: cliOverride("gemini", "pro"), ReasoningEffort: "high"},
			profile:  dispatch.OverrideProfile{Runtime: "gemini", ReasoningEffort: "low"},
			want:     dispatch.MemberModel{ReasoningEffort: "low"},
		},
	}
	for _, rt := range []string{"openclaw", "hermes", "acp"} {
		cases = append(cases,
			struct {
				name     string
				override syncwire.MemberOverride
				profile  dispatch.OverrideProfile
				want     dispatch.MemberModel
			}{
				name:     "Given a " + rt + " profile bound to the override's provider, Then neither item applies",
				override: syncwire.MemberOverride{Model: providerOverride("pk-1", "mk-2"), ReasoningEffort: "high"},
				profile:  dispatch.OverrideProfile{Runtime: rt, ProviderKey: "pk-1", ModelKey: "mk-1", ReasoningEffort: "low"},
				want:     dispatch.MemberModel{ProviderKey: "pk-1", ModelKey: "mk-1", ReasoningEffort: "low"},
			},
			struct {
				name     string
				override syncwire.MemberOverride
				profile  dispatch.OverrideProfile
				want     dispatch.MemberModel
			}{
				name:     "Given a " + rt + " CLI-login profile with a same-runtime CLI override, Then neither item applies",
				override: syncwire.MemberOverride{Model: cliOverride(rt, "m"), ReasoningEffort: "high"},
				profile:  dispatch.OverrideProfile{Runtime: rt, CLIDefaultModel: "d"},
				want:     dispatch.MemberModel{CLIModel: "d"},
			},
		)
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, dispatch.ApplyMemberOverride(c.override, c.profile))
		})
	}
}

// 哪些运行时支持成员覆盖、哪些支持思考力度:界面据此决定显不显示这两行。antigravity 的模型
// 由 Agentre 选(经网关),所以模型覆盖适用;它不下发思考力度,所以力度覆盖不适用。
func TestMemberOverrideSupport(t *testing.T) {
	for _, rt := range []string{"builtin", "claudecode", "codex", "piagent"} {
		assert.True(t, dispatch.MemberOverrideSupported(rt), rt)
		assert.True(t, dispatch.ReasoningEffortSupported(rt), rt)
	}
	assert.True(t, dispatch.MemberOverrideSupported("antigravity"))
	assert.False(t, dispatch.ReasoningEffortSupported("antigravity"))
	for _, rt := range []string{"openclaw", "hermes", "acp", "", "gemini"} {
		assert.False(t, dispatch.MemberOverrideSupported(rt), rt)
		assert.False(t, dispatch.ReasoningEffortSupported(rt), rt)
	}
}

// 引擎配置 → 判定输入:模型来源、模型与力度直接取载荷,CLI 默认模型取 config.defaultModel。
func TestOverrideProfileFrom(t *testing.T) {
	got := dispatch.OverrideProfileFrom(syncwire.EngineProfilePayload{
		Type: "codex", ProviderKey: " pk-1 ", ModelKey: "mk-1", ReasoningEffort: "high",
		Config: syncwire.EngineProfileConfig{DefaultModel: "gpt-5"},
	})
	assert.Equal(t, dispatch.OverrideProfile{
		Runtime: "codex", ProviderKey: "pk-1", ModelKey: "mk-1", CLIDefaultModel: "gpt-5", ReasoningEffort: "high",
	}, got)
}

// 规格决策 4:成员覆盖只在会话用的正是成员生效的那份引擎配置时适用;会话改用另一份、
// 或任一方没有引擎配置时都不适用。
func TestSessionUsesMemberEngine(t *testing.T) {
	cases := []struct {
		name            string
		session, member string
		want            bool
	}{
		{"Given the session runs the member's effective profile, Then the override is in play", "eng-1", "eng-1", true},
		{"Given the session switched to another profile, Then the override is not used", "eng-2", "eng-1", false},
		{"Given the member resolves to no profile, Then the override is not used", "eng-1", "", false},
		{"Given neither has a profile, Then the override is not used", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, dispatch.SessionUsesMemberEngine(c.session, c.member))
		})
	}
	assert.True(t, dispatch.SessionUsesMemberEngine[int64](7, 7), "hosts keyed by local ids use the same rule")
	assert.False(t, dispatch.SessionUsesMemberEngine[int64](0, 0))
}

// 覆盖指向的固定模型被停用 / 删除时(规格「不适用的判定」末段):宿主按自己的目录核对,目录
// 判不可用就用 WithUnavailableModelTarget 落成「这一轮模型回落到引擎配置、标为目标失效」,
// 力度覆盖照用。只有供应商来源的固定模型有可失效的目标。
func TestModelTargetUnavailable(t *testing.T) {
	t.Run("Given overrides of each kind, Then only a provider override naming a fixed model has a target to check", func(t *testing.T) {
		assert.True(t, dispatch.HasModelTarget(providerOverride("pk-1", "mk-2")))
		assert.False(t, dispatch.HasModelTarget(providerOverride("pk-1", "")), "provider default")
		assert.False(t, dispatch.HasModelTarget(cliOverride("claudecode", "opus")), "CLI model is free text")
		assert.False(t, dispatch.HasModelTarget(nil))
	})

	profile := dispatch.OverrideProfile{
		Runtime: "claudecode", ProviderKey: "pk-1", ModelKey: "mk-1", CLIDefaultModel: "sonnet", ReasoningEffort: "medium",
	}
	t.Run("Given an applied fixed-model override whose target is unavailable, Then the turn runs the profile's model, flagged unavailable, and the effort override still applies", func(t *testing.T) {
		m := dispatch.ApplyMemberOverride(syncwire.MemberOverride{Model: providerOverride("pk-1", "mk-2"), ReasoningEffort: "high"}, profile)
		assert.Equal(t, dispatch.MemberModel{
			ModelTargetUnavailable: true,
			ProviderKey:            "pk-1", ModelKey: "mk-1", CLIModel: "sonnet",
			EffortOverridden: true, ReasoningEffort: "high",
		}, m.WithUnavailableModelTarget(profile))
	})
	t.Run("Given a model override that does not apply, Then marking the target unavailable changes nothing", func(t *testing.T) {
		m := dispatch.ApplyMemberOverride(syncwire.MemberOverride{Model: providerOverride("pk-2", "mk-2")}, profile)
		assert.Equal(t, m, m.WithUnavailableModelTarget(profile))
	})
}
