package pluginevents

import (
	"container/list"
	"strings"
	"sync"
	"time"
)

// 默认轮次归属追踪表的容量与保留窗口：单轮可能持续数小时，保留 24 小时。
const (
	DefaultMaxTurnOrigins = 2048
	DefaultTurnOriginTTL  = 24 * time.Hour
)

// TurnTrackerOptions 配置轮次触发归属追踪表的时钟、容量与过期窗口。
type TurnTrackerOptions struct {
	Clock      Clock
	MaxEntries int
	TTL        time.Duration
}

type turnOriginEntry struct {
	conversationID string
	origin         Origin
	recordedAt     time.Time
	seq            uint64
}

// TurnTracker 记录「某会话当前这一轮由哪个插件与外部用户触发」，供发布侧与接收侧共用。
// 有容量上限与 24 小时过期窗口；轮次终态事件被处理或发送失败撤销时清除。
type TurnTracker struct {
	clock      Clock
	maxEntries int
	ttl        time.Duration

	mu      sync.Mutex
	nextSeq uint64
	order   *list.List // front = 最旧，back = 最新
	entries map[string]*list.Element
}

// NewTurnTracker 创建一个有界且带过期时间的轮次触发归属追踪表。
func NewTurnTracker(opts TurnTrackerOptions) *TurnTracker {
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.MaxEntries <= 0 {
		opts.MaxEntries = DefaultMaxTurnOrigins
	}
	if opts.TTL <= 0 {
		opts.TTL = DefaultTurnOriginTTL
	}
	return &TurnTracker{
		clock:      opts.Clock,
		maxEntries: opts.MaxEntries,
		ttl:        opts.TTL,
		order:      list.New(),
		entries:    make(map[string]*list.Element),
	}
}

// Note 登记会话当前轮次的插件触发来源，并返回撤销函数（发送失败时调用，仅清除同一次登记）。
func (t *TurnTracker) Note(conversationID string, origin Origin) func() {
	if t == nil {
		return func() {}
	}
	convID := strings.TrimSpace(conversationID)
	origin.PluginSyncID = strings.TrimSpace(origin.PluginSyncID)
	origin.ExternalID = strings.TrimSpace(origin.ExternalID)
	if convID == "" || origin.PluginSyncID == "" {
		return func() {}
	}

	now := t.clock.Now()
	t.mu.Lock()
	t.pruneExpiredLocked(now)
	t.nextSeq++
	seq := t.nextSeq
	if elem, ok := t.entries[convID]; ok {
		entry := elem.Value.(*turnOriginEntry)
		entry.origin = origin
		entry.recordedAt = now
		entry.seq = seq
		t.order.MoveToBack(elem)
	} else {
		elem := t.order.PushBack(&turnOriginEntry{
			conversationID: convID,
			origin:         origin,
			recordedAt:     now,
			seq:            seq,
		})
		t.entries[convID] = elem
		for len(t.entries) > t.maxEntries {
			front := t.order.Front()
			if front == nil {
				break
			}
			t.order.Remove(front)
			delete(t.entries, front.Value.(*turnOriginEntry).conversationID)
		}
	}
	t.mu.Unlock()

	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		elem, ok := t.entries[convID]
		if !ok {
			return
		}
		if elem.Value.(*turnOriginEntry).seq != seq {
			return
		}
		t.order.Remove(elem)
		delete(t.entries, convID)
	}
}

// Lookup 查询会话当前轮次的插件触发来源；过期条目会被顺带清理，有效条目保留至终态事件处理。
func (t *TurnTracker) Lookup(conversationID string) *Origin {
	if t == nil {
		return nil
	}
	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		return nil
	}

	now := t.clock.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneExpiredLocked(now)
	elem, ok := t.entries[convID]
	if !ok {
		return nil
	}
	cp := elem.Value.(*turnOriginEntry).origin
	return &cp
}

// Complete 在轮次终态事件被对应插件处理后清除记录。
// 仅当记录仍归属 pluginSyncID（或 pluginSyncID 为空）时清除，避免同设备其他插件误删。
func (t *TurnTracker) Complete(conversationID, pluginSyncID string) {
	if t == nil {
		return
	}
	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		return
	}
	pluginSyncID = strings.TrimSpace(pluginSyncID)

	t.mu.Lock()
	defer t.mu.Unlock()
	elem, ok := t.entries[convID]
	if !ok {
		return
	}
	if pluginSyncID != "" && elem.Value.(*turnOriginEntry).origin.PluginSyncID != pluginSyncID {
		return
	}
	t.order.Remove(elem)
	delete(t.entries, convID)
}

// Clear 清空全部轮次触发记录（例如账号登出时）。
func (t *TurnTracker) Clear() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.order.Init()
	t.entries = make(map[string]*list.Element)
}

func (t *TurnTracker) pruneExpiredLocked(now time.Time) {
	cutoff := now.Add(-t.ttl)
	for {
		front := t.order.Front()
		if front == nil {
			return
		}
		entry := front.Value.(*turnOriginEntry)
		if !entry.recordedAt.Before(cutoff) {
			return
		}
		t.order.Remove(front)
		delete(t.entries, entry.conversationID)
	}
}
