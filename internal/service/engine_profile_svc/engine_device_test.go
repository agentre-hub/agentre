package engine_profile_svc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_model_entity"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func setupSvcTest(t *testing.T) (
	context.Context,
	*mock_llm_provider_repo.MockLLMProviderRepo,
	*mockProber,
	*engineDeviceSvc,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	providerMock := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	prober := NewmockProber(ctrl)
	llm_provider_repo.RegisterLLMProvider(providerMock)

	svc := &engineDeviceSvc{
		now:    func() int64 { return 1234567890 },
		prober: prober,
		probes: map[string]context.CancelFunc{},
	}
	return context.Background(), providerMock, prober, svc
}

func activeProvider(key string) *llm_provider_entity.LLMProvider {
	return &llm_provider_entity.LLMProvider{
		ProviderKey:     key,
		Type:            string(llm_provider_entity.TypeAnthropic),
		Name:            "Production",
		DefaultModelKey: "model-key-" + key,
		Enabled:         llm_provider_entity.EnabledOn,
		Status:          consts.ACTIVE,
	}
}

func activeProviderWithType(key string, typ llm_provider_entity.ProviderType) *llm_provider_entity.LLMProvider {
	p := activeProvider(key)
	p.Type = string(typ)
	return p
}

// activeDefaultModel 返回 provider 的启用默认模型记录（ModelID 与既有展示断言一致）。
func activeDefaultModel(providerKey string) *llm_provider_model_entity.LLMProviderModel {
	return defaultModelWithState(providerKey, "claude-sonnet-4-6", llm_provider_model_entity.EnabledOn)
}

// defaultModelWithState 构造一条属于 provider 的默认模型记录；enabled 由调用方决定，
// 用于覆盖“默认模型已停用 → 不可解析”的边界。
func defaultModelWithState(providerKey, modelID string, enabled int) *llm_provider_model_entity.LLMProviderModel {
	return &llm_provider_model_entity.LLMProviderModel{
		ModelKey: "model-key-" + providerKey,
		ModelID:  modelID,
		Enabled:  enabled,
		Status:   consts.ACTIVE,
	}
}

// expectDefaultModelResolution 注册 provider 默认模型解析的 FindModelByKey 期望，
// times 反映该路径上会解析的次数（如 piagent 校验 + 展示各一次）。
func expectDefaultModelResolution(providerMock *mock_llm_provider_repo.MockLLMProviderRepo, providerKey string, times int) {
	providerMock.EXPECT().FindModelByKey(gomock.Any(), "model-key-"+providerKey).
		Return(activeDefaultModel(providerKey), nil).Times(times)
}

type fakeBackendGateway struct {
	status httpgateway.GatewayStatus
	url    string
	token  string
}

func (f *fakeBackendGateway) IssueToken(context.Context, *engine_profile_entity.Backend, time.Duration) (string, error) {
	if f.token != "" {
		return f.token, nil
	}
	return "test-token", nil
}

func (f *fakeBackendGateway) RevokeToken(string) {}

func (f *fakeBackendGateway) URL() string {
	if f.url != "" {
		return f.url
	}
	return "http://127.0.0.1:60080"
}

func (f *fakeBackendGateway) Status() httpgateway.GatewayStatus { return f.status }

// builtinDraft 是编辑框里一份绑定了 key-1 供应商的 builtin 草稿（测试只测草稿）。
func builtinDraft() *TestEngineProfileRequest {
	return &TestEngineProfileRequest{Type: string(engine_profile_entity.TypeBuiltin), Name: "默认助手", LLMProviderKey: "key-1"}
}

func withRequestID(req *TestEngineProfileRequest, id string) *TestEngineProfileRequest {
	req.RequestID = id
	return req
}

func TestTestEngineProfile_HappyPath(t *testing.T) {
	convey.Convey("Test a builtin draft (prober returns pong)", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)

		providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
		proberMock.EXPECT().
			Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
			Return("pong", nil)

		res, err := svc.Test(ctx, builtinDraft())

		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.True(t, res.OK)
		assert.Equal(t, "pong", res.Message)
		assert.GreaterOrEqual(t, res.LatencyMs, int64(0))
	})

	convey.Convey("Codex 关联 provider 测试时把 gateway token 与真实模型传给 prober", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)
		svc.gateway = &fakeBackendGateway{
			status: httpgateway.GatewayStatus{State: "running"},
			url:    "http://127.0.0.1:60080",
			token:  "tok-codex",
		}
		provider := activeProviderWithType("key-2", llm_provider_entity.TypeOpenAIResponse)
		providerMock.EXPECT().FindByKey(gomock.Any(), "key-2").Return(provider, nil)
		// deps.Model 应取 provider 当前默认模型的 ModelID，而非旧单模型字段。
		providerMock.EXPECT().FindModelByKey(gomock.Any(), "model-key-key-2").
			Return(defaultModelWithState("key-2", "gpt-5-codex", llm_provider_model_entity.EnabledOn), nil)

		var gotDeps ProbeDeps
		proberMock.EXPECT().
			Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ *engine_profile_entity.Backend, deps ProbeDeps) (string, error) {
				gotDeps = deps
				return "pong", nil
			})

		res, err := svc.Test(ctx, &TestEngineProfileRequest{
			Type:           string(engine_profile_entity.TypeCodex),
			Name:           "codex",
			LLMProviderKey: "key-2",
		})

		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.True(t, res.OK)
		assert.Equal(t, "tok-codex", gotDeps.Token)
		assert.Equal(t, "http://127.0.0.1:60080", gotDeps.GatewayURL)
		assert.Equal(t, "gpt-5-codex", gotDeps.Model)
	})
}

// TestTestEngineProfile_SelfFingerprintRunsLocalProbe 草稿指定的设备是本机指纹时，测试按钮
// 必须把它当本地档跑本地 prober，而不是误报「远端设备不存在」（本机指纹永远不是配对
// agentred 行）。
func TestTestEngineProfile_SelfFingerprintRunsLocalProbe(t *testing.T) {
	convey.Convey("给定指向本机指纹的 claudecode 草稿, Test 走本地 prober", t, func() {
		ctx, _, proberMock, svc := setupSvcTest(t)

		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
		rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
		rds.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
		prevSvc := remote_device_svc.Default()
		remote_device_svc.SetDefault(rds)
		t.Cleanup(func() { remote_device_svc.SetDefault(prevSvc) })

		proberMock.EXPECT().
			Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
			Return("pong", nil)

		res, err := svc.Test(ctx, &TestEngineProfileRequest{
			Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude", DeviceID: "sha256:self",
		})
		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.True(t, res.OK)
		assert.Equal(t, "pong", res.Message)
	})
}

func TestTestEngineProfile_NoProvider(t *testing.T) {
	convey.Convey("claudecode/codex 不关联供应商时跳过 gateway，调 prober 走 CLI 自身登录", t, func() {
		convey.Convey("claudecode draft 无 provider → 不签 token，prober 收到空 deps", func() {
			ctx, _, proberMock, svc := setupSvcTest(t)
			// gateway 保持 nil；流程不再因此 soft fail。
			var gotDeps ProbeDeps
			proberMock.EXPECT().
				Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
				DoAndReturn(func(_ context.Context, b *engine_profile_entity.Backend, deps ProbeDeps) (string, error) {
					gotDeps = deps
					assert.Equal(t, "", b.LLMProviderKey)
					return "pong", nil
				})

			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeClaudeCode),
				Name:           "claude",
				LLMProviderKey: "",
			})
			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.True(t, res.OK)
			assert.Equal(t, "", gotDeps.Token)
			assert.Equal(t, "", gotDeps.GatewayURL)
		})

		convey.Convey("codex draft 无 provider → 同样跳过 gateway", func() {
			ctx, _, proberMock, svc := setupSvcTest(t)
			proberMock.EXPECT().
				Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
				Return("pong", nil)

			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeCodex),
				Name:           "codex",
				LLMProviderKey: "",
			})
			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.True(t, res.OK)
		})
	})
}

func TestTestEngineProfile_PiAgentBoundUsesGateway(t *testing.T) {
	convey.Convey("piagent 绑 provider 且 gateway 在跑 → 签临时 token 交给 prober，真实 key 不下发给 Pi", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)
		svc.gateway = &fakeBackendGateway{
			status: httpgateway.GatewayStatus{State: "running"},
			url:    "http://127.0.0.1:60080",
			token:  "tok-pi",
		}
		providerMock.EXPECT().FindByKey(gomock.Any(), "key-pi").Return(activeProvider("key-pi"), nil).AnyTimes()
		// piagent 绑定时必须能解析出启用默认模型，否则校验直接拒绝。
		expectDefaultModelResolution(providerMock, "key-pi", 2)
		var gotDeps ProbeDeps
		proberMock.EXPECT().
			Run(gomock.Any(), gomock.AssignableToTypeOf(&engine_profile_entity.Backend{}), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ *engine_profile_entity.Backend, deps ProbeDeps) (string, error) {
				gotDeps = deps
				return "pong", nil
			})

		res, err := svc.Test(ctx, &TestEngineProfileRequest{
			Type:           string(engine_profile_entity.TypePiAgent),
			Name:           "pi",
			LLMProviderKey: "key-pi",
		})

		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.True(t, res.OK)
		assert.Equal(t, "tok-pi", gotDeps.Token)
		assert.Equal(t, "http://127.0.0.1:60080", gotDeps.GatewayURL)
	})

	convey.Convey("piagent 绑 provider 且 gateway 未注入 → soft failure，不调 prober（没有网关就没有可用凭据）", t, func() {
		ctx, providerMock, _, svc := setupSvcTest(t)
		providerMock.EXPECT().FindByKey(gomock.Any(), "key-pi").Return(activeProvider("key-pi"), nil)
		expectDefaultModelResolution(providerMock, "key-pi", 1)

		res, err := svc.Test(ctx, &TestEngineProfileRequest{
			Type:           string(engine_profile_entity.TypePiAgent),
			Name:           "pi",
			LLMProviderKey: "key-pi",
		})

		assert.NoError(t, err)
		assert.NotNil(t, res)
		assert.False(t, res.OK)
	})
}

func TestTestEngineProfile_Validation(t *testing.T) {
	convey.Convey("Test backend validation failures", t, func() {
		ctx, providerMock, _, svc := setupSvcTest(t)

		convey.Convey("draft 缺 llm_provider_key → entity.Check 失败", func() {
			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeBuiltin),
				Name:           "draft",
				LLMProviderKey: "",
			})
			assert.Error(t, err)
			assert.Nil(t, res)
		})

		convey.Convey("draft 非 builtin 且 gateway 未注入 → soft failure", func() {
			providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeClaudeCode),
				Name:           "claude",
				LLMProviderKey: "key-1",
			})
			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.False(t, res.OK)
		})

		convey.Convey("provider 不存在 → EngineProfileLLMProviderNotFound", func() {
			providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(nil, nil)
			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeBuiltin),
				Name:           "x",
				LLMProviderKey: "key-1",
			})
			assert.Error(t, err)
			assert.Nil(t, res)
		})

		convey.Convey("provider 非 active → EngineProfileLLMProviderInactive", func() {
			inactive := activeProvider("key-1")
			inactive.Status = consts.DELETE
			providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(inactive, nil)
			res, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeBuiltin),
				Name:           "x",
				LLMProviderKey: "key-1",
			})
			assert.Error(t, err)
			assert.Nil(t, res)
		})
	})
}

func TestTestEngineProfile_ProberFailures(t *testing.T) {
	convey.Convey("Test backend prober errors → OK:false soft response", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)

		convey.Convey("prober 超时 → 测试超时文案", func() {
			providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
			proberMock.EXPECT().
				Run(gomock.Any(), gomock.Any(), gomock.Any()).
				Return("", context.DeadlineExceeded)

			res, err := svc.Test(ctx, builtinDraft())
			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.False(t, res.OK)
			assert.Equal(t, "测试超时（30s）", res.Message)
		})

		convey.Convey("prober 普通 error → 透传 err.Error()", func() {
			providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
			proberMock.EXPECT().
				Run(gomock.Any(), gomock.Any(), gomock.Any()).
				Return("", errors.New("401 unauthorized"))

			res, err := svc.Test(ctx, builtinDraft())
			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.False(t, res.OK)
			assert.Contains(t, res.Message, "401 unauthorized")
		})
	})
}

// proberSpy 让 dispatch 测试可以观察「哪个 BackendType 的 prober 实际被命中」。
// 用普通 struct 而不是 gomock 是因为我们要走真正的 proberRegistry 派发路径，
// 而不是在 svc 上注入 mock prober 把 proberFor 短路掉。
type proberSpy struct {
	typ   engine_profile_entity.BackendType
	seen  *engine_profile_entity.BackendType
	reply string
}

func (s proberSpy) Run(_ context.Context, _ *engine_profile_entity.Backend, _ ProbeDeps) (string, error) {
	*s.seen = s.typ
	return s.reply, nil
}

// withProberRegistry 临时替换包级 proberRegistry，t.Cleanup 时复位。
// 让单测能精确观察 Test() 对 BackendType → Prober 的派发选择。
func withProberRegistry(t *testing.T, reg map[engine_profile_entity.BackendType]Prober) {
	t.Helper()
	orig := proberRegistry
	proberRegistry = reg
	t.Cleanup(func() { proberRegistry = orig })
}

// spyAllTypes 构造一个把三种 BackendType 都映射到 proberSpy 的 registry，
// 测试通过 seen 指针读出实际命中的 type。
func spyAllTypes(seen *engine_profile_entity.BackendType) map[engine_profile_entity.BackendType]Prober {
	return map[engine_profile_entity.BackendType]Prober{
		engine_profile_entity.TypeBuiltin:    proberSpy{typ: engine_profile_entity.TypeBuiltin, seen: seen, reply: "pong"},
		engine_profile_entity.TypeClaudeCode: proberSpy{typ: engine_profile_entity.TypeClaudeCode, seen: seen, reply: "pong"},
		engine_profile_entity.TypeCodex:      proberSpy{typ: engine_profile_entity.TypeCodex, seen: seen, reply: "pong"},
		engine_profile_entity.TypePiAgent:    proberSpy{typ: engine_profile_entity.TypePiAgent, seen: seen, reply: "pong"},
	}
}

// registerPermissiveProviderRepo 给 dispatch 测试装一个「FindByKey 永远返回 nil」的 mock，
// 防止万一旧的 bug 把执行流送到 builtinProber.Run（它会自己调 llm_provider_repo.FindByKey）
// 时把测试炸成 panic，让红色断言能干净地落到 dispatch 期望本身上。
func registerPermissiveProviderRepo(t *testing.T) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	m := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	m.EXPECT().FindByKey(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	llm_provider_repo.RegisterLLMProvider(m)
}

func TestTestEngineProfile_DispatchByBackendType(t *testing.T) {
	// 验证 production 单例的派发契约：当 svc.prober 没被注入 mock 时，
	// Test() 应按 entity.Type 走 proberFor 查找；之前默认单例硬编码
	// prober: builtinProber{} 会让 claudecode / codex 全部错误地走 in-process
	// builtinProber，导致用户点「测试连接」既不会拉 CLI 子进程也不会经 gateway。
	convey.Convey("production 单例按 BackendType 派发 prober", t, func() {
		convey.Convey("type=claudecode 走注册表中的 claudecode prober，而不是 builtinProber", func() {
			registerPermissiveProviderRepo(t)
			var seen engine_profile_entity.BackendType
			withProberRegistry(t, spyAllTypes(&seen))

			ctx := context.Background()
			res, err := defaultEngineDevice.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeClaudeCode),
				Name:           "cli",
				LLMProviderKey: "",
			})

			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.True(t, res.OK, "派发到 spy 后应返回 OK；如果 OK=false，说明 builtinProber 抢走了执行")
			assert.Equal(t, engine_profile_entity.TypeClaudeCode, seen,
				"production 单例必须按 BackendType 走 proberFor 派发；若仍走 builtinProber，CLI 后端就不会真的拉子进程")
		})

		convey.Convey("type=codex 走注册表中的 codex prober", func() {
			registerPermissiveProviderRepo(t)
			var seen engine_profile_entity.BackendType
			withProberRegistry(t, spyAllTypes(&seen))

			ctx := context.Background()
			res, err := defaultEngineDevice.Test(ctx, &TestEngineProfileRequest{
				Type:           string(engine_profile_entity.TypeCodex),
				Name:           "cli",
				LLMProviderKey: "",
			})

			assert.NoError(t, err)
			assert.NotNil(t, res)
			assert.True(t, res.OK)
			assert.Equal(t, engine_profile_entity.TypeCodex, seen)
		})
	})
}

func TestTestEngineProfile_Cancel(t *testing.T) {
	convey.Convey("Test 阻塞期间 CancelTest → 返回「已取消」", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)
		providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)

		// prober 模拟"长任务"：等 ctx 被 cancel 后返回 ctx.Err()。
		started := make(chan struct{})
		proberMock.EXPECT().
			Run(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(probeCtx context.Context, _ *engine_profile_entity.Backend, _ ProbeDeps) (string, error) {
				close(started)
				<-probeCtx.Done()
				return "", probeCtx.Err()
			})

		// 启动 Test，挂起在 prober.Run。
		resCh := make(chan *TestEngineProfileResponse, 1)
		go func() {
			res, _ := svc.Test(ctx, withRequestID(builtinDraft(), "req-abc"))
			resCh <- res
		}()
		<-started

		cancelResp, err := svc.CancelTest(ctx, &CancelTestEngineProfileRequest{RequestID: "req-abc"})
		assert.NoError(t, err)
		assert.True(t, cancelResp.Canceled, "正在跑的请求应被命中")

		select {
		case res := <-resCh:
			assert.NotNil(t, res)
			assert.False(t, res.OK)
			assert.Equal(t, "已取消", res.Message)
		case <-time.After(2 * time.Second):
			t.Fatal("Test 没在 cancel 后及时返回")
		}
	})

	convey.Convey("CancelTest 未知 ID → Canceled=false 不报错", t, func() {
		ctx, _, _, svc := setupSvcTest(t)
		resp, err := svc.CancelTest(ctx, &CancelTestEngineProfileRequest{RequestID: "missing"})
		assert.NoError(t, err)
		assert.False(t, resp.Canceled)
	})

	convey.Convey("CancelTest 空 ID → Canceled=false 不报错（前端竞态防御）", t, func() {
		ctx, _, _, svc := setupSvcTest(t)
		resp, err := svc.CancelTest(ctx, &CancelTestEngineProfileRequest{RequestID: ""})
		assert.NoError(t, err)
		assert.False(t, resp.Canceled)
	})

	convey.Convey("Test 正常返回后 probes 表清空（不泄漏 cancel）", t, func() {
		ctx, providerMock, proberMock, svc := setupSvcTest(t)
		providerMock.EXPECT().FindByKey(gomock.Any(), "key-1").Return(activeProvider("key-1"), nil)
		proberMock.EXPECT().
			Run(gomock.Any(), gomock.Any(), gomock.Any()).
			Return("pong", nil)

		_, err := svc.Test(ctx, withRequestID(builtinDraft(), "req-clean"))
		assert.NoError(t, err)
		svc.probesMu.Lock()
		_, stillThere := svc.probes["req-clean"]
		svc.probesMu.Unlock()
		assert.False(t, stillThere, "probe 完成后应从注册表删除")
	})
}

// setupSvcTestWithRemoteDevice wraps setupSvcTest and additionally injects
// a mock RemoteDeviceSvc as the global default. The cleanup of the existing
// gomock ctrl restores the parent.
func setupSvcTestWithRemoteDevice(t *testing.T) (
	context.Context,
	*mock_llm_provider_repo.MockLLMProviderRepo,
	*mock_remote_device_svc.MockRemoteDeviceSvc,
	*mockProber,
	*engineDeviceSvc,
) {
	t.Helper()
	ctx, providerMock, prober, svc := setupSvcTest(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	rd := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	previous := remote_device_svc.Default()
	remote_device_svc.SetDefault(rd)
	t.Cleanup(func() { remote_device_svc.SetDefault(previous) })
	return ctx, providerMock, rd, prober, svc
}

func TestTestEngineProfile_GivenCanonicalFingerprint_ResolvesPairedRowForRemoteProbe(t *testing.T) {
	ctx, _, rd, _, svc := setupSvcTestWithRemoteDevice(t)
	fake := &fakeRemoteCLI{probeResp: &handlers.CLIProbeResult{Text: "pong"}}
	svc.remoteCLI = fake
	rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{{ID: 7, DaemonFingerprint: "sha256:desktop-a"}}, nil)

	resp, err := svc.Test(ctx, &TestEngineProfileRequest{Type: "claudecode", Name: "desktop", DeviceID: "sha256:desktop-a"})
	require.NoError(t, err)
	assert.True(t, resp.OK)
	assert.Equal(t, 1, fake.probeCalls)
}

func TestResolveCLIPath_GivenCanonicalFingerprint_UsesLocalPairedRowAtDispatch(t *testing.T) {
	ctx, _, rd, _, svc := setupSvcTestWithRemoteDevice(t)
	fake := &fakeRemoteCLI{resolveResp: &ResolveCLIPathResponse{Path: "/remote/bin/claude", Found: true}}
	svc.remoteCLI = fake
	rd.EXPECT().List(ctx).Return([]*remote_device_svc.DeviceView{
		{ID: 7, DaemonFingerprint: "sha256:desktop-a"},
	}, nil)

	resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: "sha256:desktop-a"})
	require.NoError(t, err)
	assert.True(t, resp.Found)
	assert.Equal(t, int64(7), fake.resolveDeviceID)
}

// 规格「引擎配置」:「测试连接」在一台能运行它的设备上执行:桌面端优先本机,本机不能运行时
// 用派发规则选出的第一台。草稿没说在哪台设备上试时,按测试设备挑选口的结果路由。
func TestTestEngineProfile_GivenNoDevice_ThenRunsOnThePickedTestDevice(t *testing.T) {
	convey.Convey("测试连接在哪台设备上跑", t, func() {
		ctx, _, proberMock, svc := setupSvcTest(t)
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
		rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
		rds.EXPECT().List(gomock.Any()).Return(nil, nil).AnyTimes()
		prevSvc := remote_device_svc.Default()
		remote_device_svc.SetDefault(rds)
		t.Cleanup(func() { remote_device_svc.SetDefault(prevSvc) })

		var asked []string
		convey.Convey("Given 挑出的是另一台设备 Then 不在本机测,而是去那台设备(这里没配对,报远端设备不存在)", func() {
			svc.testDevice = func(_ context.Context, p *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
				asked = append(asked, p.Type)
				return "sha256:box", nil
			}
			res, err := svc.Test(ctx, &TestEngineProfileRequest{Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude"})
			assert.NoError(t, err)
			assert.False(t, res.OK)
			assert.Equal(t, []string{"claudecode"}, asked)
		})

		convey.Convey("Given 草稿配了模型分级路由 Then 挑设备时一并带上,路由用到的供应商才查得到", func() {
			var routes string
			svc.testDevice = func(_ context.Context, p *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
				routes = p.ModelRoutes
				return "", nil
			}
			proberMock.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil)
			_, err := svc.Test(ctx, &TestEngineProfileRequest{
				Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude",
				ModelRoutes: map[string]RouteTarget{"HAIKU": {ProviderKey: "pk-haiku"}},
			})
			assert.NoError(t, err)
			assert.Contains(t, routes, "pk-haiku")
		})

		convey.Convey("Given 挑出的是本机 Then 本机 prober 跑", func() {
			svc.testDevice = func(context.Context, *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
				return "", nil
			}
			proberMock.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil)
			res, err := svc.Test(ctx, &TestEngineProfileRequest{Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude"})
			assert.NoError(t, err)
			assert.True(t, res.OK)
		})

		convey.Convey("Given 草稿点名了设备 Then 不再挑", func() {
			svc.testDevice = func(context.Context, *engine_profile_entity.EngineProfile) (devicefp.Carrier, error) {
				t.Fatal("picker must not be consulted when the draft names a device")
				return "", nil
			}
			proberMock.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil)
			res, err := svc.Test(ctx, &TestEngineProfileRequest{Type: string(engine_profile_entity.TypeClaudeCode), Name: "claude", DeviceID: "sha256:self"})
			assert.NoError(t, err)
			assert.True(t, res.OK)
		})
	})
}
