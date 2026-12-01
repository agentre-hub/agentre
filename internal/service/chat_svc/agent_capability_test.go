package chat_svc_test

import (
	"context"
	"errors"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// registerCapabilityRepos 注册 agent_repo + 引擎配置仓储 mock(并在测试后还原),让
// resolveAgentBackend 可以走通 agent → 成员生效的引擎配置 → 派发。AgentBackendHasCapability
// 是无 session 的探针(resolveAgentBackend 传 sess=nil,见 chat.go),没有钉住可用,按第一轮派发。
func registerCapabilityRepos(t *testing.T, ctrl *gomock.Controller) (
	*mock_agent_repo.MockAgentRepo,
	*mock_engine_profile_repo.MockEngineProfileRepo,
) {
	t.Helper()
	agentMock := mock_agent_repo.NewMockAgentRepo(ctrl)
	profileMock := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)

	prevAgent := agent_repo.Agent()
	prevProfiles := engine_profile_repo.EngineProfile()
	agent_repo.RegisterAgent(agentMock)
	engine_profile_repo.RegisterEngineProfile(profileMock)
	t.Cleanup(func() {
		agent_repo.RegisterAgent(prevAgent)
		engine_profile_repo.RegisterEngineProfile(prevProfiles)
	})
	return agentMock, profileMock
}

// expectCapabilityBackend 让成员 agentID 生效的是引擎配置 profileID(claudecode),第一轮
// 派发把它落到 device 上(空 = 本机)。
func expectCapabilityBackend(
	t *testing.T,
	ctx context.Context,
	agentMock *mock_agent_repo.MockAgentRepo,
	profileMock *mock_engine_profile_repo.MockEngineProfileRepo,
	agentID int64,
	profileID int64,
	device devicefp.Carrier,
) {
	agentMock.EXPECT().Find(ctx, agentID).Return(&agent_entity.Agent{
		ID: agentID, EngineProfileID: profileID,
	}, nil)
	profileMock.EXPECT().Find(ctx, profileID).Return(&engine_profile_entity.EngineProfile{
		ID: profileID, Type: string(engine_profile_entity.TypeClaudeCode),
	}, nil)
	chat_svc.DispatchProfileToForTest(t, profileID, device)
}

// TestAgentBackendHasCapability_SelfFingerprintBackend_ReportsLocalCapabilities
// 派发选中的设备是本机指纹时，能力探针必须把它当本机查本地 runtime 注册表，而不是
// 当远端直接返回 false。
func TestAgentBackendHasCapability_SelfFingerprintBackend_ReportsLocalCapabilities(t *testing.T) {
	Convey("给定派发落在本机指纹上的 claudecode, CapMCPTools 应返回 true", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, profileMock := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
		rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
		prevSvc := remote_device_svc.Default()
		remote_device_svc.SetDefault(rds)
		t.Cleanup(func() { remote_device_svc.SetDefault(prevSvc) })

		expectCapabilityBackend(t, ctx, agentMock, profileMock, 13, 14, "sha256:self")

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 13, capability.CapMCPTools)
		So(err, ShouldBeNil)
		So(ok, ShouldBeTrue)
	})
}

func TestAgentBackendHasCapability_LocalClaudeCodeHasMCPTools(t *testing.T) {
	Convey("给定本地 claudecode 后端, 探测 CapMCPTools 应返回 true", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, profileMock := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		// agent 11 → 引擎配置 12(claudecode),派发落在本机。
		expectCapabilityBackend(t, ctx, agentMock, profileMock, 11, 12, "")

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 11, capability.CapMCPTools)
		So(err, ShouldBeNil)
		// 通过真实注册表解析 claudecode runtime 的能力矩阵, 不伪造结果。
		So(ok, ShouldBeTrue)
	})
}

func TestAgentBackendHasCapability_RuntimeLacksCap(t *testing.T) {
	Convey("给定本地 claudecode 后端, 探测一个该 runtime 未声明的能力应返回 false", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, profileMock := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		expectCapabilityBackend(t, ctx, agentMock, profileMock, 11, 12, "")

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 11, capability.Capability("definitely-not-a-real-cap"))
		So(err, ShouldBeNil)
		So(ok, ShouldBeFalse)
	})
}

func TestAgentBackendHasCapability_UnresolvableAgent(t *testing.T) {
	Convey("给定 agent 不存在, resolveAgentBackend 报错应原样返回 (false, err)", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, _ := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		agentMock.EXPECT().Find(ctx, int64(99)).Return(nil, nil)

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 99, capability.CapMCPTools)
		So(err, ShouldNotBeNil)
		So(ok, ShouldBeFalse)
	})
}

func TestAgentBackendHasCapability_AgentFindError(t *testing.T) {
	Convey("给定 agent_repo.Find 返回底层错误, 应原样冒泡 (false, err)", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, _ := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		agentMock.EXPECT().Find(ctx, int64(7)).Return(nil, errors.New("sqlite: disk I/O error"))

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 7, capability.CapMCPTools)
		So(err, ShouldNotBeNil)
		So(ok, ShouldBeFalse)
	})
}

func TestAgentBackendHasCapability_RemoteBackendUnsupported(t *testing.T) {
	Convey("给定派发落在远端设备, MVP 无 session 不探测能力 → (false, nil)", t, func() {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		agentMock, profileMock := registerCapabilityRepos(t, ctrl)
		ctx := context.Background()

		// LLMProviderKey 空 → resolveAgentBackend 跳过 gateway 校验, 落在远端也能解析成功;
		// AgentBackendHasCapability 因目标是另一台机器在解析 runtime 前短路返回 false。
		expectCapabilityBackend(t, ctx, agentMock, profileMock, 21, 22, "5")

		svc := chat_svc.NewChat(chat_svc.NoopEmitter{})
		ok, err := svc.AgentBackendHasCapability(ctx, 21, capability.CapMCPTools)
		So(err, ShouldBeNil)
		So(ok, ShouldBeFalse)
	})
}
