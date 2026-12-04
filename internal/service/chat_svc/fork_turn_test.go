package chat_svc_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

// 本文件钉住 spec 2026-12-04「分叉流程」第 4 步在 chat_svc 这一侧的全部内容:分支对话的
// **首轮**从原对话的 CLI 会话派生出一个新会话,此后只在新会话上续聊;派生不成时分支仍
// 挂着待派生,下一轮再派;无论哪种结局,分支都**绝不能**指回原对话的 CLI 会话。
//
// 硬不变量的落点在这里,不在各 runtime:runtime 只知道「这一轮要派生」,认不认领派生出来
// 的那个 session id 是会话归属的决定,只有 chat_svc 能做。

// branchForkRunner 复刻 claudecode `--fork-session` 的现场:开跑时 result 里还是**源**会话
// id(attachRuntime 那次读拿到的正是它 —— `--resume` 的就是源会话),派生的新 id 与 StopErr
// 要等帧流走完、close(events) 之前才写进 result。newID 原样填源 id = 派生没有真的发生。
type branchForkRunner struct {
	requests chan agentruntime.RunRequest
	newID    string
	stopErr  error
	// streamErr 在帧流里以 ErrorEvent 交出。Claude Code 的「会话不存在」走的正是这一路
	// (claudecode translator 把 stopErr 翻成 ErrorEvent),它先于 result.StopErr 到达。
	streamErr error
}

func (*branchForkRunner) Capabilities() capability.Capabilities {
	return (&recordingRunner{}).Capabilities()
}

func (r *branchForkRunner) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.requests <- req
	result := &agentruntime.RunResult{ProviderSessionID: req.ProviderSessionID}
	events := make(chan agentruntime.Event)
	go func() {
		// 无缓冲 channel:这条事件发得出去就说明 runTurn 已经过了 attachRuntime 那次读,
		// 后面的写与那次读之间有 happens-before,不构成竞态。
		events <- agentruntime.TextDelta{Text: ""}
		if r.streamErr != nil {
			events <- agentruntime.ErrorEvent{Err: r.streamErr}
		}
		result.ProviderSessionID = r.newID
		result.StopErr = r.stopErr
		close(events)
	}()
	return events, result, nil
}

// branchSession 是一条刚分叉出来、还没派生过 CLI 会话的分支:provider_session_id 留空,
// 待派生的来源记在 pending_fork_* 上(chat_svc.Fork 的落点)。Createtime 是分叉那一刻,
// 复制过来的消息都早于它 —— 「重写的是哪一段」按这条界线分(见 transcriptfork)。
func branchSession(anchor string) *chat_entity.Session {
	return &chat_entity.Session{
		ID: 100, AgentID: 7, Title: "Old · 分支", AgentStatus: "idle", Status: consts.ACTIVE,
		ForkedFromSessionID: 90, ForkedFromMessageID: 900,
		PendingForkProviderSessionID: "cc-source", PendingForkAnchor: anchor,
		Createtime: 10_000,
	}
}

// expectBranchSendMocks 配好分支首轮 Send 必经的读、事务写入与整行回写,并交回每一条
// session.Update 的快照(断言「有没有把源 id 写进会话行」用它)。
func expectBranchSendMocks(t *testing.T, m *chatMocks, sess *chat_entity.Session) *sessionWriteLog {
	t.Helper()
	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil)
	// branchSession 的来源(90)已删:派生只能按分叉那一刻记下的锚点。来源还在的用例换一个
	// 来源 id 自己声明。
	m.session.EXPECT().Find(gomock.Any(), int64(90)).Return(nil, nil).AnyTimes()
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Claude", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`,
	}, nil)
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil)

	m.dbMock.ExpectBegin()
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(1, nil)
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			if msg.Role == "user" {
				msg.ID = 1000
			} else {
				msg.ID = 1001
			}
			return nil
		}).Times(2)
	m.dbMock.ExpectCommit()

	m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(nil).AnyTimes()

	log := &sessionWriteLog{}
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, s *chat_entity.Session) error {
			log.record(*s)
			return nil
		}).AnyTimes()
	return log
}

// sessionWriteLog 收集整行回写的快照(turn goroutine 与调用方都会写,加锁)。
type sessionWriteLog struct {
	mu   sync.Mutex
	rows []chat_entity.Session
}

func (l *sessionWriteLog) record(s chat_entity.Session) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rows = append(l.rows, s)
}

func (l *sessionWriteLog) snapshots() []chat_entity.Session {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]chat_entity.Session(nil), l.rows...)
}

// providerSessions 交回所有整行回写里出现过的 provider_session_id。
func (l *sessionWriteLog) providerSessions() []string {
	rows := l.snapshots()
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ProviderSessionID)
	}
	return out
}

// lastStatus 交回最后一次整行回写的 agent_status。
func (l *sessionWriteLog) lastStatus() string {
	rows := l.snapshots()
	if len(rows) == 0 {
		return ""
	}
	return rows[len(rows)-1].AgentStatus
}

// terminalStreamError 交回本轮终态那一发 StreamError(带 assistant 整份快照,error_text 就是
// 落库值);没有这样的帧时交回 nil。
func terminalStreamError(m *chatMocks) *chat_svc.ChatStreamEvent {
	for _, ev := range m.events {
		payload, ok := ev.Payload.(chat_svc.ChatStreamEvent)
		if ok && payload.Kind == chat_svc.StreamError && payload.Message != nil {
			cp := payload
			return &cp
		}
	}
	return nil
}

// streamErrorText 交回本轮 StreamError 的文案(没有错误帧时为空串)。
func streamErrorText(m *chatMocks) string {
	for _, ev := range m.events {
		if payload, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && payload.Kind == chat_svc.StreamError {
			return payload.Error
		}
	}
	return ""
}

// awaitRunRequest 等 runtime 收到本轮请求(它必定在流收尾之前到达)。
func awaitRunRequest(t *testing.T, runner *branchForkRunner) agentruntime.RunRequest {
	t.Helper()
	select {
	case req := <-runner.requests:
		return req
	case <-time.After(2 * time.Second):
		t.Fatal("runtime never received the branch's first turn")
		return agentruntime.RunRequest{}
	}
}

// branchSendEnv 配好一条分支首轮的 Send 环境(读、事务写入、整行回写),交回 mock 与写入
// 日志。认领那条窄写(CompleteFork)由用例自己声明期望 —— 它正是「认领什么、认不认领」
// 的断言点,不能被宽松桩吃掉。
func branchSendEnv(t *testing.T, sess *chat_entity.Session, runner *branchForkRunner) (*chatMocks, *sessionWriteLog) {
	t.Helper()
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	m := setupChatTest(t)
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
	t.Cleanup(restore)
	return m, expectBranchSendMocks(t, m, sess)
}

// sendBranchFirstTurn 跑一次分支首轮的 Send 并等流收尾,交回本轮下发给 runtime 的请求。
func sendBranchFirstTurn(t *testing.T, m *chatMocks, runner *branchForkRunner) agentruntime.RunRequest {
	t.Helper()
	resp, err := m.svc.Send(m.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	req := awaitRunRequest(t, runner)
	chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)
	return req
}

// TestSend_BranchFirstTurnDerivesFromSourceProviderSession 钉住首轮请求的派生形状:从源
// CLI 会话派生(ForkSession=true,不是 fresh),分叉点就是分叉时记下的那个锚点;源会话没
// 有锚点(整段派生)时锚点为空,但派生语义不变。
func TestSend_BranchFirstTurnDerivesFromSourceProviderSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		anchor string
	}{
		{name: "带分叉点", anchor: "anchor-uuid"},
		{name: "整段派生(无锚点)", anchor: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			convey.Convey("Given 分支首轮还没有自己的 CLI 会话, When 发第一条消息, Then 从源会话派生", t, func() {
				sess := branchSession(tc.anchor)
				runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-new"}
				m, written := branchSendEnv(t, sess, runner)
				// 派生成功:认领新会话(这一轮的成功收口,断言在第 3 个用例)。
				m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "cc-branch-new").Return(nil).Times(1)
				req := sendBranchFirstTurn(t, m, runner)

				assert.Equal(t, "cc-source", req.ProviderSessionID, "必须从原对话的 CLI 会话派生")
				assert.Equal(t, tc.anchor, req.ForkAnchor, "分叉点就是分叉时记下的锚点")
				assert.True(t, req.ForkSession, "派生语义:原会话一行都不许改")
				assert.False(t, req.FreshSession, "派生不是「从头开新会话」:daemon 不能丢开源会话")
				assert.NotContains(t, written.providerSessions(), "cc-source",
					"runner-start 时 result 里还可能是源 id,分支绝不能把它落成自己的 provider 会话")
			})
		})
	}
}

// TestSend_BranchFirstTurnResolvesTheForkPointAgainstTheSourceAsItIsNow 钉住:分叉时记下的
// 「整段派生」只对分叉那一刻的源会话成立。分叉之后原对话照常续聊(spec 硬不变量:原对话不受
// 影响),源 CLI 会话的末尾早已不是分叉点 —— 首轮仍按「整段」派生,分支的 agent 会记得分叉点
// 之后原对话里的每一轮,而分支的转录里没有它们。派生点要按源会话**此刻**的转录重新定位。
func TestSend_BranchFirstTurnResolvesTheForkPointAgainstTheSourceAsItIsNow(t *testing.T) {
	convey.Convey("Given 分叉的是当时最后一条回复,之后原对话又聊了一轮, When 分支发第一条消息, Then 派生点是分叉点之后那条 user 消息记的位置", t, func() {
		sess := branchSession("")
		sess.ForkedFromSessionID = 91
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-new"}
		m, _ := branchSendEnv(t, sess, runner)
		m.session.EXPECT().Find(gomock.Any(), int64(91)).Return(&chat_entity.Session{
			ID: 91, AgentID: 7, ProviderSessionID: "cc-source", Status: consts.ACTIVE,
		}, nil).AnyTimes()
		m.message.EXPECT().ListMeta(gomock.Any(), int64(91)).Return([]*chat_entity.Message{
			{ID: 899, SessionID: 91, Role: "user", Seq: 1},
			{ID: 900, SessionID: 91, Role: "assistant", Seq: 2, DurationMs: 10},
			{ID: 901, SessionID: 91, Role: "user", Seq: 3, ForkAnchor: "cc-uuid-900"},
			{ID: 902, SessionID: 91, Role: "assistant", Seq: 4, DurationMs: 10},
		}, nil).AnyTimes()
		m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "cc-branch-new").Return(nil).Times(1)
		req := sendBranchFirstTurn(t, m, runner)

		assert.Equal(t, "cc-source", req.ProviderSessionID)
		assert.True(t, req.ForkSession)
		assert.Equal(t, "cc-uuid-900", req.ForkAnchor, "派生到分叉点为止,不带上原对话之后那一轮")
	})
}

// TestSend_BranchFirstTurnSuccessClaimsForkedSession 钉住派生成功的落地:派出新 id 时认领它,
// 并用一条窄写把 provider_session_id 换掉、两列待派生一起清空 —— 此后这一轮只在新会话上续聊,
// 下一轮不再派生。
func TestSend_BranchFirstTurnSuccessClaimsForkedSession(t *testing.T) {
	convey.Convey("Given 分支首轮从源会话派生成功, When turn 收口, Then 认领新会话并清掉待派生", t, func() {
		sess := branchSession("anchor-uuid")
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-new"}
		m, written := branchSendEnv(t, sess, runner)
		// 认领必须走那条窄写(三列一条语句),而不是整行回写。
		m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "cc-branch-new").Return(nil).Times(1)
		sendBranchFirstTurn(t, m, runner)

		convey.Convey("认领的是派生出来的新会话", func() {
			assert.Equal(t, "cc-branch-new", sess.ProviderSessionID)
			assert.Contains(t, written.providerSessions(), "cc-branch-new",
				"内存里的会话要跟着落库的那一行走,否则下一轮还会按待派生起轮")
		})
		convey.Convey("待派生清空:下一轮是普通续轮", func() {
			assert.False(t, sess.HasPendingFork())
			assert.Empty(t, sess.PendingForkAnchor)
		})
	})
}

// TestSend_BranchFirstTurnSourceGoneKeepsPendingAndExplains 钉住派生失败的两条口径:
//   - 源 CLI 会话已经没了(与既有「provider 会话失效」同一个分类器):错误卡说清是**原对话**的
//     CLI 会话没了、分叉不了,不是「本对话已重置」;
//   - 分支仍挂着待派生,下一轮再试;这一轮什么都没认领。
func TestSend_BranchFirstTurnSourceGoneKeepsPendingAndExplains(t *testing.T) {
	convey.Convey("Given 原对话的 CLI 会话已被清理, When 分支首轮派生, Then 报「原对话的 CLI 会话已不存在」并保留待派生", t, func() {
		sess := branchSession("anchor-uuid")
		runner := &branchForkRunner{
			requests: make(chan agentruntime.RunRequest, 1),
			newID:    "cc-ghost",
			stopErr:  fmt.Errorf("%w: No conversation found with session ID: cc-source", claudecode.ErrSessionNotFound),
		}
		m, written := branchSendEnv(t, sess, runner)
		sendBranchFirstTurn(t, m, runner)

		convey.Convey("错误卡写明是原对话的 CLI 会话没了", func() {
			assert.Contains(t, streamErrorText(m), "原对话的 CLI 会话已不存在",
				"分支自己的 provider 会话还是空的,不能拿「本对话已重置」搪塞")
			assert.NotContains(t, streamErrorText(m), "No conversation found")
		})
		convey.Convey("待派生仍在:下一轮重新从源会话派生", func() {
			assert.True(t, sess.HasPendingFork())
			assert.Equal(t, "cc-source", sess.PendingForkProviderSessionID)
			assert.Empty(t, sess.ProviderSessionID, "失败轮不得认领那个新铸的 id(它从没被建出来)")
			assert.NotContains(t, written.providerSessions(), "cc-ghost")
		})
		convey.Convey("这一轮是失败的轮", func() {
			assert.Equal(t, "error", written.lastStatus())
		})
	})
}

// TestSend_BranchFirstTurnStreamedSourceGoneExplainsAndKeepsPending 钉住 spec 2026-12-04
// 「失败处理」第 2 条在**流式错误**这一路的口径:Claude Code 的会话不存在是 runtime 在帧流里
// 以 ErrorEvent 交出来的,result.StopErr 只是同一个错误的另一层包装。它落到 error_text /
// StreamError 之前必须和 result.StopErr 一样过一遍 mapTurnError —— 否则用户看到的是
// 「No conversation found with session ID: …」原文,而分支源缺失那句话根本不会出现。
// 两条同源;runtime 报了 result.StopErr 时分类以它为准(哨兵只走这一路,远端形状见下一条)。
func TestSend_BranchFirstTurnStreamedSourceGoneExplainsAndKeepsPending(t *testing.T) {
	convey.Convey("Given 原对话的 CLI 会话已被清理、runtime 在流里报出会话不存在, When 分支首轮派生, Then 错误卡与落库文案都是「原对话的 CLI 会话已不存在」并保留待派生", t, func() {
		sess := branchSession("anchor-uuid")
		raw := fmt.Errorf("%w: No conversation found with session ID: cc-source", claudecode.ErrSessionNotFound)
		runner := &branchForkRunner{
			requests:  make(chan agentruntime.RunRequest, 1),
			newID:     "cc-ghost",
			streamErr: raw,
			// 实机上 RunResult.StopErr 是同一个错误再叠一层 agentruntime 哨兵。
			stopErr: fmt.Errorf("%w: %w", agentruntime.ErrSessionNotFound, raw),
		}
		m, written := branchSendEnv(t, sess, runner)
		sendBranchFirstTurn(t, m, runner)

		convey.Convey("错误卡与落库的 error_text 都是分支源缺失那句话", func() {
			ended := terminalStreamError(m)
			require.NotNil(t, ended, "这一轮必须 emit 终态 StreamError")
			assert.Contains(t, ended.Error, "原对话的 CLI 会话已不存在")
			require.NotNil(t, ended.Message, "终态帧要带 assistant 整份快照")
			assert.Contains(t, ended.Message.ErrorText, "原对话的 CLI 会话已不存在",
				"落库的 error_text 也必须是那句话,不是英文原文")
			assert.NotContains(t, ended.Message.ErrorText, "No conversation found")
		})
		convey.Convey("待派生仍在,这一轮什么都没认领", func() {
			assert.True(t, sess.HasPendingFork())
			assert.Equal(t, "cc-source", sess.PendingForkProviderSessionID)
			assert.Empty(t, sess.ProviderSessionID, "失败轮不得认领那个新铸的 id(它从没被建出来)")
			assert.NotContains(t, written.providerSessions(), "cc-ghost")
			assert.Equal(t, "error", written.lastStatus())
		})
	})
}

// TestSend_RemoteBranchFirstTurnStreamedSourceGoneExplains 是上一条在 agentred 上的形状:
// 帧流里的 ErrorEvent 过线只剩 .Error() 原文(protowire 解成 errors.New(message)),哨兵只走
// RunResult.StopErr 的领域码(remote 的 stopErrFromFrame 还原成 agentruntime.ErrSessionNotFound)。
// 分类必须认带哨兵的那一路,不能因为流里先到了一份没哨兵的原文就把用户留在英文报错上。
func TestSend_RemoteBranchFirstTurnStreamedSourceGoneExplains(t *testing.T) {
	convey.Convey("Given agentred 上的分支首轮派生源已不存在、流里的错误过线后丢了哨兵, When 收尾, Then 错误卡与落库文案仍是「原对话的 CLI 会话已不存在」", t, func() {
		sess := branchSession("anchor-uuid")
		raw := fmt.Errorf("%w: No conversation found with session ID: cc-source", claudecode.ErrSessionNotFound)
		runner := &branchForkRunner{
			requests:  make(chan agentruntime.RunRequest, 1),
			newID:     "cc-ghost",
			streamErr: errors.New(raw.Error()),
			stopErr:   agentruntime.ErrSessionNotFound,
		}
		m, written := branchSendEnv(t, sess, runner)
		sendBranchFirstTurn(t, m, runner)

		ended := terminalStreamError(m)
		require.NotNil(t, ended, "这一轮必须 emit 终态 StreamError")
		assert.Contains(t, ended.Error, "原对话的 CLI 会话已不存在")
		require.NotNil(t, ended.Message, "终态帧要带 assistant 整份快照")
		assert.Contains(t, ended.Message.ErrorText, "原对话的 CLI 会话已不存在")
		assert.True(t, sess.HasPendingFork())
		assert.NotContains(t, written.providerSessions(), "cc-ghost")
	})
}

// TestSend_BranchFirstTurnNoNewProviderSessionIsAFailure 钉住「派生其实没有发生」:后端把源
// id 原样报回来(既没有新 id,也没有报错)时,认领它等于让分支和原对话共用一个 CLI 会话 ——
// 下一轮两边互相续在同一个会话上,原对话被改写。唯一安全的落点是当成失败:不认领、保留
// 待派生、这一轮标错。
func TestSend_BranchFirstTurnNoNewProviderSessionIsAFailure(t *testing.T) {
	convey.Convey("Given runtime 没铸出新会话(报回源 id), When 分支首轮收口, Then 不认领、待派生保留、这一轮标错", t, func() {
		sess := branchSession("anchor-uuid")
		runner := &branchForkRunner{
			requests: make(chan agentruntime.RunRequest, 1),
			newID:    "cc-source",
		}
		m, written := branchSendEnv(t, sess, runner)
		sendBranchFirstTurn(t, m, runner)

		assert.Empty(t, sess.ProviderSessionID, "分支绝不能指回源会话")
		assert.True(t, sess.HasPendingFork(), "待派生保留:下一轮再派")
		assert.NotContains(t, written.providerSessions(), "cc-source")
		assert.Contains(t, streamErrorText(m), "原对话的 CLI 会话已不存在")
		assert.Equal(t, "error", written.lastStatus())
	})
}

// TestSend_BranchFirstTurnClaimWriteFailureMarksTurnError 钉住认领写库失败的口径:不能静默
// 当成功继续跑在源会话上 —— 内存里的会话不前移,待派生也不清,这一轮标错(与
// persistUserAnchor 的硬失败同一种收口)。
func TestSend_BranchFirstTurnClaimWriteFailureMarksTurnError(t *testing.T) {
	convey.Convey("Given 认领那条窄写失败, When 分支首轮收口, Then 不认领、待派生保留、这一轮标错", t, func() {
		sess := branchSession("anchor-uuid")
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-new"}
		m, written := branchSendEnv(t, sess, runner)
		m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "cc-branch-new").Return(errors.New("db down")).Times(1)

		sendBranchFirstTurn(t, m, runner)

		assert.Empty(t, sess.ProviderSessionID, "写库没成,内存里的会话不能前移")
		assert.True(t, sess.HasPendingFork(), "待派生保留:下一轮再派")
		assert.Contains(t, streamErrorText(m), "persist forked provider session")
		assert.Equal(t, "error", written.lastStatus())
	})
}

// TestSend_NonBranchSessionDoesNotFork 守住「非分支会话行为不变」:同一套 Send 路径在没有
// 待派生时不下发派生语义 —— 既有的续轮 / 首轮规则原样。
func TestSend_NonBranchSessionDoesNotFork(t *testing.T) {
	convey.Convey("Given 普通会话, When 发消息, Then 不声明派生", t, func() {
		sess := &chat_entity.Session{
			ID: 100, AgentID: 7, AgentStatus: "idle", Status: consts.ACTIVE, ProviderSessionID: "cc-old",
		}
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-next"}
		m, _ := branchSendEnv(t, sess, runner)
		req := sendBranchFirstTurn(t, m, runner)

		assert.Equal(t, "cc-old", req.ProviderSessionID)
		assert.False(t, req.ForkSession, "普通续轮不是派生")
		assert.False(t, req.FreshSession, "有可续的 CLI 会话时不声明 fresh")
		assert.Equal(t, "cc-next", sess.ProviderSessionID, "普通轮的收口认领照旧")
	})
}

// branchRegenerateMsgs 是分叉复制过来的两轮转录:user 消息上带着**源会话**里的锚点(复制
// 原样保留),创建时间早于分叉那一刻。
func branchRegenerateMsgs() []*chat_entity.Message {
	return []*chat_entity.Message{
		{ID: 1, SessionID: 100, Role: "user", Seq: 1, BlocksJSON: encodeText("first"), Createtime: 1_000},
		{ID: 2, SessionID: 100, Role: "assistant", Seq: 2, BlocksJSON: encodeText("a1"), Createtime: 2_000},
		{ID: 3, SessionID: 100, Role: "user", Seq: 3, BlocksJSON: encodeText("second"), ForkAnchor: "anchor-2", Createtime: 3_000},
		{ID: 4, SessionID: 100, Role: "assistant", Seq: 4, BlocksJSON: encodeText("a2"), Createtime: 4_000},
	}
}

// branchRegenerateEnv 配好「分支还没发过第一条消息时重新生成某条回复」的环境:转录是 msgs,
// 源会话末尾就是分叉点。
func branchRegenerateEnv(
	t *testing.T,
	sess *chat_entity.Session,
	msgs []*chat_entity.Message,
	runner *branchForkRunner,
	deleteFromSeq int,
) *chatMocks {
	t.Helper()
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	m := setupChatTest(t)
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, runner)
	t.Cleanup(restore)

	m.session.EXPECT().Find(gomock.Any(), int64(100)).Return(sess, nil)
	m.message.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*chat_entity.Message, error) {
			for _, msg := range msgs {
				if msg.ID == id {
					return msg, nil
				}
			}
			return nil, nil
		})
	expectTranscriptReads(m, 100, msgs)
	m.agent.EXPECT().Find(gomock.Any(), int64(7)).Return(&agent_entity.Agent{
		ID: 7, Name: "Claude", EngineProfileID: 12, Status: consts.ACTIVE, PromptJSON: `[]`,
	}, nil)
	m.engine.EXPECT().Find(gomock.Any(), int64(12)).Return(&engine_profile_entity.EngineProfile{
		ID: 12, Type: string(engine_profile_entity.TypeClaudeCode), Status: consts.ACTIVE,
	}, nil)
	m.session.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()

	m.dbMock.ExpectBegin()
	m.message.EXPECT().DeleteFromSeq(gomock.Any(), int64(100), deleteFromSeq).Return(int64(2), nil)
	m.message.EXPECT().NextSeq(gomock.Any(), int64(100)).Return(deleteFromSeq, nil)
	newIDs := []int64{2000, 2001}
	var calls int
	m.message.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, msg *chat_entity.Message) error {
			msg.ID = newIDs[calls]
			calls++
			return nil
		}).Times(2)
	m.dbMock.ExpectCommit()
	m.message.EXPECT().Update(gomock.Any(), gomock.Any()).AnyTimes()
	m.message.EXPECT().UpsertBlocks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	return m
}

// TestRegenerate_PendingBranchDerivesFromSourceAtTheRegeneratedTurn 钉住「分支里的回复同样
// 可以重新生成」在分支还没派生过时的口径(spec 2026-12-04「分叉流程」第 6 步 + 硬不变量
// 「现有的重新生成行为不变」):转录截到被重新生成的那一轮之前,CLI 也必须从源会话**在那一轮
// 之前**派生 —— 不能从分叉点派生,否则 agent 仍记得被重新生成掉的那一轮。
func TestRegenerate_PendingBranchDerivesFromSourceAtTheRegeneratedTurn(t *testing.T) {
	convey.Convey("Given 分支还没发过消息, When 重新生成第二轮的回复, Then 从源会话在那一轮之前派生", t, func() {
		sess := branchSession("")
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-new"}
		m := branchRegenerateEnv(t, sess, branchRegenerateMsgs(), runner, 3)
		m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "cc-branch-new").Return(nil).Times(1)

		resp, err := m.svc.Regenerate(m.ctx, &chat_svc.RegenerateRequest{SessionID: 100, MessageID: 4})
		require.NoError(t, err)
		req := awaitRunRequest(t, runner)
		chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

		assert.Equal(t, "second", req.UserText)
		assert.Equal(t, "cc-source", req.ProviderSessionID, "分支还没有自己的 CLI 会话,只能从源会话派生")
		assert.Equal(t, "anchor-2", req.ForkAnchor, "派生点是被重新生成那一轮之前,不是分叉点")
		assert.True(t, req.ForkSession, "源会话一行都不许改")
		assert.Equal(t, "cc-branch-new", sess.ProviderSessionID, "派生成功即认领")
		assert.False(t, sess.HasPendingFork())
	})
}

// TestRegenerate_PendingBranchFirstTurnStartsFresh 钉住同一窗口里重新生成**第一轮**:与普通
// 会话一样从头开一个新 CLI 会话(没有任何源内容需要带过去),并在截断转录的同一个事务里清掉
// 待派生 —— 否则下一条消息又会从分叉点派生,把被重新生成掉的内容带回来。
func TestRegenerate_PendingBranchFirstTurnStartsFresh(t *testing.T) {
	convey.Convey("Given 分支还没发过消息, When 重新生成第一轮的回复, Then 开新会话并清掉待派生", t, func() {
		sess := branchSession("")
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-fresh"}
		m := branchRegenerateEnv(t, sess, branchRegenerateMsgs(), runner, 1)
		m.session.EXPECT().CompleteFork(gomock.Any(), int64(100), "").Return(nil).Times(1)

		resp, err := m.svc.Regenerate(m.ctx, &chat_svc.RegenerateRequest{SessionID: 100, MessageID: 2})
		require.NoError(t, err)
		req := awaitRunRequest(t, runner)
		chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

		assert.Equal(t, "first", req.UserText)
		assert.Empty(t, req.ProviderSessionID, "第一轮重新生成 = 全新 CLI 会话")
		assert.False(t, req.ForkSession, "没有源内容可派生")
		assert.Empty(t, req.ForkAnchor)
		assert.False(t, sess.HasPendingFork(), "待派生已清:下一条消息续在这个新会话上")
		assert.Equal(t, "cc-fresh", sess.ProviderSessionID)
	})
}

// TestRegenerate_PendingBranchBranchOnlyTurnDerivesFromTheForkPoint 钉住「分支首轮失败后重新
// 生成那一条失败的回复」:那一轮只在分支里存在、源 CLI 会话里从来没有它,派生点就是分叉点
// 本身(与分支发第一条消息时同一个位置),待派生列原样保留 —— 下一轮仍从源会话派。
func TestRegenerate_PendingBranchBranchOnlyTurnDerivesFromTheForkPoint(t *testing.T) {
	convey.Convey("Given 分支首轮没跑成, When 重新生成那条失败的回复, Then 从分叉点派生并保留待派生", t, func() {
		sess := branchSession("fork-point-anchor")
		msgs := append(branchRegenerateMsgs(),
			&chat_entity.Message{ID: 5, SessionID: 100, Role: "user", Seq: 5, BlocksJSON: encodeText("third"), Createtime: 11_000},
			&chat_entity.Message{ID: 6, SessionID: 100, Role: "assistant", Seq: 6, Createtime: 12_000, ErrorText: "derive failed"},
		)
		runner := &branchForkRunner{requests: make(chan agentruntime.RunRequest, 1), newID: "cc-branch-derived", stopErr: errors.New("derive failed")}
		m := branchRegenerateEnv(t, sess, msgs, runner, 5)
		// 原对话已删:待派生的位置只剩分叉那一刻记下的那一份。
		m.session.EXPECT().Find(gomock.Any(), int64(90)).Return(nil, nil).AnyTimes()

		resp, err := m.svc.Regenerate(m.ctx, &chat_svc.RegenerateRequest{SessionID: 100, MessageID: 6})
		require.NoError(t, err)
		req := awaitRunRequest(t, runner)
		chat_svc.WaitForStreamForTest(m.svc, resp.AssistantMessageID)

		assert.Equal(t, "third", req.UserText)
		assert.Equal(t, "cc-source", req.ProviderSessionID, "仍从源会话派生")
		assert.True(t, req.ForkSession, "源会话一行都不许改")
		assert.Equal(t, "fork-point-anchor", req.ForkAnchor, "派生点是分叉点,不是这一轮之前")
		assert.True(t, sess.HasPendingFork(), "待派生保留:这一轮又没派成,下一轮再派")
	})
}
