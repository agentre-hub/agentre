package chat_svc

import (
	"context"
	"errors"
	"sync"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/remotepool"
)

// hosted_queue.go:在 agentred 上执行的会话,排队中与未发送的消息以那边为准(规格
// 2026-12-24-shared-message-queue)。这里留最近一份原样转给界面与对端,领取也交给那边定。turnHandover
// 对这样的会话只记「交出去了、还没有下落」,用来等引擎的下一轮和认持久帧:从不 Update,所以界面看不见。

// hostedQueue 是一条这样的会话最近一次的队列。断线、换了 Runtime 都留着。
type hostedQueue struct {
	// publishMu 让「换成新的一份 + 通知」成为一步。先于 mu 取。
	publishMu sync.Mutex

	mu sync.Mutex
	// rt 是最近接上的那个 Runtime,更早的那些再说什么都不听。
	rt   *remote.Runtime
	snap turnhandover.Snapshot
	// unanswered:有插话或领取没等到 agentred 的应答,之后还没跟它核对过,见 lastSeen。
	unanswered bool
	// gone:会话删掉了。
	gone bool
}

func (q *hostedQueue) snapshot() turnhandover.Snapshot {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.snap
}

// lastSeen 是给刚打开会话的界面与刚接上的对端的那一份。它们拿收到的队列核对没等到应答的请求,所以还没
// 跟 agentred 核对过时版本退一格:手上什么都没有的照样看得到最后的样子,已经有这一版的不会把可能送达了的
// 说成没送到。核对过之后由 hostedQueueConfirmed 再给一次。
func (q *hostedQueue) lastSeen() turnhandover.Snapshot {
	q.mu.Lock()
	defer q.mu.Unlock()
	snap := q.snap
	switch {
	case !q.unanswered:
	case !holdsMessages(snap) || snap.Revision == 0:
		return unknownQueue()
	default:
		snap.Revision--
	}
	return snap
}

func (q *hostedQueue) noteUnanswered() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.unanswered = true
}

// confirmed 在与 agentred 核对过之后调,交回之前是否有没等到应答的。
func (q *hostedQueue) confirmed() (had bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	had, q.unanswered = q.unanswered, false
	return had
}

func (q *hostedQueue) connected() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.rt.Connected()
}

// noteQueueRequestUnanswered 记下一次插话或领取没等到 agentred 的应答。
func (s *chatSvc) noteQueueRequestUnanswered(sessionID int64) {
	if q := s.hostedQueueOf(sessionID); q != nil {
		q.noteUnanswered()
	}
}

// hostedQueueConfirmed 用在重连后补齐了、或一轮结束而连接还在时:有过没等到应答的请求,就把此刻的队列再给
// 各处一次,没变也给。放弃重连的不算,要等 agentred 回来。
func (s *chatSvc) hostedQueueConfirmed(sessionID int64) {
	q := s.hostedQueueOf(sessionID)
	if q == nil || !q.connected() || !q.confirmed() {
		return
	}
	snap := q.snapshot()
	if snap.HostRunID == "" {
		return
	}
	s.emitter.Emit(context.Background(), MessageQueueEvent, ChatMessageQueue{SessionID: sessionID, Snapshot: snap})
	s.peerStream().RepublishMessageQueue(sessionID, snap)
}

// unknownQueue 是还没问到执行端时的样子:HostRunID 为空,不说它是空的。
func unknownQueue() turnhandover.Snapshot {
	return turnhandover.Snapshot{Queued: []turnhandover.Entry{}, Undelivered: []turnhandover.Entry{}}
}

func holdsMessages(snap turnhandover.Snapshot) bool {
	return len(snap.Queued)+len(snap.Undelivered) > 0
}

// hostedQueueOf 交回会话在 agentred 上的队列;没接上过那边(包括在本机执行的)时为 nil。
func (s *chatSvc) hostedQueueOf(sessionID int64) *hostedQueue {
	q, _ := s.hostedQueues.Load(sessionID)
	hosted, _ := q.(*hostedQueue)
	return hosted
}

// observeHostedQueue 接上会话在 agentred 上的队列;在本机执行的什么都不做。可以重复调。
func (s *chatSvc) observeHostedQueue(sessionID int64, runner any) {
	rt, ok := runner.(*remote.Runtime)
	if !ok || sessionID <= 0 {
		return
	}
	v, _ := s.hostedQueues.LoadOrStore(sessionID, &hostedQueue{rt: rt, snap: unknownQueue()})
	q := v.(*hostedQueue)
	q.mu.Lock()
	if q.gone {
		q.mu.Unlock()
		return
	}
	q.rt = rt
	last := q.snap
	q.mu.Unlock()
	rt.ObserveMessageQueue(sessionID, last, func(snap turnhandover.Snapshot) { s.hostedQueueChanged(sessionID, q, rt, snap) })
	go s.syncWorkHold(sessionID) // 借连接可能要拨号,不能占着调用方与通知循环
}

func (s *chatSvc) hostedQueueChanged(sessionID int64, q *hostedQueue, rt *remote.Runtime, snap turnhandover.Snapshot) {
	q.publishMu.Lock()
	defer q.publishMu.Unlock()
	q.mu.Lock()
	if q.gone || q.rt != rt {
		q.mu.Unlock()
		return
	}
	if snap.HostRunID != q.snap.HostRunID {
		q.unanswered = false // 换了进程:没等到应答的由界面按重启处理
	}
	q.snap = snap
	q.mu.Unlock()
	// 确知没送到的不会再有下一轮为它们而开。
	s.turnHandover.Take(sessionID, entryIDs(snap.Undelivered)...)
	s.publishMessageQueue(sessionID, snap)
	go s.syncWorkHold(sessionID)
}

func entryIDs(entries []turnhandover.Entry) []string {
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.ID)
	}
	return ids
}

// forgetHostedQueue 用在会话被删除时:各处清空,之后不再接上。
func (s *chatSvc) forgetHostedQueue(sessionID int64) {
	q := s.hostedQueueOf(sessionID)
	if q == nil {
		return
	}
	q.mu.Lock()
	rt := q.rt
	q.mu.Unlock()
	rt.ForgetMessageQueue(sessionID)
	q.mu.Lock()
	q.gone, q.snap = true, unknownQueue()
	q.mu.Unlock()
	s.syncWorkHold(sessionID)
}

// sessionMessageQueue 同 messageQueueOf,给刚打开会话的界面:会话在 agentred 上而还没问到时不拿本机的
// 空队列作答。
func (s *chatSvc) sessionMessageQueue(sess *chat_entity.Session) turnhandover.Snapshot {
	if q := s.hostedQueueOf(sess.ID); q != nil {
		return q.lastSeen()
	}
	if recordedRemoteDevice(sess, s.ownFingerprint) != "" {
		return unknownQueue()
	}
	return s.messageQueueOf(sess.ID)
}

// steersNotWritten 处置读走了、对话里却写不进去的几条。本机执行的见 turnhandover.Table.NotWritten;在
// agentred 上执行的已经写进那边的转录,没有丢,只是不再等。
func (s *chatSvc) steersNotWritten(sessionID int64, steers []agentruntime.ConsumedSteer) {
	if s.hostedQueueOf(sessionID) != nil {
		s.takeSteers(sessionID, steers)
		return
	}
	s.turnHandover.NotWritten(sessionID, steers)
}

// hostedSteerer 由转达给 agentred 的 runtime 实现,见 remote.Runtime.SteerHosted。
type hostedSteerer interface {
	SteerHosted(ctx context.Context, sessionID int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, uint64, error)
}

// steerVia 把一条插话交给 steerer;在 agentred 上执行的一并交回那边的队列版本,其余为 0。
func steerVia(
	ctx context.Context, steerer agentruntime.Steerer, sessionID int64, req agentruntime.SteerRequest,
) (receipt agentruntime.SteerReceipt, queueRevision uint64, err error) {
	if hosted, ok := steerer.(hostedSteerer); ok {
		return hosted.SteerHosted(ctx, sessionID, req)
	}
	receipt, err = steerer.Steer(ctx, sessionID, req)
	return receipt, 0, err
}

// queueCallError 把 runner 动队列的失败说成界面认得的错误;unsupported 是这次操作「不支持」的码。
// 与 agentred 之间断了线、不知道它收没收到时单独说明:调用方不能当成没发出去。
func queueCallError(ctx context.Context, runner any, err error, unsupported int) error {
	_, hosted := runner.(remoteTurns)
	switch {
	case errors.Is(err, agentruntime.ErrNoActiveTurn):
		return i18n.NewError(ctx, code.ChatSteerNoActive)
	case errors.Is(err, agentruntime.ErrSteerNotFound):
		return i18n.NewError(ctx, code.ChatCancelNotFound)
	case errors.Is(err, agentruntime.ErrUnsupported):
		return i18n.NewError(ctx, unsupported)
	case hosted && remote.OutcomeUnknown(err):
		return i18n.NewError(ctx, code.RemoteRunnerConnectionLost)
	}
	return i18n.NewError(ctx, code.ChatSteerInternal)
}

// findHosted 交回在 agentred 上执行的那条会话;在本机执行或已经没有了时为 nil。
func (s *chatSvc) findHosted(ctx context.Context, sessionID int64) (*chat_entity.Session, error) {
	sess, err := chat_repo.Session().Find(ctx, sessionID)
	if err != nil {
		return nil, operationFailedWithCause(ctx, err)
	}
	if !sess.Pinned() || recordedRemoteDevice(sess, s.ownFingerprint) == "" {
		return nil, nil
	}
	return sess, nil
}

// claimHosted 把 sess 的消息从 agentred 领走一批。谁领到、重试得到什么都由那边定。
func (s *chatSvc) claimHosted(
	ctx context.Context, sess *chat_entity.Session, req ClaimQueuedMessagesRequest,
) (turnhandover.Claimed, error) {
	// 闲置的会话没有一轮来归还引用,领完就还。
	rt, release, err := s.remotePool().Hold(ctx, sess.ExecDeviceFingerprint)
	if errors.Is(err, remotepool.ErrInvalidDevice) {
		return turnhandover.Claimed{}, s.mapBorrowError(ctx, err)
	}
	if err != nil {
		// 拨不通也算结果未知:这可能是重试,上一次已经领到、只是应答丢了。
		s.noteQueueRequestUnanswered(sess.ID)
		logger.Ctx(ctx).Warn("chat_svc.claimHosted: cannot reach the executing host", zap.Int64("sessionId", sess.ID), zap.Error(err))
		return turnhandover.Claimed{}, i18n.NewError(ctx, code.RemoteRunnerConnectionLost)
	}
	defer release()
	s.observeHostedQueue(sess.ID, rt)
	got, err := rt.ClaimQueued(ctx, sess.ID, remote.QueueClaim{
		ClaimID: req.ClaimID, Scope: string(req.Scope), IDs: req.IDs, Discard: req.Discard,
	})
	if err != nil {
		if remote.OutcomeUnknown(err) {
			s.noteQueueRequestUnanswered(sess.ID)
		}
		logger.Ctx(ctx).Warn("chat_svc.claimHosted: claim failed",
			zap.Int64("sessionId", sess.ID), zap.String("scope", string(req.Scope)), zap.Error(err))
		return turnhandover.Claimed{}, queueCallError(ctx, rt, err, code.ChatCancelUnsupported)
	}
	s.turnHandover.Take(sess.ID, got.Removed...)
	logger.Ctx(ctx).Info("chat_svc.claimHosted: claimed",
		zap.Int64("sessionId", sess.ID), zap.String("scope", string(req.Scope)),
		zap.Bool("discard", req.Discard), zap.Strings("queuedIds", got.Removed), zap.Bool("more", got.More))
	return got, nil
}

// claimAllHosted 同 claimHosted,一直领到没有剩下的:本机界面的应答不限大小。
func (s *chatSvc) claimAllHosted(
	ctx context.Context, sess *chat_entity.Session, req ClaimQueuedMessagesRequest,
) ([]turnhandover.Message, error) {
	return turnhandover.ClaimAll(req.ClaimID, func(claimID string) (turnhandover.Claimed, error) {
		req.ClaimID = claimID
		return s.claimHosted(ctx, sess, req)
	}, func(err error) bool { return hasErrCode(err, code.RemoteRunnerConnectionLost) })
}
