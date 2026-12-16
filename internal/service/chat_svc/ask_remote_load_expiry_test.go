package chat_svc

import (
	"context"
	"errors"
	"testing"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	chatblocks "github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
)

func setupRemoteAskLoadFixture(
	t *testing.T,
	ctrl *gomock.Controller,
	agentStatus string,
	askReqID string,
) (*chatSvc, *mock_chat_repo.MockSessionRepo) {
	t.Helper()

	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	agtRepo := mock_agent_repo.NewMockAgentRepo(ctrl)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)

	row := &chat_entity.Session{
		ID:                    42,
		ConversationID:        convID(42),
		AgentID:               7,
		AgentStatus:           agentStatus,
		Status:                consts.ACTIVE,
		EngineProfileID:       remoteWaiterProfile().ID,
		ExecDeviceID:          7,
		ExecDeviceFingerprint: testDeviceFingerprint(7),
	}
	sessRepo.EXPECT().Find(gomock.Any(), int64(42)).Return(row, nil).AnyTimes()
	agtRepo.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: remoteWaiterProfile().ID, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	profiles.EXPECT().FindAnyStatus(gomock.Any(), remoteWaiterProfile().ID).Return(remoteWaiterProfile(), nil).AnyTimes()

	askMsg := &chat_entity.Message{ID: 201, SessionID: 42, Role: "assistant", Seq: 2}
	require.NoError(t, askMsg.SetBlocks([]cagoblocks.ContentBlock{
		&chatblocks.UserAskBlock{
			RequestID: askReqID,
			Questions: []chatblocks.AskQuestionDTO{{ID: "q1", Question: "continue?"}},
		},
	}))
	meta := []*chat_entity.Message{{ID: 201, SessionID: 42, Role: "assistant", Seq: 2}}
	msgRepo.EXPECT().ListMeta(gomock.Any(), int64(42)).Return(meta, nil)
	msgRepo.EXPECT().FillBlocks(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, batch []*chat_entity.Message) error {
			for _, m := range batch {
				if m.ID == askMsg.ID {
					m.BlocksJSON = askMsg.BlocksJSON
				}
			}
			return nil
		},
	)

	prevSess, prevAgent, prevProfiles, prevMsg := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile(), transcript_repo.Message()
	chat_repo.RegisterSession(sessRepo)
	agent_repo.RegisterAgent(agtRepo)
	engine_profile_repo.RegisterEngineProfile(profiles)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() {
		chat_repo.RegisterSession(prevSess)
		agent_repo.RegisterAgent(prevAgent)
		engine_profile_repo.RegisterEngineProfile(prevProfiles)
		transcript_repo.RegisterMessage(prevMsg)
	})

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	return svc, sessRepo
}

// Given 跑在远端配对设备上的会话此刻正卡在 AskUserQuestion 上,远端 PendingWaiters 仍列着
// 这条提问(本机 runtime 没有任何 waiter),
// When 桌面端调用 LoadSession,
// Then 必须向远端查询待决策、提问卡保持未失效(仍可回答),不能因本地无 waiter 误判过期。
func TestLoadSession_RemotePairedDevice_AskStaysAnswerableWhenRemoteWaiterPresent(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	svc, sessRepo := setupRemoteAskLoadFixture(t, ctrl, "waiting", "ask-remote-1")
	rds := installPairedDevice(t, ctrl, 7)
	rds.EXPECT().SessionDevice(gomock.Any(), testDeviceFingerprint(7)).Return(nil, nil).AnyTimes()
	// 故意让 LoadSession 里的 sessionPlace 不可用（forkBackendView.DeviceFingerprint 留空），
	// 证明提问校对走的是执行侧 peerSessionExecBackend（读会话行上的远端设备指纹），不依赖 forkBackendView。
	prevDispatch := dispatch_svc.Dispatch()
	dispatch_svc.RegisterDispatch(nil)
	t.Cleanup(func() { dispatch_svc.RegisterDispatch(prevDispatch) })
	sessRepo.EXPECT().UpdateExecDaemon(gomock.Any(), int64(42), int64(7), testDeviceFingerprint(7)).Return(nil).Times(1)

	client := newRecordingDaemonClient()
	client.expect(wire.MethodSessionPendingWaiters, func(_ any, result any) error {
		*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{
			AskUserQuestions: []agentruntime.PendingAskUserQuestion{{
				RequestID: "ask-remote-1",
				Questions: []agentruntime.AskQuestion{{ID: "q1", Question: "continue?"}},
			}},
		}
		return nil
	})
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	lease := mock_remote_device_svc.NewMockLease(ctrl)
	lease.EXPECT().Client().Return(protorpctest.WrapConnection(client)).AnyTimes()
	lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
	lease.EXPECT().Release().AnyTimes()
	pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).Times(1)
	svc.setConnPoolForTest(pool)

	ctx := context.Background()
	_, release, err := svc.borrowRemoteRuntimeForTurn(ctx, remoteWaiterBackend(), 42)
	require.NoError(t, err)
	t.Cleanup(release)

	resp, err := svc.LoadSession(ctx, &LoadSessionRequest{SessionID: 42})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 1)

	blk := resp.Messages[0].Blocks[0]
	assert.Equal(t, 1, client.count(wire.MethodSessionPendingWaiters), "远端会话必须问远端 daemon 的 PendingWaiters")
	assert.False(t, blk.AskUserQuestion.Expired, "远端 waiter 仍在时不得标 expired")
	assert.False(t, blk.Canonical.UserAsk.Expired)
}

// Given 同一条远端会话在远端 daemon 上已无该提问的 waiter,
// When 桌面端调用 LoadSession,
// Then 提问卡必须标 expired。
func TestLoadSession_RemotePairedDevice_AskExpiresWhenRemoteReportsNoWaiter(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	svc, sessRepo := setupRemoteAskLoadFixture(t, ctrl, "waiting", "ask-remote-gone")
	rds := installPairedDevice(t, ctrl, 7)
	rds.EXPECT().SessionDevice(gomock.Any(), testDeviceFingerprint(7)).Return(nil, nil).AnyTimes()
	sessRepo.EXPECT().UpdateExecDaemon(gomock.Any(), int64(42), int64(7), testDeviceFingerprint(7)).Return(nil).Times(1)

	client := newRecordingDaemonClient()
	client.expect(wire.MethodSessionPendingWaiters, func(_ any, result any) error {
		*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{}
		return nil
	})
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	lease := mock_remote_device_svc.NewMockLease(ctrl)
	lease.EXPECT().Client().Return(protorpctest.WrapConnection(client)).AnyTimes()
	lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
	lease.EXPECT().Release().AnyTimes()
	pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).Times(1)
	svc.setConnPoolForTest(pool)

	ctx := context.Background()
	_, release, err := svc.borrowRemoteRuntimeForTurn(ctx, remoteWaiterBackend(), 42)
	require.NoError(t, err)
	t.Cleanup(release)

	resp, err := svc.LoadSession(ctx, &LoadSessionRequest{SessionID: 42})
	require.NoError(t, err)
	require.Len(t, resp.Messages, 1)
	require.Len(t, resp.Messages[0].Blocks, 1)

	blk := resp.Messages[0].Blocks[0]
	assert.Equal(t, 1, client.count(wire.MethodSessionPendingWaiters))
	assert.True(t, blk.AskUserQuestion.Expired, "远端回报无 waiter 时必须标 expired")
	assert.True(t, blk.Canonical.UserAsk.Expired)
}

// Given 远端会话行仍处于 waiting,但远端 daemon 暂不可达(PendingWaiters RPC 失败或尚未连上),
// When 桌面端调用 LoadSession,
// Then 不得在失联窗口内误把提问标成 expired。
func TestLoadSession_RemotePairedDevice_UnreachableWhileWaitingDoesNotExpire(t *testing.T) {
	t.Run("PendingWaiters RPC 失败", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		svc, sessRepo := setupRemoteAskLoadFixture(t, ctrl, "waiting", "ask-remote-rpc-err")
		rds := installPairedDevice(t, ctrl, 7)
		rds.EXPECT().SessionDevice(gomock.Any(), testDeviceFingerprint(7)).Return(nil, nil).AnyTimes()
		sessRepo.EXPECT().UpdateExecDaemon(gomock.Any(), int64(42), int64(7), testDeviceFingerprint(7)).Return(nil).Times(1)

		client := newRecordingDaemonClient()
		client.expect(wire.MethodSessionPendingWaiters, func(_ any, _ any) error {
			return errors.New("connection reset by peer")
		})
		pool := mock_remote_device_svc.NewMockConnPool(ctrl)
		lease := mock_remote_device_svc.NewMockLease(ctrl)
		lease.EXPECT().Client().Return(protorpctest.WrapConnection(client)).AnyTimes()
		lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
		lease.EXPECT().Release().AnyTimes()
		pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil).Times(1)
		svc.setConnPoolForTest(pool)

		ctx := context.Background()
		_, release, err := svc.borrowRemoteRuntimeForTurn(ctx, remoteWaiterBackend(), 42)
		require.NoError(t, err)
		t.Cleanup(release)

		resp, err := svc.LoadSession(ctx, &LoadSessionRequest{SessionID: 42})
		require.NoError(t, err)
		blk := resp.Messages[0].Blocks[0]
		assert.False(t, blk.AskUserQuestion.Expired, "远端不可达且会话仍 waiting 时不得误标 expired")
		assert.False(t, blk.Canonical.UserAsk.Expired)
	})

	t.Run("尚未建立远端连接", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		svc, _ := setupRemoteAskLoadFixture(t, ctrl, "waiting", "ask-remote-offline")
		rds := installPairedDevice(t, ctrl, 7)
		rds.EXPECT().SessionDevice(gomock.Any(), testDeviceFingerprint(7)).Return(nil, nil).AnyTimes()
		svc.setConnPoolForTest(mock_remote_device_svc.NewMockConnPool(ctrl))

		resp, err := svc.LoadSession(context.Background(), &LoadSessionRequest{SessionID: 42})
		require.NoError(t, err)
		blk := resp.Messages[0].Blocks[0]
		assert.False(t, blk.AskUserQuestion.Expired, "未连上 daemon 且会话仍 waiting 时不得误标 expired")
		assert.False(t, blk.Canonical.UserAsk.Expired)
	})
}

// Given 执行端引擎配置无法解析(peerSessionExecBackend 失败),
// When 桌面端调用 LoadSession,
// Then 不得误把未答提问标成 expired。
func TestLoadSession_UnresolvableExecBackendDoesNotExpireAsk(t *testing.T) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	sessRepo := mock_chat_repo.NewMockSessionRepo(ctrl)
	agtRepo := mock_agent_repo.NewMockAgentRepo(ctrl)
	profiles := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)
	msgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)

	sessRepo.EXPECT().Find(gomock.Any(), int64(43)).Return(&chat_entity.Session{
		ID: 43, AgentID: 7, AgentStatus: "waiting", Status: consts.ACTIVE, EngineProfileID: 99,
	}, nil)
	agtRepo.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, EngineProfileID: 99, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	profiles.EXPECT().FindAnyStatus(gomock.Any(), int64(99)).Return(nil, errors.New("db unavailable")).AnyTimes()

	askMsg := &chat_entity.Message{ID: 202, SessionID: 43, Role: "assistant", Seq: 2}
	require.NoError(t, askMsg.SetBlocks([]cagoblocks.ContentBlock{
		&chatblocks.UserAskBlock{
			RequestID: "ask-unknown-be",
			Questions: []chatblocks.AskQuestionDTO{{ID: "q1", Question: "proceed?"}},
		},
	}))
	msgRepo.EXPECT().ListMeta(gomock.Any(), int64(43)).Return([]*chat_entity.Message{{ID: 202, SessionID: 43, Role: "assistant", Seq: 2}}, nil)
	msgRepo.EXPECT().FillBlocks(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, batch []*chat_entity.Message) error {
			batch[0].BlocksJSON = askMsg.BlocksJSON
			return nil
		},
	)

	prevSess, prevAgent, prevProfiles, prevMsg := chat_repo.Session(), agent_repo.Agent(), engine_profile_repo.EngineProfile(), transcript_repo.Message()
	chat_repo.RegisterSession(sessRepo)
	agent_repo.RegisterAgent(agtRepo)
	engine_profile_repo.RegisterEngineProfile(profiles)
	transcript_repo.RegisterMessage(msgRepo)
	t.Cleanup(func() {
		chat_repo.RegisterSession(prevSess)
		agent_repo.RegisterAgent(prevAgent)
		engine_profile_repo.RegisterEngineProfile(prevProfiles)
		transcript_repo.RegisterMessage(prevMsg)
	})

	svc := NewChat(NoopEmitter{}).(*chatSvc)
	resp, err := svc.LoadSession(context.Background(), &LoadSessionRequest{SessionID: 43})
	require.NoError(t, err)
	blk := resp.Messages[0].Blocks[0]
	assert.False(t, blk.AskUserQuestion.Expired, "执行端无法解析时不得误标 expired")
	assert.False(t, blk.Canonical.UserAsk.Expired)
}
