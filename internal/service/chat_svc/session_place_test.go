package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住「会话落在哪台机器、在那里的工作目录、能不能对话」这几个判定（session_place.go）：
// 它们与执行目标域一起从 exec_target_svc 搬进 chat_svc，规则本身不变。

// ── 工作目录 ────────────────────────────────────────────────────────────────

func swapCwdResolver(t *testing.T, fn CwdResolver) {
	t.Helper()
	prev := CurrentCwdResolver()
	RegisterCwdResolver(fn)
	t.Cleanup(func() { RegisterCwdResolver(prev) })
}

func installProjectLocations(t *testing.T) *mock_project_location_repo.MockProjectLocationRepo {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	prev := project_location_repo.ProjectLocation()
	project_location_repo.RegisterProjectLocation(repo)
	t.Cleanup(func() { project_location_repo.RegisterProjectLocation(prev) })
	return repo
}

// Given 本机会话（含 nil 视图），Then 工作目录交给注入的 CwdResolver。
func TestResolveSessionCwd_GivenLocalOrNilBackend_ThenUsesCwdResolver(t *testing.T) {
	swapCwdResolver(t, func(context.Context, *chat_entity.Session) (string, error) { return "/Users/me/proj", nil })
	sess := &chat_entity.Session{ID: 1, ProjectID: 10, AgentID: 7}

	cwd, err := resolveSessionCwd(context.Background(), sess, &agent_backend_entity.AgentBackend{})
	require.NoError(t, err)
	assert.Equal(t, "/Users/me/proj", cwd)

	cwd, err = resolveSessionCwd(context.Background(), sess, nil)
	require.NoError(t, err)
	assert.Equal(t, "/Users/me/proj", cwd)
}

// Given 落在远端设备上的项目会话，Then 工作目录是那台设备上登记的项目路径；没登记时报
// ProjectLocationMissing。
func TestResolveSessionCwd_GivenRemoteProjectSession_ThenUsesThatDevicesProjectLocation(t *testing.T) {
	repo := installProjectLocations(t)
	remote := &agent_backend_entity.AgentBackend{DeviceFingerprint: testDeviceFingerprint(7)}
	repo.EXPECT().FindByProjectAndFingerprint(gomock.Any(), int64(10), testDeviceFingerprint(7)).Return(
		&project_location_entity.ProjectLocation{ID: 42, ProjectID: 10, DeviceID: string(testDeviceFingerprint(7)), Path: "/home/me/proj"}, nil)

	cwd, err := resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 1, ProjectID: 10}, remote)
	require.NoError(t, err)
	assert.Equal(t, "/home/me/proj", cwd)

	repo.EXPECT().FindByProjectAndFingerprint(gomock.Any(), int64(11), testDeviceFingerprint(7)).Return(nil, gorm.ErrRecordNotFound)
	_, err = resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 2, ProjectID: 11}, remote)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.ProjectLocationMissing, httpErr.Code)
}

// Given 远端的自由会话（ProjectID=0），Then 交回空串、把兜底交给远端 runtime，不查项目路径
// （mock 没有期望，查了就红）。
func TestResolveSessionCwd_GivenRemoteFreeSession_ThenEmptyWithoutLookup(t *testing.T) {
	installProjectLocations(t)
	cwd, err := resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 1, AgentID: 7},
		&agent_backend_entity.AgentBackend{DeviceFingerprint: testDeviceFingerprint(7)})
	require.NoError(t, err)
	assert.Empty(t, cwd)
}

// Given 本机未配置项目路径，Then CwdResolver 的确定错误原样透出，不折叠成别的「没有 cwd」。
func TestResolveSessionCwd_GivenLocalPathMissing_ThenPropagatesThatError(t *testing.T) {
	swapCwdResolver(t, func(ctx context.Context, _ *chat_entity.Session) (string, error) {
		return "", i18n.NewError(ctx, code.ProjectLocalPathMissing)
	})
	cwd, err := resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 1, ProjectID: 10}, nil)
	assert.Empty(t, cwd)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.ProjectLocalPathMissing, httpErr.Code)
}

// Given 会话行上存着工作目录（导入的磁盘转录记下的 cwd），Then 本机与远端两条路都先认这一列。
func TestResolveSessionCwd_GivenStoredCwd_ThenPrefersItOnBothPaths(t *testing.T) {
	swapCwdResolver(t, func(context.Context, *chat_entity.Session) (string, error) { return "/from/resolver", nil })

	cwd, err := resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 1, Cwd: "/disk/transcript/cwd"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "/disk/transcript/cwd", cwd)

	cwd, err = resolveSessionCwd(context.Background(), &chat_entity.Session{ID: 2, Cwd: "/box/repo"},
		&agent_backend_entity.AgentBackend{DeviceFingerprint: testDeviceFingerprint(4)})
	require.NoError(t, err)
	assert.Equal(t, "/box/repo", cwd)
}

// 三种「没有 cwd」映射到彼此可区分的取值，未归类的落空串。
func TestCwdUnavailableReasonFor(t *testing.T) {
	ctx := context.Background()
	assert.Equal(t, "local-path-missing", cwdUnavailableReasonFor(i18n.NewError(ctx, code.ProjectLocalPathMissing)))
	assert.Equal(t, "location-missing", cwdUnavailableReasonFor(i18n.NewError(ctx, code.ProjectLocationMissing)))
	assert.Equal(t, "", cwdUnavailableReasonFor(i18n.NewError(ctx, code.WorkspaceFsNoCwd)))
	assert.Equal(t, "", cwdUnavailableReasonFor(errors.New("unrelated failure")))
	assert.Equal(t, "", cwdUnavailableReasonFor(nil))
}

// ── 能不能对话 ──────────────────────────────────────────────────────────────

// acp 跑的是本机 / 远端 agentred 上的 CLI 子进程，自带凭证：不查供应商、不要网关。
func TestBlockReasonForBackend_GivenACP_ThenChattableLocalAndRemote(t *testing.T) {
	installPairedDevice(t, gomock.NewController(t), 98)
	ctx := context.Background()
	inactive := &llm_provider_entity.LLMProvider{ProviderKey: "pk", Status: 2}

	ok, reason, hint := blockReasonForBackend(ctx, &agent_backend_entity.AgentBackend{Type: string(agent_backend_entity.TypeACP)}, inactive, false)
	assert.True(t, ok)
	assert.Empty(t, reason)
	assert.Empty(t, hint)

	ok, reason, _ = blockReasonForBackend(ctx, &agent_backend_entity.AgentBackend{
		Type: string(agent_backend_entity.TypeACP), DeviceFingerprint: testDeviceFingerprint(98),
	}, nil, false)
	assert.True(t, ok, "acp 可派发给 agentred")
	assert.Empty(t, reason)
}

// antigravity 与 claudecode/codex 同档（经网关取 LLM），但必须绑 gemini 供应商。
func TestBlockReasonForBackend_GivenAntigravity(t *testing.T) {
	installPairedDevice(t, gomock.NewController(t), 97)
	ctx := context.Background()
	gemini := &llm_provider_entity.LLMProvider{ID: 1, ProviderKey: "gem", Type: string(llm_provider_entity.TypeGemini), Status: 1}
	be := func(remote bool) *agent_backend_entity.AgentBackend {
		b := &agent_backend_entity.AgentBackend{Type: string(agent_backend_entity.TypeAntigravity), LLMProviderKey: "gem"}
		if remote {
			b.DeviceFingerprint = testDeviceFingerprint(97)
		}
		return b
	}

	ok, reason, _ := blockReasonForBackend(ctx, be(false), gemini, true)
	assert.True(t, ok, "本机 + 网关在跑")
	assert.Empty(t, reason)

	ok, reason, _ = blockReasonForBackend(ctx, be(false), gemini, false)
	assert.False(t, ok)
	assert.Equal(t, BlockReasonGatewayNotRunning, reason)

	ok, reason, _ = blockReasonForBackend(ctx, be(true), gemini, false)
	assert.True(t, ok, "远端不要本机网关")
	assert.Empty(t, reason)

	_, reason, _ = blockReasonForBackend(ctx, be(false), nil, true)
	assert.Equal(t, BlockReasonBackendRequiresProvider, reason, "找不到供应商")

	unbound := be(false)
	unbound.LLMProviderKey = ""
	_, reason, _ = blockReasonForBackend(ctx, unbound, nil, true)
	assert.Equal(t, BlockReasonBackendRequiresProvider, reason, "不绑供应商不能退回 CLI 自身登录")

	anthropic := &llm_provider_entity.LLMProvider{ID: 2, ProviderKey: "gem", Type: string(llm_provider_entity.TypeAnthropic), Status: 1}
	_, reason, _ = blockReasonForBackend(ctx, be(false), anthropic, true)
	assert.Equal(t, BlockReasonBackendRequiresProvider, reason, "非 gemini 供应商是类型不匹配")
}

// hermes 只在本机工作：本机不看供应商与网关；远端明确拒绝，给 hermes 自己的、走语言包的文案。
func TestBlockReasonForBackend_GivenHermes(t *testing.T) {
	installPairedDevice(t, gomock.NewController(t), 88)
	ctx := context.Background()
	inactive := &llm_provider_entity.LLMProvider{ProviderKey: "pk", Status: 2}

	ok, reason, hint := blockReasonForBackend(ctx, &agent_backend_entity.AgentBackend{Type: string(agent_backend_entity.TypeHermes)}, inactive, false)
	assert.True(t, ok)
	assert.Empty(t, reason)
	assert.Empty(t, hint)

	remote := &agent_backend_entity.AgentBackend{Type: string(agent_backend_entity.TypeHermes), DeviceFingerprint: testDeviceFingerprint(88)}
	zhCtx, enCtx := i18n.WithLanguage(ctx, "zh-cn"), i18n.WithLanguage(ctx, "en")
	ok, reason, zhHint := blockReasonForBackend(zhCtx, remote, nil, false)
	require.False(t, ok)
	assert.Equal(t, BlockReasonRemoteHermesUnavailable, reason)
	assert.Equal(t, i18n.T(zhCtx, code.ChatBackendHintRemoteHermes), zhHint)
	assert.NotEqual(t, i18n.T(zhCtx, code.ChatBackendHintRemoteOpenClaw), zhHint, "不能复用 openclaw 的文案")
	_, _, enHint := blockReasonForBackend(enCtx, remote, nil, false)
	assert.Equal(t, i18n.T(enCtx, code.ChatBackendHintRemoteHermes), enHint)
	assert.NotEqual(t, zhHint, enHint)
}

// Given 一台局域网配对、没登录账号、自己也没加过供应商的 agentred（心跳报来的供应商清单
// 是空的,不是 nil),When 一个绑了本机供应商的 CLI 引擎配置要派到它上面,Then 既能对话、
// 也能开这一轮:直连派发时桌面端随这一轮附带本机这份供应商的租约,agentred 用它跑;
// 真缺凭据时由 agentred 如实报(租约不可用 / 供应商缺失),桌面端不按清单预先拦下。
func TestRemoteTurn_GivenAPairedAgentredWithNoProvidersOfItsOwn_ThenTheDesktopLeaseCarriesTheTurn(t *testing.T) {
	ctrl := gomock.NewController(t)
	view := &remote_device_svc.DeviceView{ID: 97, DaemonFingerprint: testDeviceFingerprint(97), Online: true}
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	rds.EXPECT().List(gomock.Any()).Return([]*remote_device_svc.DeviceView{view}, nil).AnyTimes()
	rds.EXPECT().Get(gomock.Any(), int64(97)).Return(view, nil).AnyTimes()
	rds.EXPECT().ListDeviceProviders(gomock.Any()).Return([]remote_device_svc.ProviderSummary{}).AnyTimes()
	prev := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	t.Cleanup(func() { remote_device_svc.SetDefault(prev) })

	prov := &llm_provider_entity.LLMProvider{
		ID: 3, ProviderKey: "pk-desk", Type: string(llm_provider_entity.TypeAnthropic),
		Enabled: llm_provider_entity.EnabledOn, Status: consts.ACTIVE,
	}
	providers := mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl)
	providers.EXPECT().FindByKey(gomock.Any(), "pk-desk").Return(prov, nil).AnyTimes()
	prevProviders := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(providers)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prevProviders) })

	be := &agent_backend_entity.AgentBackend{
		Type: string(agent_backend_entity.TypeClaudeCode), LLMProviderKey: "pk-desk",
		DeviceFingerprint: testDeviceFingerprint(97),
	}
	ctx := context.Background()

	ok, reason, _ := blockReasonForBackend(ctx, be, prov, false)
	assert.True(t, ok, "成员列表不该把它标成不能对话")
	assert.Empty(t, reason)

	_, err := (&chatSvc{}).validateTurnBackend(ctx, be)
	assert.NoError(t, err, "开这一轮不该被按心跳清单拦下")
}
