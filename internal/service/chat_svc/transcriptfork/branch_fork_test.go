package transcriptfork_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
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
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-2", anchor, "K 之后那条 user 消息的 ForkAnchor 就是「K 之后」的位置")
	})
	t.Run("claudecode:分叉最后一条回复 = 整段派生,锚点为空", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[5])
		require.NoError(t, err)
		assert.Empty(t, anchor, "整段派生不带位置")
	})
	t.Run("claudecode:下一条 user 消息没有锚点就不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[2].ForkAnchor = ""
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("claudecode:回复之后跟着一轮自主续轮再到 user 消息时不可分叉(那条 user 的锚点在续轮之后)", func(t *testing.T) {
		msgs := []*chat_entity.Message{
			{ID: 1, Role: "user", Seq: 1},
			{ID: 2, Role: "assistant", Seq: 2, DurationMs: 1200},
			{ID: 3, Role: "assistant", Seq: 3, DurationMs: 300, TurnTrigger: "background_task"},
			{ID: 4, Role: "user", Seq: 4, ForkAnchor: "cc-uuid-3"},
			{ID: 5, Role: "assistant", Seq: 5, DurationMs: 700},
		}
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err),
			"cc-uuid-3 记的是续轮之后的位置:从它派生会让分支记得分叉点之后的内容")
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-3", anchor, "续轮那条回复本身的分叉点就是下一条 user 的锚点")
	})
	t.Run("claudecode:中间夹着用户发起的旁白行(切换供应商 notice)不影响分叉", func(t *testing.T) {
		msgs := []*chat_entity.Message{
			{ID: 1, Role: "user", Seq: 1},
			{ID: 2, Role: "assistant", Seq: 2, DurationMs: 1200},
			{ID: 3, Role: "assistant", Seq: 3},
			{ID: 4, Role: "user", Seq: 4, ForkAnchor: "cc-uuid-2"},
			{ID: 5, Role: "assistant", Seq: 5, DurationMs: 700},
		}
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-2", anchor, "旁白行不进 CLI 会话")
	})
	// 回归:在两轮之间切换模型 / 供应商会在转录末尾追加一条旁白行(assistant 角色,只有
	// notice 块,元数据上与普通回复无从区分)。它不进 CLI 会话,最后那条真回复仍然是 CLI
	// 会话的末尾 —— 整段派生照样成立,不能因为它不再是最后一行就变成「定不下位置」。
	t.Run("claudecode:最后一条回复之后只跟着一条旁白行,仍按整段派生", func(t *testing.T) {
		msgs := append(branchMsgs(), &chat_entity.Message{ID: 7, Role: "assistant", Seq: 7})
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[5])
		require.NoError(t, err)
		assert.Empty(t, anchor, "旁白行之后没有 user 消息:CLI 会话的末尾就是这条回复")
	})
	t.Run("claudecode:源会话没有 provider 会话不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		sess := branchSession()
		sess.ProviderSessionID = ""
		_, err := transcriptfork.BranchForkAnchor(ctx, sess, claudeBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("piagent:锚点带首尾空白视为脏值,不可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[2].ForkAnchor = " pi-entry "
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), piBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("codex:锚点是分叉点之后的 user 轮数", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), codexBackend, msgs, false, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "2", anchor, "K 之后还有两轮用户消息")
	})
	t.Run("codex:分叉最后一条回复记 0 轮", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), codexBackend, msgs, false, msgs[5])
		require.NoError(t, err)
		assert.Equal(t, "0", anchor)
	})
	t.Run("builtin:不需要锚点,也不要求 provider 会话", func(t *testing.T) {
		msgs := branchMsgs()
		sess := &chat_entity.Session{ID: 100, AgentID: 7, AgentStatus: "idle"}
		anchor, err := transcriptfork.BranchForkAnchor(ctx, sess, builtinBackend, msgs, false, msgs[1])
		require.NoError(t, err)
		assert.Empty(t, anchor, "内置后端直接用复制过来的转录当历史")
	})
	t.Run("不支持的后端", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), acpBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkUnsupported, codeOf(t, err))
	})
	t.Run("后端解析不出来同样按不支持处理", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), nil, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkUnsupported, codeOf(t, err))
	})
	t.Run("用户消息不能作为分叉点", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[2])
		assert.Equal(t, code.ChatForkNotAssistant, codeOf(t, err))
	})
	t.Run("失败的回复不能分叉", func(t *testing.T) {
		msgs := branchMsgs()
		msgs[1].ErrorText = "boom"
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, msgs[1])
		assert.Equal(t, code.ChatForkMessageFailed, codeOf(t, err))
	})
	t.Run("正在生成的那条回复不能分叉", func(t *testing.T) {
		msgs := branchMsgs()
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, true, msgs[5])
		assert.Equal(t, code.ChatForkTurnRunning, codeOf(t, err))
	})
	t.Run("新一轮在跑时,更早的已完成回复仍可分叉", func(t *testing.T) {
		msgs := branchMsgs()
		anchor, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, true, msgs[1])
		require.NoError(t, err)
		assert.Equal(t, "cc-uuid-2", anchor)
	})
	t.Run("不在会话里的消息不猜锚点", func(t *testing.T) {
		msgs := branchMsgs()
		stray := &chat_entity.Message{ID: 99, Role: "assistant", Seq: 99, DurationMs: 10}
		_, err := transcriptfork.BranchForkAnchor(ctx, branchSession(), claudeBackend, msgs, false, stray)
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
}

// TestBranchForkPoints 批量判定的结果必须与逐条判定一致:LoadSession 用它给整条转录一次
// 打完 Forkable,不能与 Fork 的拒绝条件分成两份(cd 图标与点击后的结果必须同一个答案)。
func TestBranchForkPoints(t *testing.T) {
	msgs := branchMsgs()
	points := transcriptfork.BranchForkPoints(branchSession(), claudeBackend, msgs, true)
	require.Len(t, points, len(msgs))
	for i, point := range points {
		_, err := transcriptfork.BranchForkAnchor(context.Background(), branchSession(), claudeBackend, msgs, true, msgs[i])
		assert.Equal(t, point.Forkable, err == nil, "第 %d 条消息的可分叉性", i)
		if point.Forkable {
			assert.Empty(t, point.Code, "可分叉的消息不该带拒绝码")
		}
	}
	assert.False(t, points[5].Forkable, "在跑的那一轮不可分叉")
	assert.True(t, points[1].Forkable, "更早的已完成回复可分叉")
	assert.Equal(t, "cc-uuid-2", points[1].Anchor)
}

// reportedRow 是一轮收尾时才报告的插话:排在那一轮的回复之后,不起新的一轮,也就没有锚点。
func reportedRow(id int64, note string) *chat_entity.Message {
	data := `{"text":"插一句"}`
	if note != "" {
		data = `{"text":"插一句","note":"` + note + `"}`
	}
	return &chat_entity.Message{ID: id, Role: "user", BlocksJSON: `[{"type":"text","data":` + data + `}]`}
}

// withRowsAt 把 rows 插到第 index 条消息之前,seq 按新次序重排。
func withRowsAt(msgs []*chat_entity.Message, index int, rows ...*chat_entity.Message) []*chat_entity.Message {
	out := append(append(append([]*chat_entity.Message{}, msgs[:index]...), rows...), msgs[index:]...)
	for i, m := range out {
		m.Seq = i + 1
	}
	return out
}

// TestBranchForkPoints_ReplyFollowedByReportedMessages 收尾时才报告的插话在 CLI 会话里属于它
// 前面那一轮:不把那条回复变得不可分叉,也不把派生位置挪开。
func TestBranchForkPoints_ReplyFollowedByReportedMessages(t *testing.T) {
	codexBackend := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypeCodex)},
	}
	points := func(be *engine_profile_entity.Backend, msgs []*chat_entity.Message, at int) transcriptfork.BranchForkPoint {
		return transcriptfork.BranchForkPoints(branchSession(), be, msgs, false)[at]
	}
	t.Run("跟在最后一条回复之后:仍是整段派生", func(t *testing.T) {
		msgs := withRowsAt(branchMsgs(), 6, reportedRow(7, "unconfirmed"), reportedRow(8, ""))
		assert.Equal(t, transcriptfork.BranchForkPoint{Forkable: true, UntilNextTurn: true}, points(claudeBackend, msgs, 5))
		assert.Equal(t, transcriptfork.BranchForkPoint{Forkable: true, Anchor: "0"}, points(codexBackend, msgs, 5))
	})
	t.Run("后面还有一轮:位置取那一轮提问上的锚点", func(t *testing.T) {
		msgs := withRowsAt(branchMsgs(), 2, reportedRow(7, "unconfirmed"), reportedRow(8, ""))
		assert.Equal(t, transcriptfork.BranchForkPoint{Forkable: true, Anchor: "cc-uuid-2"}, points(claudeBackend, msgs, 1))
		assert.Equal(t, transcriptfork.BranchForkPoint{Forkable: true, Anchor: "2"}, points(codexBackend, msgs, 1))
	})
	t.Run("一轮中途的插话把回复断成两截:前半截仍不能分叉", func(t *testing.T) {
		msgs := append(branchMsgs(), &chat_entity.Message{ID: 7, Role: "user", Seq: 7}, &chat_entity.Message{ID: 8, Role: "assistant", Seq: 8})
		assert.Equal(t, transcriptfork.BranchForkPoint{Code: code.ChatForkNoAnchor}, points(claudeBackend, msgs, 5))
	})
}

func TestReportedRows(t *testing.T) {
	noted, plain := reportedRow(1, "sent_before_stop"), reportedRow(2, "")
	asked := &chat_entity.Message{ID: 3, Role: "user", ForkAnchor: "cc-uuid"}
	for _, tc := range []struct {
		name string
		run  []*chat_entity.Message
		last bool
		want []*chat_entity.Message
	}{
		{"后面再没有回复:都是这一轮的", []*chat_entity.Message{plain, noted}, true, []*chat_entity.Message{plain, noted}},
		{"下一轮的提问带锚点:它前面的都是", []*chat_entity.Message{plain, noted, asked}, false, []*chat_entity.Message{plain, noted}},
		{"都没有锚点:只认得出带注记的", []*chat_entity.Message{noted, plain}, false, []*chat_entity.Message{noted}},
		{"一轮中途的插话不算", []*chat_entity.Message{plain}, false, []*chat_entity.Message{}},
	} {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, transcriptfork.ReportedRows(tc.run, tc.last)) })
	}
}

// pendingBranch 是一条还没派生出自己 CLI 会话的分支:provider_session_id 为空,待派生指向源会话。
// Createtime 是分叉那一刻(chat_repo.Session().Create 在建分支行时写),复制过来的消息都早于它。
func pendingBranch(anchor string) *chat_entity.Session {
	return &chat_entity.Session{
		ID: 100, AgentID: 7, AgentStatus: "idle", ForkedFromSessionID: 90, ForkedFromMessageID: 50,
		PendingForkProviderSessionID: "src", PendingForkAnchor: anchor,
		Createtime: 10_000,
	}
}

// registerSessions 换上会话仓储的 mock(派生点要按来源会话此刻的状态定位)。
func registerSessions(t *testing.T) *mock_chat_repo.MockSessionRepo {
	t.Helper()
	repo := mock_chat_repo.NewMockSessionRepo(gomock.NewController(t))
	prev := chat_repo.Session()
	chat_repo.RegisterSession(repo)
	t.Cleanup(func() { chat_repo.RegisterSession(prev) })
	return repo
}

// sourceGone 让 pendingBranch 的来源(90)读出来是已删:只剩分叉那一刻记下的锚点可用。
func sourceGone(t *testing.T) {
	t.Helper()
	registerSessions(t).EXPECT().Find(gomock.Any(), int64(90)).Return(nil, nil).AnyTimes()
}

// TestBackendForkAnchor_PendingBranch 钉住「分支还没发过消息时重新生成 / 编辑」的锚点:按源会话
// 算到被重写那一轮之前(spec 2026-12-04「分叉流程」第 6 步),重写第一轮时从头开新会话。
func TestBackendForkAnchor_PendingBranch(t *testing.T) {
	ctx := context.Background()
	msgs := []*chat_entity.Message{
		{ID: 1, SessionID: 100, Role: "user", Seq: 1, ForkAnchor: "u1", Createtime: 1_000},
		{ID: 2, SessionID: 100, Role: "assistant", Seq: 2, Createtime: 2_000},
		{ID: 3, SessionID: 100, Role: "user", Seq: 3, ForkAnchor: "u3", Createtime: 3_000},
		{ID: 4, SessionID: 100, Role: "assistant", Seq: 4, Createtime: 4_000},
	}

	t.Run("codex:源 thread 末尾要丢掉的轮数 = 分支里被重写起的轮数 + 分叉时已丢的轮数", func(t *testing.T) {
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		sess := pendingBranch("2")
		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "3", anchor)
		assert.True(t, sess.HasPendingFork(), "仍从源会话派生")
	})
	t.Run("codex:重写第一轮 = 全新 thread,清掉待派生", func(t *testing.T) {
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		sess := pendingBranch("2")
		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[0])
		require.NoError(t, err)
		assert.Empty(t, anchor)
		assert.False(t, sess.HasPendingFork())
	})
	t.Run("codex:分叉时记下的锚点不是轮数就不猜", func(t *testing.T) {
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		_, err := transcriptfork.BackendForkAnchor(ctx, pendingBranch("x"), codexBackend, msgs[2])
		assert.Equal(t, code.ChatForkNoAnchor, codeOf(t, err))
	})
	t.Run("codex:分叉之后原对话又聊了两轮 —— 要丢掉的轮数按源 thread 此刻数", func(t *testing.T) {
		registerSessions(t).EXPECT().Find(gomock.Any(), int64(90)).
			Return(&chat_entity.Session{ID: 90, ProviderSessionID: "src"}, nil).AnyTimes()
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil).AnyTimes()
		// 分叉点(50)当时是源会话最后一条回复(记的是 "0");之后源会话又跑了两轮。
		repo.EXPECT().ListMeta(gomock.Any(), int64(90)).Return([]*chat_entity.Message{
			{ID: 49, SessionID: 90, Role: "user", Seq: 1},
			{ID: 50, SessionID: 90, Role: "assistant", Seq: 2},
			{ID: 51, SessionID: 90, Role: "user", Seq: 3},
			{ID: 52, SessionID: 90, Role: "assistant", Seq: 4},
			{ID: 53, SessionID: 90, Role: "user", Seq: 5},
			{ID: 54, SessionID: 90, Role: "assistant", Seq: 6},
		}, nil).AnyTimes()
		anchor, err := transcriptfork.BackendForkAnchor(ctx, pendingBranch("0"), codexBackend, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "3", anchor, "分支里被重写的 1 轮 + 源会话分叉点之后此刻的 2 轮")
	})
	t.Run("piagent:用复制过来的 user 消息上的源会话 entry id", func(t *testing.T) {
		registerMessages(t).EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		sess := pendingBranch("")
		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, piBackend, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "u3", anchor)
		assert.True(t, sess.HasPendingFork())
	})
	t.Run("claudecode:用复制过来的 user 消息上的源会话锚点", func(t *testing.T) {
		registerMessages(t).EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		sess := pendingBranch("")
		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, claudeBackend, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "u3", anchor)
		assert.True(t, sess.HasPendingFork())
	})
}

// TestResolvePendingForkAnchor_Boundaries 钉住重新定位的两条边界:源对话已换到别的 CLI 会话
// 时它此刻的转录不描述待派生的那个会话,只能用分叉时记下的锚点;源会话里分叉点已被原地
// 回退掉时派生不出分支要的上下文,明确拒绝而不是猜一个位置。
func TestResolvePendingForkAnchor_Boundaries(t *testing.T) {
	ctx := context.Background()
	t.Run("源对话已换到别的 CLI 会话:用分叉时记下的锚点", func(t *testing.T) {
		registerSessions(t).EXPECT().Find(gomock.Any(), int64(90)).
			Return(&chat_entity.Session{ID: 90, ProviderSessionID: "src-after-regenerate"}, nil)
		registerMessages(t) // 不该读源转录
		anchor, err := transcriptfork.ResolvePendingForkAnchor(ctx, pendingBranch("2"), codexBackend)
		require.NoError(t, err)
		assert.Equal(t, "2", anchor)
	})
	t.Run("分叉点已不在源会话的转录里:拒绝派生", func(t *testing.T) {
		registerSessions(t).EXPECT().Find(gomock.Any(), int64(90)).
			Return(&chat_entity.Session{ID: 90, ProviderSessionID: "src"}, nil)
		registerMessages(t).EXPECT().ListMeta(gomock.Any(), int64(90)).Return([]*chat_entity.Message{
			{ID: 49, SessionID: 90, Role: "user", Seq: 1},
		}, nil)
		_, err := transcriptfork.ResolvePendingForkAnchor(ctx, pendingBranch("0"), codexBackend)
		assert.Equal(t, code.ChatForkSourceGone, codeOf(t, err))
	})
	t.Run("没有待派生:不读任何东西", func(t *testing.T) {
		anchor, err := transcriptfork.ResolvePendingForkAnchor(ctx, &chat_entity.Session{ID: 100}, codexBackend)
		require.NoError(t, err)
		assert.Empty(t, anchor)
	})
}

// pendingBranchAfterFailedTurn 是一条分叉之后**第一轮就没跑成**的分支:seq 1..4 是分叉时
// 从源会话复制过来的那一段(创建时间早于分叉那一刻),seq 5/6 是分叉之后才有的那一轮
// —— 用户消息在源会话里根本没有、失败的回复带着错误卡。分叉点(源会话那条回复 50)在源
// 会话里是第 1 轮,之后源会话还有 1 轮(待派生锚点 "1")。
func pendingBranchAfterFailedTurn(t *testing.T, anchor string) (*chat_entity.Session, []*chat_entity.Message) {
	t.Helper()
	sess := pendingBranch(anchor)
	msgs := []*chat_entity.Message{
		{ID: 11, SessionID: 100, Role: "user", Seq: 1, Createtime: 1_000},
		{ID: 12, SessionID: 100, Role: "assistant", Seq: 2, Createtime: 2_000},
		{ID: 13, SessionID: 100, Role: "user", Seq: 3, ForkAnchor: "u3", Createtime: 3_000},
		{ID: 14, SessionID: 100, Role: "assistant", Seq: 4, Createtime: 4_000},
		{ID: 15, SessionID: 100, Role: "user", Seq: 5, Createtime: 11_000},
		{ID: 16, SessionID: 100, Role: "assistant", Seq: 6, Createtime: 12_000,
			ErrorText: "codex: cannot fork 2 turns after the fork point: thread contains 2"},
	}
	return sess, msgs
}

// sourceStillThere 让分叉的来源(90)此刻仍是当初那个 CLI 会话,转录两轮、分叉点是第 1 轮的
// 回复(50):待派生锚点按它重新定位仍是 "1"。
func sourceStillThere(t *testing.T, repo *mock_transcript_repo.MockMessageRepo) {
	t.Helper()
	registerSessions(t).EXPECT().Find(gomock.Any(), int64(90)).
		Return(&chat_entity.Session{ID: 90, ProviderSessionID: "src"}, nil).AnyTimes()
	repo.EXPECT().ListMeta(gomock.Any(), int64(90)).Return([]*chat_entity.Message{
		{ID: 49, SessionID: 90, Role: "user", Seq: 1},
		{ID: 50, SessionID: 90, Role: "assistant", Seq: 2},
		{ID: 51, SessionID: 90, Role: "user", Seq: 3},
		{ID: 52, SessionID: 90, Role: "assistant", Seq: 4},
	}, nil).AnyTimes()
}

// TestBackendForkAnchor_PendingBranchAfterAFailedTurn 钉住「分支首轮没跑成之后重写其中一轮」
// 的派生点。分叉之后才有的那一轮(分支自己跑出来的、失败的那一轮)从没进过源 CLI 会话,
// 派生点就是分叉点本身(与分支发第一条消息时同一个位置);重写复制过来的那一轮时,派生点
// 仍在它之前,并按源 thread 数轮数(实机:源 thread 两轮、分叉点后一轮,重写分支那一轮时
// 算出 2 > 2)。
func TestBackendForkAnchor_PendingBranchAfterAFailedTurn(t *testing.T) {
	ctx := context.Background()

	t.Run("codex:分叉之后才有的那一轮按分叉点派生,不再往回多丢一轮", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "1")
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)
		sourceStillThere(t, repo)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[4])
		require.NoError(t, err)
		assert.Equal(t, "1", anchor, "源 thread 两轮、派生点是第 1 轮之后 = 往回丢 1 轮")
		assert.True(t, sess.HasPendingFork(), "待派生保留:下一轮仍从源会话派生")
		assert.Equal(t, "1", sess.PendingForkAnchor)
	})
	t.Run("codex:源对话已删,分叉之后才有的那一轮仍按分叉时记下的位置派生", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "1")
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[4])
		require.NoError(t, err)
		assert.Equal(t, "1", anchor)
		assert.True(t, sess.HasPendingFork())
	})
	t.Run("codex:重写复制过来的第二轮,派生点仍在它之前并算上分叉点之后的轮数", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "1")
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[2])
		require.NoError(t, err)
		assert.Equal(t, "2", anchor, "分支里被重写的 1 轮 + 分叉点之后源会话的 1 轮")
		assert.True(t, sess.HasPendingFork())
	})
	t.Run("codex:重写复制过来的第一轮仍从头开新 thread 并清掉待派生", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "1")
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, codexBackend, msgs[0])
		require.NoError(t, err)
		assert.Empty(t, anchor)
		assert.False(t, sess.HasPendingFork(), "第一轮重写 = 全新 thread,不再派生")
	})
	t.Run("claudecode:分叉之后才有的那一轮(没有锚点)从分叉点派生,不是空白会话", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "cc-anchor-2")
		sourceGone(t) // 源对话已删:只剩分叉那一刻记下的位置
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, claudeBackend, msgs[4])
		require.NoError(t, err)
		assert.Equal(t, "cc-anchor-2", anchor, "从分叉点派生,与分支发第一条消息时同一个位置")
		assert.True(t, sess.HasPendingFork(), "待派生保留:复制过来的上下文不许丢")
	})
	t.Run("claudecode:分叉最后一条回复(整段派生、锚点为空)的分支重写失败那一轮,仍保留待派生", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "")
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, claudeBackend, msgs[4])
		require.NoError(t, err)
		assert.Empty(t, anchor, "整段派生不带位置")
		assert.True(t, sess.HasPendingFork(), "空锚点不等于「没有源内容可带」:仍要从源会话派生")
	})
	t.Run("piagent:分叉之后才有的那一轮(没有锚点)从分叉点派生,不是空白会话", func(t *testing.T) {
		sess, msgs := pendingBranchAfterFailedTurn(t, "pi-entry-2")
		sourceGone(t)
		repo := registerMessages(t)
		repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

		anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, piBackend, msgs[4])
		require.NoError(t, err)
		assert.Equal(t, "pi-entry-2", anchor)
		assert.True(t, sess.HasPendingFork())
	})
	// 首轮派生其实已经发生(CLI 建出了新会话、记下了这一轮 user 消息的锚点),这一轮却以
	// 错误收场:新会话没被认领,锚点照样落在了那条 user 消息上。它是那个**没被认领的**
	// 会话里的位置,源会话里没有 —— 拿它从源会话派生,每一次重试都必然失败。
	for _, tc := range []struct {
		name    string
		backend *engine_profile_entity.Backend
		pending string
	}{
		{"claudecode", claudeBackend, "cc-anchor-2"},
		{"piagent", piBackend, "pi-entry-2"},
	} {
		t.Run(tc.name+":分叉之后才有的那一轮带着没认领的派生会话里的锚点,仍从分叉点派生", func(t *testing.T) {
			sess, msgs := pendingBranchAfterFailedTurn(t, tc.pending)
			msgs[4].ForkAnchor = "anchor-in-the-unclaimed-derived-session"
			sourceGone(t)
			repo := registerMessages(t)
			repo.EXPECT().ListMeta(gomock.Any(), int64(100)).Return(msgs, nil)

			anchor, err := transcriptfork.BackendForkAnchor(ctx, sess, tc.backend, msgs[4])
			require.NoError(t, err)
			assert.Equal(t, tc.pending, anchor, "派生点是分叉点,不是没认领的会话里的位置")
			assert.True(t, sess.HasPendingFork())
		})
	}
}
