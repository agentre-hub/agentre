package remote

import (
	"context"
	"errors"
	"sync"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// 远程会话的排队消息(规格 2026-12-24-shared-message-queue):队列在 agentred 上,这里只留最近一份原样
// 交出去。断线时不清空;agentred 换了进程,原来那份就没有了。

// hostRunner 由握手时得知对端进程号的连接实现,见 AuthAccountResponse.host_run_id。它是可选接口,
// 包装连接的一层要显式转交(同 directRouted)。
type hostRunner interface{ HostRunID() string }

// hostRunIDOf 是连接那一端正在跑的进程;连接没说时为空。
func hostRunIDOf(c client.ProtobufConnection) string {
	if h, ok := c.(hostRunner); ok {
		return h.HostRunID()
	}
	return ""
}

// remoteQueue 是一条会话最近一次的队列。
type remoteQueue struct {
	// notifyMu 让「换成新的一份 + 通知」成为一步,观察者收到的次序与变化一致。先于 Runtime.queueMu 取。
	notifyMu sync.Mutex

	// 以下由 Runtime.queueMu 保护。now.HostRunID 空 = 还不知道。
	now      turnhandover.Snapshot
	observer func(turnhandover.Snapshot)
}

func emptyQueue(run string, revision uint64) turnhandover.Snapshot {
	return turnhandover.Snapshot{
		HostRunID: run, Revision: revision, Queued: []turnhandover.Entry{}, Undelivered: []turnhandover.Entry{},
	}
}

func holdsMessages(snap turnhandover.Snapshot) bool {
	return len(snap.Queued)+len(snap.Undelivered) > 0
}

// ObserveMessageQueue 登记会话队列的观察者(只留最后登记的那个)。last 是调用方手里最后看到的一份,
// 可以来自上一个 Runtime;比它新的才交给 onChange:登记时手上已经有的立刻交,之后每次变化都交完整的
// 一份。连着的 agentred 与 last 不是同一个进程时,那份已经不存在,交出带新进程号的空队列。
//
// onChange 在通知循环里同步调用,不得阻塞。
func (r *Runtime) ObserveMessageQueue(sessionID int64, last turnhandover.Snapshot, onChange func(turnhandover.Snapshot)) {
	// 与 ObserveBackgroundWork 同理:先登记对话身份,推上来的通知才翻得回这个 sessionID。
	r.conversationID(sessionID)
	q := r.queueFor(sessionID)
	q.notifyMu.Lock()
	defer q.notifyMu.Unlock()
	run := hostRunIDOf(r.conn())
	r.queueMu.Lock()
	q.observer = onChange
	if q.now.HostRunID == "" || (q.now.HostRunID == last.HostRunID && q.now.Revision < last.Revision) {
		q.now = last
	}
	if run != "" && q.now.HostRunID != run {
		q.now = emptyQueue(run, 0)
	}
	now := q.now
	r.queueMu.Unlock()
	if now.HostRunID != last.HostRunID || now.Revision != last.Revision {
		onChange(now)
	}
}

// ForgetMessageQueue 用在会话被删除时:观察者收到空的一份,之后的推送不再交出。
func (r *Runtime) ForgetMessageQueue(sessionID int64) {
	r.clearMessageQueue(sessionID)
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	delete(r.queues, sessionID)
}

func (r *Runtime) queueFor(sid int64) *remoteQueue {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	q := r.queues[sid]
	if q == nil {
		q = &remoteQueue{}
		if r.queues == nil {
			r.queues = map[int64]*remoteQueue{}
		}
		r.queues[sid] = q
	}
	return q
}

func (r *Runtime) lookupQueue(sid int64) *remoteQueue {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	return r.queues[sid]
}

func (r *Runtime) handleMessageQueue(ctx context.Context, params any) (any, error) {
	frame, ok := notificationFrameOf[wire.MessageQueueFrame](ctx, "remote.handleMessageQueue", params)
	if !ok {
		return nil, nil
	}
	// 没人登记过的会话不留:内容只给看着它的界面。
	q := r.lookupQueue(r.localSessionID(frame.ConversationID))
	if q == nil {
		return nil, nil
	}
	run := hostRunIDOf(r.conn())
	r.changeQueue(q, func(now turnhandover.Snapshot) (turnhandover.Snapshot, bool) {
		switch {
		case run != "" && frame.HostRunID != run: // 换连接之前的迟到帧
			return now, false
		case now.HostRunID == frame.HostRunID && frame.Revision <= now.Revision:
			return now, false
		}
		return protowire.MessageQueueSnapshotOf(frame), true
	})
	return nil, nil
}

// changeQueue 把 next 交回的一份换上并通知观察者;它说不换就什么都不做。
func (r *Runtime) changeQueue(q *remoteQueue, next func(now turnhandover.Snapshot) (turnhandover.Snapshot, bool)) {
	q.notifyMu.Lock()
	defer q.notifyMu.Unlock()
	r.queueMu.Lock()
	snap, changed := next(q.now)
	if changed {
		q.now = snap
	}
	observer := q.observer
	r.queueMu.Unlock()
	if changed && observer != nil {
		observer(snap)
	}
}

// clearMessageQueue 用在 agentred 上已经没有这条会话时。版本要比手上的新,界面才会采用。
func (r *Runtime) clearMessageQueue(sid int64) {
	if q := r.lookupQueue(sid); q != nil {
		r.changeQueue(q, func(now turnhandover.Snapshot) (turnhandover.Snapshot, bool) {
			return emptyQueue(now.HostRunID, now.Revision+1), holdsMessages(now)
		})
	}
}

// dropQueuesOfOtherRuns 在换上新连接之后调:不是这个进程的队列随那个进程没了。不等接管的结果:重启
// 时被中断的会话拒绝接管,不会再补发。
func (r *Runtime) dropQueuesOfOtherRuns() {
	run := hostRunIDOf(r.conn())
	if run == "" {
		return
	}
	r.queueMu.Lock()
	all := make([]*remoteQueue, 0, len(r.queues))
	for _, q := range r.queues {
		all = append(all, q)
	}
	r.queueMu.Unlock()
	for _, q := range all {
		r.changeQueue(q, func(now turnhandover.Snapshot) (turnhandover.Snapshot, bool) {
			return emptyQueue(run, 0), now.HostRunID != run
		})
	}
}

func (r *Runtime) hasQueuedMessages(sid int64) bool {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	q := r.queues[sid]
	return q != nil && holdsMessages(q.now)
}

// sessionsWithQueuedMessages 列出还有排队中或未发送消息的会话。
func (r *Runtime) sessionsWithQueuedMessages() (out []int64) {
	r.queueMu.Lock()
	defer r.queueMu.Unlock()
	for sid, q := range r.queues {
		if holdsMessages(q.now) {
			out = append(out, sid)
		}
	}
	return out
}

// QueueClaim 是一次领取,字段含义见 agentrewire.RuntimeCancelSteerRequest。
type QueueClaim struct {
	ClaimID string
	Scope   string
	IDs     []string
	Discard bool
}

// ClaimQueued 把排队中或未发送的消息从 agentred 领走一批,谁领到由那边定。与 CancelSteer 同理不看本机
// 是否登记着轮次。
func (r *Runtime) ClaimQueued(ctx context.Context, sessionID int64, claim QueueClaim) (turnhandover.Claimed, error) {
	res, err := callSession(ctx, r, sessionID, wirecall.RuntimeCancelSteer, wire.MethodCancelSteer, &agentrewire.RuntimeCancelSteerRequest{
		ConversationId: r.conversationID(sessionID), PeerFingerprint: string(r.originFor(sessionID)),
		ClaimId: claim.ClaimID, Scope: claim.Scope, QueuedIds: claim.IDs, Discard: claim.Discard,
	})
	if err != nil {
		return turnhandover.Claimed{}, err
	}
	return protowire.ClaimResponseFrom(res)
}

// certainOutcomes 是 agentred 明确答复过(或请求根本没发出去)的几种失败。
var certainOutcomes = []error{
	ErrDaemonDisconnected, agentruntime.ErrNoActiveTurn, agentruntime.ErrSteerNotFound, agentruntime.ErrUnsupported,
	agentruntime.ErrSessionNotFound, agentruntime.ErrAborted,
}

// OutcomeUnknown 报告动队列的一次请求失败时,是否不知道 agentred 收没收到:等应答时断了线或没等到。
func OutcomeUnknown(err error) bool {
	if err == nil {
		return false
	}
	for _, certain := range certainOutcomes {
		if errors.Is(err, certain) {
			return false
		}
	}
	var answered *rpcerror.Error
	return !errors.As(err, &answered)
}
