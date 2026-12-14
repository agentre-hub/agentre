package chat_svc

import (
	"context"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc/mock_dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// Given 桌面端经直连派一轮给 agentred,When 要给这一轮可能用到的供应商附带租约,
// Then 每个本机有 key 的启用供应商给一份(key 来自本机钥匙串支撑的仓储,端点照抄),
// 到期时刻是 24 小时的上限(长轮次不至于中途断掉);没 key、停用或不存在的不给。
func TestDesktopProviderLeases_GivenTheTurnsProviders_ThenEachUsableOneGetsARunScopedLease(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })

	repo.EXPECT().FindByKey(gomock.Any(), "pk-ok").Return(&llm_provider_entity.LLMProvider{
		ID: 3, ProviderKey: "pk-ok", Name: "Anthropic", Type: "anthropic", APIKey: "sk-desk", BaseURL: "https://api.example",
		DefaultModelKey: "mk-1", Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE, ReachMode: llm_provider_entity.ReachAny,
	}, nil)
	repo.EXPECT().ListModels(gomock.Any(), int64(3)).Return([]*llm_provider_model_entity.LLMProviderModel{
		{ModelKey: "mk-1", ModelID: "claude-x", Name: "X", ContextWindow: 200000, TextOnly: true, Enabled: llm_provider_model_entity.EnabledOn, Status: consts.ACTIVE},
		{ModelKey: "mk-2", ModelID: "claude-y", Enabled: llm_provider_model_entity.EnabledOff, Status: consts.ACTIVE},
	}, nil)
	repo.EXPECT().FindByKey(gomock.Any(), "pk-nokey").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk-nokey", Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE, ReachMode: llm_provider_entity.ReachAny,
	}, nil)
	repo.EXPECT().FindByKey(gomock.Any(), "pk-off").Return(&llm_provider_entity.LLMProvider{
		ProviderKey: "pk-off", APIKey: "sk-off", Enabled: llm_provider_entity.EnabledOff, Status: consts.ACTIVE, ReachMode: llm_provider_entity.ReachAny,
	}, nil)
	repo.EXPECT().FindByKey(gomock.Any(), "pk-gone").Return(nil, nil)

	now := time.UnixMilli(1_700_000_000_000)
	got := desktopProviderLeases{now: func() time.Time { return now }}.ProviderLeases(context.Background(),
		"sha256:box", []string{"pk-ok", "pk-nokey", "pk-off", "pk-gone"})

	require.Len(t, got, 1)
	assert.Equal(t, "pk-ok", got[0].GetProviderKey())
	assert.Equal(t, "sk-desk", got[0].GetApiKey())
	assert.Equal(t, "https://api.example", got[0].GetBaseUrl())
	assert.Equal(t, now.Add(24*time.Hour).UnixMilli(), got[0].GetExpiresAt())
	// 元数据随行:未登录账号的 agentred 没有快照,类型与模型目录只能从这一轮拿。
	assert.Equal(t, "anthropic", got[0].GetType())
	assert.Equal(t, "Anthropic", got[0].GetName())
	assert.Equal(t, "mk-1", got[0].GetDefaultModelKey())
	require.Len(t, got[0].GetModels(), 2)
	assert.Equal(t, "claude-x", got[0].GetModels()[0].GetModelId())
	assert.True(t, got[0].GetModels()[0].GetEnabled())
	assert.Equal(t, int64(200000), got[0].GetModels()[0].GetContextWindow())
	assert.True(t, got[0].GetModels()[0].GetTextOnly())
	assert.False(t, got[0].GetModels()[1].GetEnabled())
	assert.False(t, got[0].GetModels()[1].GetTextOnly())
}

// Given 一个只有别的设备连得到的供应商（「谁能连到」= 只有这些设备,不含目标 agentred）,
// When 桌面端经直连派一轮给这台 agentred,Then 不附带它的 key:派发查的是引擎配置用到的
// 供应商,会话自己选的供应商、以及可达范围收窄前钉住的会话也会走到这里,桌面端不能绕过
// 账号服务器同样会拒绝的那条规则。
func TestDesktopProviderLeases_GivenAProviderTheTargetCannotReach_ThenItsKeyIsNotAttached(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })

	repo.EXPECT().FindByKey(gomock.Any(), "pk-elsewhere").Return(&llm_provider_entity.LLMProvider{ //nolint:gosec // G101: 测试用假 key，不是凭据。
		ID: 4, ProviderKey: "pk-elsewhere", APIKey: "sk-local-only", Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
		ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:desk"]`,
	}, nil)
	repo.EXPECT().FindByKey(gomock.Any(), "pk-here").Return(&llm_provider_entity.LLMProvider{
		ID: 5, ProviderKey: "pk-here", APIKey: "sk-box", Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
		ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["sha256:box"]`,
	}, nil)
	repo.EXPECT().ListModels(gomock.Any(), int64(5)).Return(nil, nil)

	got := desktopProviderLeases{}.ProviderLeases(context.Background(), "sha256:box", []string{"pk-elsewhere", "pk-here"})

	require.Len(t, got, 1)
	assert.Equal(t, "pk-here", got[0].GetProviderKey())
}

// Given 同一份供应商数据,When 派发判一台 agentred、桌面端又给直连这台的一轮附带租约,Then
// 两边结论一致:派发说能跑,用到的每一家都拿得到租约;派发说不能,那一家就拿不到。key 都有,
// 差别只来自供应商可用性。
func TestDesktopProviderLeases_AgreesWithDispatch(t *testing.T) {
	const box devicefp.Carrier = "sha256:box"
	usable := func(key string) *llm_provider_entity.LLMProvider {
		return &llm_provider_entity.LLMProvider{
			ID: 1, ProviderKey: key, Name: "Name of " + key, APIKey: "sk", Status: consts.ACTIVE,
			Enabled: llm_provider_entity.EnabledOn, ReachMode: llm_provider_entity.ReachAny, ReachDevicesJSON: "[]",
		}
	}
	reach := func(mode, devices string) func(*llm_provider_entity.LLMProvider) {
		return func(p *llm_provider_entity.LLMProvider) { p.ReachMode, p.ReachDevicesJSON = mode, devices }
	}
	cases := []struct {
		name     string
		missing  bool
		mutate   func(*llm_provider_entity.LLMProvider)
		wantCode string // 空 = 可用
	}{
		{name: "usable"},
		{name: "missing", missing: true, wantCode: "provider_not_found"},
		{name: "deleted", mutate: func(p *llm_provider_entity.LLMProvider) { p.Status = consts.DELETE }, wantCode: "provider_not_found"},
		{name: "disabled", mutate: func(p *llm_provider_entity.LLMProvider) { p.Enabled = llm_provider_entity.EnabledOff }, wantCode: "provider_disabled"},
		{name: "lists this device", mutate: reach("devices", `["sha256:box"]`)},
		{name: "lists another device", mutate: reach("devices", `["sha256:desk"]`), wantCode: "provider_unreachable"},
		{name: "lists no device", mutate: reach("devices", `[]`), wantCode: "provider_unreachable"},
		{name: "unreadable list", mutate: reach("devices", `["sha256:box"`), wantCode: "provider_unreachable"},
		{name: "empty mode", mutate: reach("", `["sha256:box"]`), wantCode: "provider_unreachable"},
		{name: "unknown mode", mutate: reach("nearby", `["sha256:box"]`), wantCode: "provider_unreachable"},
	}
	for _, position := range []string{"pk-main", "pk-route"} {
		for _, tc := range cases {
			t.Run(position+" "+tc.name, func(t *testing.T) {
				rows := map[string]*llm_provider_entity.LLMProvider{"pk-main": usable("pk-main"), "pk-route": usable("pk-route")}
				if tc.missing {
					delete(rows, position)
				} else if tc.mutate != nil {
					tc.mutate(rows[position])
				}

				plan, err := providerDispatch(t, box, rows).EngineProfileAvailability(context.Background(), 31)
				require.NoError(t, err)
				require.Len(t, plan.Devices, 1)
				gotCode := ""
				if r := plan.Devices[0].Reason; r != nil {
					gotCode = r.Code
				}
				assert.Equal(t, tc.wantCode, gotCode)

				leased := map[string]bool{}
				for _, l := range providerLeases(t, box, rows, "pk-main", "pk-route") {
					leased[l] = true
				}
				want := map[string]bool{"pk-main": true, "pk-route": true}
				if tc.wantCode != "" {
					delete(want, position)
				}
				assert.Equal(t, want, leased)
				assert.Equal(t, plan.Devices[0].Eligible, leased["pk-main"] && leased["pk-route"])
			})
		}
	}
}

// providerDispatch 是只看得到一台已配对 agentred 的派发服务:运行时齐全,能不能跑只取决于
// 供应商。引擎配置 31 的主供应商是 pk-main,HAIKU 档走 pk-route。
func providerDispatch(t *testing.T, box devicefp.Carrier, rows map[string]*llm_provider_entity.LLMProvider) dispatch_svc.DispatchSvc {
	t.Helper()
	ctrl := gomock.NewController(t)
	devices := mock_dispatch_svc.NewMockDevices(ctrl)
	devices.EXPECT().Self().Return(devicefp.Carrier(""), nil)
	devices.EXPECT().Account(gomock.Any()).Return(nil, false)
	devices.EXPECT().Paired(gomock.Any()).Return([]dispatch_svc.PairedDevice{{ID: 7, Fingerprint: box, Online: true}}, nil)
	facts := mock_dispatch_svc.NewMockFacts(ctrl)
	facts.EXPECT().Reports(gomock.Any()).Return(map[devicefp.Carrier]*syncwire.DeviceFactsReport{
		box: {Runtimes: []syncwire.RuntimeFact{{Runtime: "claudecode", Found: true}}},
	})
	prefs := mock_dispatch_svc.NewMockPrefs(ctrl)
	prefs.EXPECT().Order(gomock.Any()).Return(nil, nil)
	prefs.EXPECT().LocalFirst(gomock.Any()).Return(false, nil)
	engines := mock_dispatch_svc.NewMockEngines(ctrl)
	engines.EXPECT().Profile(gomock.Any(), int64(31)).Return(&engine_profile_entity.EngineProfile{
		ID: 31, Type: "claudecode", Name: "Claude", LLMProviderKey: "pk-main",
		ModelRoutes: `{"HAIKU":{"providerKey":"pk-route"}}`, Status: consts.ACTIVE,
	}, nil)
	providers := mock_dispatch_svc.NewMockProviders(ctrl)
	providers.EXPECT().ListByKeysAnyStatus(gomock.Any(), []string{"pk-main", "pk-route"}).Return(rows, nil)
	return dispatch_svc.New(dispatch_svc.Deps{
		Devices: devices, Facts: facts, Prefs: prefs, Engines: engines, Providers: providers,
		Projects: mock_dispatch_svc.NewMockProjects(ctrl), Sessions: mock_dispatch_svc.NewMockSessions(ctrl),
	})
}

// providerLeases 列出桌面端给直连 device 的一轮附带了哪几家的租约。
func providerLeases(t *testing.T, device devicefp.Carrier, rows map[string]*llm_provider_entity.LLMProvider, keys ...string) []string {
	t.Helper()
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
	repo.EXPECT().FindByKey(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) { return rows[key], nil }).Times(len(keys))
	repo.EXPECT().ListModels(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()

	out := make([]string, 0, len(keys))
	for _, l := range (desktopProviderLeases{}).ProviderLeases(context.Background(), device, keys) {
		out = append(out, l.GetProviderKey())
	}
	return out
}
