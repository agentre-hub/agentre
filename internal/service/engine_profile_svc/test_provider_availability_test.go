package engine_profile_svc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 哪台设备都不能跑时「测试连接」回到本机,本机要自己报出原因:停用的供应商照样能测,主供应商
// 或分级路由用到的供应商找不到、从这台电脑连不到时不发请求,并写出是哪一家。
func TestTestEngineProfile_LocalProviderAvailability(t *testing.T) {
	provider := func(key, name string) *llm_provider_entity.LLMProvider {
		return &llm_provider_entity.LLMProvider{
			ProviderKey: key, Name: name, Type: string(llm_provider_entity.TypeAnthropic), Status: consts.ACTIVE,
			Enabled: llm_provider_entity.EnabledOn, ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
		}
	}
	type providers = map[string]*llm_provider_entity.LLMProvider
	cases := []struct {
		name    string
		mutate  func(providers)
		message string // 空 = 测试照常进行
	}{
		{name: "every provider usable", mutate: func(providers) {}},
		{name: "disabled providers are still tested", mutate: func(p providers) {
			p["pk-main"].Enabled, p["pk-route"].Enabled = llm_provider_entity.EnabledOff, llm_provider_entity.EnabledOff
		}},
		{name: "main provider out of reach", message: "Main 连不到这台设备", mutate: func(p providers) {
			p["pk-main"].ReachMode, p["pk-main"].ReachDevicesJSON = llm_provider_entity.ReachDevices, `["sha256:box"]`
		}},
		{name: "main provider with a bad reach mode", message: "Main 连不到这台设备", mutate: func(p providers) {
			p["pk-main"].ReachMode = ""
		}},
		{name: "route provider out of reach", message: "Route 连不到这台设备", mutate: func(p providers) {
			p["pk-route"].ReachMode = llm_provider_entity.ReachDevices
		}},
		{name: "route provider missing", message: "找不到供应商 pk-route", mutate: func(p providers) { delete(p, "pk-route") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, providerMock, rd, prober, svc := setupSvcTestWithRemoteDevice(t)
			rd.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
			rd.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
			svc.testDevice = func(context.Context, *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) { return "", nil }
			svc.gateway = &fakeBackendGateway{
				token: "tok", url: "http://127.0.0.1:1", status: httpgateway.GatewayStatus{State: "running"},
			}

			rows := providers{"pk-main": provider("pk-main", "Main"), "pk-route": provider("pk-route", "Route")}
			tc.mutate(rows)
			providerMock.EXPECT().FindByKey(gomock.Any(), "pk-main").Return(rows["pk-main"], nil)
			providerMock.EXPECT().ListByKeysAnyStatus(gomock.Any(), []string{"pk-main", "pk-route"}).Return(rows, nil)
			if tc.message == "" {
				prober.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil)
			}

			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude", LLMProviderKey: "pk-main",
				ModelRoutes: map[string]RouteTarget{"HAIKU": {ProviderKey: "pk-route"}},
			})
			require.NoError(t, err)
			assert.Equal(t, tc.message == "", res.OK)
			if tc.message != "" {
				assert.Contains(t, res.Message, tc.message)
			}
		})
	}
}
