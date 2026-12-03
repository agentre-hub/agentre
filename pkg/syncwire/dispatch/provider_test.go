package dispatch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func anyReach() syncwire.LLMProviderReach {
	return syncwire.LLMProviderReach{Mode: syncwire.ReachAny}
}

// 「谁能连到」:只有明确的 any 才是任何设备;空模式与不认识的模式一台都不行。
func TestReachable(t *testing.T) {
	cases := []struct {
		name  string
		reach syncwire.LLMProviderReach
		want  bool
	}{
		{"any", anyReach(), true},
		{"any with a leftover list", syncwire.LLMProviderReach{Mode: "any", Devices: []string{"other"}}, true},
		{"devices listing it", syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"other", "a"}}, true},
		{"devices without it", syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"other"}}, false},
		{"devices with an empty list", syncwire.LLMProviderReach{Mode: "devices"}, false},
		{"empty mode", syncwire.LLMProviderReach{Devices: []string{"a"}}, false},
		{"unknown mode", syncwire.LLMProviderReach{Mode: "nearby", Devices: []string{"a"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, dispatch.Reachable(tc.reach, "a"))
		})
	}
}

// 单个供应商:存在 › 已启用 › 这台设备连得到。测试连接与模型发现可以用停用的供应商,别的
// 检查不变;没写或不认识的用途按最严的开一轮判。
func TestCheckProvider(t *testing.T) {
	ok := dispatch.Provider{Found: true, Name: "Ollama", Enabled: true, Reach: anyReach()}
	with := func(mutate func(*dispatch.Provider)) dispatch.Provider {
		p := ok
		mutate(&p)
		return p
	}
	disabled := with(func(p *dispatch.Provider) { p.Enabled = false })
	reason := func(code dispatch.ReasonCode, provider string) dispatch.Reason {
		return dispatch.Reason{Code: code, Provider: provider}
	}
	cases := []struct {
		name     string
		provider dispatch.Provider
		purpose  string
		want     dispatch.Reason
	}{
		{"usable", ok, syncwire.LeasePurposeTurn, dispatch.Reason{}},
		{"unknown provider shows its key", dispatch.Provider{}, syncwire.LeasePurposeTurn, reason("provider_not_found", "pk")},
		{"deleted provider keeps its name", with(func(p *dispatch.Provider) { p.Found = false }), syncwire.LeasePurposeTurn, reason("provider_not_found", "Ollama")},
		{"disabled", disabled, syncwire.LeasePurposeTurn, reason("provider_disabled", "Ollama")},
		{"a nameless provider shows its key", dispatch.Provider{Found: true, Name: "  ", Reach: anyReach()}, syncwire.LeasePurposeTurn, reason("provider_disabled", "pk")},
		{"not listed", with(func(p *dispatch.Provider) {
			p.Reach = syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"other"}}
		}), syncwire.LeasePurposeTurn, reason("provider_unreachable", "Ollama")},
		{"devices with an empty list", with(func(p *dispatch.Provider) {
			p.Reach = syncwire.LLMProviderReach{Mode: "devices"}
		}), syncwire.LeasePurposeTurn, reason("provider_unreachable", "Ollama")},
		{"empty reach mode", with(func(p *dispatch.Provider) { p.Reach.Mode = "" }), syncwire.LeasePurposeTurn, reason("provider_unreachable", "Ollama")},
		{"unknown reach mode", with(func(p *dispatch.Provider) { p.Reach.Mode = "nearby" }), syncwire.LeasePurposeTurn, reason("provider_unreachable", "Ollama")},
		{"missing beats disabled", dispatch.Provider{Name: "Ollama"}, syncwire.LeasePurposeTurn, reason("provider_not_found", "Ollama")},
		{"disabled beats unreachable", with(func(p *dispatch.Provider) { p.Enabled, p.Reach.Mode = false, "" }), syncwire.LeasePurposeTurn, reason("provider_disabled", "Ollama")},

		{"testing a disabled provider", disabled, syncwire.LeasePurposeTest, dispatch.Reason{}},
		{"discovering a disabled provider's models", disabled, syncwire.LeasePurposeDiscover, dispatch.Reason{}},
		{"testing a missing provider", dispatch.Provider{}, syncwire.LeasePurposeTest, reason("provider_not_found", "pk")},
		{"testing a disabled provider out of reach", with(func(p *dispatch.Provider) { p.Enabled, p.Reach.Mode = false, "nearby" }), syncwire.LeasePurposeTest, reason("provider_unreachable", "Ollama")},
		{"no purpose is as strict as a turn", disabled, "", reason("provider_disabled", "Ollama")},
		{"an unknown purpose is as strict as a turn", disabled, "audit", reason("provider_disabled", "Ollama")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, dispatch.CheckProvider("pk", tc.provider, "a", tc.purpose))
		})
	}
}

// 多个供应商:按给出的顺序逐个判完三项,第一个不满足的就是原因;表里没有的就是找不到。
func TestCheckProviders_FirstFailureInKeyOrder(t *testing.T) {
	usable := dispatch.Provider{Found: true, Name: "Main", Enabled: true, Reach: anyReach()}
	providers := map[string]dispatch.Provider{
		"main":     usable,
		"disabled": {Found: true, Name: "Off", Reach: anyReach()},
		"far":      {Found: true, Name: "Far", Enabled: true, Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"b"}}},
	}
	check := func(keys ...string) dispatch.Reason {
		return dispatch.CheckProviders(keys, providers, "a", syncwire.LeasePurposeTurn)
	}
	assert.Equal(t, dispatch.Reason{}, check())
	assert.Equal(t, dispatch.Reason{}, check("main"))
	assert.Equal(t, dispatch.Reason{Code: "provider_unreachable", Provider: "Far"}, check("main", "far", "disabled", "gone"))
	assert.Equal(t, dispatch.Reason{Code: "provider_disabled", Provider: "Off"}, check("main", "disabled", "far"))
	assert.Equal(t, dispatch.Reason{Code: "provider_not_found", Provider: "gone"}, check("gone", "disabled"))
	assert.Equal(t, dispatch.Reason{}, dispatch.CheckProviders([]string{"disabled", "main"}, providers, "a", syncwire.LeasePurposeTest))
}

// Evaluate 用的就是这一份:同一批供应商与设备,派发的结论与逐个租约判的完全一致。
func TestEvaluate_AgreesWithCheckProvider(t *testing.T) {
	reaches := []syncwire.LLMProviderReach{
		anyReach(), {Mode: "devices", Devices: []string{"a"}}, {Mode: "devices", Devices: []string{"b"}},
		{Mode: "devices"}, {}, {Mode: "nearby", Devices: []string{"a"}},
	}
	providers := make([]dispatch.Provider, 0, 4*len(reaches))
	for _, reach := range reaches {
		for _, found := range []bool{true, false} {
			for _, enabled := range []bool{true, false} {
				providers = append(providers, dispatch.Provider{Found: found, Name: "P", Enabled: enabled, Reach: reach})
			}
		}
	}
	for _, purpose := range []string{syncwire.LeasePurposeTurn, syncwire.LeasePurposeTest, syncwire.LeasePurposeDiscover, ""} {
		for _, p := range providers {
			in := baseInput(okDevice("a"))
			in.Engine.ModelSource = dispatch.ModelProvider
			in.Engine.ProviderKeys = []string{"main", "route"}
			in.Purpose = purpose
			in.Providers = map[string]dispatch.Provider{
				"main": {Found: true, Name: "Main", Enabled: true, Reach: anyReach()}, "route": p,
			}
			want := dispatch.CheckProvider("route", p, "a", purpose)
			got := dispatch.Evaluate(in)
			assert.Equal(t, want, reasonOf(t, got, "a"), "purpose=%q provider=%+v", purpose, p)
			assert.Equal(t, want.Code == dispatch.ReasonNone, got.Found, "purpose=%q provider=%+v", purpose, p)
		}
	}
}
