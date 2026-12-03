package llm_provider_entity

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/code"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestCheck(t *testing.T) {
	ctx := context.Background()

	t.Run("nil receiver", func(t *testing.T) {
		var p *LLMProvider
		assert.Error(t, p.Check(ctx))
	})

	t.Run("empty name", func(t *testing.T) {
		p := &LLMProvider{Type: string(TypeOpenAIChat)}
		assert.Error(t, p.Check(ctx))
	})

	t.Run("unsupported type", func(t *testing.T) {
		p := &LLMProvider{Type: "google", Name: "x"}
		assert.Error(t, p.Check(ctx))
	})

	t.Run("valid anthropic", func(t *testing.T) {
		p := &LLMProvider{Type: string(TypeAnthropic), Name: "prod"}
		assert.NoError(t, p.Check(ctx))
	})

	t.Run("valid openai-chat", func(t *testing.T) {
		p := &LLMProvider{Type: string(TypeOpenAIChat), Name: "prod"}
		assert.NoError(t, p.Check(ctx))
	})

	t.Run("valid openai-response", func(t *testing.T) {
		p := &LLMProvider{Type: string(TypeOpenAIResponse), Name: "prod"}
		assert.NoError(t, p.Check(ctx))
	})

	t.Run("valid gemini", func(t *testing.T) {
		p := &LLMProvider{Type: string(TypeGemini), Name: "prod"}
		assert.NoError(t, p.Check(ctx))
		assert.Equal(t, "gemini", string(TypeGemini))
	})

	t.Run("legacy openai value rejected", func(t *testing.T) {
		// "openai" 不是合法类型（合法的是 openai-chat / openai-response）。
		p := &LLMProvider{Type: "openai", Name: "x"}
		assert.Error(t, p.Check(ctx))
	})
}

func TestProviderTypeHelpers(t *testing.T) {
	chat := &LLMProvider{Type: string(TypeOpenAIChat)}
	resp := &LLMProvider{Type: string(TypeOpenAIResponse)}
	ant := &LLMProvider{Type: string(TypeAnthropic)}

	assert.True(t, chat.IsOpenAIChat())
	assert.False(t, chat.IsOpenAIResponse())
	assert.True(t, chat.IsOpenAICompatible())

	assert.False(t, resp.IsOpenAIChat())
	assert.True(t, resp.IsOpenAIResponse())
	assert.True(t, resp.IsOpenAICompatible())

	assert.True(t, ant.IsAnthropic())
	assert.False(t, ant.IsOpenAICompatible())
}

func TestProviderEnabledState(t *testing.T) {
	t.Run("IsEnabled reflects independent enabled flag", func(t *testing.T) {
		assert.True(t, (&LLMProvider{Enabled: EnabledOn}).IsEnabled())
		assert.False(t, (&LLMProvider{Enabled: EnabledOff}).IsEnabled())
		assert.False(t, (*LLMProvider)(nil).IsEnabled())
	})

	t.Run("HasDefaultModel reports non-empty default_model_key", func(t *testing.T) {
		assert.True(t, (&LLMProvider{DefaultModelKey: "mk-1"}).HasDefaultModel())
		assert.False(t, (&LLMProvider{DefaultModelKey: ""}).HasDefaultModel())
		assert.False(t, (*LLMProvider)(nil).HasDefaultModel())
	})

	t.Run("TableName binds llm_providers", func(t *testing.T) {
		assert.Equal(t, "llm_providers", (&LLMProvider{}).TableName())
	})
}

func TestMaskedAPIKey(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "short", want: "•••••"},
		{in: "sk-ant-1234abcd5678", want: "sk-a••••••5678"},
	}
	for _, tc := range cases {
		p := &LLMProvider{APIKey: tc.in}
		assert.Equal(t, tc.want, p.MaskedAPIKey(), "key=%q", tc.in)
	}
}

// 「谁能连到」的读出：只有明确的 any 才是任何设备。空模式、不认识的模式与读不出的设备列表
// 都照原样交出（不换成 any），并且没有一台设备连得到。
func TestReach_OnlyAnExplicitAnyMeansEveryDevice(t *testing.T) {
	cases := []struct {
		name        string
		mode, raw   string
		wantMode    string
		wantDevices []devicefp.Carrier
		reachableA  bool
		reachableB  bool
	}{
		{"any", ReachAny, "[]", ReachAny, nil, true, true},
		{"any ignores a leftover list", ReachAny, `["sha256:a"]`, ReachAny, nil, true, true},
		{"devices", ReachDevices, `["sha256:a"]`, ReachDevices, []devicefp.Carrier{"sha256:a"}, true, false},
		{"devices with an empty list", ReachDevices, "[]", ReachDevices, nil, false, false},
		{"devices with an unreadable list", ReachDevices, `["sha256:a"`, ReachDevices, nil, false, false},
		{"empty mode", "", `["sha256:a"]`, "", nil, false, false},
		{"unknown mode", "nearby", `["sha256:a"]`, "nearby", nil, false, false},
		{"mode is compared exactly", "ANY", "[]", "ANY", nil, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &LLMProvider{ReachMode: tc.mode, ReachDevicesJSON: tc.raw}
			mode, devices := p.Reach()
			assert.Equal(t, tc.wantMode, mode)
			assert.ElementsMatch(t, tc.wantDevices, devices)
			assert.Equal(t, tc.reachableA, reachableFrom(p, "sha256:a"))
			assert.Equal(t, tc.reachableB, reachableFrom(p, "sha256:b"))
		})
	}

	t.Run("no provider reaches nothing", func(t *testing.T) {
		assert.False(t, reachableFrom(nil, "sha256:a"))
	})
}

// reachableFrom 用共享规则判这个实体存的「谁能连到」。
func reachableFrom(p *LLMProvider, device string) bool {
	return dispatch.Reachable(p.ForDispatch().Reach, device)
}

// 换给共享可用性规则的几项：查不到与已删除都是不存在，已删除的保留名称；停用与「谁能连到」
// 原样带过去。
func TestForDispatch(t *testing.T) {
	full := func(mutate func(*LLMProvider)) *LLMProvider {
		p := &LLMProvider{
			Name: "Ollama", Status: consts.ACTIVE, Enabled: EnabledOn,
			ReachMode: ReachDevices, ReachDevicesJSON: `["sha256:a","sha256:b"]`,
		}
		mutate(p)
		return p
	}
	reach := syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"sha256:a", "sha256:b"}}
	cases := []struct {
		name string
		in   *LLMProvider
		want dispatch.Provider
	}{
		{"usable", full(func(*LLMProvider) {}), dispatch.Provider{Found: true, Name: "Ollama", Enabled: true, Reach: reach}},
		{"not there", nil, dispatch.Provider{}},
		{"deleted", full(func(p *LLMProvider) { p.Status = consts.DELETE }), dispatch.Provider{Name: "Ollama", Enabled: true, Reach: reach}},
		{"disabled", full(func(p *LLMProvider) { p.Enabled = EnabledOff }), dispatch.Provider{Found: true, Name: "Ollama", Reach: reach}},
		{"unknown reach mode", full(func(p *LLMProvider) { p.ReachMode = "nearby" }),
			dispatch.Provider{Found: true, Name: "Ollama", Enabled: true, Reach: syncwire.LLMProviderReach{Mode: "nearby"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.in.ForDispatch())
		})
	}
}

func TestSetReach(t *testing.T) {
	ctx := context.Background()

	t.Run("only these devices normalizes the list once", func(t *testing.T) {
		p := &LLMProvider{}
		require.NoError(t, p.SetReach(ctx, ReachDevices, []devicefp.Carrier{" sha256:a ", "", "sha256:b", "sha256:a"}))
		mode, devices := p.Reach()
		assert.Equal(t, ReachDevices, mode)
		assert.Equal(t, []devicefp.Carrier{"sha256:a", "sha256:b"}, devices)
		assert.True(t, reachableFrom(p, "sha256:b"))
		assert.False(t, reachableFrom(p, "sha256:c"))
	})

	t.Run("any device drops a previous list", func(t *testing.T) {
		p := &LLMProvider{}
		require.NoError(t, p.SetReach(ctx, ReachDevices, []devicefp.Carrier{"sha256:a"}))
		require.NoError(t, p.SetReach(ctx, ReachAny, []devicefp.Carrier{"sha256:a"}))
		mode, devices := p.Reach()
		assert.Equal(t, ReachAny, mode)
		assert.Empty(t, devices)
		assert.JSONEq(t, `[]`, p.ReachDevicesJSON)
	})

	t.Run("only these devices with no device is refused", func(t *testing.T) {
		p := &LLMProvider{}
		err := p.SetReach(ctx, ReachDevices, []devicefp.Carrier{" ", ""})
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.LLMProviderReachInvalid, httpErr.Code)
	})

	t.Run("unknown mode is refused", func(t *testing.T) {
		p := &LLMProvider{}
		assert.Error(t, p.SetReach(ctx, "nobody", nil))
	})
}
