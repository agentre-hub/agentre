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

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// 规格 2026-12-01「什么时候处理」→ 点「停止」而 agent 已经不在时,远端会话一侧:桌面端这一轮早已
// 结束,停止照样送到 agentred;agentred 收尾那张卡、推出持久帧后答「没有活跃轮次」,桌面端回报
// 成功且不自己改卡(否则会把「结果未知」盖成「已停止」);agentred 收尾落库失败时把错误交给用户。

// stopRemoteRig 是一条在 agentred 上执行、本机没有在跑的一轮的会话 42,库里那张卡 tu1 仍在运行。
type stopRemoteRig struct {
	svc    *chatSvc
	client *recordingDaemonClient
}

func newStopRemoteRig(t *testing.T) *stopRemoteRig {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	const deviceID = 7
	profile := &engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}
	installPairedDevice(t, ctrl, deviceID)

	sessions := mock_chat_repo.NewMockSessionRepo(ctrl)
	sessions.EXPECT().Find(gomock.Any(), int64(42)).Return(&chat_entity.Session{
		ID: 42, AgentID: 3, EngineProfileID: profile.ID, ExecDeviceID: deviceID, ExecDeviceFingerprint: testDeviceFingerprint(deviceID),
		ConversationID: convID(42), Status: consts.ACTIVE,
	}, nil).AnyTimes()
	sessions.EXPECT().UpdateExecDaemon(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	agents := mock_agent_repo.NewMockAgentRepo(ctrl)
	agents.EXPECT().Find(gomock.Any(), int64(3)).Return(&agent_entity.Agent{ID: 3, EngineProfileID: profile.ID, Status: consts.ACTIVE}, nil).AnyTimes()
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	profiles.EXPECT().FindAnyStatus(gomock.Any(), profile.ID).Return(profile, nil).AnyTimes()
	// 远端的卡归 agentred:桌面端只读它的 task_id,任何改卡的调用都是 unexpected call。
	messages := mock_transcript_repo.NewMockMessageRepo(ctrl)
	messages.EXPECT().FindSubagentState(gomock.Any(), int64(42), "tu1").Return("t1", "running", true, nil)
	registerStopRemoteRepos(t, sessions, agents, profiles, messages)

	rig := &stopRemoteRig{svc: &chatSvc{emitter: NoopEmitter{}}, client: newRecordingDaemonClient()}
	lease := mock_remote_device_svc.NewMockLease(ctrl)
	lease.EXPECT().Client().Return(protorpctest.WrapConnection(rig.client)).AnyTimes()
	lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
	lease.EXPECT().Release().AnyTimes()
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	pool.EXPECT().Borrow(gomock.Any(), int64(deviceID)).Return(lease, nil).AnyTimes()
	rig.svc.setConnPoolForTest(pool)
	return rig
}

func registerStopRemoteRepos(t *testing.T, sessions chat_repo.SessionRepo, agents agent_repo.AgentRepo,
	profiles engine_profile_repo.EngineProfileRepo, messages transcript_repo.MessageRepo,
) {
	t.Helper()
	prevSessions, prevAgents, prevProfiles, prevMessages := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile(), transcript_repo.Message()
	chat_repo.RegisterSession(sessions)
	agent_repo.RegisterAgent(agents)
	engine_profile_repo.RegisterEngineProfile(profiles)
	transcript_repo.RegisterMessage(messages)
	t.Cleanup(func() {
		chat_repo.RegisterSession(prevSessions)
		agent_repo.RegisterAgent(prevAgents)
		engine_profile_repo.RegisterEngineProfile(prevProfiles)
		transcript_repo.RegisterMessage(prevMessages)
	})
}

// agentredAnswers 让 agentred 对每一次停止都这样回答(callSession 遇到「没有活跃轮次」会重新接管
// 再试一次)。
func (r *stopRemoteRig) agentredAnswers(err error) {
	for range 2 {
		r.client.expect(wire.MethodStopBackgroundTask, func(params, _ any) error {
			p := params.(wire.StopBackgroundTaskParams)
			if p.ConversationID != convID(42) || p.TaskID != "t1" {
				return errors.New("unexpected stop target")
			}
			return err
		})
	}
}

func TestStopBackgroundTask_GivenRemoteSessionWithNoDesktopTurn(t *testing.T) {
	t.Run("When agentred settled the card of its gone agent, Then the stop reached it and succeeds without a desktop card write", func(t *testing.T) {
		rig := newStopRemoteRig(t)
		rig.agentredAnswers(&rpcerror.Error{Code: wire.ErrCodeNoActiveTurn, Message: "no active turn"})

		resp, err := rig.svc.StopBackgroundTask(context.Background(), &StopBackgroundTaskRequest{SessionID: 42, ToolCallID: "tu1"})

		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.True(t, resp.Stopped)
		assert.Positive(t, rig.client.count(wire.MethodStopBackgroundTask), "停止必须送到 agentred")
	})

	t.Run("When agentred fails to save the settled card, Then the error reaches the user", func(t *testing.T) {
		rig := newStopRemoteRig(t)
		rig.agentredAnswers(errors.New("database is locked"))

		resp, err := rig.svc.StopBackgroundTask(context.Background(), &StopBackgroundTaskRequest{SessionID: 42, ToolCallID: "tu1"})

		assert.Nil(t, resp)
		var httpErr *httputils.Error
		require.ErrorAs(t, err, &httpErr)
		assert.Equal(t, code.ChatStopInternal, httpErr.Code)
	})
}
