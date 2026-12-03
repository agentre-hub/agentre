package dispatch_svc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// enabledProvider 是一家在用、已启用、任何设备都连得到的供应商。
func enabledProvider(key, name string) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey: key, Name: name, Status: consts.ACTIVE,
		Enabled: llm_provider_entity.EnabledOn, ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
	}
}

// 供应商可用性(规格「派发 › 供应商可用」):主供应商与模型分级路由用到的每一家都要存在、
// 已启用、连得到;第一个不满足的作为原因,带名称,名称未知时带标识。
func TestPlan_ProviderAvailability(t *testing.T) {
	const routes = `{"OPUS":{"providerKey":"pk-opus"},"HAIKU":{"providerKey":"pk-haiku"},"SONNET":{"providerKey":"pk-main"}}`
	cases := []struct {
		name         string
		native       bool
		mutate       func(w *world)
		wantCode     string // 空 = 能跑
		wantProvider string
	}{
		{name: "every provider usable"},
		{name: "main provider unknown", wantCode: "provider_not_found", wantProvider: "pk-main",
			mutate: func(w *world) { delete(w.providers, "pk-main") }},
		{name: "main provider deleted keeps its name", wantCode: "provider_not_found", wantProvider: "Main",
			mutate: func(w *world) { w.providers["pk-main"].Status = consts.DELETE }},
		{name: "main provider disabled", wantCode: "provider_disabled", wantProvider: "Main",
			mutate: func(w *world) { w.providers["pk-main"].Enabled = llm_provider_entity.EnabledOff }},
		{name: "route provider unknown", wantCode: "provider_not_found", wantProvider: "pk-haiku",
			mutate: func(w *world) { delete(w.providers, "pk-haiku") }},
		{name: "route provider disabled", wantCode: "provider_disabled", wantProvider: "Opus",
			mutate: func(w *world) { w.providers["pk-opus"].Enabled = llm_provider_entity.EnabledOff }},
		{name: "route provider out of reach", wantCode: "provider_unreachable", wantProvider: "Haiku",
			mutate: func(w *world) {
				w.providers["pk-haiku"].ReachMode = llm_provider_entity.ReachDevices
				w.providers["pk-haiku"].ReachDevicesJSON = `["` + string(otherFP) + `"]`
			}},
		{name: "devices with an empty list reaches nothing", wantCode: "provider_unreachable", wantProvider: "Main",
			mutate: func(w *world) { w.providers["pk-main"].ReachMode = llm_provider_entity.ReachDevices }},
		{name: "empty reach mode is refused", wantCode: "provider_unreachable", wantProvider: "Main",
			mutate: func(w *world) { w.providers["pk-main"].ReachMode = "" }},
		{name: "unknown reach mode is refused", wantCode: "provider_unreachable", wantProvider: "Main",
			mutate: func(w *world) { w.providers["pk-main"].ReachMode = "nearby" }},
		{name: "main comes before the routes", wantCode: "provider_unreachable", wantProvider: "Main",
			mutate: func(w *world) {
				w.providers["pk-main"].ReachMode = "nearby"
				delete(w.providers, "pk-haiku")
			}},
		{name: "routes go by alias", wantCode: "provider_disabled", wantProvider: "Haiku",
			mutate: func(w *world) {
				delete(w.providers, "pk-opus")
				w.providers["pk-haiku"].Enabled = llm_provider_entity.EnabledOff
			}},
		{name: "native login needs no provider", native: true,
			mutate: func(w *world) { w.providers = map[string]*llm_provider_entity.LLMProvider{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			w.providers = map[string]*llm_provider_entity.LLMProvider{
				"pk-main": enabledProvider("pk-main", "Main"), "pk-opus": enabledProvider("pk-opus", "Opus"),
				"pk-haiku": enabledProvider("pk-haiku", "Haiku"),
			}
			if tc.native {
				w.effective[1] = profile(11, "Claude", "claudecode", "")
			} else {
				w.effective[1] = profile(11, "Claude", "claudecode", "pk-main")
				w.effective[1].ModelRoutes = routes
			}
			if tc.mutate != nil {
				tc.mutate(w)
			}
			p, err := w.svc(t).Plan(context.Background(), &dispatch_svc.PlanRequest{AgentID: 1})
			require.NoError(t, err)
			for _, fp := range []devicefp.Carrier{selfFP, boxFP} {
				d := deviceOf(p, fp)
				assert.Equal(t, tc.wantCode == "", d.Eligible, "device %s", fp)
				if tc.wantCode == "" {
					assert.Nil(t, d.Reason)
					continue
				}
				require.NotNil(t, d.Reason)
				assert.Equal(t, tc.wantCode, d.Reason.Code)
				assert.Equal(t, tc.wantProvider, d.Reason.Provider)
			}
		})
	}
}

// 「测试连接」仍可用于已停用的供应商,其它检查相同。
func TestTestDevice_ProviderAvailability(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(w *world)
		want   devicefp.Carrier // 空 = 本机
	}{
		// 本机没装运行时:还有 agentred 能跑就去那台测,一台都不行才回到本机。
		{"disabled providers are still tested", func(w *world) {
			w.providers["pk-main"].Enabled = llm_provider_entity.EnabledOff
			w.providers["pk-haiku"].Enabled = llm_provider_entity.EnabledOff
		}, boxFP},
		{"a missing route provider is not", func(w *world) { delete(w.providers, "pk-haiku") }, ""},
		{"a route provider out of reach is not", func(w *world) {
			w.providers["pk-haiku"].ReachMode = llm_provider_entity.ReachDevices
			w.providers["pk-haiku"].ReachDevicesJSON = `["` + string(selfFP) + `"]`
		}, ""},
		{"a bad reach mode is not", func(w *world) { w.providers["pk-main"].ReachMode = "" }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld()
			w.reports[selfFP] = runtimeFacts("claudecode", false, "")
			w.reports[boxFP] = runtimeFacts("claudecode", true, syncwire.NativeLoginUnknown)
			w.providers = map[string]*llm_provider_entity.LLMProvider{
				"pk-main": enabledProvider("pk-main", "Main"), "pk-haiku": enabledProvider("pk-haiku", "Haiku"),
			}
			tc.mutate(w)
			got, err := w.svc(t).TestDevice(context.Background(), &engine_profile_entity.EngineProfile{
				Type: "claudecode", Name: "Claude", LLMProviderKey: "pk-main",
				ModelRoutes: `{"HAIKU":{"providerKey":"pk-haiku"}}`,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// 一次派发只读一次供应商，不随分级路由的条数增长；原生登录一次都不读。读取失败时报错，
// 不当作「找不到」。
func TestPlan_ReadsProvidersOnce(t *testing.T) {
	routed := func() *world {
		w := newWorld()
		w.effective[1] = profile(11, "Claude", "claudecode", "pk-main")
		w.effective[1].ModelRoutes = `{"OPUS":{"providerKey":"pk-opus"},"HAIKU":{"providerKey":"pk-haiku"},"SONNET":{"providerKey":"pk-main"}}`
		return w
	}
	w := routed()
	_, err := w.svc(t).Plan(context.Background(), &dispatch_svc.PlanRequest{AgentID: 1})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"pk-main", "pk-haiku", "pk-opus"}}, w.providerReads)

	w = newWorld()
	_, err = w.svc(t).Plan(context.Background(), &dispatch_svc.PlanRequest{AgentID: 1})
	require.NoError(t, err)
	assert.Empty(t, w.providerReads)

	w = routed()
	w.providersErr = errors.New("db down")
	_, err = w.svc(t).Plan(context.Background(), &dispatch_svc.PlanRequest{AgentID: 1})
	assert.Error(t, err)
}
