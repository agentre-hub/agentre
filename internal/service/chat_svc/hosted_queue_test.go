package chat_svc

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// hostedConn 是桌面端到假 agentred 的一条连接;run 是握手时得知的进程号。
type hostedConn struct {
	*gitStateProtoClient
	run    string
	server *protorpc.Conn
}

func (c *hostedConn) HostRunID() string { return c.run }

// hostedDaemon 是一台说真协议的假 agentred:一条会话,队列由用例摆好。
type hostedDaemon struct {
	mu        sync.Mutex
	conn      *hostedConn
	summary   *agentrewire.SessionSummary
	queue     turnhandover.Snapshot
	attached  int
	steered   []*agentrewire.RuntimeSteerRequest
	claims    []*agentrewire.RuntimeCancelSteerRequest
	onSteer   func(*hostedConn) error
	onPull    func()
	onClaim   func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error)
	undeliver int32
	// gaveUp 让桌面端下一次试着重连时就放弃,不必等满约一分钟的退避表;refused 数着被这样回绝了几次。
	gaveUp  bool
	refused int
	// interrupted 让接管被拒,像刚重启过的 agentred 对中断态会话那样。
	interrupted bool
	// hangUp 在用例结束、连接关掉之前停下桌面端的 runtime,不然它会一直重连到别的用例里去。
	hangUp func()
}

func (d *hostedDaemon) dial(t *testing.T, run string) *hostedConn {
	t.Helper()
	registry := protorpc.NewRegistry()
	conn := &hostedConn{run: run}
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST, func(*agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		return &agentrewire.SessionListResponse{Sessions: []*agentrewire.SessionSummary{d.summary}}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH, func(r *agentrewire.SessionAttachRequest) (*agentrewire.SessionAttachResponse, error) {
		d.mu.Lock()
		d.attached++
		state, queue, interrupted := d.summary.GetLifecycleState(), d.queue, d.interrupted
		d.mu.Unlock()
		if interrupted {
			return nil, &rpcerror.Error{Code: wire.ErrCodeNoActiveTurn}
		}
		if err := d.push(conn, queue); err != nil {
			return nil, err
		}
		return &agentrewire.SessionAttachResponse{ConversationId: r.GetConversationId(), LifecycleState: state, LatestSeq: 5}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL, func(*agentrewire.SessionPullRequest) (*agentrewire.SessionPullResponse, error) {
		d.mu.Lock()
		onPull := d.onPull
		d.mu.Unlock()
		if onPull != nil {
			onPull()
		}
		return &agentrewire.SessionPullResponse{OldestSeq: 1}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS, func(*agentrewire.SessionPendingWaitersRequest) (*agentrewire.SessionPendingWaitersResponse, error) {
		return &agentrewire.SessionPendingWaitersResponse{}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES, func(*agentrewire.RuntimeCapabilitiesRequest) (*agentrewire.RuntimeCapabilitiesResponse, error) {
		return &agentrewire.RuntimeCapabilitiesResponse{}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER, func(r *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
		d.mu.Lock()
		d.steered = append(d.steered, r)
		onSteer := d.onSteer
		d.mu.Unlock()
		if onSteer != nil {
			if err := onSteer(conn); err != nil {
				return nil, err
			}
		}
		return &agentrewire.RuntimeSteerResponse{QueuedId: r.GetQueuedId(), Mode: "insert", State: "waiting_step", Cancellable: true}, nil
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CANCEL_STEER, func(r *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
		d.mu.Lock()
		d.claims = append(d.claims, r)
		onClaim := d.onClaim
		d.mu.Unlock()
		return onClaim(r)
	})
	handle(registry, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_ABORT, func(*agentrewire.RuntimeAbortRequest) (*agentrewire.RuntimeAbortResponse, error) {
		return &agentrewire.RuntimeAbortResponse{TurnKind: string(agentruntime.TurnKindUser), Undelivered: d.undeliver}, nil
	})
	a, b, done, once := make(chan []byte, 64), make(chan []byte, 64), make(chan struct{}), &sync.Once{}
	clientConn := protorpc.NewConn(&gitStateProtoPipe{in: a, out: b, done: done, once: once}, protorpc.NewRegistry())
	conn.server = protorpc.NewConn(&gitStateProtoPipe{in: b, out: a, done: done, once: once}, registry)
	conn.gitStateProtoClient = &gitStateProtoClient{conn: clientConn, done: done}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		if d.hangUp != nil {
			d.hangUp()
		}
		cancel()
		_ = clientConn.Close()
	})
	go clientConn.Serve(ctx)
	go conn.server.Serve(ctx)
	return conn
}

func handle[Req any, Resp proto.Message, PReq interface {
	*Req
	proto.Message
}](registry *protorpc.Registry, method agentrewire.RpcMethod, fn func(PReq) (Resp, error)) {
	protorpc.RegisterMethod(registry, uint32(method), func() PReq { return new(Req) }, func(_ context.Context, r PReq) (Resp, error) { return fn(r) })
}

func (d *hostedDaemon) push(conn *hostedConn, snap turnhandover.Snapshot) error {
	n, err := protowire.WireNotificationToProto(wire.NotifyMessageQueue, protowire.MessageQueueFrameOf(execConvID(hostedSession), snap))
	if err != nil {
		return err
	}
	return conn.server.Notify(n)
}

// change 让队列变成 snap 并推给连着的桌面端。
func (d *hostedDaemon) change(t *testing.T, snap turnhandover.Snapshot) {
	t.Helper()
	d.mu.Lock()
	d.queue = snap
	conn := d.conn
	d.mu.Unlock()
	require.NoError(t, d.push(conn, snap))
}

// queueLog 记下界面收到的每一份队列。
type queueLog struct {
	mu   sync.Mutex
	seen []ChatMessageQueue
}

func (l *queueLog) Emit(_ context.Context, name string, payload any) {
	if name == MessageQueueEvent {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.seen = append(l.seen, payload.(ChatMessageQueue))
	}
}

func (l *queueLog) all() []ChatMessageQueue {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen)
}

func (l *queueLog) await(t *testing.T, want turnhandover.Snapshot) {
	t.Helper()
	require.Eventually(t, func() bool {
		all := l.all()
		return len(all) > 0 && assert.ObjectsAreEqual(ChatMessageQueue{SessionID: hostedSession, Snapshot: want}, all[len(all)-1])
	}, 5*time.Second, 2*time.Millisecond, "want %+v, got %+v", want, l.all())
}

type slowRead struct{ entered, release chan struct{} }

type hostedRig struct {
	*peerSessionTestDeps
	svc    *chatSvc
	daemon *hostedDaemon
	log    *queueLog
	// held 数着桌面端此刻占着几条连接引用。
	held atomic.Int32
	// unreadable 让会话行读不出来:引擎自己开的一轮因此只抽干事件,不必摆好落库那一套。
	unreadable atomic.Bool
	// slowRead 非空时,下一次读会话行先交出一个信号,等到放行才返回。
	slowRead atomic.Pointer[slowRead]
	// runtimes 是补齐时用过的;断线后连接池可能已经不认得它们。
	runtimes []*remote.Runtime
}

const (
	hostedDevice  = int64(7)
	hostedSession = int64(42)
)

// newHostedRig 是一台桌面端和它配对的 agentred:会话 hostedSession 在那边执行,lifecycle 是它此刻的状态。
func newHostedRig(t *testing.T, lifecycle string, queue turnhandover.Snapshot) *hostedRig {
	t.Helper()
	deps := setupPeerSessionTest(t)
	ctrl := gomock.NewController(t)
	installPairedDevice(t, ctrl, hostedDevice)
	log := &queueLog{}
	rig := &hostedRig{peerSessionTestDeps: deps, svc: NewChat(log).(*chatSvc), log: log, daemon: &hostedDaemon{
		queue: queue,
		summary: &agentrewire.SessionSummary{
			ConversationId: execConvID(hostedSession), LifecycleState: lifecycle, LatestSeq: 5,
			QueuedMessages: int32(len(queue.Queued) + len(queue.Undelivered)), // #nosec G115 -- 用例里的几条
		},
	}}
	rig.daemon.conn = rig.daemon.dial(t, "run-a")
	row := &chat_entity.Session{
		ID: hostedSession, ConversationID: execConvID(hostedSession), AgentID: 9, AgentStatus: "running", Status: consts.ACTIVE, Title: "t",
		EngineProfileID: 3, ExecDeviceID: hostedDevice, ExecDeviceFingerprint: testDeviceFingerprint(hostedDevice), EventCursor: 5,
	}
	deps.session.EXPECT().ListRemoteExecSessions(gomock.Any()).Return([]*chat_entity.Session{row}, nil).AnyTimes()
	deps.session.EXPECT().Find(gomock.Any(), int64(hostedSession)).DoAndReturn(func(context.Context, int64) (*chat_entity.Session, error) {
		if slow := rig.slowRead.Swap(nil); slow != nil {
			close(slow.entered)
			<-slow.release
		}
		if rig.unreadable.Load() {
			return nil, errors.New("database is locked")
		}
		copied := *row
		return &copied, nil
	}).AnyTimes()
	deps.session.EXPECT().UpdateEventCursor(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	deps.session.EXPECT().UpdateExecDaemon(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	deps.session.EXPECT().ResetActiveSessionsByIDs(gomock.Any(), gomock.Any()).Return(int64(0), nil).AnyTimes()
	deps.session.EXPECT().Update(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	deps.agent.EXPECT().Find(gomock.Any(), int64(9)).Return(&agent_entity.Agent{ID: 9, EngineProfileID: 3, Status: consts.ACTIVE}, nil).AnyTimes()
	deps.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(3)).Return(&engine_profile_entity.EngineProfile{
		ID: 3, Type: string(engine_profile_entity.TypeClaudeCode), EnvJSON: "{}", Status: consts.ACTIVE,
	}, nil).AnyTimes()
	deps.message.EXPECT().List(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	deps.message.EXPECT().ListMeta(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
	deps.message.EXPECT().FillBlocks(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	pool := mock_remote_device_svc.NewMockConnPool(ctrl)
	pool.EXPECT().Borrow(gomock.Any(), hostedDevice).DoAndReturn(func(context.Context, int64) (remote_device_svc.Lease, error) {
		rig.daemon.mu.Lock()
		conn, gaveUp := rig.daemon.conn, rig.daemon.gaveUp
		if gaveUp {
			rig.daemon.refused++
		}
		rig.daemon.mu.Unlock()
		if gaveUp {
			return nil, remote_device_svc.ErrPoolClosed
		}
		if conn == nil {
			return nil, errors.New("offline")
		}
		select {
		case <-conn.Closed():
			return nil, errors.New("offline")
		default:
		}
		var once sync.Once
		lease := mock_remote_device_svc.NewMockLease(ctrl)
		lease.EXPECT().Client().Return(client.ProtobufConnection(conn)).AnyTimes()
		lease.EXPECT().Closed().Return(conn.Closed()).AnyTimes()
		lease.EXPECT().Release().Do(func() { once.Do(func() { rig.held.Add(-1) }) }).AnyTimes()
		rig.held.Add(1)
		return lease, nil
	}).AnyTimes()
	rig.svc.setConnPoolForTest(pool)
	rig.daemon.hangUp = func() {
		for _, rt := range append(rig.runtimes, rig.svc.peekRemoteRuntime(hostedDevice)) {
			if rt != nil {
				_ = rt.Close()
			}
		}
	}
	return rig
}

func (r *hostedRig) catchUp(t *testing.T) {
	t.Helper()
	require.NoError(t, r.svc.CatchUpRemoteSessions(context.Background()))
	r.runtimes = append(r.runtimes, r.svc.peekRemoteRuntime(hostedDevice))
	r.daemon.mu.Lock()
	holding := len(r.daemon.queue.Queued)+len(r.daemon.queue.Undelivered) > 0
	r.daemon.mu.Unlock()
	if holding {
		// 占连接在自己的 goroutine 里做;不等它,用例结束、替身换掉之后它才跑到。
		require.Eventually(t, func() bool { return r.svc.workHeld(hostedSession) }, 5*time.Second, time.Millisecond)
	}
}

func hostedSnapshot(run string, revision uint64, queued, undelivered []string) turnhandover.Snapshot {
	entries := func(ids []string) []turnhandover.Entry {
		out := make([]turnhandover.Entry, 0, len(ids))
		for _, id := range ids {
			out = append(out, turnhandover.Entry{
				ID: id, Text: "text of " + id, ImageCount: 1,
				Source: turnhandover.Source{Device: "sha256:phone", Name: "手机", Origin: &agentruntime.TurnOrigin{Kind: "agrctl"}},
				Delivery: turnhandover.Delivery{
					Mode: agentruntime.DeliverInsert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true,
				},
			})
		}
		return out
	}
	return turnhandover.Snapshot{HostRunID: run, Revision: revision, Queued: entries(queued), Undelivered: entries(undelivered)}
}

func errCodeOf(t *testing.T, err error) int {
	t.Helper()
	var coded *httputils.Error
	require.ErrorAs(t, err, &coded)
	return coded.Code
}

// Given 桌面端刚启动,agentred 上一条闲置会话里有别人发的、没送到的消息 When 补齐
// Then 那份队列一字不改到达本机界面、清单与附着的对端,连接一直占着;在别处处理掉之后各处都清空、连接放掉。
func TestHostedQueue_AnIdleSessionShowsWhatTheHostHoldsUntilItIsHandled(t *testing.T) {
	held := hostedSnapshot("run-a", 4, []string{"q1"}, []string{"u1", "u2"})
	rig := newHostedRig(t, wire.SessionLifecycleIdle, held)
	peer := newQueueRecorder()
	rig.attach(t, peer)
	assert.Empty(t, peer.all(), "还没问到那边的队列,不能替它说是空的")

	rig.catchUp(t)
	rig.log.await(t, held)
	assert.Equal(t, held, rig.svc.messageQueueOf(hostedSession))
	assert.Equal(t, []ChatMessageQueue{{SessionID: hostedSession, Snapshot: held}}, rig.svc.MessageQueues(context.Background()))
	peer.await(t, held)
	late := newQueueRecorder()
	rig.attach(t, late)
	late.await(t, held)
	require.Eventually(t, func() bool { return rig.svc.remoteRuntimeCount(hostedDevice) == 1 }, 5*time.Second, 2*time.Millisecond)
	assert.Equal(t, int32(1), rig.held.Load(), "还有没处理的消息,连接要占着")

	empty := hostedSnapshot("run-a", 5, nil, nil)
	rig.daemon.change(t, empty)
	rig.log.await(t, empty)
	peer.await(t, empty)
	assert.Empty(t, rig.svc.MessageQueues(context.Background()))
	require.Eventually(t, func() bool { return rig.held.Load() == 0 }, 5*time.Second, 2*time.Millisecond, "处理完就放掉")
}

// Given 闲置会话还有未发送的 When 连接断开,重连上的是重启过的 agentred
// Then 断开期间留着最后看到的,之后得到带新进程号的空队列,连接放掉。
func TestHostedQueue_ARestartedHostHoldsNothing(t *testing.T) {
	held := hostedSnapshot("run-a", 4, nil, []string{"u1"})
	rig := newHostedRig(t, wire.SessionLifecycleIdle, held)
	rig.catchUp(t)
	rig.log.await(t, held)
	require.Eventually(t, func() bool { return rig.svc.workHeld(hostedSession) }, 5*time.Second, 2*time.Millisecond)

	rig.daemon.mu.Lock()
	old := rig.daemon.conn
	rig.daemon.conn = nil
	rig.daemon.mu.Unlock()
	_ = old.server.Close()
	require.Never(t, func() bool { return !assert.ObjectsAreEqual(held, rig.svc.messageQueueOf(hostedSession)) }, 100*time.Millisecond, 10*time.Millisecond)

	rig.daemon.mu.Lock()
	rig.daemon.conn = rig.daemon.dial(t, "run-b")
	rig.daemon.queue = hostedSnapshot("run-b", 0, nil, nil)
	rig.daemon.summary.LifecycleState, rig.daemon.summary.QueuedMessages = wire.SessionLifecycleInterrupted, 0
	rig.daemon.mu.Unlock()
	rig.log.await(t, hostedSnapshot("run-b", 0, nil, nil))
	require.Eventually(t, func() bool { return rig.held.Load() == 0 }, 5*time.Second, 2*time.Millisecond)
}

// Given 会话正在 agentred 上跑一轮 When 本机界面、别的设备、agrctl 各插一句
// Then 编号与来源交给 agentred;界面只显示它给的队列,本机不另发一份。
func TestHostedQueue_SteersCarryTheirSubmitterAndTheHostSpeaksForTheQueue(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleRunning, hostedSnapshot("run-a", 0, nil, nil))
	rig.catchUp(t)
	rig.log.await(t, hostedSnapshot("run-a", 0, nil, nil))
	ctx := context.Background()

	got, err := rig.svc.Enqueue(ctx, &EnqueueRequest{SessionID: hostedSession, QueuedID: "mine", Text: "本机"})
	require.NoError(t, err)
	assert.Equal(t, "mine", got.QueuedID)
	_, err = rig.svc.EnqueuePeerSession(ctx, wire.SteerParams{ConversationID: execConvID(hostedSession), QueuedID: "theirs", Text: "手机"},
		PeerSessionSource{Device: "sha256:phone", Name: "手机"})
	require.NoError(t, err)
	_, err = rig.svc.SteerCtlConversation(ctx, hostedSession, "脚本")
	require.NoError(t, err)

	rig.daemon.mu.Lock()
	steered := slices.Clone(rig.daemon.steered)
	rig.daemon.mu.Unlock()
	require.Len(t, steered, 3)
	assert.Equal(t, []string{"mine", "", ""}, []string{steered[0].GetQueuedId(), steered[0].GetSourceDevice(), steered[0].GetOrigin().GetKind()})
	assert.Equal(t, []string{"theirs", "sha256:phone", "手机"}, []string{steered[1].GetQueuedId(), steered[1].GetSourceDevice(), steered[1].GetSourceDeviceName()})
	assert.Equal(t, "agrctl", steered[2].GetOrigin().GetKind())
	assert.Len(t, rig.log.all(), 1, "收没收下、排成什么样由 agentred 说")

	host := hostedSnapshot("run-a", 3, []string{"mine", "theirs"}, []string{"other"})
	rig.daemon.change(t, host)
	rig.log.await(t, host)

	rig.daemon.undeliver = 1 // 停止期间又被读走了一条
	undelivered, err := rig.svc.StopPeerSession(ctx, execConvID(hostedSession))
	require.NoError(t, err)
	assert.Equal(t, 1, undelivered, "条数以 agentred 的应答为准")
	assert.Equal(t, host, rig.svc.messageQueueOf(hostedSession), "停止不在本机另记一份未发送")
}

// Given 会话在 agentred 上跑着、还排着两条 When agrctl stop 停下它 Then 不先撤:停止自己会把排着的转成未发送,
// 先撤掉它们就没有了;条数是停下之后 agentred 报的。桌面端刚启动、还没接上那边的队列时也一样。
func TestHostedQueue_AgrctlStopReportsWhatTheHostCounted(t *testing.T) {
	for name, caughtUp := range map[string]bool{"已经接上": true, "刚启动": false} {
		t.Run(name, func(t *testing.T) {
			host := hostedSnapshot("run-a", 3, []string{"a", "b"}, nil)
			rig := newHostedRig(t, wire.SessionLifecycleRunning, host)
			rig.daemon.onClaim = func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
				return &agentrewire.RuntimeCancelSteerResponse{Removed: []string{"a", "b"}}, nil
			}
			if caughtUp {
				rig.catchUp(t)
				rig.log.await(t, host)
			}
			rig.daemon.undeliver = 1 // 停止期间又被读走了一条

			undelivered, err := rig.svc.DiscardCtlSteers(context.Background(), hostedSession)
			require.NoError(t, err)
			assert.Empty(t, rig.daemon.claims)
			if !caughtUp {
				rig.catchUp(t)
			}
			stopped, err := rig.svc.Stop(context.Background(), &StopRequest{SessionID: hostedSession})
			require.NoError(t, err)
			assert.Equal(t, 1, stopped.Undelivered)
			assert.Zero(t, undelivered(context.Background()), "本机不另数一份")
		})
	}
}

// Given 插话送出后断线、没发出去、被拒绝 When 交给 agentred Then 只有不知道收没收到的那一种报「连接已断开」。
func TestHostedQueue_ALostSteerIsToldApartFromOneThatWasNotSent(t *testing.T) {
	enqueue := func(t *testing.T, onSteer func(*hostedConn) error) int {
		rig := newHostedRig(t, wire.SessionLifecycleRunning, hostedSnapshot("run-a", 0, nil, nil))
		rig.daemon.onSteer = onSteer
		rig.catchUp(t)
		_, err := rig.svc.Enqueue(context.Background(), &EnqueueRequest{SessionID: hostedSession, QueuedID: "q1", Text: "hi"})
		require.Error(t, err)
		assert.Empty(t, rig.svc.messageQueueOf(hostedSession).Undelivered)
		return errCodeOf(t, err)
	}
	for name, tc := range map[string]struct {
		want    int
		onSteer func(*hostedConn) error
	}{
		"应答前断线": {code.RemoteRunnerConnectionLost, func(c *hostedConn) error { return c.server.Close() }},
		"没有轮次":  {code.ChatSteerNoActive, func(*hostedConn) error { return &rpcerror.Error{Code: wire.ErrCodeNoActiveTurn} }},
		"编号用过":  {code.ChatQueuedIDExists, func(*hostedConn) error { return &rpcerror.Error{Code: rpcerror.CodeInvalidParams} }},
		"拒绝":    {code.ChatSteerInternal, func(*hostedConn) error { return &rpcerror.Error{Code: rpcerror.CodeInternal} }},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, tc.want, enqueue(t, tc.onSteer)) })
	}
}

// Given 对端的插话交给 agentred 之后断了线,When 重新连上,Then 对端(包括补齐途中才接上的)要等这台桌面端补齐了
// 对话才收到那时的队列——早了它会把已经送达的当成没送到、让用户重发;队列与断线前一样时也收到一份,本机界面
// 同样,否则它们一直不知道。
func TestHostedQueue_APeerLearnsWhatBecameOfALostSteerOnceCaughtUp(t *testing.T) {
	before := hostedSnapshot("run-a", 4, nil, nil)
	for name, after := range map[string]turnhandover.Snapshot{
		"没收到":     before,
		"收下后已经送达": hostedSnapshot("run-a", 6, nil, nil),
	} {
		t.Run(name, func(t *testing.T) {
			rig := newHostedRig(t, wire.SessionLifecycleRunning, before)
			rig.catchUp(t)
			rig.log.await(t, before)
			rig.svc.activeCancels.Store(hostedSession, &activeTurnControl{})
			t.Cleanup(func() { rig.svc.activeCancels.Delete(hostedSession) })
			peer := newQueueRecorder()
			rig.attach(t, peer)
			peer.await(t, before)

			rig.daemon.mu.Lock()
			rig.daemon.onSteer = func(c *hostedConn) error { return c.server.Close() }
			rig.daemon.mu.Unlock()
			_, err := rig.svc.EnqueuePeerSession(context.Background(),
				wire.SteerParams{ConversationID: execConvID(hostedSession), QueuedID: "q1", Text: "hi"}, PeerSessionSource{Device: "sha256:phone"})
			require.Equal(t, code.RemoteRunnerConnectionLost, errCodeOf(t, err))
			require.Eventually(t, func() bool { return rig.svc.sessionConnState(hostedSession) == remote.ConnStateReconnecting }, 5*time.Second, time.Millisecond)

			pulling, pulled := make(chan struct{}, 8), make(chan struct{})
			rig.daemon.mu.Lock()
			rig.daemon.onPull = func() { pulling <- struct{}{}; <-pulled }
			rig.daemon.queue = after
			rig.daemon.conn = rig.daemon.dial(t, "run-a")
			rig.daemon.mu.Unlock()
			select {
			case <-pulling:
			case <-time.After(30 * time.Second):
				t.Fatal("没有重新连上")
			}
			late := newQueueRecorder()
			rig.attach(t, late)
			assert.Never(t, func() bool { return len(peer.all()) > 1 || len(late.all()) > 0 }, 50*time.Millisecond, 5*time.Millisecond, "对话还没补齐")
			shown := len(rig.log.all())
			close(pulled)
			require.Eventually(t, func() bool { return len(peer.all()) > 1 && len(late.all()) > 0 }, 5*time.Second, 2*time.Millisecond)
			assert.Equal(t, []turnhandover.Snapshot{before, after}, peer.all())
			assert.Equal(t, []turnhandover.Snapshot{after}, late.all())
			require.Eventually(t, func() bool { return len(rig.log.all()) > shown }, 5*time.Second, 2*time.Millisecond, "本机界面也在等这一份")
			rig.log.await(t, after)
		})
	}
}

// Given 本机与对端各有一次请求没等到 agentred 的应答 When agentred 一直没回来、桌面端不再重连
// Then 这时打开会话与接上的对端看得到最后的队列,但那一份不能当成核对过的:界面会据它把可能已经送达的说成
// 没送到、让用户重发。agentred 回来、补齐之后各处才得到能核对的一份,队列一点没变也一样。
func TestHostedQueue_NothingIsVouchedForUntilTheHostIsBack(t *testing.T) {
	steer := func(t *testing.T, rig *hostedRig) error {
		_, err := rig.svc.EnqueuePeerSession(context.Background(),
			wire.SteerParams{ConversationID: execConvID(hostedSession), QueuedID: "q1", Text: "hi"}, PeerSessionSource{Device: "sha256:phone"})
		return err
	}
	claim := func(t *testing.T, rig *hostedRig) error {
		_, err := rig.svc.ClaimQueuedMessages(context.Background(),
			&ClaimQueuedMessagesRequest{SessionID: hostedSession, ClaimID: "c1", Scope: ClaimUndelivered, IDs: []string{"u1"}})
		return err
	}
	for name, tc := range map[string]struct {
		last turnhandover.Snapshot
		ask  func(*testing.T, *hostedRig) error
	}{
		"插话,队列从没变过":  {hostedSnapshot("run-a", 0, nil, nil), steer},
		"插话,还有别的没处理": {hostedSnapshot("run-a", 4, []string{"other"}, []string{"u1"}), steer},
		"领取":         {hostedSnapshot("run-a", 4, nil, []string{"u1"}), claim},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newHostedRig(t, wire.SessionLifecycleRunning, tc.last)
			rig.catchUp(t)
			rig.log.await(t, tc.last)
			peer := newQueueRecorder()
			rig.attach(t, peer)
			peer.await(t, tc.last)
			hangUp := func(c *hostedConn) error {
				rig.daemon.mu.Lock()
				rig.daemon.conn, rig.daemon.gaveUp = nil, true
				rig.daemon.mu.Unlock()
				return c.server.Close()
			}
			rig.daemon.mu.Lock()
			conn := rig.daemon.conn
			rig.daemon.onSteer = hangUp
			rig.daemon.onClaim = func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
				return nil, hangUp(conn)
			}
			rig.daemon.mu.Unlock()
			shown, sent := len(rig.log.all()), len(peer.all())
			rig.svc.activeCancels.Store(hostedSession, &activeTurnControl{})
			require.Equal(t, code.RemoteRunnerConnectionLost, errCodeOf(t, tc.ask(t, rig)))
			require.Eventually(t, func() bool { return rig.svc.sessionConnState(hostedSession) == remote.ConnStateReconnecting }, 5*time.Second, time.Millisecond)
			during := newQueueRecorder()
			rig.attach(t, during)
			assert.Empty(t, during.all())
			require.Eventually(t, func() bool {
				rig.daemon.mu.Lock()
				defer rig.daemon.mu.Unlock()
				return rig.daemon.refused > 0
			}, 5*time.Second, 2*time.Millisecond, "没有放弃重连")
			require.Eventually(t, func() bool { return rig.svc.sessionConnState(hostedSession) == remote.ConnStateConnected }, 5*time.Second, time.Millisecond)
			rig.svc.activeCancels.Delete(hostedSession)

			notVouchedFor := func(got turnhandover.Snapshot) {
				t.Helper()
				if len(tc.last.Queued)+len(tc.last.Undelivered) == 0 {
					assert.Empty(t, got.HostRunID, "没什么可显示的,就说还不知道")
					return
				}
				assert.Equal(t, []any{tc.last.HostRunID, tc.last.Queued, tc.last.Undelivered}, []any{got.HostRunID, got.Queued, got.Undelivered})
				assert.Less(t, got.Revision, tc.last.Revision, "手上已经有这一版的界面不会拿它来核对")
			}
			sess, err := chat_repo.Session().Find(context.Background(), hostedSession)
			require.NoError(t, err)
			notVouchedFor(rig.svc.sessionMessageQueue(sess))
			late := newQueueRecorder()
			rig.attach(t, late)
			for _, opened := range []*queueRecorder{during, late} {
				if len(tc.last.Queued)+len(tc.last.Undelivered) == 0 {
					assert.Never(t, func() bool { return len(opened.all()) > 0 }, 50*time.Millisecond, 5*time.Millisecond)
				} else {
					require.Eventually(t, func() bool { return len(opened.all()) > 0 }, 5*time.Second, 2*time.Millisecond)
					notVouchedFor(opened.all()[0])
				}
			}
			assert.Len(t, rig.log.all(), shown)
			assert.Len(t, peer.all(), sent)
			lateSent := len(late.all())

			rig.daemon.mu.Lock()
			rig.daemon.conn, rig.daemon.gaveUp, rig.daemon.onSteer = rig.daemon.dial(t, "run-a"), false, nil
			rig.daemon.mu.Unlock()
			require.NoError(t, rig.svc.CatchUpRemoteDevice(context.Background(), hostedDevice))
			rig.runtimes = append(rig.runtimes, rig.svc.peekRemoteRuntime(hostedDevice))
			require.Eventually(t, func() bool {
				return len(rig.log.all()) > shown && len(peer.all()) > sent && len(late.all()) > lateSent
			}, 5*time.Second, 2*time.Millisecond)
			rig.log.await(t, tc.last)
			peer.await(t, tc.last)
			late.await(t, tc.last)
			assert.Equal(t, tc.last, rig.svc.sessionMessageQueue(sess))
		})
	}
}

// Given agentred 断开时,跑着的是引擎自己开的一轮(回答排队消息),桌面端后来放弃了重连 When agentred 回来、
// 用户又开了一轮 Then 对端照常收到之后的队列:上一轮的「重连中」没有收尾的话会一直扣着不给。
func TestHostedQueue_GivingUpOnAnEngineOpenedTurnDoesNotHoldBackTheNext(t *testing.T) {
	before := hostedSnapshot("run-a", 4, []string{"a"}, nil)
	rig := newHostedRig(t, wire.SessionLifecycleRunning, before)
	rig.catchUp(t)
	peer := newQueueRecorder()
	rig.attach(t, peer)
	peer.await(t, before)
	rig.svc.activeCancels.Store(hostedSession, &activeTurnControl{})
	rig.daemon.mu.Lock()
	conn := rig.daemon.conn
	rig.daemon.conn, rig.daemon.gaveUp = nil, true
	rig.daemon.mu.Unlock()
	_ = conn.server.Close()
	require.Eventually(t, func() bool { return rig.svc.sessionConnState(hostedSession) == remote.ConnStateReconnecting }, 5*time.Second, time.Millisecond)
	assert.Eventually(t, func() bool { return rig.svc.sessionConnState(hostedSession) == remote.ConnStateConnected }, 5*time.Second, time.Millisecond, "放弃之后不再是重连中")

	after := hostedSnapshot("run-a", 5, []string{"a", "b"}, nil)
	rig.daemon.mu.Lock()
	rig.daemon.gaveUp, rig.daemon.queue, rig.daemon.conn = false, after, rig.daemon.dial(t, "run-a")
	rig.daemon.mu.Unlock()
	rt, _, err := rig.svc.remotePool().ForDevice(context.Background(), hostedDevice, []int64{hostedSession}, nil)
	require.NoError(t, err)
	rig.runtimes = append(rig.runtimes, rt)
	rig.svc.observeHostedQueue(hostedSession, rt)
	rig.daemon.change(t, after)
	peer.await(t, after)
}

// Given agentred 上那一轮已经结束、之后没有新内容 When 有过没等到应答的请求,agentred 又上线
// Then 这条会话用不着补齐,各处照样得到能核对的一份。
func TestHostedQueue_ASessionWithNothingToCatchUpIsStillVouchedFor(t *testing.T) {
	last := hostedSnapshot("run-a", 6, nil, nil)
	rig := newHostedRig(t, wire.SessionLifecycleRunning, last)
	rig.catchUp(t)
	rig.log.await(t, last)
	rig.svc.hostedQueueOf(hostedSession).noteUnanswered()
	rig.daemon.mu.Lock()
	rig.daemon.summary.LifecycleState = wire.SessionLifecycleIdle
	attached := rig.daemon.attached
	rig.daemon.mu.Unlock()
	shown := len(rig.log.all())

	require.NoError(t, rig.svc.CatchUpRemoteDevice(context.Background(), hostedDevice))
	assert.Len(t, rig.log.all(), shown+1)
	assert.Equal(t, last, rig.svc.messageQueueOf(hostedSession))
	rig.daemon.mu.Lock()
	defer rig.daemon.mu.Unlock()
	assert.Equal(t, attached, rig.daemon.attached)
}

// Given 应答没等到而连接没断,或用户赶在补齐之前就开了下一轮 When 那一轮结束 Then 不会再有「已接上」,这时核对。
func TestHostedQueue_TheEndOfATurnVouchesForTheQueue(t *testing.T) {
	last := hostedSnapshot("run-a", 6, []string{"a"}, nil)
	for name, turn := range map[string]func(*hostedRig){
		"用户的一轮": func(rig *hostedRig) {
			rig.svc.leaveSeat(hostedSession, rig.svc.turnHandover.Begin(hostedSession))
		},
		"引擎自己开的一轮": func(rig *hostedRig) {
			rig.unreadable.Store(true)
			events := make(chan agentruntime.Event)
			close(events)
			rig.svc.driveAutonomousTurn(context.Background(), hostedSession, nil, agentruntime.AutonomousTurn{
				Trigger: remote.TriggerCatchUp, Result: &agentruntime.RunResult{}, Events: events,
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newHostedRig(t, wire.SessionLifecycleRunning, last)
			rig.catchUp(t)
			rig.log.await(t, last)
			rig.svc.hostedQueueOf(hostedSession).noteUnanswered()
			shown := len(rig.log.all())
			turn(rig)
			require.Eventually(t, func() bool { return len(rig.log.all()) == shown+1 }, 5*time.Second, 2*time.Millisecond)
			rig.log.await(t, last)
		})
	}
}

// Given agentred 说一个应答装不下 When 本机界面与对端各来领取
// Then 本机一次拿全,重试走同一串领取号;对端原样分页;丢了应答时说结果未知。
func TestHostedQueue_ClaimsAreDecidedByTheHost(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleIdle, hostedSnapshot("run-a", 4, nil, []string{"u1", "u2"}))
	pages := map[string]int{}
	rig.daemon.onClaim = func(r *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
		page, seen := pages[r.GetClaimId()]
		if !seen {
			page = len(pages) + 1
			pages[r.GetClaimId()] = page
		}
		id := "u" + strconv.Itoa(page)
		return &agentrewire.RuntimeCancelSteerResponse{
			Removed: []string{id}, Contents: []*agentrewire.ClaimedMessage{{QueuedId: id, Text: "完整的 " + id}}, More: page == 1,
		}, nil
	}
	rig.catchUp(t)
	ctx := context.Background()
	req := &ClaimQueuedMessagesRequest{SessionID: hostedSession, ClaimID: "c1", Scope: ClaimUndelivered, IDs: []string{"u1", "u2"}}
	want := []ClaimedMessage{{ID: "u1", Text: "完整的 u1", Images: []SendImage{}}, {ID: "u2", Text: "完整的 u2", Images: []SendImage{}}}
	for range 2 {
		got, err := rig.svc.ClaimQueuedMessages(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, want, got.Messages)
	}
	assert.Len(t, pages, 2, "重试不会领到别的")
	first := rig.daemon.claims[0]
	assert.Equal(t, []any{"c1", "undelivered", []string{"u1", "u2"}, false}, []any{first.GetClaimId(), first.GetScope(), first.GetQueuedIds(), first.GetDiscard()})

	clear(pages)
	page, err := rig.svc.ClaimPeerSessionQueued(ctx, execConvID(hostedSession), ClaimQueuedMessagesRequest{ClaimID: "p1", Scope: ClaimUndelivered})
	require.NoError(t, err)
	assert.Equal(t, []string{"u1"}, page.Removed)
	assert.True(t, page.More)
	assert.Equal(t, "完整的 u1", page.Messages[0].Text)

	for want, refusal := range map[int]error{
		code.ChatCancelNotFound: &rpcerror.Error{Code: wire.ErrCodeSteerNotFound}, code.ChatSteerNoActive: &rpcerror.Error{Code: wire.ErrCodeNoActiveTurn},
		code.ChatCancelUnsupported: &rpcerror.Error{Code: wire.ErrCodeUnsupported}, code.ChatSteerInternal: &rpcerror.Error{Code: rpcerror.CodeInternal},
	} {
		rig.daemon.onClaim = func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
			return nil, refusal
		}
		_, err = rig.svc.ClaimQueuedMessages(ctx, &ClaimQueuedMessagesRequest{SessionID: hostedSession, ClaimID: "c2", Scope: ClaimQueued})
		assert.Equal(t, want, errCodeOf(t, err))
	}
	rig.daemon.onClaim = func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
		return nil, rig.daemon.conn.server.Close()
	}
	_, err = rig.svc.ClaimQueuedMessages(ctx, req)
	assert.Equal(t, code.RemoteRunnerConnectionLost, errCodeOf(t, err))
	rig.daemon.mu.Lock()
	rig.daemon.conn = nil
	rig.daemon.mu.Unlock()
	require.Eventually(t, func() bool { return rig.svc.peekRemoteRuntime(hostedDevice) == nil }, 5*time.Second, 2*time.Millisecond)
	_, err = rig.svc.ClaimQueuedMessages(ctx, req)
	assert.Equal(t, code.RemoteRunnerConnectionLost, errCodeOf(t, err), "拨不通时上一次领没领到仍不知道")
}

// Given 断线后桌面端手上还有排队消息,旧的那一份正等着退避表重连 When 设备监视先报它上线、触发补齐
// Then 仍由原来那个 runtime 接上新连接:另造一个的话,两个会在同一条连接上登记同一批 handler,整个 App 崩掉。
func TestHostedQueue_ComingBackOnlineDoesNotPutTwoRuntimesOnOneConnection(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleIdle, hostedSnapshot("run-a", 4, nil, []string{"u1"}))
	rig.catchUp(t)
	first := rig.svc.peekRemoteRuntime(hostedDevice)
	require.NotNil(t, first)
	require.NoError(t, rig.daemon.conn.server.Close())
	require.Eventually(t, func() bool { return rig.svc.peekRemoteRuntime(hostedDevice) == nil }, 5*time.Second, 2*time.Millisecond)

	after := hostedSnapshot("run-b", 1, nil, []string{"u2"})
	rig.daemon.mu.Lock()
	rig.daemon.queue = after
	rig.daemon.conn = rig.daemon.dial(t, "run-b")
	rig.daemon.mu.Unlock()
	require.NoError(t, rig.svc.CatchUpRemoteDevice(context.Background(), hostedDevice))
	rig.runtimes = append(rig.runtimes, rig.svc.peekRemoteRuntime(hostedDevice))
	assert.Same(t, first, rig.svc.peekRemoteRuntime(hostedDevice))
	rig.log.await(t, after)
	// 退避表的头一次(1 秒)过去之后也没有谁再来登记。
	require.Never(t, func() bool { return rig.svc.peekRemoteRuntime(hostedDevice) != first }, 1500*time.Millisecond, 50*time.Millisecond)
}

// Given 上一条的情形,而且断线时有人占着连接、断线期间用完了 When 重连上来、队列也清空了
// Then 连接照样放掉:断线期间的归还没有丢。
func TestHostedQueue_AReferenceReleasedWhileReconnectingIsGone(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleIdle, hostedSnapshot("run-a", 4, nil, []string{"u1"}))
	rig.catchUp(t)
	_, release, err := rig.svc.remotePool().Hold(context.Background(), testDeviceFingerprint(hostedDevice))
	require.NoError(t, err)
	require.NoError(t, rig.daemon.conn.server.Close())
	require.Eventually(t, func() bool { return rig.svc.peekRemoteRuntime(hostedDevice) == nil }, 5*time.Second, 2*time.Millisecond)
	release()

	rig.daemon.mu.Lock()
	rig.daemon.queue = hostedSnapshot("run-b", 1, nil, []string{"u2"})
	rig.daemon.conn = rig.daemon.dial(t, "run-b")
	rig.daemon.mu.Unlock()
	require.NoError(t, rig.svc.CatchUpRemoteDevice(context.Background(), hostedDevice))
	rig.runtimes = append(rig.runtimes, rig.svc.peekRemoteRuntime(hostedDevice))
	rig.log.await(t, hostedSnapshot("run-b", 1, nil, []string{"u2"}))
	rig.daemon.change(t, hostedSnapshot("run-b", 2, nil, nil))
	require.Eventually(t, func() bool { return rig.held.Load() == 0 }, 5*time.Second, 2*time.Millisecond)
}

// Given 引擎自己开的一轮正在落库时 agentred 重启,会话成了中断态,断线前的最后一段还没拿到
// When 它重新上线、补齐把那一段放出来 Then 有人在收:新的消费方已经接在 runtime 此刻那条流上,不因旧的还没收完就不接。
func TestHostedQueue_TheTailReplayedAfterARestartHasAReader(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleRunning, hostedSnapshot("run-a", 4, nil, []string{"u1"}))
	rig.catchUp(t)
	first := rig.svc.peekRemoteRuntime(hostedDevice)
	slow := &slowRead{entered: make(chan struct{}), release: make(chan struct{})}
	rig.slowRead.Store(slow)
	started, err := protowire.WireNotificationToProto(wire.NotifyAutonomousTurnStarted, &wire.AutonomousTurnStartedFrame{ConversationID: execConvID(hostedSession)})
	require.NoError(t, err)
	require.NoError(t, rig.daemon.conn.server.Notify(started))
	<-slow.entered
	defer func() {
		rig.unreadable.Store(true)
		close(slow.release)
	}()
	require.NoError(t, rig.daemon.conn.server.Close())
	require.Eventually(t, func() bool { return rig.svc.peekRemoteRuntime(hostedDevice) == nil }, 5*time.Second, 2*time.Millisecond)

	var read atomic.Int32
	rig.daemon.mu.Lock()
	rig.daemon.summary.LifecycleState, rig.daemon.interrupted = wire.SessionLifecycleInterrupted, true
	rig.daemon.queue = hostedSnapshot("run-b", 0, nil, nil)
	rig.daemon.onPull = func() {
		w, ok := rig.svc.autoWatchers.Load(processWatcherKey{sessionID: hostedSession})
		if ok && w.(*turnWatcher).turns == first.AutonomousTurns(hostedSession) {
			read.Store(1)
		} else {
			read.Store(-1)
		}
	}
	rig.daemon.conn = rig.daemon.dial(t, "run-b")
	rig.daemon.mu.Unlock()
	require.NoError(t, rig.svc.CatchUpRemoteDevice(context.Background(), hostedDevice))
	assert.Equal(t, int32(1), read.Load(), "补齐时没有消费方")
}

// Given 桌面端还没连上过那台 agentred When 有人来领取 Then 问的仍是 agentred,不拿本机的空队列作答。
func TestHostedQueue_AClaimBeforeCatchUpStillReachesTheHost(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleIdle, hostedSnapshot("run-a", 4, nil, []string{"u1"}))
	rig.daemon.onClaim = func(*agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
		return &agentrewire.RuntimeCancelSteerResponse{Removed: []string{"u1"}, Contents: []*agentrewire.ClaimedMessage{{QueuedId: "u1", Text: "x"}}}, nil
	}
	got, err := rig.svc.ClaimQueuedMessages(context.Background(), &ClaimQueuedMessagesRequest{SessionID: hostedSession, ClaimID: "c1", Scope: ClaimUndelivered})
	require.NoError(t, err)
	assert.Len(t, got.Messages, 1)
	require.Eventually(t, func() bool { return rig.held.Load() == 0 }, 5*time.Second, 2*time.Millisecond, "领完就还")
}

// Given 队列不空的会话 When 删除 Then 各处清空,之后的推送不再显示,也不再占着连接。
func TestHostedQueue_ADeletedSessionLeavesNothingBehind(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleIdle, hostedSnapshot("run-a", 4, nil, []string{"u1"}))
	rig.catchUp(t)
	rig.svc.forgetHostedQueue(hostedSession)
	require.Eventually(t, func() bool { return rig.held.Load() == 0 }, 5*time.Second, 2*time.Millisecond)
	last := rig.log.all()[len(rig.log.all())-1]
	assert.Empty(t, last.Undelivered)
	assert.Greater(t, last.Revision, uint64(4))
	assert.Empty(t, rig.svc.MessageQueues(context.Background()))
	seen := len(rig.log.all())
	_ = rig.daemon.push(rig.daemon.conn, hostedSnapshot("run-a", 9, nil, []string{"u1"}))
	require.Never(t, func() bool { return len(rig.log.all()) != seen }, 50*time.Millisecond, 5*time.Millisecond)
}

// Given AI 已经在 agentred 上读走了一条,而本机这一份转录写不进去
// Then 不算「未发送」:它确实送到了,那边的转录里有。
func TestHostedQueue_AMessageTheHostDeliveredIsNeverUndelivered(t *testing.T) {
	rig := newHostedRig(t, wire.SessionLifecycleRunning, hostedSnapshot("run-a", 0, nil, nil))
	rig.catchUp(t)
	rig.svc.turnHandover.Accept(hostedSession, turnhandover.Message{ID: "q1", Text: "hi"})
	rig.svc.steersNotWritten(hostedSession, []agentruntime.ConsumedSteer{{QueuedID: "q1", Text: "hi"}})
	assert.Empty(t, rig.svc.turnHandover.Snapshot(hostedSession).Undelivered)
	assert.Empty(t, rig.svc.turnHandover.Owed(hostedSession))
}

// workHeld 报告这条会话是否占着连接。
func (s *chatSvc) workHeld(sessionID int64) bool {
	w := s.workOf(sessionID)
	w.holdMu.Lock()
	defer w.holdMu.Unlock()
	return w.release != nil
}

// queueRecorder 是一个附着的对端,只记队列。
type queueRecorder struct {
	done chan struct{}
	mu   sync.Mutex
	seen []turnhandover.Snapshot
}

func newQueueRecorder() *queueRecorder { return &queueRecorder{done: make(chan struct{})} }

func (r *queueRecorder) Notify(_ string, params any) error {
	if frame, ok := params.(*wire.MessageQueueFrame); ok {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.seen = append(r.seen, protowire.MessageQueueSnapshotOf(frame))
	}
	return nil
}

func (r *queueRecorder) Done() <-chan struct{} { return r.done }

func (r *queueRecorder) all() []turnhandover.Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

func (r *queueRecorder) await(t *testing.T, want turnhandover.Snapshot) {
	t.Helper()
	require.Eventually(t, func() bool {
		all := r.all()
		return len(all) > 0 && assert.ObjectsAreEqual(want, all[len(all)-1])
	}, 5*time.Second, 2*time.Millisecond, "want %+v, got %+v", want, r.all())
}

func (r *hostedRig) attach(t *testing.T, subscriber PeerSessionSubscriber) {
	t.Helper()
	_, err := r.svc.AttachPeerSession(context.Background(), wire.SessionAttachParams{ConversationID: execConvID(hostedSession)}, subscriber)
	require.NoError(t, err)
}
