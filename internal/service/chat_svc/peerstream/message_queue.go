package peerstream

import (
	"reflect"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
)

// MessageQueue 交出一条会话此刻排队中与未发送的消息（规格 2026-12-24-shared-message-queue），由
// chat_svc 提供。
type MessageQueue interface {
	MessageQueue(sessionID int64) turnhandover.Snapshot
	// MessageQueueHeldBack 报告这条会话的队列此刻先不给对端，刚接上的也不给；之后由提供方再推一次。
	MessageQueueHeldBack(sessionID int64) bool
}

// WithMessageQueue 注入排队消息的来源；nil 时摘要与通知都不带它。
func (s *Publisher) WithMessageQueue(queue MessageQueue) *Publisher {
	s.queue = queue
	return s
}

// PublishMessageQueue 把一条会话变化之后的队列推给订阅者；已经有了更新的一份的不再推。snap 可以在锁外
// 取得、晚到：每个订阅者收到的版本只增不减。内容与上一份一样也推：对端发来的插话可能没等列出就已经送达，
// 它要等到这一版才知道。
//
// 与边界帧一样不受队列封顶约束，但还没交出去的旧的一份由新的取代，写不动的对端因此不会攒下一串。
func (s *Publisher) PublishMessageQueue(sessionID int64, snap turnhandover.Snapshot) {
	s.publishQueue(sessionID, snap, (*peerSessionSubscription).outdated)
}

// RepublishMessageQueue 同 PublishMessageQueue，版本没变也推。用在与会话所在的 agentred 重新连上之后：
// 断线时没等到应答的对端，要靠它知道那边收没收到。
func (s *Publisher) RepublishMessageQueue(sessionID int64, snap turnhandover.Snapshot) {
	s.publishQueue(sessionID, snap, func(sub *peerSessionSubscription, snap turnhandover.Snapshot) bool {
		return sub.outdated(snap) || sub.queue.Revision == snap.Revision
	})
}

func (s *Publisher) publishQueue(
	sessionID int64, snap turnhandover.Snapshot, wants func(*peerSessionSubscription, turnhandover.Snapshot) bool,
) {
	value, ok := s.peerPublications.Load(sessionID)
	if !ok || (s.queue != nil && s.queue.MessageQueueHeldBack(sessionID)) {
		return
	}
	publication := value.(*peerSessionPublication)
	if !publication.wantsQueue(snap, wants) {
		return
	}
	frame := protowire.MessageQueueFrameOf(publication.conversationID, snap) // 可能很大,不占着锁算
	publication.mu.Lock()
	for _, sub := range publication.subscribers {
		if wants(sub, snap) {
			sub.replaceQueueLocked(frame)
			sub.queue = &snap
		}
	}
	publication.mu.Unlock()
	publication.signal()
}

// publishCurrentQueue 推此刻的队列，内容没变的不推。每一轮的终态帧之前调它：引起变化的那次通知可能还在别的
// goroutine 手里，而对端收到终态时要已经看得到哪些没有送到。
func (s *Publisher) publishCurrentQueue(sessionID int64) {
	if s.queue == nil || s.SubscriberCount(sessionID) == 0 {
		return
	}
	if snap := s.queue.MessageQueue(sessionID); snap.HostRunID != "" { // 空 = 还没问到执行端
		s.publishQueue(sessionID, snap, (*peerSessionSubscription).showsOther)
	}
}

// publishQueueOnAttach 同 publishCurrentQueue，给刚接上的对端。会话在别的机器上执行、这台电脑还没问到
// 那边时什么都不推：拿本机的空队列作答，对端会以为执行端重启过、它发的消息都丢了。
func (s *Publisher) publishQueueOnAttach(session *chat_entity.Session) {
	if s.queue == nil {
		return
	}
	if s.queue.MessageQueue(session.ID).HostRunID == turnhandover.HostRunID() {
		if device, _ := dispatch_svc.ReadRecordedPlace(session, dispatch_svc.SelfOnce()).Device(); device != "" {
			return
		}
	}
	s.publishCurrentQueue(session.ID)
}

func (p *peerSessionPublication) wantsQueue(
	snap turnhandover.Snapshot, wants func(*peerSessionSubscription, turnhandover.Snapshot) bool,
) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, sub := range p.subscribers {
		if wants(sub, snap) {
			return true
		}
	}
	return false
}

// outdated 报告排给它的那份比 snap 旧。
func (sub *peerSessionSubscription) outdated(snap turnhandover.Snapshot) bool {
	return sub.queue == nil || sub.queue.HostRunID != snap.HostRunID || sub.queue.Revision < snap.Revision
}

// showsOther 报告排给它的那份比 snap 旧，内容也不一样。
func (sub *peerSessionSubscription) showsOther(snap turnhandover.Snapshot) bool {
	last := sub.queue
	if last == nil || last.HostRunID != snap.HostRunID {
		return true
	}
	return sub.outdated(snap) &&
		(!reflect.DeepEqual(last.Queued, snap.Queued) || !reflect.DeepEqual(last.Undelivered, snap.Undelivered))
}

// replaceQueueLocked 排上新的一份，去掉最近一次轮次边界之后还没交出去的旧的。边界之前的留着：对端
// 收到边界时要看得到那时的队列。
func (sub *peerSessionSubscription) replaceQueueLocked(frame *wire.MessageQueueFrame) {
scan:
	for i := len(sub.pending) - 1; i >= 0; i-- {
		switch sub.pending[i].method {
		case wire.NotifyMessageQueue:
			sub.pending = append(sub.pending[:i], sub.pending[i+1:]...)
			break scan
		case wire.NotifyTurnStarted, wire.NotifyRunResultDone, wire.NotifyAutonomousTurnStarted, wire.NotifyAutonomousTurnDone:
			break scan
		}
	}
	sub.pending = append(sub.pending, queuedNotification{method: wire.NotifyMessageQueue, params: frame})
}
