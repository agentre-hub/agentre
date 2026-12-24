package chat_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/protorpctest"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
)

// perSessionRuntime 是本机登记的那一份：0 是通常的情况，其余按会话。
type perSessionRuntime struct {
	agentruntime.Runtime
	profiles map[int64]agentruntime.DeliveryProfile
}

func (r perSessionRuntime) DeliveryProfile(sessionID int64) agentruntime.DeliveryProfile {
	return r.profiles[sessionID]
}

func modes(m ...agentruntime.DeliveryMode) agentruntime.DeliveryProfile {
	return agentruntime.DeliveryProfile{Modes: m}
}

func TestSessionDelivery(t *testing.T) {
	const bt = engine_profile_entity.TypeClaudeCode
	ctx := context.Background()
	usual, own := modes(agentruntime.DeliverInsert, agentruntime.DeliverNow), modes(agentruntime.DeliverAfterTurn)
	t.Cleanup(agentruntime.SwapRuntimeForTest(bt, perSessionRuntime{profiles: map[int64]agentruntime.DeliveryProfile{0: usual, 41: own}}))

	t.Run("本机的会话问本机的 runtime", func(t *testing.T) {
		svc := &chatSvc{emitter: NoopEmitter{}}
		assert.Equal(t, own, svc.SessionDelivery(ctx, &chat_entity.Session{ID: 41}, bt))
	})

	remote := &chat_entity.Session{ID: 41, ConversationID: convID(41), Status: consts.ACTIVE, ExecDeviceFingerprint: testDeviceFingerprint(7)}
	t.Run("另一台设备上的会话在没有连接时不拨号，按通常的情况答", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		installPairedDevice(t, ctrl, 7)
		svc := &chatSvc{emitter: NoopEmitter{}}
		svc.setConnPoolForTest(mock_remote_device_svc.NewMockConnPool(ctrl)) // 任何 Borrow 都是 unexpected call
		assert.Equal(t, usual, svc.SessionDelivery(ctx, remote, bt))
	})

	t.Run("连着那台设备时问它，问不到就用它上一次的答法", func(t *testing.T) {
		deps := setupPeerSessionTest(t)
		ctrl := gomock.NewController(t)
		installPairedDevice(t, ctrl, 7)
		deps.session.EXPECT().UpdateExecDaemon(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		deps.session.EXPECT().Find(gomock.Any(), int64(41)).Return(remote, nil).AnyTimes()

		theirs := agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{agentruntime.DeliverInsert}, WithdrawInserted: true, ImagesMidTurn: true}
		var asked []wire.CapabilitiesParams
		var failure error
		rec := newRecordingDaemonClient()
		for range 3 { // 借连接时的预取、按会话问一次、再问一次
			rec.expect(wire.MethodCapabilities, func(params, result any) error {
				asked = append(asked, params.(wire.CapabilitiesParams))
				*(result.(*wire.CapabilitiesResult)) = wire.CapabilitiesResult{Delivery: theirs}
				return failure
			})
		}
		pool := mock_remote_device_svc.NewMockConnPool(ctrl)
		lease := mock_remote_device_svc.NewMockLease(ctrl)
		pool.EXPECT().Borrow(gomock.Any(), int64(7)).Return(lease, nil)
		lease.EXPECT().Client().Return(protorpctest.WrapConnection(rec)).AnyTimes()
		lease.EXPECT().Closed().Return(make(chan struct{})).AnyTimes()
		lease.EXPECT().Release().AnyTimes()
		svc := deps.svc
		svc.setConnPoolForTest(pool)
		_, release, err := svc.borrowRemoteRuntimeForTurn(ctx, &engine_profile_entity.Backend{
			EngineProfile:     engine_profile_entity.EngineProfile{ID: 12, Type: string(bt)},
			DeviceFingerprint: testDeviceFingerprint(7),
		}, 41)
		require.NoError(t, err)
		release()

		asked = nil
		got, err := svc.PeerSessionDelivery(ctx, convID(41), bt)
		require.NoError(t, err)
		assert.Equal(t, theirs, got)
		assert.Equal(t, []wire.CapabilitiesParams{{BackendType: string(bt), ConversationID: convID(41)}}, asked)

		failure = errors.New("gone")
		assert.Equal(t, theirs, svc.SessionDelivery(ctx, remote, bt))

		got, err = svc.PeerSessionDelivery(ctx, convID(404), bt)
		require.NoError(t, err)
		assert.Equal(t, usual, got, "本机不认识的对话按通常的情况答")
	})
}
