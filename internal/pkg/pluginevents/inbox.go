package pluginevents

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// InboxOptions 配置事件接收端的去重窗口、上下文来源与本地投递端口。
type InboxOptions struct {
	Deliver         func(ctx context.Context, pluginSyncID string, env Envelope) (accepted []string, err error)
	ContextProvider func(pluginSyncID string) (*Context, bool)
	RecordNotified  func(pluginSyncID, conversationID string)
	// ResolveOwnership 在投递前按本机记录补齐跨设备事件的会话与轮次归属；
	// 按与发布侧一致的 resolveOwnership 规则推导 owned / startedBy，且绝不降低已设置的归属。
	ResolveOwnership func(ctx context.Context, conversationID string) (sessionOrigin, turnOrigin *Origin)
	// Subscription 返回目标插件在接收端当前的事件订阅快照；配置后 Inbox 在补齐归属之后
	// 执行最终的种类过滤与正文裁剪，使跨设备自管轮次不受事件与正文开关影响，而非自管事件严格遵守开关。
	Subscription func(pluginSyncID string) (Subscription, bool)
	// OnTurnHandled 在轮次终态事件（turn.ended / session.failed）被插件接受后回调，
	// 供宿主清理该轮次的临时触发归属并记录已知终态。
	OnTurnHandled    func(pluginSyncID, conversationID string)
	Clock            Clock
	DedupeTTL        time.Duration
	MaxDedupeEntries int
}

type dedupeKey struct {
	pluginSyncID string
	eventID      string
}

type dedupeEntry struct {
	key    dedupeKey
	seenAt time.Time
}

// Inbox 运行在插件所在设备上，负责按事件 ID 去重（有界 2 小时）、记录插件曾被通知过的会话、
// 附带宿主当前上下文信封，并交给本地插件宿主投递。
type Inbox struct {
	opts InboxOptions

	mu          sync.Mutex
	seen        map[dedupeKey]time.Time
	seenOrder   []dedupeEntry
	lastContext map[string]string
}

// NewInbox 创建一个事件接收端。
func NewInbox(opts InboxOptions) *Inbox {
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.DedupeTTL <= 0 {
		opts.DedupeTTL = DefaultDedupeTTL
	}
	if opts.MaxDedupeEntries <= 0 {
		opts.MaxDedupeEntries = DefaultMaxDedupeEntries
	}
	return &Inbox{
		opts:        opts,
		seen:        make(map[dedupeKey]time.Time),
		lastContext: make(map[string]string),
	}
}

// Accept 接收一批发往指定插件的事件：过滤 2 小时内已接受的重复 ID，附带当前上下文信封交给
// Deliver，仅对真正被接受的事件写入去重表并记录 Notified 会话。
func (in *Inbox) Accept(ctx context.Context, pluginSyncID string, events []Event) ([]string, error) {
	if in == nil || len(events) == 0 {
		return nil, nil
	}

	now := in.opts.Clock.Now()
	alreadySeen := make([]string, 0)
	fresh := make([]Event, 0, len(events))
	batchSeen := make(map[string]struct{}, len(events))

	in.mu.Lock()
	in.pruneExpiredLocked(now)
	for _, ev := range events {
		if _, dupInBatch := batchSeen[ev.ID]; dupInBatch {
			continue
		}
		batchSeen[ev.ID] = struct{}{}
		if _, ok := in.seen[dedupeKey{pluginSyncID: pluginSyncID, eventID: ev.ID}]; ok {
			alreadySeen = append(alreadySeen, ev.ID)
			continue
		}
		fresh = append(fresh, ev)
	}
	in.mu.Unlock()

	if len(fresh) == 0 {
		return alreadySeen, nil
	}
	if in.opts.Deliver == nil {
		return alreadySeen, errNoDeliverer
	}

	if in.opts.ResolveOwnership != nil {
		for i := range fresh {
			if fresh[i].ConversationID == "" {
				continue
			}
			sessionOrigin, turnOrigin := in.opts.ResolveOwnership(ctx, fresh[i].ConversationID)
			probe := fresh[i]
			probe.SessionOrigin = sessionOrigin
			probe.TurnOrigin = turnOrigin
			owned, startedBy := resolveOwnership(probe, pluginSyncID)
			if owned {
				fresh[i].Owned = true
				if fresh[i].StartedBy == "" && startedBy != "" {
					fresh[i].StartedBy = startedBy
				}
			}
		}
	}

	var droppedBySub []string
	if in.opts.Subscription != nil {
		sub, ok := in.opts.Subscription(pluginSyncID)
		kept := fresh[:0]
		for i := range fresh {
			ev := fresh[i]
			if !ok || (!ev.Owned && !sub.Kinds[ev.Kind]) {
				droppedBySub = append(droppedBySub, ev.ID)
				continue
			}
			if !ev.Owned && !sub.IncludeBody {
				ev.Body = ""
			}
			kept = append(kept, ev)
		}
		fresh = kept
		if len(droppedBySub) > 0 {
			now = in.opts.Clock.Now()
			in.mu.Lock()
			for _, id := range droppedBySub {
				in.markSeenLocked(dedupeKey{pluginSyncID: pluginSyncID, eventID: id}, now)
			}
			in.mu.Unlock()
		}
		if len(fresh) == 0 {
			out := make([]string, 0, len(alreadySeen)+len(droppedBySub))
			out = append(out, alreadySeen...)
			out = append(out, droppedBySub...)
			return out, nil
		}
	}

	var normCtx *Context
	var ctxJSON string
	if in.opts.ContextProvider != nil {
		if cur, ok := in.opts.ContextProvider(pluginSyncID); ok && cur != nil {
			normCtx = cur.normalize()
			if raw, merr := json.Marshal(normCtx); merr == nil {
				ctxJSON = string(raw)
			}
		}
	}

	accepted, err := in.opts.Deliver(ctx, pluginSyncID, Envelope{
		Events:  fresh,
		Context: normCtx,
	})

	acceptedSet := make(map[string]struct{}, len(accepted))
	for _, id := range accepted {
		acceptedSet[id] = struct{}{}
	}

	var toNotify []string
	var handledTurns []string
	if len(acceptedSet) > 0 || (err == nil && ctxJSON != "") {
		now = in.opts.Clock.Now()
		in.mu.Lock()
		for _, ev := range fresh {
			if _, ok := acceptedSet[ev.ID]; !ok {
				continue
			}
			in.markSeenLocked(dedupeKey{pluginSyncID: pluginSyncID, eventID: ev.ID}, now)
			if ev.ConversationID != "" {
				toNotify = append(toNotify, ev.ConversationID)
				if ev.Kind == KindTurnEnded || ev.Kind == KindSessionFailed {
					handledTurns = append(handledTurns, ev.ConversationID)
				}
			}
		}
		if err == nil && ctxJSON != "" {
			in.lastContext[pluginSyncID] = ctxJSON
		}
		in.mu.Unlock()
	}

	if in.opts.RecordNotified != nil {
		for _, convID := range toNotify {
			in.opts.RecordNotified(pluginSyncID, convID)
		}
	}
	if in.opts.OnTurnHandled != nil {
		for _, convID := range handledTurns {
			in.opts.OnTurnHandled(pluginSyncID, convID)
		}
	}

	out := make([]string, 0, len(alreadySeen)+len(droppedBySub)+len(accepted))
	out = append(out, alreadySeen...)
	out = append(out, droppedBySub...)
	out = append(out, accepted...)
	return out, err
}

// PushContext 在插件的绑定人员、可用 agent 或回调开关发生变化时，向其推送空事件列表与最新上下文。
// 若上下文与上次成功推送时完全一致则不发送；发送失败不更新缓存，下次调用仍会补推。
func (in *Inbox) PushContext(ctx context.Context, pluginSyncID string) error {
	if in == nil || pluginSyncID == "" || in.opts.ContextProvider == nil || in.opts.Deliver == nil {
		return nil
	}
	cur, ok := in.opts.ContextProvider(pluginSyncID)
	if !ok || cur == nil {
		return nil
	}
	normCtx := cur.normalize()
	raw, err := json.Marshal(normCtx)
	if err != nil {
		return err
	}
	ctxJSON := string(raw)

	in.mu.Lock()
	unchanged := in.lastContext[pluginSyncID] == ctxJSON
	in.mu.Unlock()
	if unchanged {
		return nil
	}

	if _, err := in.opts.Deliver(ctx, pluginSyncID, Envelope{
		Events:  []Event{},
		Context: normCtx,
	}); err != nil {
		return err
	}

	in.mu.Lock()
	in.lastContext[pluginSyncID] = ctxJSON
	in.mu.Unlock()
	return nil
}

func (in *Inbox) pruneExpiredLocked(now time.Time) {
	if len(in.seenOrder) == 0 {
		return
	}
	cutoff := now.Add(-in.opts.DedupeTTL)
	dropCount := 0
	for dropCount < len(in.seenOrder) && in.seenOrder[dropCount].seenAt.Before(cutoff) {
		entry := in.seenOrder[dropCount]
		if cur, ok := in.seen[entry.key]; ok && cur.Equal(entry.seenAt) {
			delete(in.seen, entry.key)
		}
		dropCount++
	}
	if dropCount > 0 {
		in.seenOrder = append([]dedupeEntry(nil), in.seenOrder[dropCount:]...)
	}
}

func (in *Inbox) markSeenLocked(key dedupeKey, now time.Time) {
	in.seen[key] = now
	in.seenOrder = append(in.seenOrder, dedupeEntry{key: key, seenAt: now})
	for len(in.seen) > in.opts.MaxDedupeEntries && len(in.seenOrder) > 0 {
		oldest := in.seenOrder[0]
		in.seenOrder = in.seenOrder[1:]
		if cur, ok := in.seen[oldest.key]; ok && cur.Equal(oldest.seenAt) {
			delete(in.seen, oldest.key)
		}
	}
}
