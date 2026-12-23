package peerstream

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
)

type fakeWork struct {
	counts  map[int64]bgwork.Counts
	outside int64
}

func (f *fakeWork) Counts(sessionID int64) bgwork.Counts { return f.counts[sessionID] }
func (f *fakeWork) SessionsWorkingOutsideTurns(context.Context) (int64, error) {
	return f.outside, nil
}

func pushedWork(sub interface{ notifications() []peerNotification }) []wire.BackgroundWork {
	var out []wire.BackgroundWork
	for _, n := range sub.notifications() {
		if frame, ok := n.params.(*wire.BackgroundWorkFrame); ok && n.method == wire.NotifyBackgroundWork {
			if frame.ConversationID == convID(41) {
				out = append(out, frame.Work)
			}
		}
	}
	return out
}

// Given 会话有后台工作 When 对端接上、之后工作结束
// Then 接上就收到当前值,变化时再收到完整的新值。
func TestPublishBackgroundWork_GivenAttachedPeer_ThenItGetsTheCurrentValueAndEveryChange(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	work := &fakeWork{counts: map[int64]bgwork.Counts{41: {Agents: 1, Commands: 2}}}
	deps.svc.WithBackgroundWork(work)
	sub := newRecordingPeerSubscriber()
	attachReadyPeer(t, deps, 41, sub)
	require.Eventually(t, func() bool { return len(pushedWork(sub)) == 1 }, 2*time.Second, time.Millisecond)

	work.counts = nil
	deps.svc.PublishBackgroundWork(41)

	require.Eventually(t, func() bool { return len(pushedWork(sub)) == 2 }, 2*time.Second, time.Millisecond)
	assert.Equal(t, []wire.BackgroundWork{{Agents: 1, Commands: 2}, {}}, pushedWork(sub))
}

func TestPeerSessions_GivenBackgroundWork_ThenListAndCountsReportIt(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	deps.svc.WithBackgroundWork(&fakeWork{counts: map[int64]bgwork.Counts{41: {Agents: 1}}, outside: 1})
	agent := agentForPeerSession()
	agent.Name, agent.SyncID = "Release captain", "01HXAGENTIDENTITY0000000000"
	deps.agent.EXPECT().List(ctx).Return([]*agent_entity.Agent{agent}, nil)
	deps.engine.EXPECT().Find(ctx, int64(11)).Return(nil, nil).AnyTimes()
	deps.session.EXPECT().ListIndexPaged(ctx, peerListFilter(""), 0, math.MaxInt).Return([]*chat_entity.Session{
		{ID: 41, ConversationID: convID(41), AgentID: 7, Title: "a", AgentStatus: "idle", Status: consts.ACTIVE},
		{ID: 42, ConversationID: convID(42), AgentID: 7, Title: "b", AgentStatus: "idle", Status: consts.ACTIVE},
	}, nil)
	deps.session.EXPECT().CountIndex(ctx, peerListFilter("")).Return(int64(9), nil)
	deps.session.EXPECT().CountActive(ctx, []string{"running"}).Return(int64(2), nil)
	deps.session.EXPECT().CountActive(ctx, []string{"waiting"}).Return(int64(1), nil)

	list, err := deps.svc.ListPeerSessions(ctx, wire.SessionListParams{})
	require.NoError(t, err)
	require.Len(t, list.Sessions, 2)
	assert.Equal(t, &wire.BackgroundWork{Agents: 1}, list.Sessions[0].BackgroundWork)
	assert.Nil(t, list.Sessions[1].BackgroundWork)

	counts, err := deps.svc.CountPeerSessions(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(3), counts.Running, "主对话结束、AI 还在后台干活的会话也算在跑")
	assert.Equal(t, int64(1), counts.Waiting)
}
