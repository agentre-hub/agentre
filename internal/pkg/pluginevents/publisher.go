package pluginevents

import (
	"context"
	"errors"
	"sync"
	"time"
)

var errNoDeliverer = errors.New("pluginevents: deliverer not configured")

// PublisherOptions 配置事件发布器的宿主端口与队列边界。
type PublisherOptions struct {
	LocalDeviceFingerprint string
	Subscriptions          func() []Subscription
	LocalDeliver           func(ctx context.Context, pluginSyncID string, events []Event) (accepted []string, err error)
	RemoteDeliver          func(ctx context.Context, deviceFingerprint, pluginSyncID string, events []Event) (accepted []string, err error)
	PendingStillOpen       func(conversationID, requestID string) bool
	Clock                  Clock
	Retention              time.Duration
	MaxQueuePerPlugin      int
	MaxBodyBytes           int
	DeliverTimeout         time.Duration
	Backoff                func(attempt int) time.Duration
}

// Publisher 运行在执行会话的设备上，负责按订阅过滤与裁剪事件、维护单插件有序队列，
// 并在目标不可达时按退避重试（最长保留 1 小时，有界容量，恢复后按序补送）。
type Publisher struct {
	opts PublisherOptions

	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	wg        sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	workers map[string]*pluginWorker
}

type queuedItem struct {
	event      Event
	enqueuedAt time.Time
}

type pluginWorker struct {
	pub          *Publisher
	pluginSyncID string

	mu     sync.Mutex
	queue  []queuedItem
	notify chan struct{}
	kick   chan struct{}
}

// NewPublisher 创建一个事件发布器。调用方在退出时应调用 Close 停止后台投递协程。
func NewPublisher(opts PublisherOptions) *Publisher {
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.Retention <= 0 {
		opts.Retention = DefaultRetention
	}
	if opts.MaxQueuePerPlugin <= 0 {
		opts.MaxQueuePerPlugin = DefaultMaxQueuePerPlugin
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if opts.DeliverTimeout <= 0 {
		opts.DeliverTimeout = DefaultDeliverTimeout
	}
	if opts.Backoff == nil {
		opts.Backoff = defaultBackoff
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Publisher{
		opts:    opts,
		ctx:     ctx,
		cancel:  cancel,
		workers: make(map[string]*pluginWorker),
	}
}

// Publish 将一条宿主事件按当前订阅分发到各目标插件的有序队列中；该方法永不阻塞。
func (p *Publisher) Publish(ev Event) {
	if p == nil || p.opts.Subscriptions == nil {
		return
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return
	}

	now := p.opts.Clock.Now()
	if ev.At == 0 {
		ev.At = now.UnixMilli()
	}
	if ev.ID == "" {
		ev.ID = StableEventID(ev)
	}

	subs := p.opts.Subscriptions()
	for _, sub := range subs {
		if sub.PluginSyncID == "" {
			continue
		}
		owned, startedBy := resolveOwnership(ev, sub.PluginSyncID)
		isRemote := sub.DeviceFingerprint != "" && sub.DeviceFingerprint != p.opts.LocalDeviceFingerprint
		// 跨设备回调插件在执行设备上不知晓远端会话或轮次归属，交由接收端 Inbox 结合归属判定开关与正文裁剪。
		deferToRemoteInbox := isRemote && sub.HasCallbacks && isSessionEventKind(ev.Kind)
		if !owned && !sub.Kinds[ev.Kind] && !deferToRemoteInbox {
			continue
		}

		perPlugin := ev.cloneForDelivery()
		perPlugin.Owned = owned
		perPlugin.StartedBy = startedBy
		if owned || sub.IncludeBody || deferToRemoteInbox {
			perPlugin.Body = TruncateBody(perPlugin.Body, p.opts.MaxBodyBytes)
		} else {
			perPlugin.Body = ""
		}

		p.enqueue(sub.PluginSyncID, queuedItem{
			event:      perPlugin,
			enqueuedAt: now,
		})
	}
}

// Kick 在目标插件或目标设备恢复可用时唤醒其队列，重置退避并立即尝试按序补送。
func (p *Publisher) Kick(pluginSyncID string) {
	if p == nil || pluginSyncID == "" {
		return
	}
	p.mu.Lock()
	w := p.workers[pluginSyncID]
	p.mu.Unlock()
	if w == nil {
		return
	}
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Close 取消所有进行中的投递并等待后台协程退出；多次调用安全。
func (p *Publisher) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.cancel()
		p.wg.Wait()
	})
}

func (p *Publisher) enqueue(pluginSyncID string, item queuedItem) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	w, ok := p.workers[pluginSyncID]
	if !ok {
		w = &pluginWorker{
			pub:          p,
			pluginSyncID: pluginSyncID,
			notify:       make(chan struct{}, 1),
			kick:         make(chan struct{}, 1),
		}
		p.workers[pluginSyncID] = w
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			w.run()
		}()
	}
	p.mu.Unlock()

	w.mu.Lock()
	w.queue = append(w.queue, item)
	if excess := len(w.queue) - p.opts.MaxQueuePerPlugin; excess > 0 {
		// 超出单插件队列容量时丢弃最老的事件，保留最新事件且维持顺序。
		w.queue = append([]queuedItem(nil), w.queue[excess:]...)
	}
	w.mu.Unlock()

	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *pluginWorker) run() {
	attempt := 0
	for {
		if w.pub.ctx.Err() != nil {
			return
		}

		batch, targetFP := w.prepareBatch()
		if len(batch) == 0 {
			attempt = 0
			select {
			case <-w.notify:
			case <-w.kick:
			case <-w.pub.ctx.Done():
				return
			}
			continue
		}

		accepted, err := w.deliver(targetFP, batch)
		allAccepted := w.applyAccepted(batch, accepted)

		if err == nil && allAccepted {
			attempt = 0
			continue
		}

		attempt++
		delay := w.pub.opts.Backoff(attempt)
		select {
		case <-w.pub.opts.Clock.After(delay):
		case <-w.kick:
			attempt = 0
		case <-w.pub.ctx.Done():
			return
		}
	}
}

func (w *pluginWorker) prepareBatch() ([]Event, string) {
	now := w.pub.opts.Clock.Now()
	targetFP, subscribed := w.targetDevice()

	w.mu.Lock()
	if !subscribed {
		// 插件已停用或删除:积压的事件一条都不能再发给它。
		w.queue = nil
	}
	// 先按 1 小时保留窗口清理过期项。
	kept := w.queue[:0]
	for _, item := range w.queue {
		if now.Sub(item.enqueuedAt) > w.pub.opts.Retention {
			continue
		}
		kept = append(kept, item)
	}
	w.queue = kept
	snapshot := append([]queuedItem(nil), w.queue...)
	w.mu.Unlock()

	if len(snapshot) == 0 {
		return nil, ""
	}

	// 在锁外核对等待型事件是否仍未处理，已处理的等待直接丢弃不再补送。
	if w.pub.opts.PendingStillOpen != nil {
		var droppedIDs map[string]struct{}
		for _, item := range snapshot {
			if item.event.Kind != KindSessionWaiting || item.event.Pending == nil || item.event.Pending.RequestID == "" {
				continue
			}
			if !w.pub.opts.PendingStillOpen(item.event.ConversationID, item.event.Pending.RequestID) {
				if droppedIDs == nil {
					droppedIDs = make(map[string]struct{})
				}
				droppedIDs[item.event.ID] = struct{}{}
			}
		}
		if len(droppedIDs) > 0 {
			w.removeIDs(droppedIDs)
			filtered := snapshot[:0]
			for _, item := range snapshot {
				if _, drop := droppedIDs[item.event.ID]; !drop {
					filtered = append(filtered, item)
				}
			}
			snapshot = filtered
		}
	}

	if len(snapshot) == 0 {
		return nil, ""
	}

	if len(snapshot) > DefaultMaxBatch {
		snapshot = snapshot[:DefaultMaxBatch]
	}
	events := make([]Event, len(snapshot))
	for i, item := range snapshot {
		events[i] = item.event
	}
	return events, targetFP
}

// targetDevice 取插件当前所在设备;插件换了设备时,积压的事件跟着走。
func (w *pluginWorker) targetDevice() (string, bool) {
	for _, sub := range w.pub.opts.Subscriptions() {
		if sub.PluginSyncID == w.pluginSyncID {
			return sub.DeviceFingerprint, true
		}
	}
	return "", false
}

func (w *pluginWorker) deliver(targetFP string, events []Event) ([]string, error) {
	ctx, cancel := context.WithTimeout(w.pub.ctx, w.pub.opts.DeliverTimeout)
	defer cancel()

	if targetFP == "" || targetFP == w.pub.opts.LocalDeviceFingerprint {
		if w.pub.opts.LocalDeliver == nil {
			return nil, errNoDeliverer
		}
		return w.pub.opts.LocalDeliver(ctx, w.pluginSyncID, events)
	}
	if w.pub.opts.RemoteDeliver == nil {
		return nil, errNoDeliverer
	}
	return w.pub.opts.RemoteDeliver(ctx, targetFP, w.pluginSyncID, events)
}

func (w *pluginWorker) applyAccepted(sent []Event, accepted []string) bool {
	if len(accepted) == 0 {
		return false
	}
	acceptedSet := make(map[string]struct{}, len(accepted))
	for _, id := range accepted {
		acceptedSet[id] = struct{}{}
	}
	w.removeIDs(acceptedSet)

	for _, ev := range sent {
		if _, ok := acceptedSet[ev.ID]; !ok {
			return false
		}
	}
	return true
}

func (w *pluginWorker) removeIDs(ids map[string]struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	kept := w.queue[:0]
	for _, item := range w.queue {
		if _, remove := ids[item.event.ID]; remove {
			continue
		}
		kept = append(kept, item)
	}
	w.queue = kept
}

func isSessionEventKind(kind string) bool {
	switch kind {
	case KindTurnEnded, KindSessionWaiting, KindSessionFailed:
		return true
	default:
		return false
	}
}

// resolveOwnership 判定事件对某个插件是否属于「自管」：
// 仅对会话类事件生效（turn.ended / session.waiting / session.failed）。
// 若本轮由该插件发来的消息触发，则归属它且 startedBy 为本轮触发者；
// 否则若会话由该插件发起，则归属它且 startedBy 为会话发起者。
func resolveOwnership(ev Event, pluginSyncID string) (bool, string) {
	if !isSessionEventKind(ev.Kind) {
		return false, ""
	}
	if ev.TurnOrigin != nil && ev.TurnOrigin.PluginSyncID == pluginSyncID {
		return true, ev.TurnOrigin.ExternalID
	}
	if ev.SessionOrigin != nil && ev.SessionOrigin.PluginSyncID == pluginSyncID {
		return true, ev.SessionOrigin.ExternalID
	}
	return false, ""
}
