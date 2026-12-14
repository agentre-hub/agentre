package pluginevents_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
)

// fakeClock 用于确定性地推进保留窗口、退避与去重过期，避免测试依赖真实 wall clock。
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []clockWaiter
}

type clockWaiter struct {
	deadline time.Time
	ch       chan time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.waiters = append(c.waiters, clockWaiter{deadline: c.now.Add(d), ch: ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	remaining := c.waiters[:0]
	for _, w := range c.waiters {
		if !w.deadline.After(now) {
			w.ch <- now
		} else {
			remaining = append(remaining, w)
		}
	}
	c.waiters = remaining
	c.mu.Unlock()
}

func (c *fakeClock) WaiterCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waiters)
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestEvent_JSONAndStableID(t *testing.T) {
	t.Run("事件 JSON 字段与契约逐字一致，内部归属与轮次字段不泄露", func(t *testing.T) {
		ev := pluginevents.Event{
			ID:             "ev_1",
			Kind:           pluginevents.KindSessionWaiting,
			At:             1700000000123,
			ConversationID: "conv-1",
			Title:          "Fix bug",
			Agent:          &pluginevents.AgentRef{SyncID: "agent-1", Name: "Coder"},
			Device:         &pluginevents.DeviceRef{Fingerprint: "sha256:dev1", Name: "Mac"},
			URL:            "https://app.agentrehub.com/c/conv-1",
			Pending: &pluginevents.PendingInfo{
				RequestID: "req-9",
				Type:      pluginevents.PendingTypeApproval,
				Tool:      "shell",
				Summary:   "rm -rf /tmp/x",
				Options:   []string{"allow", "deny"},
			},
			Body:          "hello",
			Owned:         true,
			StartedBy:     "tg:42",
			TurnID:        "turn-1",
			SessionOrigin: &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"},
			TurnOrigin:    &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"},
		}
		raw, err := json.Marshal(ev)
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		assert.Equal(t, "ev_1", m["id"])
		assert.Equal(t, "session.waiting", m["kind"])
		assert.Equal(t, float64(1700000000123), m["at"])
		assert.Equal(t, "conv-1", m["conversationId"])
		assert.Equal(t, "Fix bug", m["title"])
		assert.Equal(t, true, m["owned"])
		assert.Equal(t, "tg:42", m["startedBy"])
		assert.NotContains(t, m, "TurnID")
		assert.NotContains(t, m, "SessionOrigin")
		assert.NotContains(t, m, "TurnOrigin")

		pendingMap := m["pending"].(map[string]any)
		assert.Equal(t, "req-9", pendingMap["requestId"])
		assert.Equal(t, "approval", pendingMap["type"])
	})

	t.Run("app.stopped 不带 conversationId 并携带 app 引用", func(t *testing.T) {
		ev := pluginevents.Event{
			ID:   "ev_app",
			Kind: pluginevents.KindAppStopped,
			At:   1700000000999,
			App:  &pluginevents.AppRef{ID: "app-status", Name: "Status Panel"},
		}
		raw, err := json.Marshal(ev)
		require.NoError(t, err)

		var m map[string]any
		require.NoError(t, json.Unmarshal(raw, &m))
		assert.NotContains(t, m, "conversationId")
		appMap := m["app"].(map[string]any)
		assert.Equal(t, "app-status", appMap["id"])
		assert.Equal(t, "Status Panel", appMap["name"])
	})

	t.Run("稳定事件标识由 kind + conversation + turn/request 推导且跨时间戳不变", func(t *testing.T) {
		ev1 := pluginevents.Event{
			Kind:           pluginevents.KindTurnEnded,
			At:             1000,
			ConversationID: "conv-1",
			TurnID:         "turn-42",
		}
		ev2 := pluginevents.Event{
			Kind:           pluginevents.KindTurnEnded,
			At:             9999,
			ConversationID: "conv-1",
			TurnID:         "turn-42",
		}
		evOtherTurn := pluginevents.Event{
			Kind:           pluginevents.KindTurnEnded,
			At:             1000,
			ConversationID: "conv-1",
			TurnID:         "turn-43",
		}
		id1 := pluginevents.StableEventID(ev1)
		id2 := pluginevents.StableEventID(ev2)
		idOther := pluginevents.StableEventID(evOtherTurn)
		assert.NotEmpty(t, id1)
		assert.Equal(t, id1, id2)
		assert.NotEqual(t, id1, idOther)

		wait1 := pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			At:             1000,
			ConversationID: "conv-1",
			Pending:        &pluginevents.PendingInfo{RequestID: "req-1"},
		}
		wait2 := pluginevents.Event{
			Kind:           pluginevents.KindSessionWaiting,
			At:             2000,
			ConversationID: "conv-1",
			Pending:        &pluginevents.PendingInfo{RequestID: "req-1"},
		}
		assert.Equal(t, pluginevents.StableEventID(wait1), pluginevents.StableEventID(wait2))

		// 调用方已指定 ID 时保持原值。
		explicit := pluginevents.Event{ID: "custom-id", Kind: pluginevents.KindTurnEnded}
		assert.Equal(t, "custom-id", pluginevents.StableEventID(explicit))
	})
}

func TestTruncateBody_RuneSafe(t *testing.T) {
	short := "hello 世界"
	assert.Equal(t, short, pluginevents.TruncateBody(short, pluginevents.DefaultMaxBodyBytes))

	// 构造超出 16 KiB 且边界落在 3 字节中文字符中间的正文。
	long := strings.Repeat("中", 6000) // 18000 bytes > 16384
	got := pluginevents.TruncateBody(long, pluginevents.DefaultMaxBodyBytes)
	assert.LessOrEqual(t, len(got), pluginevents.DefaultMaxBodyBytes)
	assert.True(t, utf8.ValidString(got), "truncated body must remain valid UTF-8")
	assert.True(t, strings.HasSuffix(got, pluginevents.BodyTruncatedMarker))
}

func TestPublisher_FilteringBodyAndOwnership(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))

	var mu sync.Mutex
	delivered := map[string][]pluginevents.Event{}

	subs := []pluginevents.Subscription{
		{
			PluginSyncID:      "plug-ntfy",
			Kinds:             map[string]bool{pluginevents.KindTurnEnded: true},
			IncludeBody:       false,
			DeviceFingerprint: "fp-local",
		},
		{
			PluginSyncID:      "plug-slack",
			Kinds:             map[string]bool{pluginevents.KindTurnEnded: true},
			IncludeBody:       true,
			DeviceFingerprint: "fp-local",
		},
		{
			// 所有事件开关与正文开关均关闭，但作为会话/轮次归属方仍应收到带正文的 owned 事件。
			PluginSyncID:      "plug-tg",
			Kinds:             map[string]bool{},
			IncludeBody:       false,
			DeviceFingerprint: "fp-local",
		},
	}

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Subscriptions:          func() []pluginevents.Subscription { return subs },
		LocalDeliver: func(ctx context.Context, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			delivered[pluginSyncID] = append(delivered[pluginSyncID], events...)
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})
	defer pub.Close()

	// 1. 桌面发起的会话，由 plug-tg 的外部用户 tg:99 触发本轮：
	//    - plug-ntfy: 订阅了 turn.ended 但未开正文 -> 收到，body 为空，owned=false
	//    - plug-slack: 订阅了 turn.ended 且开正文 -> 收到，body 保留，owned=false
	//    - plug-tg: 未开事件开关也未开正文，但触发了本轮 -> 绕过开关，收到，body 保留，owned=true, startedBy=tg:99
	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-1",
		TurnID:         "t-1",
		Body:           "final answer",
		TurnOrigin:     &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:99"},
	})

	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered["plug-ntfy"]) == 1 && len(delivered["plug-slack"]) == 1 && len(delivered["plug-tg"]) == 1
	})

	mu.Lock()
	ntfyEv := delivered["plug-ntfy"][0]
	slackEv := delivered["plug-slack"][0]
	tgEv := delivered["plug-tg"][0]
	mu.Unlock()

	assert.Equal(t, ntfyEv.ID, slackEv.ID)
	assert.Equal(t, ntfyEv.ID, tgEv.ID)
	assert.Empty(t, ntfyEv.Body)
	assert.False(t, ntfyEv.Owned)
	assert.Empty(t, ntfyEv.StartedBy)

	assert.Equal(t, "final answer", slackEv.Body)
	assert.False(t, slackEv.Owned)

	assert.Equal(t, "final answer", tgEv.Body)
	assert.True(t, tgEv.Owned)
	assert.Equal(t, "tg:99", tgEv.StartedBy)

	// 2. 会话由 plug-tg(tg:1) 发起，桌面继续对话（TurnOrigin 为空）：startedBy 应为发起人 tg:1。
	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindSessionFailed,
		ConversationID: "conv-2",
		TurnID:         "t-2",
		Error:          "boom",
		Body:           "partial",
		SessionOrigin:  &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:1"},
	})

	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered["plug-tg"]) == 2
	})

	mu.Lock()
	tgEv2 := delivered["plug-tg"][1]
	ntfyCount := len(delivered["plug-ntfy"])
	mu.Unlock()
	assert.True(t, tgEv2.Owned)
	assert.Equal(t, "tg:1", tgEv2.StartedBy)
	assert.Equal(t, "partial", tgEv2.Body)
	assert.Equal(t, 1, ntfyCount, "plug-ntfy did not subscribe to session.failed")

	// 3. app.stopped 不受 owned 绕过影响，即使误填 SessionOrigin 也不会推给未订阅的 plug-tg。
	pub.Publish(pluginevents.Event{
		Kind:          pluginevents.KindAppStopped,
		App:           &pluginevents.AppRef{ID: "app-1", Name: "Panel"},
		SessionOrigin: &pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:1"},
	})
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	assert.Len(t, delivered["plug-tg"], 2)
	mu.Unlock()
}

func TestPublisher_RemoteRoutingAndNonBlocking(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	blockCh := make(chan struct{})
	var remoteFP atomic.Value
	var remoteCount atomic.Int32

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{
				{
					PluginSyncID:      "plug-remote",
					Kinds:             map[string]bool{pluginevents.KindTurnEnded: true},
					DeviceFingerprint: "fp-box",
				},
			}
		},
		RemoteDeliver: func(ctx context.Context, fp, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			remoteFP.Store(fp)
			select {
			case <-blockCh:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			remoteCount.Add(int32(len(events)))
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})

	start := time.Now()
	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-r1",
		TurnID:         "turn-1",
	})
	assert.Less(t, time.Since(start), 50*time.Millisecond, "Publish must not block on slow RemoteDeliver")

	close(blockCh)
	waitUntil(t, time.Second, func() bool { return remoteCount.Load() == 1 })
	assert.Equal(t, "fp-box", remoteFP.Load())

	// Close 必须干净停止后台 worker。
	pub.Close()
	// Close 后 Publish 静默忽略且不 panic。
	pub.Publish(pluginevents.Event{Kind: pluginevents.KindTurnEnded, ConversationID: "conv-after", TurnID: "t"})
}

func TestPublisher_RetryRetentionBoundKickAndAnsweredWaitingDropped(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))

	var mu sync.Mutex
	failDeliver := true
	deliveredIDs := []string{}
	pendingOpen := map[string]bool{
		"req-answered": true,
		"req-open":     true,
	}

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Retention:              time.Hour,
		MaxQueuePerPlugin:      4,
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{
				{
					PluginSyncID:      "plug-tg",
					Kinds:             map[string]bool{pluginevents.KindTurnEnded: true, pluginevents.KindSessionWaiting: true},
					DeviceFingerprint: "fp-local",
				},
			}
		},
		PendingStillOpen: func(conversationID, requestID string) bool {
			mu.Lock()
			defer mu.Unlock()
			return pendingOpen[requestID]
		},
		LocalDeliver: func(ctx context.Context, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			if failDeliver {
				return nil, errors.New("plugin offline")
			}
			ids := make([]string, 0, len(events))
			for _, ev := range events {
				deliveredIDs = append(deliveredIDs, ev.ID)
				ids = append(ids, ev.ID)
			}
			return ids, nil
		},
	})
	defer pub.Close()

	// 先入队一条旧事件，待会儿推进超过 1 小时验证被过期丢弃。
	pub.Publish(pluginevents.Event{ID: "ev-expired", Kind: pluginevents.KindTurnEnded, ConversationID: "c1", TurnID: "t0"})
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })

	// 在 t+0 入队 ev-expired，t+30m 入队 3 条事件，此时队列刚好 4 条；
	// 再推进 35 分钟（总 65 分钟）：ev-expired 已超 1 小时被丢弃，其余 3 条仍在保留期内。
	clk.Advance(30 * time.Minute)
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })
	pub.Publish(pluginevents.Event{
		ID:             "ev-wait-answered",
		Kind:           pluginevents.KindSessionWaiting,
		ConversationID: "c1",
		Pending:        &pluginevents.PendingInfo{RequestID: "req-answered", Type: pluginevents.PendingTypeApproval},
	})
	pub.Publish(pluginevents.Event{
		ID:             "ev-wait-open",
		Kind:           pluginevents.KindSessionWaiting,
		ConversationID: "c1",
		Pending:        &pluginevents.PendingInfo{RequestID: "req-open", Type: pluginevents.PendingTypeApproval},
	})
	pub.Publish(pluginevents.Event{ID: "ev-fresh", Kind: pluginevents.KindTurnEnded, ConversationID: "c1", TurnID: "t1"})

	// 推进 35 分钟：ev-expired 年龄 65 分钟（>1h 应丢弃）；其余 3 条年龄 35 分钟（<=1h 保留）。
	clk.Advance(35 * time.Minute)
	// 等这次补送失败、重新进入退避,否则已取走的那一批仍会带着下面才标记的等待。
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })

	// 在恢复前把 req-answered 标记为已处理，并让目标恢复在线。
	mu.Lock()
	pendingOpen["req-answered"] = false
	failDeliver = false
	mu.Unlock()

	pub.Kick("plug-tg")

	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(deliveredIDs) == 2
	})

	mu.Lock()
	got := append([]string(nil), deliveredIDs...)
	mu.Unlock()
	assert.Equal(t, []string{"ev-wait-open", "ev-fresh"}, got, "expired and answered-waiting events must be dropped; remaining delivered in order")
}

func TestPublisher_BoundedQueueDropsOldest(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	var mu sync.Mutex
	failDeliver := true
	deliveredIDs := []string{}

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		MaxQueuePerPlugin:      3,
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{
				{PluginSyncID: "plug-1", Kinds: map[string]bool{pluginevents.KindTurnEnded: true}, DeviceFingerprint: "fp-local"},
			}
		},
		LocalDeliver: func(ctx context.Context, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			if failDeliver {
				return nil, errors.New("offline")
			}
			ids := make([]string, 0, len(events))
			for _, ev := range events {
				deliveredIDs = append(deliveredIDs, ev.ID)
				ids = append(ids, ev.ID)
			}
			return ids, nil
		},
	})
	defer pub.Close()

	// 先触发一次失败让 worker 进入退避等待。
	pub.Publish(pluginevents.Event{ID: "e1", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })

	pub.Publish(pluginevents.Event{ID: "e2", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	pub.Publish(pluginevents.Event{ID: "e3", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	pub.Publish(pluginevents.Event{ID: "e4", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	pub.Publish(pluginevents.Event{ID: "e5", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})

	mu.Lock()
	failDeliver = false
	mu.Unlock()
	pub.Kick("plug-1")

	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(deliveredIDs) == 3
	})

	mu.Lock()
	got := append([]string(nil), deliveredIDs...)
	mu.Unlock()
	assert.Equal(t, []string{"e3", "e4", "e5"}, got)
}

func TestPublisher_BackoffRetryAndPartialAccept(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	var mu sync.Mutex
	attempts := 0
	var batches [][]string

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{
				{PluginSyncID: "plug-1", Kinds: map[string]bool{pluginevents.KindTurnEnded: true}, DeviceFingerprint: "fp-local"},
			}
		},
		LocalDeliver: func(ctx context.Context, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			batches = append(batches, ids)
			switch attempts {
			case 1:
				// 首次仅接受第一条，第二条需退避重试。
				return ids[:1], errors.New("partial failure")
			default:
				return ids, nil
			}
		},
	})
	defer pub.Close()

	pub.Publish(pluginevents.Event{ID: "e1", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	pub.Publish(pluginevents.Event{ID: "e2", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})

	// 等待首次投递失败并进入退避定时器。
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })

	// 推进 1 秒触发退避重试（不调用 Kick）。
	clk.Advance(time.Second)

	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts >= 2
	})

	mu.Lock()
	gotBatches := append([][]string(nil), batches...)
	mu.Unlock()
	require.GreaterOrEqual(t, len(gotBatches), 2)
	// 第一批至少包含 e1；被接受的 e1 不应出现在后续重试批次中，且 e2 最终被送达。
	for _, b := range gotBatches[1:] {
		assert.NotContains(t, b, "e1")
	}
	assert.Contains(t, gotBatches[len(gotBatches)-1], "e2")
}

// 插件停用或删除后,还在排队的事件不能再发给它。
func TestPublisher_DropsQueueWhenSubscriptionIsGone(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	var mu sync.Mutex
	enabled, offline := true, true
	attempts := 0

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Subscriptions: func() []pluginevents.Subscription {
			mu.Lock()
			defer mu.Unlock()
			if !enabled {
				return nil
			}
			return []pluginevents.Subscription{
				{PluginSyncID: "plug-1", Kinds: map[string]bool{pluginevents.KindTurnEnded: true}, DeviceFingerprint: "fp-local"},
			}
		},
		LocalDeliver: func(_ context.Context, _ string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if offline {
				return nil, errors.New("offline")
			}
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})
	defer pub.Close()

	pub.Publish(pluginevents.Event{ID: "e1", Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })

	mu.Lock()
	enabled, offline = false, false
	before := attempts
	mu.Unlock()
	pub.Kick("plug-1")

	assert.Never(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts > before
	}, 100*time.Millisecond, 5*time.Millisecond)

	// 重新启用后从新事件开始,停用期间积压的旧事件不补发。
	mu.Lock()
	enabled = true
	mu.Unlock()
	pub.Kick("plug-1")
	assert.Never(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return attempts > before
	}, 100*time.Millisecond, 5*time.Millisecond)
}

// 积压很多时分批送,单次调用才不会大到必然超时。
func TestPublisher_DeliversBacklogInBoundedOrderedBatches(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	var mu sync.Mutex
	offline := true
	var batches [][]string
	total := pluginevents.DefaultMaxBatch*2 + 5

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-local",
		Clock:                  clk,
		Subscriptions: func() []pluginevents.Subscription {
			return []pluginevents.Subscription{
				{PluginSyncID: "plug-1", Kinds: map[string]bool{pluginevents.KindTurnEnded: true}, DeviceFingerprint: "fp-local"},
			}
		},
		LocalDeliver: func(_ context.Context, _ string, events []pluginevents.Event) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			if offline {
				return nil, errors.New("offline")
			}
			ids := make([]string, len(events))
			for i, ev := range events {
				ids[i] = ev.ID
			}
			batches = append(batches, ids)
			return ids, nil
		},
	})
	defer pub.Close()

	want := make([]string, 0, total)
	for i := range total {
		id := fmt.Sprintf("e%03d", i)
		want = append(want, id)
		pub.Publish(pluginevents.Event{ID: id, Kind: pluginevents.KindTurnEnded, ConversationID: "c1"})
	}
	waitUntil(t, time.Second, func() bool { return clk.WaiterCount() > 0 })
	mu.Lock()
	offline = false
	mu.Unlock()
	pub.Kick("plug-1")

	var got []string
	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		got = got[:0]
		for _, b := range batches {
			got = append(got, b...)
		}
		return len(got) == total
	})
	assert.Equal(t, want, got)
	mu.Lock()
	defer mu.Unlock()
	for _, b := range batches {
		assert.LessOrEqual(t, len(b), pluginevents.DefaultMaxBatch)
	}
}

// Given 跨设备回调插件（固定在远端设备）关闭了 turn.ended 与正文开关，
// When  执行设备发布一轮结束事件（执行设备不知晓远端插件触发归属），
// Then  执行设备仍将带正文的事件送达远端 Inbox；远端 Inbox 确认归属后带正文投递，
//
//	非归属事件按远端订阅规则丢弃（不送插件、不记 notified），订阅开启但正文关闭时裁剪正文。
func TestPublisherAndInbox_CrossDeviceCallbackPluginOwnedBypassesRemoteSwitches(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	tracker := pluginevents.NewTurnTracker(pluginevents.TurnTrackerOptions{Clock: clk})
	tracker.Note("conv-chat-turn", pluginevents.Origin{PluginSyncID: "plug-tg", ExternalID: "tg:42"})

	var (
		mu             sync.Mutex
		delivered      []pluginevents.Event
		notifiedConvs  []string
		remoteSubKinds = map[string]bool{}
		remoteBody     = false
	)

	remoteInbox := pluginevents.NewInbox(pluginevents.InboxOptions{
		Clock: clk,
		ResolveOwnership: func(_ context.Context, conversationID string) (*pluginevents.Origin, *pluginevents.Origin) {
			return nil, tracker.Lookup(conversationID)
		},
		OnTurnHandled: func(pluginSyncID, conversationID string) {
			tracker.Complete(conversationID, pluginSyncID)
		},
		RecordNotified: func(_, conversationID string) {
			mu.Lock()
			notifiedConvs = append(notifiedConvs, conversationID)
			mu.Unlock()
		},
		Subscription: func(pluginSyncID string) (pluginevents.Subscription, bool) {
			if pluginSyncID != "plug-tg" {
				return pluginevents.Subscription{}, false
			}
			mu.Lock()
			defer mu.Unlock()
			return pluginevents.Subscription{
				PluginSyncID:      "plug-tg",
				Kinds:             remoteSubKinds,
				IncludeBody:       remoteBody,
				HasCallbacks:      true,
				DeviceFingerprint: "fp-remote",
			}, true
		},
		Deliver: func(_ context.Context, _ string, env pluginevents.Envelope) ([]string, error) {
			mu.Lock()
			delivered = append(delivered, env.Events...)
			mu.Unlock()
			ids := make([]string, len(env.Events))
			for i, ev := range env.Events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})

	pub := pluginevents.NewPublisher(pluginevents.PublisherOptions{
		LocalDeviceFingerprint: "fp-exec",
		Clock:                  clk,
		Subscriptions: func() []pluginevents.Subscription {
			mu.Lock()
			defer mu.Unlock()
			return []pluginevents.Subscription{
				{
					PluginSyncID:      "plug-tg",
					Kinds:             remoteSubKinds,
					IncludeBody:       remoteBody,
					HasCallbacks:      true,
					DeviceFingerprint: "fp-remote",
				},
			}
		},
		RemoteDeliver: func(ctx context.Context, _ string, pluginSyncID string, events []pluginevents.Event) ([]string, error) {
			return remoteInbox.Accept(ctx, pluginSyncID, events)
		},
	})
	defer pub.Close()

	// 1. turn.ended 与 IncludeBody 均关闭：聊天插件触发的那一轮仍须把正文送回聊天。
	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-chat-turn",
		TurnID:         "t-1",
		Body:           "reply for telegram",
	})
	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 1
	})
	mu.Lock()
	assert.True(t, delivered[0].Owned)
	assert.Equal(t, "tg:42", delivered[0].StartedBy)
	assert.Equal(t, "reply for telegram", delivered[0].Body)
	mu.Unlock()

	// 2. turn.ended 关闭且为人类触发的其他会话：远端 Inbox 丢弃，既不送插件也不记 notified。
	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-other-human",
		TurnID:         "t-2",
		Body:           "private desktop reply",
	})
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	assert.Len(t, delivered, 1)
	assert.NotContains(t, notifiedConvs, "conv-other-human")

	// 3. turn.ended 打开但 IncludeBody 关闭、非归属会话：送达通知但裁剪正文。
	remoteSubKinds = map[string]bool{pluginevents.KindTurnEnded: true}
	mu.Unlock()

	pub.Publish(pluginevents.Event{
		Kind:           pluginevents.KindTurnEnded,
		ConversationID: "conv-other-human-2",
		TurnID:         "t-3",
		Body:           "secret body should be stripped",
	})
	waitUntil(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) == 2
	})
	mu.Lock()
	assert.False(t, delivered[1].Owned)
	assert.Empty(t, delivered[1].Body)
	assert.Contains(t, notifiedConvs, "conv-other-human-2")
	mu.Unlock()
}
