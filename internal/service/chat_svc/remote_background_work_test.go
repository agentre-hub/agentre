package chat_svc

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// pushingDaemonClient 是会推通知的 scriptedDaemonClient。
type pushingDaemonClient struct {
	*scriptedDaemonClient
	push map[string]func(context.Context, json.RawMessage) (any, error)
}

func (c *pushingDaemonClient) Handle(method string, fn func(context.Context, json.RawMessage) (any, error)) {
	c.push[method] = fn
}

// Given App 刚启动,agentred 说一条闲置的会话还有子代理在跑 When 补齐
// Then 桌面端把它算作 AI 还在干活,本地残留的 running 行照样收尾,并占着那条连接直到子代理跑完
// —— 会话自己那份引用在补齐后就还了,不占着的话空闲回收会切断它的完成通知。
func TestCatchUpRemoteSessions_IdleSessionWithWorkingAgent_IsRunningAndKeepsTheConnection(t *testing.T) {
	ctrl := gomock.NewController(t)
	const (
		deviceID int64 = 7
		sid      int64 = 100
	)
	const fp = "sha256:beef"
	client := &pushingDaemonClient{push: map[string]func(context.Context, json.RawMessage) (any, error){}}
	client.scriptedDaemonClient = newScriptedDaemonClient(func(method string, params, result any) error {
		switch method {
		case wire.MethodSessionList:
			*(result.(*wire.SessionListResult)) = wire.SessionListResult{Sessions: []wire.SessionSummary{{
				ConversationID: execConvID(sid), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 5,
				BackgroundWork: &wire.BackgroundWork{Agents: 1},
			}}}
		case wire.MethodSessionAttach:
			*(result.(*wire.SessionAttachResult)) = wire.SessionAttachResult{
				ConversationID: execConvID(sid), LifecycleState: wire.SessionLifecycleIdle, LatestSeq: 5,
			}
		case wire.MethodSessionPull:
			*(result.(*wire.SessionPullResult)) = wire.SessionPullResult{Cursor: params.(wire.SessionPullParams).Cursor, OldestSeq: 1}
		case wire.MethodSessionPendingWaiters:
			*(result.(*wire.SessionPendingWaitersResult)) = wire.SessionPendingWaitersResult{}
		}
		return nil
	})
	conn := protorpctest.WrapConnection(client)
	closed := make(chan struct{})
	var held atomic.Int32
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	pool.EXPECT().Borrow(gomock.Any(), deviceID).DoAndReturn(func(context.Context, int64) (remote_device_svc.Lease, error) {
		lease := mock_remote_device_svc.NewMockLease(ctrl)
		lease.EXPECT().Client().Return(conn).AnyTimes()
		lease.EXPECT().Closed().Return(closed).AnyTimes()
		lease.EXPECT().Release().Do(func() { held.Add(-1) }).AnyTimes()
		held.Add(1)
		return lease, nil
	}).AnyTimes()
	rds := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	rds.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	rds.EXPECT().Get(gomock.Any(), deviceID).
		Return(&remote_device_svc.DeviceView{ID: deviceID, DaemonFingerprint: fp}, nil).AnyTimes()
	prevSvc := remote_device_svc.Default()
	remote_device_svc.SetDefault(rds)
	t.Cleanup(func() { remote_device_svc.SetDefault(prevSvc) })
	registerCatchUpRepos(t, ctrl, []*chat_entity.Session{{
		ID: sid, ConversationID: execConvID(sid), AgentID: 9, AgentStatus: "running", Status: consts.ACTIVE,
		EngineProfileID: 3, ExecDeviceID: deviceID, ExecDeviceFingerprint: fp, EventCursor: 5,
	}}, func(sessRepo *mock_chat_repo.MockSessionRepo) {
		sessRepo.EXPECT().ResetActiveSessionsByIDs(gomock.Any(), []int64{sid}).Return(int64(1), nil).Times(1)
	})
	svc := NewChat(NoopEmitter{}).(*chatSvc)
	svc.setConnPoolForTest(pool)

	require.NoError(t, svc.CatchUpRemoteSessions(context.Background()))

	assert.Equal(t, bgwork.Counts{Agents: 1}, svc.workCounts(sid))
	require.Eventually(t, func() bool { return held.Load() == 1 && svc.remoteRuntimeCount(deviceID) == 1 },
		2*time.Second, 5*time.Millisecond, "子代理还在跑:连接要占着")
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, int32(1), held.Load())

	_, err := client.push[wire.NotifyBackgroundWork](context.Background(), json.RawMessage(`{"conversationId":"`+execConvID(sid)+`","work":{}}`))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return held.Load() == 0 }, 2*time.Second, 5*time.Millisecond, "跑完就放掉")
	assert.False(t, svc.workCounts(sid).Any())
}

// tail 只输出转录与轮次边界:后台工作的计数在接上时必来一条、排队消息每次变化都来一份,都不能多出一行。
func TestCtlTail_DropsSessionStateFrames(t *testing.T) {
	sub := &ctlTailSubscriber{ch: make(chan CtlTailNotification, 3), done: context.Background().Done()}
	require.NoError(t, sub.Notify(wire.NotifyBackgroundWork, &wire.BackgroundWorkFrame{}))
	require.NoError(t, sub.Notify(wire.NotifyMessageQueue, &wire.MessageQueueFrame{}))
	require.NoError(t, sub.Notify(wire.NotifyTurnStarted, wire.TurnStartedFrame{}))
	assert.Equal(t, wire.NotifyTurnStarted, (<-sub.ch).Method)
	assert.Empty(t, sub.ch)
}
