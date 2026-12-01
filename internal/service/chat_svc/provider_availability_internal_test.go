package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
)

func registerProviders(t *testing.T, rows ...*llm_provider_entity.LLMProvider) {
	t.Helper()
	byKey := map[string]*llm_provider_entity.LLMProvider{}
	for _, row := range rows {
		byKey[row.ProviderKey] = row
	}
	repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
	repo.EXPECT().FindByKey(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) { return byKey[key], nil },
	).AnyTimes()
	prev := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(repo)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
}

// 钉在远端设备上的会话不再派发，开跑前就按那台设备用共享规则判断：等 agentred 申请租约被拒
// 才失败的话，用户看到的是「凭据租约过期」，不是真正的原因。
func TestResolveSessionProvider_GivenRemoteTurn_ThenTheSharedRuleIsCheckedForThatDevice(t *testing.T) {
	const deviceID = int64(97)
	device := testDeviceFingerprint(deviceID)
	provider := func(key string, change func(*llm_provider_entity.LLMProvider)) *llm_provider_entity.LLMProvider {
		p := &llm_provider_entity.LLMProvider{
			ProviderKey: key, Name: "供应商 " + key, Type: string(llm_provider_entity.TypeAnthropic),
			Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE, ReachMode: llm_provider_entity.ReachAny,
		}
		if change != nil {
			change(p)
		}
		return p
	}
	disabled := func(p *llm_provider_entity.LLMProvider) { p.Enabled = llm_provider_entity.EnabledOff }
	onlyOn := func(fingerprint string) func(*llm_provider_entity.LLMProvider) {
		return func(p *llm_provider_entity.LLMProvider) {
			p.ReachMode, p.ReachDevicesJSON = llm_provider_entity.ReachDevices, `["`+fingerprint+`"]`
		}
	}
	const routes = `{"OPUS":{"providerKey":"route"}}`

	for _, tc := range []struct {
		name      string
		engineKey string
		routes    string
		sess      *chat_entity.Session
		providers []*llm_provider_entity.LLMProvider
		want      string // 空 = 放行
	}{
		{name: "引擎的供应商可用", engineKey: "base", providers: []*llm_provider_entity.LLMProvider{provider("base", nil)}},
		{name: "只有那台设备连得到", engineKey: "base", providers: []*llm_provider_entity.LLMProvider{provider("base", onlyOn(string(device)))}},
		{name: "CLI 自身登录", engineKey: ""},
		{name: "引擎的供应商不存在", engineKey: "base", want: "找不到供应商 base"},
		{name: "引擎的供应商已停用", engineKey: "base", want: "供应商 base 已停用", providers: []*llm_provider_entity.LLMProvider{provider("base", disabled)}},
		{name: "那台设备连不到", engineKey: "base", want: "供应商 base 连不到这台设备", providers: []*llm_provider_entity.LLMProvider{provider("base", onlyOn("sha256:self"))}},
		{name: "路由的供应商已停用", engineKey: "base", routes: routes, want: "供应商 route 已停用",
			providers: []*llm_provider_entity.LLMProvider{provider("base", nil), provider("route", disabled)}},
		{name: "会话选了可用的另一家，引擎的那家停用也不影响", engineKey: "base", sess: &chat_entity.Session{ProviderKey: "mine"},
			providers: []*llm_provider_entity.LLMProvider{provider("base", disabled), provider("mine", nil)}},
		{name: "会话选的那家已停用", engineKey: "base", sess: &chat_entity.Session{ProviderKey: "mine"}, want: "供应商 mine 已停用",
			providers: []*llm_provider_entity.LLMProvider{provider("base", nil), provider("mine", disabled)}},
		{name: "会话选的那家不存在：agentred 会回退到引擎的那家", engineKey: "base", sess: &chat_entity.Session{ProviderKey: "gone"},
			providers: []*llm_provider_entity.LLMProvider{provider("base", nil)}},
		{name: "会话选的那家不存在，引擎的那家也停用", engineKey: "base", sess: &chat_entity.Session{ProviderKey: "gone"}, want: "供应商 base 已停用",
			providers: []*llm_provider_entity.LLMProvider{provider("base", disabled)}},
		{name: "会话选的那家不存在，引擎走 CLI 自身登录", engineKey: "", sess: &chat_entity.Session{ProviderKey: "gone"}},
		{name: "固定模型的供应商不存在：不回退", engineKey: "base", sess: &chat_entity.Session{ProviderKey: "gone", ModelKey: "mk"}, want: "找不到供应商 gone",
			providers: []*llm_provider_entity.LLMProvider{provider("base", nil)}},
		{name: "会话供应商也会用到引擎的路由", engineKey: "", routes: routes, sess: &chat_entity.Session{ProviderKey: "mine"}, want: "找不到供应商 route",
			providers: []*llm_provider_entity.LLMProvider{provider("mine", nil)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installPairedDevice(t, gomock.NewController(t), deviceID)
			registerProviders(t, tc.providers...)
			be := &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:           string(agent_backend_entity.TypeClaudeCode),
					LLMProviderKey: tc.engineKey,
					ModelRoutes:    tc.routes,
				},
				DeviceFingerprint: device,
			}
			base := &llm_provider_entity.LLMProvider{ProviderKey: "passed-through"}

			prov, notice, err := (&chatSvc{}).resolveSessionProvider(context.Background(), tc.sess, be, base)

			if tc.want == "" {
				require.NoError(t, err)
				assert.Same(t, base, prov, "远端这一轮用哪家由 agentred 自己解析")
				assert.Nil(t, notice, "回退提示由 agentred 回传")
				return
			}
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, tc.want, httpErr.Msg)
		})
	}
}

// 引擎没指定设备就在本机跑：只允许本机连的供应商要放行，不允许本机连的要拦下。
func TestResolveSessionProvider_GivenLocalTurn_ThenReachIsCheckedForThisComputer(t *testing.T) {
	for _, tc := range []struct {
		name, allowed, want string
	}{
		{name: "允许本机", allowed: "sha256:self"},
		{name: "只允许别的设备", allowed: "sha256:another-box", want: "本机供应商 连不到这台设备"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installPairedDevice(t, gomock.NewController(t), 97)
			base := &llm_provider_entity.LLMProvider{
				ProviderKey: "base", Name: "本机供应商", Type: string(llm_provider_entity.TypeAnthropic),
				Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
				ReachMode: llm_provider_entity.ReachDevices, ReachDevicesJSON: `["` + tc.allowed + `"]`,
			}
			registerProviders(t, base)
			be := &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:           string(agent_backend_entity.TypeClaudeCode),
					LLMProviderKey: "base",
				},
			}

			prov, _, err := (&chatSvc{}).resolveSessionProvider(context.Background(), &chat_entity.Session{}, be, base)

			if tc.want == "" {
				require.NoError(t, err)
				assert.Same(t, base, prov)
				return
			}
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, tc.want, httpErr.Msg)
		})
	}
}

// 读不到供应商时不知道它能不能用：这一轮不开跑，也不当成「不存在」去换一家。每个用例只让
// 那一次读取失败，后面的读取都正常，所以不能靠后面的检查碰巧拦下。
func TestResolveSessionProvider_GivenAProviderCannotBeRead_ThenTheTurnStops(t *testing.T) {
	const deviceID = int64(97)
	for _, tc := range []struct {
		name   string
		remote bool
		sess   *chat_entity.Session
		failed string
	}{
		{name: "本机：会话选的那家", sess: &chat_entity.Session{ProviderKey: "mine"}, failed: "mine"},
		{name: "本机：引擎的那家", sess: &chat_entity.Session{}, failed: "base"},
		{name: "远端：会话选的那家", remote: true, sess: &chat_entity.Session{ProviderKey: "mine"}, failed: "mine"},
		{name: "远端：引擎的那家", remote: true, sess: &chat_entity.Session{}, failed: "base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installPairedDevice(t, gomock.NewController(t), deviceID)
			usable := func(key string) *llm_provider_entity.LLMProvider {
				return &llm_provider_entity.LLMProvider{
					ProviderKey: key, Name: key, Type: string(llm_provider_entity.TypeAnthropic),
					Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE, ReachMode: llm_provider_entity.ReachAny,
				}
			}
			failed := false
			repo := mock_llm_provider_repo.NewMockLLMProviderRepo(gomock.NewController(t))
			repo.EXPECT().FindByKey(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, key string) (*llm_provider_entity.LLMProvider, error) {
					if key == tc.failed && !failed {
						failed = true
						return nil, errors.New("database is locked")
					}
					return usable(key), nil
				},
			).AnyTimes()
			prev := llm_provider_repo.LLMProvider()
			llm_provider_repo.RegisterLLMProvider(repo)
			t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prev) })
			be := &agent_backend_entity.AgentBackend{
				EngineProfile: agent_backend_entity.EngineProfile{
					Type:           string(agent_backend_entity.TypeClaudeCode),
					LLMProviderKey: "base",
				},
			}
			if tc.remote {
				be.DeviceFingerprint = testDeviceFingerprint(deviceID)
			}

			prov, notice, err := (&chatSvc{}).resolveSessionProvider(context.Background(), tc.sess, be, usable("base"))

			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.OperationFailed, httpErr.Code)
			assert.Nil(t, prov)
			assert.Nil(t, notice)
			assert.True(t, failed)
		})
	}
}

// 内置引擎没有 CLI 登录可退：没绑供应商在开跑前就拒绝，不能等跑起来才失败。
func TestValidateTurnBackend_GivenBuiltinWithoutAProvider_ThenTheTurnIsRefused(t *testing.T) {
	registerProviders(t)

	_, err := (&chatSvc{}).validateTurnBackend(context.Background(), &agent_backend_entity.AgentBackend{
		EngineProfile: agent_backend_entity.EngineProfile{
			Type: string(agent_backend_entity.TypeBuiltin),
		},
	})

	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.ChatAgentNotChattable, httpErr.Code)
}
