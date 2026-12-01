package chat_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件锁住 acp 在「轮次解析」里的插槽语义：
//   - 本机 acp 能解析成一轮可执行的 backend，且不解析 Agentre LLMProvider、
//     不要求本地网关（ACP Agent 自带模型配置与凭证）。
//   - 远端 acp 同样可解析 —— 它是本机 CLI 子进程，和 claudecode/codex/piagent
//     同档可派发给 agentred，不是 hermes/openclaw 那种明确拒绝的形状。
//   - selectRunner 真能拿到已注册的 acp runtime（blank import 缺了它就是 nil）。
func TestResolveAgentBackend_GivenLocalACP_ThenResolvesWithoutProviderOrGateway(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	sess := &chat_entity.Session{ID: 960, AgentID: 460, EngineProfileID: 861}
	m.agent.EXPECT().Find(ctx, int64(460)).Return(&agent_entity.Agent{ID: 460}, nil)
	m.profiles.EXPECT().FindAnyStatus(ctx, int64(861)).Return(&engine_profile_entity.EngineProfile{
		ID: 861, Type: string(engine_profile_entity.TypeACP),
	}, nil)

	a, be, prov, err := svc.resolveAgentBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	require.NoError(t, err)
	assert.Equal(t, int64(460), a.ID)
	assert.Equal(t, string(engine_profile_entity.TypeACP), be.Type)
	assert.Nil(t, prov, "acp 自带模型配置，不解析 Agentre LLMProvider")
}

func TestResolveAgentBackend_GivenRemoteACP_ThenResolvesForAgentredDispatch(t *testing.T) {
	ctx, m, svc := setupEnginePinTest(t)
	sess := &chat_entity.Session{ID: 961, AgentID: 461, EngineProfileID: 862, ExecDeviceFingerprint: "sha256:remote-box"}
	m.agent.EXPECT().Find(ctx, int64(461)).Return(&agent_entity.Agent{ID: 461}, nil)
	m.profiles.EXPECT().FindAnyStatus(ctx, int64(862)).Return(&engine_profile_entity.EngineProfile{
		ID: 862, Type: string(engine_profile_entity.TypeACP),
	}, nil)

	a, be, _, err := svc.resolveAgentBackend(ctx, sess, sess.AgentID, sess.ProjectID)
	require.NoError(t, err, "远端 acp 可派发到 agentred，不能被解析层拒绝")
	assert.Equal(t, devicefp.Carrier("sha256:remote-box"), be.DeviceFingerprint, "钉住的那台远端设备")
	assert.Equal(t, int64(461), a.ID)
	assert.Equal(t, string(engine_profile_entity.TypeACP), be.Type)
}

func TestSelectRunner_GivenLocalACP_ThenReturnsRegisteredRuntime(t *testing.T) {
	ctx, _, svc := setupEnginePinTest(t)
	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			ID:   863,
			Type: string(engine_profile_entity.TypeACP),
		},
	}

	runner, err := svc.selectRunner(ctx, be, 1)
	require.NoError(t, err)
	require.NotNil(t, runner, "acp runtime 必须已注册（chat.go 的 blank import），否则一轮对话起不来")
	assert.True(t, runner.Capabilities().Has(capability.CapAbort))
	assert.True(t, runner.Capabilities().Has(capability.CapToolPermission))
	assert.True(t, runner.Capabilities().Has(capability.CapImageInput))
	assert.True(t, runner.Capabilities().Has(capability.CapMCPTools))
	assert.False(t, runner.Capabilities().Has(capability.CapSteer), "acp 尚不支持 steer")
	assert.False(t, runner.Capabilities().Has(capability.CapCompact), "acp 尚不支持 compress")
	assert.False(t, runner.Capabilities().Has(capability.CapForkSession), "acp 尚不支持 fork")
}
