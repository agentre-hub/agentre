package chat_svc

import (
	"context"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

type compactCapableRuntime struct{ agentruntime.Runtime }

func (compactCapableRuntime) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapCompact: true}}
}

// Given 对端在这条会话上排了 /compact(压缩那一轮没有用户那一行可认), When 本机一轮收尾
// 把它取走续跑, Then 对端收到「已取走」—— 否则那条一直排着,被用户领回重发就压两遍。
func TestLeftoverTurn_GivenAttachedPeer_ThenPeerLearnsTheBatchWasTaken(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx, _, dbMock := testutils.Database(t)
	dbMock.ExpectBegin()
	dbMock.ExpectCommit()
	sess := chat_entity.Session{ID: 41, ConversationID: convID(41), AgentID: 7, AgentStatus: "running", Status: consts.ACTIVE}
	expectRunningPeerSession(t, deps, sess)
	deps.message.EXPECT().NextSeq(gomock.Any(), int64(41)).Return(3, nil)
	deps.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message) error {
			assert.Equal(t, "assistant", msg.Role)
			msg.ID = 72
			return nil
		})
	deps.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil)
	sub := newRecordingPeerSubscriber()
	_, err := deps.svc.AttachPeerSession(ctx, wire.SessionAttachParams{ConversationID: convID(41)}, sub)
	require.NoError(t, err)

	running := sess
	previous := &chat_entity.Message{ID: 71, SessionID: 41, Role: "assistant", Seq: 2, BlocksJSON: "[]"}
	next := &leftoverTurn{
		svc: deps.svc, sess: &running, runner: compactCapableRuntime{}, previous: previous,
		be:      &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{ID: 11, Type: string(engine_profile_entity.TypeCodex)}},
		stream:  StreamName(41, previous.ID),
		pending: []agentruntime.ConsumedSteer{{QueuedID: "q-c", Text: "/compact"}},
	}
	require.True(t, next.begin(ctx))

	var consumed []agentruntime.ConsumedSteer
	require.Eventually(t, func() bool {
		for _, n := range notificationsOf(sub, wire.NotifyEvent) {
			frame, ok := n.params.(wire.EventFrame)
			if !ok {
				continue
			}
			if sc, ok := frame.Event.(agentruntime.SteerConsumed); ok {
				consumed = sc.Steers
				return true
			}
		}
		return false
	}, time.Second, time.Millisecond, "对端要收到 steer_consumed")
	require.Len(t, consumed, 1)
	assert.Equal(t, "q-c", consumed[0].QueuedID)
}
