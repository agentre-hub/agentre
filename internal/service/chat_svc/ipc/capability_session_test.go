package ipc

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// 本文件锁住 GetSessionCapabilities 的后端来源：会话此刻用的引擎配置视图（SessionEnginePort =
// sessionengine.ForSession），而不是成员身上的某一档后端。

type capSessions struct{ sess *chat_entity.Session }

func (f capSessions) Find(context.Context, int64) (*chat_entity.Session, error) { return f.sess, nil }
func (capSessions) UpdatePermissionMode(context.Context, int64, string) error   { return nil }

type capAgents struct{ agent *agent_entity.Agent }

func (f capAgents) Find(context.Context, int64) (*agent_entity.Agent, error) { return f.agent, nil }

// capEngines 记下收到的会话与成员，答 be / err。
type capEngines struct {
	be        *engine_profile_entity.EngineProfile
	err       error
	gotSess   *chat_entity.Session
	gotMember *agent_entity.Agent
}

func (f *capEngines) ForSession(_ context.Context, sess *chat_entity.Session, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	f.gotSess, f.gotMember = sess, a
	return f.be, f.err
}

func withCapabilityPorts(t *testing.T, engines *capEngines) (*chat_entity.Session, *agent_entity.Agent) {
	t.Helper()
	sess := &chat_entity.Session{ID: 100, AgentID: 7, EngineProfileID: 31}
	member := &agent_entity.Agent{ID: 7}
	prevS, prevA, prevE := capabilitySessions, capabilityAgents, capabilityEngines
	capabilitySessions, capabilityAgents, capabilityEngines = capSessions{sess}, capAgents{member}, engines
	t.Cleanup(func() { capabilitySessions, capabilityAgents, capabilityEngines = prevS, prevA, prevE })
	return sess, member
}

// Given 会话钉住的引擎配置是 Codex（成员身上不再有后端），When 取会话能力，Then 按那份配置的
// 运行时给出能力矩阵，且把会话与成员原样交给 SessionEnginePort。
func TestGetSessionCapabilities_GivenSessionEngine_ThenCapabilitiesFollowItsRuntime(t *testing.T) {
	engines := &capEngines{be: &engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeCodex)}}
	sess, member := withCapabilityPorts(t, engines)

	resp, err := GetSessionCapabilities(context.Background(), &GetSessionCapabilitiesRequest{SessionID: 100})
	require.NoError(t, err)
	want := capabilitiesFor(engine_profile_entity.TypeCodex)
	assert.ElementsMatch(t, capListToStrings(want), resp.Capabilities)
	assert.False(t, resp.PermissionModeMeta.SwitchableDuringTurn, "codex 轮中不可切")
	assert.Same(t, sess, engines.gotSess)
	assert.Same(t, member, engines.gotMember)

	engines.be = &engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}
	resp, err = GetSessionCapabilities(context.Background(), &GetSessionCapabilitiesRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Contains(t, resp.Capabilities, string(capability.CapSetPermission))
	assert.True(t, resp.PermissionModeMeta.SwitchableDuringTurn)
}

// profiledRuntime 按会话回答不同的送达方式。
type profiledRuntime struct {
	profiles map[int64]agentruntime.DeliveryProfile
}

func (profiledRuntime) Capabilities() capability.Capabilities { return capability.Capabilities{} }
func (profiledRuntime) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return nil, nil, agentruntime.ErrUnsupported
}
func (r profiledRuntime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	return r.profiles[sessionID]
}

// recordingDelivery 记下问的是哪条会话、哪个后端。
type recordingDelivery struct {
	answer agentruntime.DeliveryProfile
	sess   *chat_entity.Session
	bt     engine_profile_entity.BackendType
}

func (r *recordingDelivery) SessionDelivery(_ context.Context, sess *chat_entity.Session, bt engine_profile_entity.BackendType) agentruntime.DeliveryProfile {
	r.sess, r.bt = sess, bt
	return r.answer
}

func TestGetSessionCapabilities_DeliveryIsAskedPerSession(t *testing.T) {
	const insert, after, now = agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, profiledRuntime{profiles: map[int64]agentruntime.DeliveryProfile{
		0: {Modes: []agentruntime.DeliveryMode{insert, after, now}, NowKeepsCommands: true, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true},
	}}))
	sess, _ := withCapabilityPorts(t, &capEngines{be: &engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeClaudeCode)}})
	perSession := &recordingDelivery{answer: agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{after, now}}}
	prev := capabilityDelivery
	RegisterSessionDelivery(perSession)
	t.Cleanup(func() { capabilityDelivery = prev })

	resp, err := GetSessionCapabilities(context.Background(), &GetSessionCapabilitiesRequest{SessionID: 100})
	require.NoError(t, err)
	assert.Equal(t, DeliveryProfile{Modes: []agentruntime.DeliveryMode{after, now}, DefaultMode: after}, resp.Delivery)
	assert.Same(t, sess, perSession.sess)
	assert.Equal(t, engine_profile_entity.TypeClaudeCode, perSession.bt)

	// 还没有会话的新对话：按这个后端通常的情况答。
	backend, err := GetBackendCapabilities(context.Background(), &GetBackendCapabilitiesRequest{BackendType: string(engine_profile_entity.TypeClaudeCode)})
	require.NoError(t, err)
	assert.Equal(t, DeliveryProfile{
		Modes: []agentruntime.DeliveryMode{insert, after, now}, DefaultMode: insert,
		NowKeepsCommands: true, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}, backend.Delivery)
}

// Given 会话既没钉住、成员也没有生效的引擎配置，Then 报 ChatAgentNoBackend。
func TestGetSessionCapabilities_GivenNoEngine_ThenChatAgentNoBackend(t *testing.T) {
	withCapabilityPorts(t, &capEngines{})

	_, err := GetSessionCapabilities(context.Background(), &GetSessionCapabilitiesRequest{SessionID: 100})
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.ChatAgentNoBackend, httpErr.Code)
}

// Given 解析会话引擎出错（例如钉住的配置那一行已不存在），Then 原样报出，不降级成「无后端」。
func TestGetSessionCapabilities_GivenEngineError_ThenPropagates(t *testing.T) {
	withCapabilityPorts(t, &capEngines{err: assert.AnError})

	_, err := GetSessionCapabilities(context.Background(), &GetSessionCapabilitiesRequest{SessionID: 100})
	assert.ErrorIs(t, err, assert.AnError)
}
