package chat_entity

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
)

func TestSession_Check(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		s    *Session
		ok   bool
	}{
		{"valid", &Session{AgentID: 1, Title: "hi", AgentStatus: "idle"}, true},
		{"missing agent", &Session{Title: "x", AgentStatus: "idle"}, false},
		{"unknown status", &Session{AgentID: 1, AgentStatus: "weird"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.s.Check(ctx)
			if tc.ok {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestSession_ProviderKey(t *testing.T) {
	t.Run("默认值为空串", func(t *testing.T) {
		assert.Equal(t, "", (&Session{}).ProviderKey, "未设置的 provider_key 应为空串(跟随 agent 绑定)")
	})
	t.Run("空串可过 Check", func(t *testing.T) {
		err := (&Session{AgentID: 1, AgentStatus: "idle", ProviderKey: ""}).Check(context.Background())
		assert.NoError(t, err, "空串 provider_key 代表跟随 agent 绑定,应放行")
	})
	t.Run("非空 provider_key 也可过 Check", func(t *testing.T) {
		err := (&Session{AgentID: 1, AgentStatus: "idle", ProviderKey: "anthropic-main"}).Check(context.Background())
		assert.NoError(t, err)
	})
}

func TestSession_IsActive(t *testing.T) {
	assert.True(t, (&Session{Status: consts.ACTIVE}).IsActive())
	assert.False(t, (&Session{Status: 0}).IsActive())
	assert.False(t, (*Session)(nil).IsActive())
}

func TestSession_ProviderSessionHelpers(t *testing.T) {
	t.Run("HasProviderSession 区分空串与非空", func(t *testing.T) {
		var nilSess *Session
		assert.False(t, nilSess.HasProviderSession(), "nil receiver 应为 false")
		s := &Session{}
		assert.False(t, s.HasProviderSession(), "空串应为 false")
		s.ProviderSessionID = "cc-deadbeef"
		assert.True(t, s.HasProviderSession())
	})
	t.Run("SetProviderSession 写入字段", func(t *testing.T) {
		s := &Session{}
		s.SetProviderSession("codex-abc")
		assert.Equal(t, "codex-abc", s.ProviderSessionID)
	})
	t.Run("SetProviderSession 对 nil receiver 不 panic", func(t *testing.T) {
		var s *Session
		assert.NotPanics(t, func() { s.SetProviderSession("x") })
	})
}

// TestSession_ForkOriginHelpers 钉住分支来源与「待派生」两条判据（spec 2026-12-04
// 「新对话的来源标识」/「续聊」）：分支来源只看来源会话列，待派生只看待派生的 provider
// 会话列 —— 两列各有含义，不能互相推断（builtin 分支有来源、没有待派生）。
func TestSession_ForkOriginHelpers(t *testing.T) {
	t.Run("IsBranch 只看来源会话", func(t *testing.T) {
		assert.True(t, (&Session{ID: 2, ForkedFromSessionID: 1, ForkedFromMessageID: 9}).IsBranch())
		assert.False(t, (&Session{ID: 2}).IsBranch(), "没有来源会话的不是分支")
		assert.False(t, (*Session)(nil).IsBranch(), "nil receiver 应为 false")
	})
	t.Run("HasPendingFork 看待派生的 provider 会话", func(t *testing.T) {
		assert.True(t, (&Session{PendingForkProviderSessionID: "cc-1", PendingForkAnchor: "uuid"}).HasPendingFork())
		assert.False(t, (&Session{PendingForkAnchor: "uuid"}).HasPendingFork(), "空源 = 没有待派生")
		assert.False(t, (*Session)(nil).HasPendingFork(), "nil receiver 应为 false")
	})
}
