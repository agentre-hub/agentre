package chat_svc

import (
	"cmp"
	"context"
	"slices"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

// 会话里排队中与未发送的消息(规格 2026-12-24-shared-message-queue):在本机执行的会话 turnHandover 是
// 唯一的记录,在 agentred 上执行的以那边为准(见 hosted_queue.go),界面只显示它们给的内容。经这台电脑
// 发出的每条消息附带的来源、对界面内容的回答记在 turnHandover 里,送达时从那里取。

// MessageQueueEvent 是「某条会话的排队消息变了」在 Wails 事件总线上的名字,载荷是
// ChatMessageQueue。应用级事件:没有打开对话面板的会话也收得到。
const MessageQueueEvent = "chat:message-queue"

// ChatMessageQueue 见 MessageQueueEvent。
type ChatMessageQueue struct {
	SessionID int64 `json:"sessionId"`
	turnhandover.Snapshot
}

// publishMessageQueue 是「一条会话的队列变成了这样」的唯一出口:这台电脑的界面与附着的对端都从这里
// 得到同一份。调用方按变化的先后调;它要与 messageQueueOf 交出的是同一处的队列。
func (s *chatSvc) publishMessageQueue(sessionID int64, snapshot turnhandover.Snapshot) {
	if holdsMessages(snapshot) {
		s.queuedSessions.Store(sessionID, struct{}{})
	} else {
		s.queuedSessions.Delete(sessionID)
	}
	s.emitter.Emit(context.Background(), MessageQueueEvent, ChatMessageQueue{SessionID: sessionID, Snapshot: snapshot})
	s.peerStream().PublishMessageQueue(sessionID, snapshot)
}

// messageQueueOf 是一条会话此刻的队列;打开会话的界面、刚接上的对端与会话清单都读它。
func (s *chatSvc) messageQueueOf(sessionID int64) turnhandover.Snapshot {
	if q := s.hostedQueueOf(sessionID); q != nil {
		return q.snapshot()
	}
	return s.turnHandover.Snapshot(sessionID)
}

// MessageQueues 交回此刻有排队中或未发送消息的每条会话的队列,按会话 id。窗口重载之后没有打开对话的
// 界面(审阅页)靠它补上错过的 MessageQueueEvent。
func (s *chatSvc) MessageQueues(context.Context) []ChatMessageQueue {
	out := []ChatMessageQueue{}
	s.queuedSessions.Range(func(key, _ any) bool {
		sessionID, _ := key.(int64)
		if snap := s.messageQueueOf(sessionID); holdsMessages(snap) {
			out = append(out, ChatMessageQueue{SessionID: sessionID, Snapshot: snap})
		}
		return true
	})
	slices.SortFunc(out, func(a, b ChatMessageQueue) int { return cmp.Compare(a.SessionID, b.SessionID) })
	return out
}

// settleSteers 记下引擎读走了这几条:不再等它们,写进对话之后再由 takeSteers 移出队列。
func (s *chatSvc) settleSteers(sessionID int64, steers []agentruntime.ConsumedSteer) {
	s.turnHandover.Settle(sessionID, consumedSteerIDs(steers)...)
}

// takeSteers 把已经了结的几条移出队列。它们的附带信息此后取不到了。
func (s *chatSvc) takeSteers(sessionID int64, steers []agentruntime.ConsumedSteer) {
	s.turnHandover.Take(sessionID, consumedSteerIDs(steers)...)
}

// withQueuedDetails 补上这几条排队时记下的来源设备与对界面内容的回答;引擎自己带了的以它为准。
func (s *chatSvc) withQueuedDetails(sessionID int64, steers []agentruntime.ConsumedSteer) []agentruntime.ConsumedSteer {
	for i := range steers {
		msg, ok := s.turnHandover.Find(sessionID, steers[i].QueuedID)
		if !ok {
			continue
		}
		if steers[i].SourcePeer == "" && msg.Source.Device != "" {
			steers[i].SourcePeer, steers[i].SourceName = msg.Source.Device, msg.Source.Name
		}
		if len(steers[i].SurfaceReplies) == 0 {
			steers[i].SurfaceReplies = msg.SurfaceReplies
		}
	}
	return steers
}

// queuedDisplayOrigin 是一条排队消息写进对话时标明的应用或插件。
func (s *chatSvc) queuedDisplayOrigin(sessionID int64, queuedID string) *agentruntime.TurnOrigin {
	msg, _ := s.turnHandover.Find(sessionID, queuedID)
	return cloneTurnOrigin(msg.Source.TranscriptOrigin())
}

// queuedEventOrigin 是这几条排队消息的插件事件归属,取最后一条有的;都没有时为 nil。
func (s *chatSvc) queuedEventOrigin(sessionID int64, steers []agentruntime.ConsumedSteer) (last *pluginevents.Origin) {
	for _, st := range steers {
		if msg, _ := s.turnHandover.Find(sessionID, st.QueuedID); msg.EventOrigin != nil {
			last = clonePluginOrigin(msg.EventOrigin)
		}
	}
	return last
}
