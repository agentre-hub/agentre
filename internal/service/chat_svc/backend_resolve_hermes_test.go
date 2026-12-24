package chat_svc

import (
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// 本文件锁住 hermes 在「轮次解析」里的插槽语义：
//   - 本机 hermes 能解析成一轮可执行的 backend，且不解析 Agentre LLMProvider、
//     不要求本地网关（它自带模型配置并自持 URL）。
//   - 远端 hermes 明确拒绝，给结构化错误码，而不是让它悄悄走 agentred 通道。
//   - selectRunner 真能拿到已注册的 hermes runtime（可停止、可在运行中发消息与图片）。

func TestResolveBackend_GivenLocalHermes_ThenResolvesWithoutProviderOrGateway(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	sess := &chat_entity.Session{ID: 950, AgentID: 450, EngineProfileID: 851}
	m.agent.EXPECT().Find(ctx, int64(450)).Return(&agent_entity.Agent{ID: 450}, nil)
	m.profiles.EXPECT().FindAnyStatus(ctx, int64(851)).Return(&engine_profile_entity.EngineProfile{
		ID: 851, Type: string(engine_profile_entity.TypeHermes),
	}, nil)

	a, be, prov, err := svc.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	require.NoError(t, err)
	assert.Equal(t, int64(450), a.ID)
	assert.Equal(t, string(engine_profile_entity.TypeHermes), be.Type)
	assert.Nil(t, prov, "hermes 自带模型配置，不解析 Agentre LLMProvider")
}

func TestResolveBackend_GivenRemoteHermes_ThenRejectsWithRemoteHermesError(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	sess := &chat_entity.Session{ID: 951, AgentID: 451, EngineProfileID: 852, ExecDeviceFingerprint: "sha256:remote-box"}
	m.agent.EXPECT().Find(ctx, int64(451)).Return(&agent_entity.Agent{ID: 451}, nil)
	m.profiles.EXPECT().FindAnyStatus(ctx, int64(852)).Return(&engine_profile_entity.EngineProfile{
		ID: 852, Type: string(engine_profile_entity.TypeHermes),
	}, nil)

	_, _, _, err := svc.resolveBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	require.Error(t, err)
	var httpErr *httputils.Error
	require.True(t, errors.As(err, &httpErr))
	assert.Equal(t, code.ChatBackendRemoteHermesUnavailable, httpErr.Code)
}

func TestSelectRunner_GivenLocalHermes_ThenReturnsRegisteredRuntimeThatTakesMessagesWhileRunning(t *testing.T) {
	ctx, _, svc := setupEnginePinTest(t)
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   853,
			Type: string(engine_profile_entity.TypeHermes),
		},
	}

	runner, err := svc.selectRunner(ctx, be, 1)
	require.NoError(t, err)
	require.NotNil(t, runner, "hermes runtime 必须已注册，否则一轮对话起不来")
	for _, c := range []capability.Capability{
		capability.CapAbort, capability.CapSteer, capability.CapCancelSteer, capability.CapDrainSteer, capability.CapImageInput,
	} {
		assert.True(t, runner.Capabilities().Has(c), c)
	}
	assert.False(t, runner.Capabilities().Has(capability.CapCompact), "hermes 尚不支持 compress")
}
