package pluginevents_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/pluginevents"
)

func TestInbox_AcceptDedupeNotifiedAndContextEnvelope(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))

	var mu sync.Mutex
	var envelopes []pluginevents.Envelope
	notified := map[string][]string{}
	curCtx := &pluginevents.Context{
		People:       []pluginevents.ContextPerson{{ExternalID: "tg:42", Name: "Alice"}},
		Agents:       []pluginevents.ContextAgent{{SyncID: "agent-1", Name: "Coder"}},
		DefaultAgent: &pluginevents.ContextAgent{SyncID: "agent-1", Name: "Coder"},
		Can:          pluginevents.ContextCan{Reply: true, Approve: true, Create: true},
	}

	inbox := pluginevents.NewInbox(pluginevents.InboxOptions{
		Clock:            clk,
		DedupeTTL:        2 * time.Hour,
		MaxDedupeEntries: 100,
		ContextProvider: func(pluginSyncID string) (*pluginevents.Context, bool) {
			mu.Lock()
			defer mu.Unlock()
			return curCtx, true
		},
		RecordNotified: func(pluginSyncID, conversationID string) {
			mu.Lock()
			defer mu.Unlock()
			notified[pluginSyncID] = append(notified[pluginSyncID], conversationID)
		},
		Deliver: func(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
			mu.Lock()
			defer mu.Unlock()
			envelopes = append(envelopes, env)
			ids := make([]string, len(env.Events))
			for i, ev := range env.Events {
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})

	// 1. 首次投递含会话事件与无会话的 app.stopped，均应成功；只有有 conversationId 的记录 Notified。
	accepted, err := inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-1"},
		{ID: "ev-app", Kind: pluginevents.KindAppStopped, App: &pluginevents.AppRef{ID: "app-1", Name: "Panel"}},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1", "ev-app"}, accepted)
	require.Len(t, envelopes, 1)
	require.NotNil(t, envelopes[0].Context)
	assert.Equal(t, "tg:42", envelopes[0].Context.People[0].ExternalID)
	assert.Equal(t, []string{"conv-1"}, notified["plug-tg"])

	// 2. 2 小时内重复投递 ev-1：不再次调用 Deliver，仍返回 ev-1 为已接受。
	accepted, err = inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-1"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, accepted)
	assert.Len(t, envelopes, 1, "duplicate event must not be re-delivered")

	// 3. 超过 2 小时 TTL 后，同 ID 离开去重表，可再次投递。
	clk.Advance(2*time.Hour + time.Second)
	accepted, err = inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-1", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-1"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, accepted)
	assert.Len(t, envelopes, 2)
}

func TestInbox_AcceptFailureDoesNotMarkSeenOrNotified(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	fail := true
	notifiedCount := 0
	calls := 0

	inbox := pluginevents.NewInbox(pluginevents.InboxOptions{
		Clock: clk,
		RecordNotified: func(pluginSyncID, conversationID string) {
			notifiedCount++
		},
		Deliver: func(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
			calls++
			if fail {
				return nil, errors.New("plugin crashed")
			}
			return []string{env.Events[0].ID}, nil
		},
	})

	_, err := inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-retry", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-9"},
	})
	require.Error(t, err)
	assert.Equal(t, 0, notifiedCount)

	fail = false
	accepted, err := inbox.Accept(context.Background(), "plug-tg", []pluginevents.Event{
		{ID: "ev-retry", Kind: pluginevents.KindTurnEnded, ConversationID: "conv-9"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-retry"}, accepted)
	assert.Equal(t, 2, calls)
	assert.Equal(t, 1, notifiedCount)
}

func TestInbox_PushContextOnChangeOnly(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	curCtx := &pluginevents.Context{
		People:       nil, // 应序列化为 [] 而非 null
		Agents:       nil, // 应序列化为 [] 而非 null
		DefaultAgent: nil, // 应序列化为 null
		Can:          pluginevents.ContextCan{Reply: true},
	}

	var pushed []pluginevents.Envelope
	failNext := false

	inbox := pluginevents.NewInbox(pluginevents.InboxOptions{
		Clock: clk,
		ContextProvider: func(pluginSyncID string) (*pluginevents.Context, bool) {
			return curCtx, true
		},
		Deliver: func(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
			if failNext {
				return nil, errors.New("temporarily down")
			}
			pushed = append(pushed, env)
			return nil, nil
		},
	})

	// 1. 首次推送：带空 events 与当前 context。
	require.NoError(t, inbox.PushContext(context.Background(), "plug-tg"))
	require.Len(t, pushed, 1)
	assert.Empty(t, pushed[0].Events)

	// 验证信封 JSON 格式符合契约 §10：events=[], people=[], agents=[], defaultAgent=null。
	raw, err := json.Marshal(pushed[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"events":[],"context":{"people":[],"agents":[],"defaultAgent":null,"can":{"reply":true,"approve":false,"create":false}}}`, string(raw))

	// 2. 上下文未变化时不再重复推送。
	require.NoError(t, inbox.PushContext(context.Background(), "plug-tg"))
	assert.Len(t, pushed, 1)

	// 3. 绑定人员变化但推送失败时，不更新已推送快照，恢复后仍会补推。
	curCtx = &pluginevents.Context{
		People: []pluginevents.ContextPerson{{ExternalID: "tg:7", Name: "Bob"}},
		Can:    pluginevents.ContextCan{Reply: true},
	}
	failNext = true
	require.Error(t, inbox.PushContext(context.Background(), "plug-tg"))
	assert.Len(t, pushed, 1)

	failNext = false
	require.NoError(t, inbox.PushContext(context.Background(), "plug-tg"))
	require.Len(t, pushed, 2)
	assert.Equal(t, "tg:7", pushed[1].Context.People[0].ExternalID)
}

func TestInbox_BoundedDedupeEvictionAndPluginIsolation(t *testing.T) {
	clk := newFakeClock(time.Unix(1700000000, 0))
	delivered := map[string][]string{}

	inbox := pluginevents.NewInbox(pluginevents.InboxOptions{
		Clock:            clk,
		DedupeTTL:        2 * time.Hour,
		MaxDedupeEntries: 2,
		Deliver: func(ctx context.Context, pluginSyncID string, env pluginevents.Envelope) ([]string, error) {
			ids := make([]string, len(env.Events))
			for i, ev := range env.Events {
				delivered[pluginSyncID] = append(delivered[pluginSyncID], ev.ID)
				ids[i] = ev.ID
			}
			return ids, nil
		},
	})

	// 同一事件 ID 投递给两个不同插件，互不干扰去重。
	_, err := inbox.Accept(context.Background(), "plug-a", []pluginevents.Event{{ID: "ev-1", Kind: pluginevents.KindTurnEnded}})
	require.NoError(t, err)
	_, err = inbox.Accept(context.Background(), "plug-b", []pluginevents.Event{{ID: "ev-1", Kind: pluginevents.KindTurnEnded}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1"}, delivered["plug-a"])
	assert.Equal(t, []string{"ev-1"}, delivered["plug-b"])

	// 再写入一条 ev-2（超出 MaxDedupeEntries=2），最老的 (plug-a, ev-1) 被淘汰。
	_, err = inbox.Accept(context.Background(), "plug-a", []pluginevents.Event{{ID: "ev-2", Kind: pluginevents.KindTurnEnded}})
	require.NoError(t, err)
	_, err = inbox.Accept(context.Background(), "plug-a", []pluginevents.Event{{ID: "ev-1", Kind: pluginevents.KindTurnEnded}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ev-1", "ev-2", "ev-1"}, delivered["plug-a"])
}
