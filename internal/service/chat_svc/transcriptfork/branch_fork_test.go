package transcriptfork_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/transcriptfork"
)

var (
	claudeBackend = &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
		},
	}
	builtinBackend = &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeBuiltin),
		},
	}
	acpBackend = &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeACP),
		},
	}
)

// branchSession 是一条已经跑过 CLI 的原对话:来源 provider 会话非空。
func branchSession() *chat_entity.Session {
	return &chat_entity.Session{ID: 100, AgentID: 7, ProviderSessionID: "cc-source", AgentStatus: "idle"}
}

// branchMsgs 是「user / assistant」交替的三轮:每条 user 消息带着它那一轮的 fork 锚点,
// 也就是「到它前面那条 assistant 为止」在 CLI 会话里的位置。
func branchMsgs() []*chat_entity.Message {
	return []*chat_entity.Message{
		{ID: 1, Role: "user", Seq: 1},
		{ID: 2, Role: "assistant", Seq: 2, DurationMs: 1200},
		{ID: 3, Role: "user", Seq: 3, ForkAnchor: "cc-uuid-2"},
		{ID: 4, Role: "assistant", Seq: 4, DurationMs: 900},
		{ID: 5, Role: "user", Seq: 5, ForkAnchor: "cc-uuid-4"},
		{ID: 6, Role: "assistant", Seq: 6, DurationMs: 700},
	}
}

func codeOf(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

// TestBranchForkAnchor 钉住「按某条回复分叉时,首轮要从 CLI 会话的哪个位置派生」
// （spec 2026-12-04「分叉入口与可见性」/「分叉流程」第 4 步）。
func TestBranchForkAnchor(t *testing.T) {
	ctx := context.Background()

	t.Run("claudecode:锚点取分叉点之后第一条 user 消息上记的位置", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-2", anchor, "K 之后那条 user 消息的 ForkAnchor 就是「K 之后」的位置")
	})
	t.Run("claudecode:分叉最后一条回复 = 整段派生,锚点为空", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, msgs[5])
		require.NoError(t, err)
		assert.Empty(t, anchor, "整段派生不带位置")
	})
	t.Run("claudecode:下一条 user 消息没有锚点就不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[2].ForkAnchor = ""
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("claudecode:源会话没有 provider 会话不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		sess := branchSession()
		sess.ProviderSessionID = ""
		_, err := transcriptfork.BranchForkAnchor(ctx, sess, claudeBackend, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("piagent:锚点带首尾空白视为脏值,不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[2].ForkAnchor = " pi-entry "
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), piBackend, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("codex:锚点是分叉点之后的 user 轮数", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), codexBackend, msgs, 0, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "2", anchor, "K 之后还有两轮用户消息")
	})
	t.Run("codex:分叉最后一条回复记 0 轮", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), codexBackend, msgs, 0, msgs[5])
		require.NoError(t, err)
		assert.Equal(t, "0", anchor)
	})
	t.Run("builtin:不需要锚点,也不要求 provider 会话", func(t *testing.T) {
		msgs := branchMsgs()
		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle"}
		anchor, err := transcriptfork.BranchForkAnchor(ctx, sess, builtinBackend, msgs, 0, msgs[1])
		require.NoError(t, err)
		assert.Empty(t, anchor, "内置后端直接用复制过来的转录当历史")
	})
	t.Run("不支持的后端", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), acpBackend, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkUnsupported, codeOf(t, err))
	})
	t.Run("后端解析不出来同样按不支持处理", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), nil, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkUnsupported, codeOf(t, err))
	})
	t.Run("用户消息不能作为分叉点", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, msgs[2])
		assert.Equal(t, code.ChatForkNotAssistant, codeOf(t, err))
	})
	t.Run("失败的回复不能分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[1].ErrorText = "boom"
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, msgs[1])
		assert.Equal(t, code.ChatForkMessageFailed, codeOf(t, err))
	})
	t.Run("正在生成的那条回复不能分叉", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, msgs[5].ID, msgs[5])
		assert.Equal(t, code.ChatForkTurnRunning, codeOf(t, err))
	})
	t.Run("新一轮在跑时,更早的已完成回复仍可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, msgs[5].ID, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-2", anchor)
	})
	t.Run("不在会话里的消息不猜锚点", func(t *testing.T) {
		msgs := branchMsgs()
		stray := &chat_entity.Message{ID: 99, Role: "assistant", Seq: 99, DurationMs: 10}
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, 0, stray)
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
}

// TestBranchForkPoints 批量判定的结果必须与逐条判定一致:LoadSession 用它给整条转录一次
// 打完 Forkable,不能与 Fork 的拒绝条件分成两份(cd 图标与点击后的结果必须同一个答案)。
func TestBranchForkPoints(t *testing.T) {
	msgs := branchMsgs()
	points := transcriptfork.BranchForkPoints(branchSession(), claudeBackend, msgs, msgs[5].ID)
	require.Len(t, points, len(msgs))
	for i, point := range points {
		_, err := transcriptfork.BranchForkAnchor(context.Background(), branchSession(), claudeBackend, msgs, msgs[5].ID, msgs[i])
		assert.Equal(t, point.Forkable, err == nil, "第 %d 条消息的可分叉性", i)
		if point.Forkable {
			assert.Empty(t, point.Code, "可分叉的消息不该带拒绝码")
		}
	}
	assert.False(t, points[5].Forkable, "在跑的那一轮不可分叉")
	assert.True(t, points[1].Forkable, "更早的已完成回复可分叉")
	assert.Equal(t, "cc-uuid-2", points[1].Anchor)
}
