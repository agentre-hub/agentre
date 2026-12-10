package sessionengine_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo/mock_llm_provider_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type repos struct {
	profiles  *mock_engine_profile_repo.MockEngineProfileRepo
	providers *mock_llm_provider_repo.MockLLMProviderRepo
}

func setup(t *testing.T) repos {
	t.Helper()
	ctrl := gomock.NewController(t)
	r := repos{
		profiles:  mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl),
		providers: mock_llm_provider_repo.NewMockLLMProviderRepo(ctrl),
	}
	prevProfiles := engine_profile_repo.EngineProfile()
	engine_profile_repo.RegisterEngineProfile(r.profiles)
	t.Cleanup(func() { engine_profile_repo.RegisterEngineProfile(prevProfiles) })
	prevProviders := llm_provider_repo.LLMProvider()
	llm_provider_repo.RegisterLLMProvider(r.providers)
	t.Cleanup(func() { llm_provider_repo.RegisterLLMProvider(prevProviders) })
	sessionengine.RegisterEffective(nil)
	sessionengine.RegisterEffectiveBatch(nil)
	t.Cleanup(func() {
		sessionengine.RegisterEffective(nil)
		sessionengine.RegisterEffectiveBatch(nil)
	})
	return r
}

const deviceD = devicefp.Carrier("sha256:device-d")

// codexProfile 迁移时由「backend X」所在组落成的那份配置：模型、力度、权限都原样带过来。
func codexProfile(status int) *engine_profile_entity.EngineProfile {
	return &engine_profile_entity.EngineProfile{
		ID: 31, Type: string(engine_profile_entity.TypeCodex), Name: "Codex",
		LLMProviderKey: "prov-x", LLMModelKey: "model-x", ReasoningEffort: "high",
		Sandbox: "workspace-write", Approval: "on-request", Status: status,
	}
}

func requireCode(t *testing.T, err error, want int) {
	t.Helper()
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, want, httpErr.Code)
}

// Given 已钉在设备 D 上引擎配置 31 的会话，When 续接，Then 仍在 D 上、用同一份
// 模型 / 力度 / 权限设置跑。
func TestPinned_GivenSessionPinnedOnDeviceD_ThenResumesOnDWithSameSettings(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	sess := &chat_entity.Session{ID: 7, EngineProfileID: 31, ExecDeviceID: 4, ExecDeviceFingerprint: deviceD}
	r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(codexProfile(consts.ACTIVE), nil)

	be, ok, err := sessionengine.Pinned(ctx, sess)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, string(engine_profile_entity.TypeCodex), be.Type)
	assert.Equal(t, "prov-x", be.LLMProviderKey)
	assert.Equal(t, "model-x", be.LLMModelKey)
	assert.Equal(t, "high", be.ReasoningEffort)
	assert.Equal(t, "workspace-write", be.Sandbox)
	assert.Equal(t, "on-request", be.Approval)
}

// Given 钉住的引擎配置已被删除，When 续接，Then 按它最后的设置继续（不报错、不换配置）。
func TestPinned_GivenDeletedProfile_ThenKeepsLastSettings(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(codexProfile(consts.DELETE), nil)

	be, ok, err := sessionengine.Pinned(ctx, &chat_entity.Session{ID: 9, EngineProfileID: 31})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "model-x", be.LLMModelKey)
}

// Given 钉住的配置那一行已不存在，Then 报 EngineProfileNotFound，而不是悄悄换一份。
func TestPinned_GivenMissingProfile_ThenEngineProfileNotFound(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(nil, nil)

	_, _, err := sessionengine.Pinned(ctx, &chat_entity.Session{ID: 10, EngineProfileID: 31})
	requireCode(t, err, code.EngineProfileNotFound)
}

// Given 还没跑过第一轮的会话，When 只读读者要它的后端，Then 是成员此刻生效的配置在本机的
// 视图，且不碰任何钉住相关的仓储；没有生效配置时为 nil。
func TestForSession_GivenUnpinnedSession_ThenMemberEffectiveEngine(t *testing.T) {
	setup(t)
	ctx := context.Background()
	a := &agent_entity.Agent{ID: 5}
	be, err := sessionengine.ForSession(ctx, &chat_entity.Session{ID: 13, AgentID: 5}, a)
	require.NoError(t, err)
	assert.Nil(t, be, "未接线 / 无生效配置 = nil")

	sessionengine.RegisterEffective(func(_ context.Context, got *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		assert.Same(t, a, got)
		return codexProfile(consts.ACTIVE), nil
	})
	be, err = sessionengine.ForSession(ctx, &chat_entity.Session{ID: 13, AgentID: 5}, a)
	require.NoError(t, err)
	require.NotNil(t, be)
	assert.Equal(t, "model-x", be.LLMModelKey)
	assert.Equal(t, int64(31), be.ID)
}

// Given FindAnyStatus 出错，Then 报出错而不是当成没钉。
func TestPinned_GivenARepoError_ThenItSurfaces(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	r.profiles.EXPECT().FindAnyStatus(ctx, int64(32)).Return(nil, assert.AnError)
	_, ok, err := sessionengine.Pinned(ctx, &chat_entity.Session{ID: 9, EngineProfileID: 32})
	require.Error(t, err)
	assert.False(t, ok)
}

// Given 没钉引擎配置的会话（含 nil），Then Pinned 不碰仓储、ok=false。
func TestPinned_GivenNoEngineProfile_ThenNotPinned(t *testing.T) {
	setup(t)
	ctx := context.Background()
	for _, sess := range []*chat_entity.Session{nil, {ID: 12, ExecDeviceFingerprint: deviceD}} {
		be, ok, err := sessionengine.Pinned(ctx, sess)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, be)
	}
}

// Given 已钉住的会话，When 只读读者要它的引擎配置，Then 是钉住的那份，不看成员此刻生效的配置。
func TestForSession_GivenPinnedSession_ThenPinnedProfile(t *testing.T) {
	r := setup(t)
	ctx := context.Background()
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		t.Fatal("已钉住的会话不该读成员生效的配置")
		return nil, nil
	})
	r.profiles.EXPECT().FindAnyStatus(ctx, int64(31)).Return(codexProfile(consts.ACTIVE), nil)

	be, err := sessionengine.ForSession(ctx, &chat_entity.Session{ID: 14, EngineProfileID: 31, ExecDeviceFingerprint: deviceD}, &agent_entity.Agent{ID: 5})
	require.NoError(t, err)
	assert.Equal(t, "model-x", be.LLMModelKey)
}

// Given 设备列已有值、引擎配置还没钉的会话（从别的设备导入），Then 仍是成员生效的配置 —— 只有
// 设备不算钉住；生效解析出错时原样报出。
func TestForSession_GivenUnpinnedSessionWithDeviceColumn_ThenEffective(t *testing.T) {
	setup(t)
	ctx := context.Background()
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return codexProfile(consts.ACTIVE), nil
	})
	be, err := sessionengine.ForSession(ctx, &chat_entity.Session{ID: 15, ExecDeviceFingerprint: deviceD}, &agent_entity.Agent{ID: 5})
	require.NoError(t, err)
	assert.Equal(t, int64(31), be.ID)

	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return nil, assert.AnError
	})
	_, err = sessionengine.ForSession(ctx, &chat_entity.Session{ID: 15}, &agent_entity.Agent{ID: 5})
	assert.ErrorIs(t, err, assert.AnError)
}

// Given 接了批量口，When EffectiveAll，Then 一次调用交回整批（与成员数无关），不逐个走 Effective。
func TestEffectiveAll_GivenBatchRegistered_ThenSingleBatchCall(t *testing.T) {
	setup(t)
	ctx := context.Background()
	agents := []*agent_entity.Agent{{ID: 1}, {ID: 2}, {ID: 3}}
	want := map[int64]*engine_profile_entity.EngineProfile{1: codexProfile(consts.ACTIVE)}
	calls := 0
	sessionengine.RegisterEffectiveBatch(func(_ context.Context, got []*agent_entity.Agent) (map[int64]*engine_profile_entity.EngineProfile, error) {
		calls++
		assert.Equal(t, agents, got)
		return want, nil
	})
	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		t.Fatal("接了批量口时不该逐个解析")
		return nil, nil
	})

	got, err := sessionengine.EffectiveAll(ctx, agents)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	assert.Equal(t, 1, calls)
}

// Given 没接批量口，When EffectiveAll，Then 逐个走 Effective，没有生效配置的成员不在结果里；
// 任何一个出错就整体报错。
func TestEffectiveAll_GivenNoBatch_ThenLoopsEffectiveSkippingNil(t *testing.T) {
	setup(t)
	ctx := context.Background()
	p := codexProfile(consts.ACTIVE)
	sessionengine.RegisterEffective(func(_ context.Context, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		if a.ID == 1 {
			return p, nil
		}
		return nil, nil
	})
	got, err := sessionengine.EffectiveAll(ctx, []*agent_entity.Agent{{ID: 1}, {ID: 2}, nil})
	require.NoError(t, err)
	assert.Equal(t, map[int64]*engine_profile_entity.EngineProfile{1: p}, got)

	sessionengine.RegisterEffective(func(context.Context, *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
		return nil, assert.AnError
	})
	_, err = sessionengine.EffectiveAll(ctx, []*agent_entity.Agent{{ID: 1}})
	assert.ErrorIs(t, err, assert.AnError)
}
