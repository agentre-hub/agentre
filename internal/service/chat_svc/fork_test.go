package chat_svc_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// forkFixture 是一条可以分叉的原对话:三轮 user / assistant,每条 user 消息带着它那一轮
// 的 fork 锚点(「到它前面那条 assistant 为止」在 CLI 会话里的位置)。
type forkFixture struct {
	sess *chat_entity.Session
	msgs []*chat_entity.Message
	// at 是要分叉的那条回复:第二轮(seq 4),后面还有一整轮。
	at *chat_entity.Message
}

func newForkFixture(t *testing.T) *forkFixture {
	t.Helper()
	sess := &chat_entity.Session{
		ID: 100, AgentID: 7, ProjectID: 3, ConversationID: "conv-old", Title: "Old",
		ProviderSessionID: "cc-source", AgentStatus: "idle", Status: consts.ACTIVE,
		Cwd: "/work", PermissionMode: "acceptEdits", PermissionModeAtLaunch: "acceptEdits",
		ProviderKey: "pk", ModelKey: "mk", CLIModelMode: "fixed", CLIModel: "claude-x",
		ReasoningEffort: "high", EngineProfileID: 12, ExecDeviceID: 5,
		ExecDeviceFingerprint: "sha256:dev", EventCursor: 42, LastReadAt: 77,
	}
	msgs := []*chat_entity.Message{
		{ID: 101, SessionID: 100, Role: "user", Seq: 1},
		{ID: 102, SessionID: 100, Role: "assistant", Seq: 2, Model: "claude-x", DurationMs: 1200,
			PromptTokens: 11, CompletionTokens: 22, CachedTokens: 3, ReasoningTokens: 4, TurnTrigger: "background_task"},
		{ID: 103, SessionID: 100, Role: "user", Seq: 3, ForkAnchor: "cc-uuid-2"},
		{ID: 104, SessionID: 100, Role: "assistant", Seq: 4, Model: "claude-x", DurationMs: 900,
			PromptTokens: 33, CompletionTokens: 44},
		{ID: 105, SessionID: 100, Role: "user", Seq: 5, ForkAnchor: "cc-uuid-4"},
		{ID: 106, SessionID: 100, Role: "assistant", Seq: 6, Model: "claude-x", DurationMs: 700},
	}
	for _, m := range msgs {
		require.NoError(t, m.SetBlocks([]blocks.ContentBlock{&blocks.TextBlock{Text: m.Role + "-text"}}))
	}
	return &forkFixture{sess: sess, msgs: msgs, at: msgs[3]}
}

// expectForkBackend 让「这条会话用哪一档后端」的解析落到给定类型上。
func expectForkBackend(m *chatMocks, ctx context.Context, sess *chat_entity.Session, backendType engine_profile_entity.BackendType) {
	m.agent.EXPECT().Find(ctx, sess.AgentID).Return(&agent_entity.Agent{
		ID: sess.AgentID, EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil)
	m.engine.EXPECT().FindAnyStatus(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(backendType), Status: consts.ACTIVE,
	}, nil)
}

// expectForkWrites 放行事务里的写入,并把新建的那条会话抓出来。
func expectForkWrites(t *testing.T, m *chatMocks, newSessionID int64) (*chat_entity.Session, *[]*chat_entity.Message) {
	t.Helper()
	created := &chat_entity.Session{}
	copied := &[]*chat_entity.Message{}
	m.dbMock.ExpectBegin()
	m.session.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, sess *chat_entity.Session) error {
			*created = *sess
			sess.ID = newSessionID
			return nil
		})
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = 5000 + int64(len(*copied))
			*copied = append(*copied, msg)
			return nil
		}).AnyTimes()
	m.dbMock.ExpectCommit()
	return created, copied
}

// expectForkReads 放行读侧:原会话、要分叉的回复、整条转录的元数据、以及分叉点之前那段
// 消息的正文。
func expectForkReads(m *chatMocks, ctx context.Context, f *forkFixture) {
	m.session.EXPECT().Find(ctx, f.sess.ID).Return(f.sess, nil)
	m.message.EXPECT().Find(ctx, f.at.ID).Return(f.at, nil)
	m.message.EXPECT().ListMeta(ctx, f.sess.ID).Return(f.msgs, nil)
	m.message.EXPECT().FillBlocks(ctx, gomock.Any()).Return(nil)
}

func forkErrorCode(t *testing.T, err error) int {
	t.Helper()
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	return httpErr.Code
}

// TestFork_CopiesTranscriptUpToChosenReply 钉住分叉的核心合同(spec 2026-12-04「分叉流程」
// 第 2 步):一个新会话 + 到这条回复为止(含)的整段转录,在一个事务里落库;归属与执行配置
// 整份继承,来源记在 forked_from_*,首轮要从原 CLI 会话的哪个位置派生记在 pending_fork_*。
func TestFork_CopiesTranscriptUpToChosenReply(t *testing.T) {
	convey.Convey("分叉第二条回复", t, func() {
		m := setupChatTest(t)
		ctx := m.ctx
		f := newForkFixture(t)
		expectForkReads(m, ctx, f)
		expectForkBackend(m, ctx, f.sess, engine_profile_entity.TypeClaudeCode)
		created, copied := expectForkWrites(t, m, 900)

		resp, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

		require.NoError(t, err)
		assert.Equal(t, int64(900), resp.SessionID)

		convey.Convey("新会话继承归属与执行配置,但拿到自己的身份与新鲜的运行态", func() {
			assert.Equal(t, int64(7), created.AgentID)
			assert.Equal(t, int64(3), created.ProjectID)
			assert.Equal(t, "/work", created.Cwd)
			assert.Equal(t, "acceptEdits", created.PermissionMode)
			assert.Equal(t, "pk", created.ProviderKey)
			assert.Equal(t, "mk", created.ModelKey)
			assert.Equal(t, "fixed", created.CLIModelMode)
			assert.Equal(t, "claude-x", created.CLIModel)
			assert.Equal(t, "high", created.ReasoningEffort)
			assert.Equal(t, int64(12), created.EngineProfileID)
			assert.Equal(t, int64(5), created.ExecDeviceID)
			assert.Equal(t, "sha256:dev", string(created.ExecDeviceFingerprint))
			assert.Equal(t, "Old · 分支", created.Title)
			assert.Equal(t, "idle", created.AgentStatus)
			assert.Equal(t, consts.ACTIVE, created.Status)
			assert.Empty(t, created.ProviderSessionID, "provider 会话留待首轮派生")
			assert.Empty(t, created.ConversationID, "分支对话有自己的全局身份")
			assert.Equal(t, int64(0), created.EventCursor, "event_cursor 归零")
			// 侧栏按 last_message_at 倒序：分支要排在最上面（spec「打开」：侧栏里出现这条会话），
			// 且复制来的历史用户都看过，不该冒出未读。
			assert.Greater(t, created.LastMessageAt, int64(77), "最后活动时间是分叉那一刻")
			assert.Equal(t, created.LastMessageAt, created.LastReadAt, "分支建好即已读")
		})

		convey.Convey("来源记成分叉的会话与这条回复,标题按分叉那一刻保存", func() {
			assert.Equal(t, int64(100), created.ForkedFromSessionID)
			assert.Equal(t, int64(104), created.ForkedFromMessageID)
			assert.Equal(t, "Old", created.ForkedFromTitle)
		})

		convey.Convey("首轮要在原 CLI 会话的哪个位置派生:分叉点之后那条 user 消息上的锚点", func() {
			assert.Equal(t, "cc-source", created.PendingForkProviderSessionID)
			assert.Equal(t, "cc-uuid-4", created.PendingForkAnchor)
		})

		convey.Convey("转录复制到分叉点为止(含),之后的轮不复制", func() {
			require.Len(t, *copied, 4)
			seqs := make([]int, 0, len(*copied))
			for _, msg := range *copied {
				seqs = append(seqs, msg.Seq)
				assert.Equal(t, int64(900), msg.SessionID, "复制的消息挂在新会话上")
				assert.NotZero(t, msg.ID, "复制出来的是新行")
			}
			assert.Equal(t, []int{1, 2, 3, 4}, seqs)
			assert.Equal(t, "user-text", textOfMessage(t, (*copied)[0]))
			assert.Equal(t, "cc-uuid-2", (*copied)[2].ForkAnchor, "user 消息的分叉点位置原样保留")
		})

		convey.Convey("统计字段与元数据原样复制", func() {
			copiedAssistant := (*copied)[1]
			assert.Equal(t, "assistant", copiedAssistant.Role)
			assert.Equal(t, "claude-x", copiedAssistant.Model)
			assert.Equal(t, 1200, copiedAssistant.DurationMs)
			assert.Equal(t, 11, copiedAssistant.PromptTokens)
			assert.Equal(t, 22, copiedAssistant.CompletionTokens)
			assert.Equal(t, 3, copiedAssistant.CachedTokens)
			assert.Equal(t, 4, copiedAssistant.ReasoningTokens)
			assert.Equal(t, "background_task", copiedAssistant.TurnTrigger)
			assert.Equal(t, "assistant-text", textOfMessage(t, copiedAssistant))
		})

		convey.Convey("提交之后叫侧栏重拉,新会话才出现在列表里", func() {
			var changed []any
			for _, ev := range m.events {
				if ev.Name == chat_svc.SessionsChangedEvent {
					changed = append(changed, ev.Payload)
				}
			}
			assert.Equal(t, []any{int64(900)}, changed)
		})
	})
}

func textOfMessage(t *testing.T, m *chat_entity.Message) string {
	t.Helper()
	bs, err := m.GetBlocks()
	require.NoError(t, err)
	for _, b := range bs {
		if tb, ok := b.(blocks.TextBlock); ok {
			return tb.Text
		}
		if tb, ok := b.(*blocks.TextBlock); ok && tb != nil {
			return tb.Text
		}
	}
	return ""
}

// TestFork_AnchorPerBackend 钉住「首轮从哪儿派生」按后端分档(spec 决策 9):
// 内置没有任何待派生;claudecode 分叉最后一条回复留空锚点(整段派生);codex 记之后的轮数。
func TestFork_AnchorPerBackend(t *testing.T) {
	cases := []struct {
		name           string
		backendType    engine_profile_entity.BackendType
		lastReply      bool
		providerID     string
		wantProviderID string
		wantAnchor     string
	}{
		{name: "claudecode 中段", backendType: engine_profile_entity.TypeClaudeCode,
			providerID: "cc-source", wantProviderID: "cc-source", wantAnchor: "cc-uuid-4"},
		{name: "claudecode 最后一条", backendType: engine_profile_entity.TypeClaudeCode, lastReply: true,
			providerID: "cc-source", wantProviderID: "cc-source", wantAnchor: ""},
		{name: "codex 中段", backendType: engine_profile_entity.TypeCodex,
			providerID: "codex-source", wantProviderID: "codex-source", wantAnchor: "1"},
		{name: "codex 最后一条", backendType: engine_profile_entity.TypeCodex, lastReply: true,
			providerID: "codex-source", wantProviderID: "codex-source", wantAnchor: "0"},
		{name: "builtin 不派生", backendType: engine_profile_entity.TypeBuiltin,
			providerID: "", wantProviderID: "", wantAnchor: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			ctx := m.ctx
			f := newForkFixture(t)
			f.sess.ProviderSessionID = tc.providerID
			if tc.lastReply {
				f.at = f.msgs[5]
			}
			expectForkReads(m, ctx, f)
			expectForkBackend(m, ctx, f.sess, tc.backendType)
			created, _ := expectForkWrites(t, m, 900)

			_, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

			require.NoError(t, err)
			assert.Equal(t, tc.wantProviderID, created.PendingForkProviderSessionID)
			assert.Equal(t, tc.wantAnchor, created.PendingForkAnchor)
		})
	}
}

// TestFork_Refusals 钉住每一条拒绝:不支持的、失败的、生成中的、锚点定不下来的回复都不
// 建任何东西,也不开事务。
func TestFork_Refusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, m *chatMocks, f *forkFixture)
		want  int
	}{
		{
			name: "原会话不存在",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(nil, nil)
			},
			want: code.ChatSessionNotFound,
		},
		{
			name: "消息不存在",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(nil, nil)
			},
			want: code.ChatMessageNotFound,
		},
		{
			name: "消息不属于这条会话",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				f.at.SessionID = 999
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
			},
			want: code.ChatMessageNotFound,
		},
		{
			name: "用户消息不能分叉",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				f.at = f.msgs[2]
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				expectForkBackend(m, context.Background(), f.sess, engine_profile_entity.TypeClaudeCode)
			},
			want: code.ChatForkNotAssistant,
		},
		{
			name: "失败的回复不能分叉",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				f.at.ErrorText = "boom"
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				expectForkBackend(m, context.Background(), f.sess, engine_profile_entity.TypeClaudeCode)
			},
			want: code.ChatForkMessageFailed,
		},
		{
			name: "正在生成的那条回复不能分叉",
			setup: func(t *testing.T, m *chatMocks, f *forkFixture) {
				f.at = f.msgs[5]
				release := chat_svc.MarkTurnActiveForTest(m.svc, f.sess.ID)
				t.Cleanup(release)
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				expectForkBackend(m, context.Background(), f.sess, engine_profile_entity.TypeClaudeCode)
			},
			want: code.ChatForkTurnRunning,
		},
		{
			name: "不支持的后端",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				m.agent.EXPECT().Find(gomock.Any(), f.sess.AgentID).Return(&agent_entity.Agent{
					ID: f.sess.AgentID, EngineProfileID: 12, Status: consts.ACTIVE,
				}, nil)
				m.engine.EXPECT().FindAnyStatus(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
					ID: 12, Type: string(engine_profile_entity.TypeACP), Status: consts.ACTIVE,
				}, nil)
			},
			want: code.ChatForkUnsupported,
		},
		{
			name: "分叉点之后那条 user 消息没有锚点",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				f.msgs[2].ForkAnchor = ""
				f.at = f.msgs[1]
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				expectForkBackend(m, context.Background(), f.sess, engine_profile_entity.TypeClaudeCode)
			},
			want: code.ChatForkNoAnchor,
		},
		{
			name: "原会话没有 provider 会话可派生",
			setup: func(_ *testing.T, m *chatMocks, f *forkFixture) {
				f.sess.ProviderSessionID = ""
				f.at = f.msgs[1]
				m.session.EXPECT().Find(gomock.Any(), f.sess.ID).Return(f.sess, nil)
				m.message.EXPECT().Find(gomock.Any(), f.at.ID).Return(f.at, nil)
				m.message.EXPECT().ListMeta(gomock.Any(), f.sess.ID).Return(f.msgs, nil)
				expectForkBackend(m, context.Background(), f.sess, engine_profile_entity.TypeClaudeCode)
			},
			want: code.ChatForkNoAnchor,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setupChatTest(t)
			f := newForkFixture(t)
			tc.setup(t, m, f)

			resp, err := m.svc.Fork(context.Background(), &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

			assert.Nil(t, resp)
			assert.Equal(t, tc.want, forkErrorCode(t, err))
			assert.NoError(t, m.dbMock.ExpectationsWereMet(), "拒绝时不得开写事务")
		})
	}
}

// TestFork_WriteFailureLeavesNothing 复制转录中途失败:事务回滚,不报成功、不发侧栏事件
// (spec「失败处理」第一条:不留半成品对话)。
func TestFork_WriteFailureLeavesNothing(t *testing.T) {
	m := setupChatTest(t)
	ctx := m.ctx
	f := newForkFixture(t)
	expectForkReads(m, ctx, f)
	expectForkBackend(m, ctx, f.sess, engine_profile_entity.TypeClaudeCode)

	m.dbMock.ExpectBegin()
	m.session.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, sess *chat_entity.Session) error {
			sess.ID = 900
			return nil
		})
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).Return(errors.New("disk full")).Times(1)
	m.dbMock.ExpectRollback()

	resp, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

	assert.Nil(t, resp)
	assert.Equal(t, code.OperationFailed, forkErrorCode(t, err))
	assert.True(t, strings.Contains(err.Error(), "disk full"), "失败原因要随错误文本给到用户")
	assert.NoError(t, m.dbMock.ExpectationsWereMet())
	for _, ev := range m.events {
		assert.NotEqual(t, chat_svc.SessionsChangedEvent, ev.Name, "没建成就不该叫侧栏重拉")
	}
}

// TestFork_BranchTitleSuffixFollowsLanguage 钉住「新文案都走 i18n，中英文都要有」(spec
// 「兼容与安全」):分支标题的后缀是落库的新文案,与导入缺口说明同一条 i18n.T 出口,
// 原标题(动态内容)原样保留。
func TestFork_BranchTitleSuffixFollowsLanguage(t *testing.T) {
	cases := []struct {
		lang string
		want string
	}{
		{lang: "zh-cn", want: "Old · 分支"},
		{lang: "en", want: "Old · Branch"},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			m := setupChatTest(t)
			ctx := i18n.WithLanguage(m.ctx, tc.lang)
			f := newForkFixture(t)
			expectForkReads(m, ctx, f)
			expectForkBackend(m, ctx, f.sess, engine_profile_entity.TypeClaudeCode)
			created, _ := expectForkWrites(t, m, 900)

			_, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

			require.NoError(t, err)
			assert.Equal(t, tc.want, created.Title)
		})
	}
}

// Given 原对话没有标题(首条消息只有图片时标题就是空的,界面显示「未命名会话」), When 分叉,
// Then 分支标题同样留空 —— 不能只剩一截「 · 分支」:非空标题会绕过界面的「未命名」兜底,
// 侧栏上就挂着一个以分隔符打头的标题。
func TestFork_UntitledSourceLeavesTheBranchUntitled(t *testing.T) {
	for _, title := range []string{"", "   "} {
		t.Run("title="+title, func(t *testing.T) {
			m := setupChatTest(t)
			ctx := i18n.WithLanguage(m.ctx, "zh-cn")
			f := newForkFixture(t)
			f.sess.Title = title
			expectForkReads(m, ctx, f)
			expectForkBackend(m, ctx, f.sess, engine_profile_entity.TypeClaudeCode)
			created, _ := expectForkWrites(t, m, 900)

			_, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

			require.NoError(t, err)
			assert.Empty(t, created.Title)
		})
	}
}

// Given 原对话是一条子 agent 委派会话(agent_call / agrctl send --isolated 建的隔离会话,
// 从「关联」工具窗能在 tab 里打开), When 用户从它的回复分叉, Then 分支是用户自己的顶层
// 对话(purpose 为空):spec「分叉流程」3 要求侧栏里出现这条会话,而委派会话的 purpose
// 会让它在所有会话列表里隐藏 —— 新对话只剩那个 tab 能找到。
func TestFork_BranchOfDelegatedSessionIsTopLevel(t *testing.T) {
	m := setupChatTest(t)
	ctx := m.ctx
	f := newForkFixture(t)
	f.sess.Purpose = chat_entity.SessionPurposeSubagent
	expectForkReads(m, ctx, f)
	expectForkBackend(m, ctx, f.sess, engine_profile_entity.TypeClaudeCode)
	created, _ := expectForkWrites(t, m, 900)

	_, err := m.svc.Fork(ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})

	require.NoError(t, err)
	assert.Empty(t, created.Purpose, "分支是侧栏里可见的顶层用户对话")
}

// TestFork_RejectsInvalidRequest 缺参不查库。
func TestFork_RejectsInvalidRequest(t *testing.T) {
	m := setupChatTest(t)
	for _, req := range []*chat_svc.ForkRequest{nil, {}, {SessionID: 100}, {MessageID: 9}} {
		_, err := m.svc.Fork(context.Background(), req)
		assert.Equal(t, code.InvalidParameter, forkErrorCode(t, err))
	}
}

// loadForkedSession 是 LoadSession 的最小装配:一条会话 + 它的消息。
func loadForkedSession(
	t *testing.T,
	m *chatMocks,
	sess *chat_entity.Session,
	msgs []*chat_entity.Message,
	backendType engine_profile_entity.BackendType,
) *chat_svc.LoadSessionResponse {
	t.Helper()
	ctx := context.Background()
	sess.Status = consts.ACTIVE
	// 分叉资格与模型目标无关:夹具清掉这两格,读路径就不必再解析供应商。
	sess.ProviderKey, sess.ModelKey = "", ""
	m.session.EXPECT().Find(ctx, sess.ID).Return(sess, nil)
	m.agent.EXPECT().Find(ctx, sess.AgentID).Return(&agent_entity.Agent{
		ID: sess.AgentID, Name: "A", EngineProfileID: 12, Status: consts.ACTIVE,
	}, nil)
	if sess.Pinned() {
		m.engine.EXPECT().FindAnyStatus(ctx, sess.EngineProfileID).Return(&engine_profile_entity.EngineProfile{
			ID: sess.EngineProfileID, Type: string(backendType), Status: consts.ACTIVE,
		}, nil)
	} else {
		m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
			ID: 12, Type: string(backendType), Status: consts.ACTIVE,
		}, nil)
	}
	expectTranscriptWindowFilled(m)
	m.message.EXPECT().ListMeta(ctx, sess.ID).Return(msgs, nil)
	resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: sess.ID})
	require.NoError(t, err)
	return resp
}

// TestLoadSession_ReportsForkOrigin 钉住会话头「分叉自」的数据(spec「新对话的来源标识」):
// 来源还在 → 当前标题、可点;来源已删 → 删除时的原标题 + deleted(改名后再删,显示的是
// 删除那一刻的名字);来源行都已不在时才退回分叉时保存的标题。
func TestLoadSession_ReportsForkOrigin(t *testing.T) {
	convey.Convey("分支会话报出来源", t, func() {
		m := setupChatTest(t)
		ctx := context.Background()
		branch := &chat_entity.Session{
			ID: 200, AgentID: 7, Title: "Old · 分支", ForkedFromSessionID: 100,
			ForkedFromMessageID: 104, ForkedFromTitle: "Old at fork time",
		}
		m.session.EXPECT().Find(ctx, int64(200)).Return(branch, nil)
		m.agent.EXPECT().Find(ctx, int64(7)).Return(&agent_entity.Agent{
			ID: 7, EngineProfileID: 12, Status: consts.ACTIVE,
		}, nil)
		m.engine.EXPECT().Find(ctx, int64(12)).Return(&engine_profile_entity.EngineProfile{
			ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
		}, nil)
		expectTranscriptWindowFilled(m)
		m.message.EXPECT().ListMeta(ctx, int64(200)).Return(nil, nil)

		convey.Convey("来源还在时显示它的当前标题", func() {
			m.session.EXPECT().FindAnyStatus(ctx, int64(100)).Return(&chat_entity.Session{
				ID: 100, Title: "Renamed source", Status: consts.ACTIVE,
			}, nil)
			resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 200})
			require.NoError(t, err)
			assert.Equal(t, int64(100), resp.Session.ForkedFromSessionID)
			assert.Equal(t, "Renamed source", resp.Session.ForkedFromTitle, "来源改名后跟着当前标题")
			assert.False(t, resp.Session.ForkedFromDeleted)
		})

		convey.Convey("来源改名后被删时显示删除时的原标题并标 deleted", func() {
			m.session.EXPECT().FindAnyStatus(ctx, int64(100)).Return(&chat_entity.Session{
				ID: 100, Title: "Renamed then deleted", Status: consts.DELETE,
			}, nil)
			resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 200})
			require.NoError(t, err)
			assert.Equal(t, int64(100), resp.Session.ForkedFromSessionID)
			assert.Equal(t, "Renamed then deleted", resp.Session.ForkedFromTitle, "删除时的原标题,不是分叉那一刻的")
			assert.True(t, resp.Session.ForkedFromDeleted)
		})

		convey.Convey("来源行已不在时退回分叉时保存的标题并标 deleted", func() {
			m.session.EXPECT().FindAnyStatus(ctx, int64(100)).Return(nil, nil)
			resp, err := m.svc.LoadSession(ctx, &chat_svc.LoadSessionRequest{SessionID: 200})
			require.NoError(t, err)
			assert.Equal(t, int64(100), resp.Session.ForkedFromSessionID)
			assert.Equal(t, "Old at fork time", resp.Session.ForkedFromTitle)
			assert.True(t, resp.Session.ForkedFromDeleted)
		})
	})

	convey.Convey("不是分支的会话不带来源", t, func() {
		m := setupChatTest(t)
		branch := &chat_entity.Session{ID: 201, AgentID: 7, Title: "Plain"}
		resp := loadForkedSession(t, m, branch, nil, engine_profile_entity.TypeClaudeCode)
		assert.Zero(t, resp.Session.ForkedFromSessionID)
		assert.Empty(t, resp.Session.ForkedFromTitle)
	})
}

// TestLoadSession_ForkableMessageIDs 钉住分叉图标的数据条件:与 Fork 的拒绝条件同一份判据,
// 图标不会出现在 Fork 会拒的回复上。它是会话级的整条列表(不是挂在单条消息上的字段):
// 往上翻页取回的更早回复、以及新一轮开始后资格变了的旧回复,都按最新一次 LoadSession 判。
func TestLoadSession_ForkableMessageIDs(t *testing.T) {
	convey.Convey("按回复给出可分叉列表", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		f.msgs[1].ErrorText = "boom" // 第一条回复失败
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeClaudeCode)

		// 101 是用户消息、102 失败:都不在列表里;104 已完成、106 是最后一条(整段派生)。
		assert.Equal(t, []int64{104, 106}, resp.ForkableMessageIDs)
	})

	convey.Convey("生成中的那条回复不分叉,更早的仍然可分叉", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		release := chat_svc.MarkTurnActiveForTest(m.svc, f.sess.ID)
		t.Cleanup(release)
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeClaudeCode)

		assert.NotContains(t, resp.ForkableMessageIDs, int64(106), "正在生成的那条回复不能分叉")
		assert.Contains(t, resp.ForkableMessageIDs, int64(104), "更早的已完成回复仍可分叉")
	})

	// 回归:轮中切换模型会在正在生成的回复之后立刻落一条旁白行(assistant 角色、只有 notice
	// 块)。读路径只拿元数据判资格,旁白行没有正文,不能被当成「在跑的那条回复」—— 否则真正
	// 在生成的那条(codex 的分叉位置恒定得出)会被放行分叉。
	convey.Convey("轮中切换模型落了旁白行,正在生成的那条回复仍然不分叉", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		notice := &chat_entity.Message{ID: 107, SessionID: f.sess.ID, Role: "assistant", Seq: 7}
		release := chat_svc.MarkTurnActiveForTest(m.svc, f.sess.ID)
		t.Cleanup(release)
		resp := loadForkedSession(t, m, f.sess, append(f.msgs, notice), engine_profile_entity.TypeCodex)

		assert.NotContains(t, resp.ForkableMessageIDs, int64(106), "正在生成的那条回复不能分叉")
		assert.Contains(t, resp.ForkableMessageIDs, int64(104), "更早的已完成回复仍可分叉")
	})

	// 回归（e2e 抓到）：Claude Code 会话起过一轮后整段生命周期都挂着自主续轮监听器，
	// 监听器在 ≠ 有轮在跑 —— 否则最新那条回复永远「还在生成中」，不能分叉。
	convey.Convey("挂着自主续轮监听器但没有自主轮在跑,最后一条回复照样可分叉", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		release := chat_svc.MarkAutonomousWatcherForTest(m.svc, f.sess.ID)
		t.Cleanup(release)
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeClaudeCode)
		assert.Contains(t, resp.ForkableMessageIDs, int64(106))
	})

	convey.Convey("自主续轮正在落库时,它写的那条回复不分叉", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		release := chat_svc.MarkAutonomousTurnInFlightForTest(m.svc, f.sess.ID)
		t.Cleanup(release)
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeClaudeCode)
		assert.NotContains(t, resp.ForkableMessageIDs, int64(106))
		assert.Contains(t, resp.ForkableMessageIDs, int64(104))
	})

	// 回归:Claude Code / Pi 分叉最后一条回复是「整段派生」,位置就是 CLI 会话的末尾。下一轮
	// 一开始,末尾就后移了,而那一轮 user 消息上的锚点要等这一轮收尾才落库 —— 这段时间里这条
	// 回复不可分叉(Fork 会以「定不下位置」拒绝)。前端的可分叉列表是上一次加载时算的,轮中
	// 不重拉,所以读路径要把「下一轮开始就失效」的那几条单独交出去,前端在有轮在跑时据此收起
	// 图标。codex 的位置按轮数数,新一轮开始后照样定得出,不在其中。
	convey.Convey("整段派生的最后一条回复报为「下一轮开始就失效」", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeClaudeCode)
		assert.Contains(t, resp.ForkableMessageIDs, int64(106))
		assert.Equal(t, []int64{106}, resp.ForkableUntilNextTurnIDs)
	})

	convey.Convey("codex 的分叉位置按轮数计,没有「下一轮开始就失效」的回复", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		f.sess.ProviderSessionID = "codex-source"
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeCodex)
		assert.Contains(t, resp.ForkableMessageIDs, int64(106))
		assert.Empty(t, resp.ForkableUntilNextTurnIDs)
	})

	convey.Convey("不支持分叉的后端一条都不给分叉", t, func() {
		m := setupChatTest(t)
		f := newForkFixture(t)
		resp := loadForkedSession(t, m, f.sess, f.msgs, engine_profile_entity.TypeACP)
		assert.Empty(t, resp.ForkableMessageIDs)
	})
}
