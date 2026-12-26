package peerstream

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

func queueSnapshot(revision uint64, ids ...string) turnhandover.Snapshot {
	snap := turnhandover.Snapshot{HostRunID: "run-1", Revision: revision, Queued: []turnhandover.Entry{}, Undelivered: []turnhandover.Entry{}}
	for _, id := range ids {
		snap.Queued = append(snap.Queued, turnhandover.Entry{ID: id, Text: "text of " + id})
	}
	return snap
}

type queueSource struct {
	mu   sync.Mutex
	snap turnhandover.Snapshot
}

func (q *queueSource) MessageQueue(int64) turnhandover.Snapshot {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snap
}

func (*queueSource) MessageQueueHeldBack(int64) bool { return false }

func (q *queueSource) set(snap turnhandover.Snapshot) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.snap = snap
}

// queueRow 是一份队列的版本与编号;终态帧记成 revision 0、没有编号。
type queueRow struct {
	revision uint64
	ids      []string
}

func queueRows(records []peerNotification) []queueRow {
	out := []queueRow{}
	for _, n := range records {
		switch frame := n.params.(type) {
		case *wire.MessageQueueFrame:
			row := queueRow{revision: frame.Revision, ids: []string{}}
			for _, m := range frame.Queued {
				row.ids = append(row.ids, m.QueuedID)
			}
			out = append(out, row)
		case wire.RunResultDoneFrame:
			out = append(out, queueRow{})
		}
	}
	return out
}

func awaitQueueRows(t *testing.T, records func() []peerNotification, want ...queueRow) {
	t.Helper()
	assert.Eventually(t, func() bool { return len(queueRows(records())) >= len(want) }, 5*time.Second, time.Millisecond)
	assert.Equal(t, want, queueRows(records()))
}

// Given 会话排着消息,When 对端接上、队列变化,Then 接上就收到当前的完整一份,之后每次变化一份;
// 迟到的旧版本不发,内容没变的新版本照发(发来插话的一端在等它);再接一次又收到当前的一份。
func TestPublishMessageQueue_GivenAttachedPeer_ThenItGetsTheCurrentQueueAndEveryChangeInOrder(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	source := &queueSource{snap: queueSnapshot(3, "a")}
	deps.svc.WithMessageQueue(source)
	sub := newRecordingPeerSubscriber()
	attachReadyPeer(t, deps, 41, sub)
	awaitQueueRows(t, sub.notifications, queueRow{3, []string{"a"}})
	first := sub.notifications()
	assert.Equal(t, convID(41), first[len(first)-1].params.(*wire.MessageQueueFrame).ConversationID)

	deps.svc.PublishMessageQueue(41, queueSnapshot(5, "a", "b"))
	awaitQueueRows(t, sub.notifications, queueRow{3, []string{"a"}}, queueRow{5, []string{"a", "b"}})
	deps.svc.PublishMessageQueue(41, queueSnapshot(4, "b"))
	deps.svc.PublishMessageQueue(41, queueSnapshot(7, "a", "b"))
	awaitQueueRows(t, sub.notifications, queueRow{3, []string{"a"}}, queueRow{5, []string{"a", "b"}}, queueRow{7, []string{"a", "b"}})
	deps.svc.PublishMessageQueue(41, queueSnapshot(6, "b"))
	deps.svc.PublishMessageQueue(41, queueSnapshot(8))
	want := []queueRow{{3, []string{"a"}}, {5, []string{"a", "b"}}, {7, []string{"a", "b"}}, {8, []string{}}, {9, []string{}}}
	awaitQueueRows(t, sub.notifications, want[:4]...)

	source.set(queueSnapshot(9))
	attachReadyPeer(t, deps, 41, sub)
	awaitQueueRows(t, sub.notifications, want...)
}

// Given 一轮收场时队列没有变、只是版本号被别的会话推高了,Then 终态帧之前不多发一份;随后才到的变化通知
// 版本低一些,也照发。
func TestPublishTurnEnd_GivenNothingChanged_ThenAChangeStillOnItsWayIsNotSwallowed(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	source := &queueSource{snap: queueSnapshot(1, "a")}
	deps.svc.WithMessageQueue(source)
	sub := newRecordingPeerSubscriber()
	attachReadyPeer(t, deps, 41, sub)
	awaitQueueRows(t, sub.notifications, queueRow{1, []string{"a"}})

	source.set(queueSnapshot(9, "a"))
	deps.svc.PublishRunResultDone(41, wire.RunResultDoneFrame{})
	awaitQueueRows(t, sub.notifications, queueRow{1, []string{"a"}}, queueRow{})
	deps.svc.PublishMessageQueue(41, queueSnapshot(5, "a"))
	awaitQueueRows(t, sub.notifications, queueRow{1, []string{"a"}}, queueRow{}, queueRow{5, []string{"a"}})
}

// 执行端重启后版本号从头数起,不能当成旧的丢掉。
func TestPublishMessageQueue_GivenAnotherHostRun_ThenALowerRevisionIsStillNews(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	deps.svc.WithMessageQueue(&queueSource{snap: queueSnapshot(9, "a")})
	sub := newRecordingPeerSubscriber()
	attachReadyPeer(t, deps, 41, sub)
	awaitQueueRows(t, sub.notifications, queueRow{9, []string{"a"}})

	restarted := queueSnapshot(1)
	restarted.HostRunID = "run-2"
	deps.svc.PublishMessageQueue(41, restarted)
	awaitQueueRows(t, sub.notifications, queueRow{9, []string{"a"}}, queueRow{1, []string{}})
}

// Given 变化的通知还没到、一轮已经收场,When 发终态帧,Then 此刻的队列先到。
func TestPublishTurnEnd_GivenAnUnannouncedChange_ThenTheQueueComesFirst(t *testing.T) {
	for name, end := range map[string]func(*Publisher){
		"用户发起的": func(p *Publisher) { p.PublishRunResultDone(41, wire.RunResultDoneFrame{}) },
		"自主续起的": func(p *Publisher) { p.PublishAutonomousTurnDone(41, wire.RunResultDoneFrame{}) },
	} {
		t.Run(name, func(t *testing.T) {
			deps := setupPeerSessionTest(t)
			expectPeerSession41(deps)
			source := &queueSource{snap: queueSnapshot(1, "a")}
			deps.svc.WithMessageQueue(source)
			sub := newRecordingPeerSubscriber()
			attachReadyPeer(t, deps, 41, sub)
			awaitQueueRows(t, sub.notifications, queueRow{1, []string{"a"}})

			source.set(queueSnapshot(2))
			end(deps.svc)
			awaitQueueRows(t, sub.notifications, queueRow{1, []string{"a"}}, queueRow{2, []string{}}, queueRow{})
		})
	}
}

// Given 一个写不动的对端,When 队列变了很多次、中间一轮收了场,Then 排着的只剩终态帧前后各一份。
func TestPublishMessageQueue_GivenStalledPeer_ThenOnlyTheLatestWaits(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	source := &queueSource{snap: queueSnapshot(1)}
	deps.svc.WithMessageQueue(source)
	stalled := &blockingPeerSubscriber{released: make(chan struct{}), notified: make(chan struct{}, 1)}
	attachReadyPeer(t, deps, 41, stalled)
	t.Cleanup(func() { close(stalled.released) })
	value, _ := deps.svc.peerPublications.Load(int64(41))
	publication := value.(*peerSessionPublication)
	pending := func() (out []peerNotification) {
		publication.mu.Lock()
		defer publication.mu.Unlock()
		for _, sub := range publication.subscribers {
			for _, n := range sub.pending {
				out = append(out, peerNotification(n))
			}
		}
		return out
	}
	require.Eventually(t, func() bool { return len(pending()) == 0 }, 5*time.Second, time.Millisecond, "第一份卡在路上")

	change := func(revision uint64, ids ...string) {
		source.set(queueSnapshot(revision, ids...))
		deps.svc.PublishMessageQueue(41, source.MessageQueue(41))
	}
	for i := range uint64(20) {
		change(10+i, "a", string(rune('a'+i)))
		publishPeerDurableFrame(t, deps.svc, 41, int64(100+i), "text")
	}
	deps.svc.PublishRunResultDone(41, wire.RunResultDoneFrame{})
	for i := range uint64(20) {
		change(40+i, string(rune('a'+i)))
	}

	assert.Equal(t, []queueRow{{29, []string{"a", "t"}}, {}, {59, []string{"t"}}}, queueRows(pending()))
}

// 队列一边变、对端一边接上与离开:每个对端收到的版本只增不减,最后一份是最新的。
func TestPublishMessageQueue_GivenChangesWhilePeersAttach_ThenEveryPeerEndsUpCurrent(t *testing.T) {
	deps := setupPeerSessionTest(t)
	expectPeerSession41(deps)
	var table turnhandover.Table[any]
	deps.svc.WithMessageQueue(tableQueue{&table})
	table.Observe(deps.svc.PublishMessageQueue)
	const peers, changes = 8, 40
	var wg sync.WaitGroup
	subs := make([]*peerRecordingSubscriber, peers)
	for i := range subs {
		subs[i] = newRecordingPeerSubscriber()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := deps.svc.AttachPeerSession(context.Background(), wire.SessionAttachParams{ConversationID: convID(41)}, subs[i])
			assert.NoError(t, err)
		}()
	}
	for worker := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range changes {
				id := string(rune('a'+worker)) + string(rune('A'+i))
				table.Accept(41, turnhandover.Message{ID: id})
				table.Update(41, id, agentruntime.DeliveryProfile{}, "", agentruntime.SteerReceipt{})
				table.Take(41, id)
			}
		}()
	}
	wg.Wait()
	table.Accept(41, turnhandover.Message{ID: "last"})
	table.Update(41, "last", agentruntime.DeliveryProfile{}, "", agentruntime.SteerReceipt{})
	for _, sub := range subs {
		assert.Eventually(t, func() bool {
			rows := queueRows(sub.notifications())
			return len(rows) > 0 && len(rows[len(rows)-1].ids) == 1 && rows[len(rows)-1].ids[0] == "last"
		}, 5*time.Second, time.Millisecond)
		var revision uint64
		for _, row := range queueRows(sub.notifications()) {
			assert.GreaterOrEqual(t, row.revision, revision)
			revision = row.revision
		}
	}
}

type tableQueue struct{ table *turnhandover.Table[any] }

func (tableQueue) MessageQueueHeldBack(int64) bool { return false }

func (q tableQueue) MessageQueue(sessionID int64) turnhandover.Snapshot {
	return q.table.Snapshot(sessionID)
}

func TestPeerSessions_GivenQueuedMessages_ThenTheSummaryCountsThem(t *testing.T) {
	deps := setupPeerSessionTest(t)
	ctx := context.Background()
	snap := queueSnapshot(1, "a", "b")
	snap.Undelivered = []turnhandover.Entry{{ID: "c"}}
	deps.svc.WithMessageQueue(&queueSource{snap: snap})
	agent := agentForPeerSession()
	agent.Name, agent.SyncID = "Release captain", "01HXAGENTIDENTITY0000000000"
	deps.agent.EXPECT().List(ctx).Return([]*agent_entity.Agent{agent}, nil)
	deps.engine.EXPECT().Find(ctx, int64(11)).Return(nil, nil).AnyTimes()
	deps.session.EXPECT().ListIndexPaged(ctx, peerListFilter(""), 0, math.MaxInt).Return([]*chat_entity.Session{
		{ID: 41, ConversationID: convID(41), AgentID: 7, Title: "a", AgentStatus: "idle", Status: consts.ACTIVE},
	}, nil)

	list, err := deps.svc.ListPeerSessions(ctx, wire.SessionListParams{})
	require.NoError(t, err)
	require.Len(t, list.Sessions, 1)
	assert.Equal(t, 3, list.Sessions[0].QueuedMessages)
}
