package chat_svc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo/mock_agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo/mock_session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
)

// 桌面重启后,承载 agrctl 的进程已随上一个桌面进程死掉:本机父会话里仍是 running/waiting
// 的 agrctl 卡永远等不到收尾(spec「卡片状态不说谎」「取消」「重载」)。启动清理把它们
// 收成已取消,走与运行期同一条写入分工(handlers.ApplyAgrctlInfo),单运行快照跟着翻。

// settleCutoff 是这些用例里的「启动时刻」;孤儿卡的宿主消息都建于它之前。
var settleCutoff = time.UnixMilli(1_000_000)

// hostedAt 让仓储交回 toolCallID 所在宿主消息,建于 createtime(毫秒)。
func hostedAt(repo *mock_transcript_repo.MockMessageRepo, sessionID int64, toolCallID string, createtime int64) {
	repo.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), sessionID, toolCallID).
		Return(&transcript_entity.Message{Createtime: createtime}, nil).AnyTimes()
}

func agrctlCard(kind, status string) *blocks.SubagentStateBlock {
	return &blocks.SubagentStateBlock{
		ParentToolCallID: "tu1",
		Kind:             kind,
		Status:           status,
		Origin:           agentruntime.SubagentOriginAgrctl,
		Mode:             "single",
		Runs:             []agentruntime.SubagentRun{{ID: "r1", Agent: "reviewer", Status: status}},
	}
}

// settleWith 让仓储交回 cards 指定的卡,并把 PatchSubagentState 的 mutate 作用在 stored 上。
func settleWith(t *testing.T, stored *blocks.SubagentStateBlock) (int, int, error) {
	ctrl := gomock.NewController(t)
	repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
	prev := transcript_repo.Message()
	transcript_repo.RegisterMessage(repo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })

	patched := 0
	hostedAt(repo, 7, "tu1", 999_000)
	repo.EXPECT().ListOpenAgrctlCards(gomock.Any()).
		Return([]transcript_repo.OpenAgrctlCard{{SessionID: 7, ToolCallID: "tu1"}}, nil)
	repo.EXPECT().PatchSubagentState(gomock.Any(), int64(7), "tu1", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, _ string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
			if mutate(stored) {
				patched++
			}
			return true, nil
		}).AnyTimes()
	n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
	return n, patched, err
}

func TestSettleOrphanedAgrctlCards(t *testing.T) {
	Convey("given an agrctl card left running in a local parent by a dead desktop", t, func() {
		for _, kind := range []string{"local_bash", "agrctl_send"} {
			for _, status := range []string{"running", "waiting"} {
				Convey("when the card is a "+kind+" card in "+status+", then it is settled canceled including runs[0]", func() {
					card := agrctlCard(kind, status)
					n, patched, err := settleWith(t, card)
					So(err, ShouldBeNil)
					So(n, ShouldEqual, 1)
					So(patched, ShouldEqual, 1)
					So(card.Status, ShouldEqual, "canceled")
					So(card.Runs, ShouldHaveLength, 1)
					So(card.Runs[0].Status, ShouldEqual, "canceled")
				})
			}
		}

		Convey("when the card already completed, then it is untouched", func() {
			card := agrctlCard("local_bash", "completed")
			_, patched, err := settleWith(t, card)
			So(err, ShouldBeNil)
			So(patched, ShouldEqual, 0)
			So(card.Status, ShouldEqual, "completed")
			So(card.Runs[0].Status, ShouldEqual, "completed")
		})

		Convey("when the card is a native background card (no agrctl origin), then it is untouched", func() {
			card := agrctlCard("local_bash", "running")
			card.Origin = ""
			_, patched, err := settleWith(t, card)
			So(err, ShouldBeNil)
			So(patched, ShouldEqual, 0)
			So(card.Status, ShouldEqual, "running")
		})
	})
}

func TestSettleOrphanedAgrctlCards_NoOpenCardsPatchesNothing(t *testing.T) {
	Convey("given the repo reports no open agrctl cards in local parents (remote parents are filtered out by the query)", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
		prev := transcript_repo.Message()
		transcript_repo.RegisterMessage(repo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
		repo.EXPECT().ListOpenAgrctlCards(gomock.Any()).Return(nil, nil)

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 0)
	})
}

func TestSettleOrphanedAgrctlCards_ErrorsDoNotStopTheSweep(t *testing.T) {
	Convey("given one card's patch fails and another succeeds", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
		prev := transcript_repo.Message()
		transcript_repo.RegisterMessage(repo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
		repo.EXPECT().ListOpenAgrctlCards(gomock.Any()).Return([]transcript_repo.OpenAgrctlCard{
			{SessionID: 1, ToolCallID: "a"}, {SessionID: 2, ToolCallID: "b"},
		}, nil)
		hostedAt(repo, 1, "a", 1)
		hostedAt(repo, 2, "b", 1)
		repo.EXPECT().PatchSubagentState(gomock.Any(), int64(1), "a", gomock.Any()).Return(false, errors.New("db busy"))
		repo.EXPECT().PatchSubagentState(gomock.Any(), int64(2), "b", gomock.Any()).
			DoAndReturn(func(_ context.Context, _ int64, _ string, m func(*blocks.SubagentStateBlock) bool) (bool, error) {
				return m(agrctlCard("local_bash", "running")), nil
			})

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 1)
	})
}

func TestSettleOrphanedAgrctlCards_ListFailureIsReturned(t *testing.T) {
	Convey("given listing fails", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
		prev := transcript_repo.Message()
		transcript_repo.RegisterMessage(repo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
		repo.EXPECT().ListOpenAgrctlCards(gomock.Any()).Return(nil, errors.New("boom"))

		_, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldNotBeNil)
	})
}

func TestSettleOrphanedAgrctlCards_SkipsCardsCreatedAfterCutoff(t *testing.T) {
	Convey("given a settle that runs in the background after the chat service is live", t, func() {
		ctrl := gomock.NewController(t)
		repo := mock_transcript_repo.NewMockMessageRepo(ctrl)
		prev := transcript_repo.Message()
		transcript_repo.RegisterMessage(repo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prev) })
		repo.EXPECT().ListOpenAgrctlCards(gomock.Any()).Return([]transcript_repo.OpenAgrctlCard{
			{SessionID: 1, ToolCallID: "old"}, {SessionID: 2, ToolCallID: "live"},
		}, nil)
		hostedAt(repo, 1, "old", 999_999)
		hostedAt(repo, 2, "live", 1_000_000)
		// 只有启动前的孤儿卡会被改写;启动之后新开的卡属于本进程里活着的运行。
		repo.EXPECT().PatchSubagentState(gomock.Any(), int64(1), "old", gomock.Any()).
			DoAndReturn(func(_ context.Context, _ int64, _ string, m func(*blocks.SubagentStateBlock) bool) (bool, error) {
				return m(agrctlCard("local_bash", "running")), nil
			})

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 1)
	})
}

// ── 异步卡重启后跟着子会话(spec 2026-12-04 决策 7、「重启与重载」)───────────────

const resumeChildID = int64(99)

// resumeFix 是异步卡重启收尾的夹具:仓储替身 + 已注册为生产 Chat() 的服务实例。
type resumeFix struct {
	message  *mock_transcript_repo.MockMessageRepo
	session  *mock_chat_repo.MockSessionRepo
	dispatch *mock_session_dispatch_repo.MockSessionDispatchRepo
	svc      *chatSvc

	// dispatched 是子会话的派发记录(派发行建于 send 起轮之前,重启后卡片的耗时从它算起)。
	mu         sync.Mutex
	dispatched []*session_dispatch_entity.SessionDispatch
}

func setupResume(t *testing.T) *resumeFix {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &resumeFix{
		message:  mock_transcript_repo.NewMockMessageRepo(ctrl),
		session:  mock_chat_repo.NewMockSessionRepo(ctrl),
		dispatch: mock_session_dispatch_repo.NewMockSessionDispatchRepo(ctrl),
		svc:      NewChat(NoopEmitter{}).(*chatSvc),
	}
	f.dispatch.EXPECT().ListByDispatched(gomock.Any(), resumeChildID).DoAndReturn(
		func(context.Context, int64) ([]*session_dispatch_entity.SessionDispatch, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.dispatched, nil
		}).AnyTimes()
	prevMessage, prevSession, prevDispatch, prevChat := transcript_repo.Message(), chat_repo.Session(), session_dispatch_repo.SessionDispatch(), Chat()
	transcript_repo.RegisterMessage(f.message)
	chat_repo.RegisterSession(f.session)
	session_dispatch_repo.RegisterSessionDispatch(f.dispatch)
	RegisterChat(f.svc)
	t.Cleanup(func() {
		transcript_repo.RegisterMessage(prevMessage)
		chat_repo.RegisterSession(prevSession)
		session_dispatch_repo.RegisterSessionDispatch(prevDispatch)
		RegisterChat(prevChat)
	})
	return f
}

// lockedCard 是库里的那张卡:启动收尾与后台跟进都会改写它,用例只通过锁读。
type lockedCard struct {
	mu   sync.Mutex
	card blocks.SubagentStateBlock
}

func (c *lockedCard) load() blocks.SubagentStateBlock {
	c.mu.Lock()
	defer c.mu.Unlock()
	cp := c.card
	cp.Runs = append([]agentruntime.SubagentRun(nil), c.card.Runs...)
	return cp
}

func (c *lockedCard) patch(_ context.Context, _ int64, _ string, mutate func(*blocks.SubagentStateBlock) bool) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.card
	next.Runs = append([]agentruntime.SubagentRun(nil), c.card.Runs...)
	if mutate(&next) {
		c.card = next
	}
	return true, nil
}

// asyncResumeCard 让仓储交回一张启动前留下的异步卡:本机父会话(remote=false)或远端父会话。
func asyncResumeCard(f *resumeFix, card *lockedCard, remote bool) {
	card.card = *agrctlCard(agentruntime.SubagentKindAgrctlAsync, "running")
	card.card.ChildSessionID = resumeChildID
	f.message.EXPECT().ListOpenAgrctlCards(gomock.Any()).DoAndReturn(
		func(context.Context) ([]transcript_repo.OpenAgrctlCard, error) {
			return []transcript_repo.OpenAgrctlCard{{
				SessionID: 7, ToolCallID: "tu1", Kind: agentruntime.SubagentKindAgrctlAsync,
				ChildSessionID: resumeChildID, Remote: remote, ToolUses: card.load().ToolUses,
			}}, nil
		})
	f.message.EXPECT().FindAssistantBySubagentToolCallID(gomock.Any(), int64(7), "tu1").
		Return(&transcript_entity.Message{ID: 700, Createtime: 999_000}, nil).AnyTimes()
	f.message.EXPECT().PatchSubagentState(gomock.Any(), int64(7), "tu1", gomock.Any()).
		DoAndReturn(card.patch).AnyTimes()
}

// childRow 让子会话行报出给定状态(status 为函数时每次读都现取,用例据此推进子轮)。
func childRow(f *resumeFix, status func() string) {
	f.session.EXPECT().Find(gomock.Any(), resumeChildID).DoAndReturn(
		func(context.Context, int64) (*chat_entity.Session, error) {
			s := status()
			if s == "deleted" {
				return nil, nil
			}
			return &chat_entity.Session{ID: resumeChildID, AgentID: 8, AgentStatus: s, ExecDeviceID: 3, ExecDeviceFingerprint: "sha256:box"}, nil
		}).AnyTimes()
}

func childLastMessage(f *resumeFix, msg *transcript_entity.Message) {
	f.message.EXPECT().LatestAssistant(gomock.Any(), resumeChildID).Return(msg, nil).AnyTimes()
	if msg != nil {
		f.message.EXPECT().Find(gomock.Any(), msg.ID).Return(msg, nil).AnyTimes()
	}
}

func fixedStatus(s string) func() string { return func() string { return s } }

// withResumePoll 缩短跟进间隔;生产默认一秒一轮。
func withResumePoll(t *testing.T) {
	t.Helper()
	prev := ctlSendResumePollInterval
	ctlSendResumePollInterval = time.Millisecond
	t.Cleanup(func() { ctlSendResumePollInterval = prev })
}

func withResumePort(t *testing.T, port ctlSendRemotePort) {
	t.Helper()
	prev := ctlSendResumePort
	ctlSendResumePort = func(*chatSvc) ctlSendRemotePort { return port }
	t.Cleanup(func() { ctlSendResumePort = prev })
}

func TestSettleOrphanedAgrctlCards_GivenAsyncCard_WhenTheChildTurnAlreadyEnded_ThenSettlesFromTheChildRow(t *testing.T) {
	withResumePoll(t)
	Convey("given a local parent's async card left running and a child whose turn already ended", t, func() {
		cases := []struct {
			name   string
			status string
			last   *transcript_entity.Message
			want   string
			text   string
		}{
			{"child idle → completed with the child's final text", "idle",
				&transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"LGTM"}}]`}, "completed", "LGTM"},
			{"child error → failed with the session's last error", "error",
				&transcript_entity.Message{ID: 991, ErrorText: "rate limited"}, "failed", "rate limited"},
			{"child error without a message → failed with a short reason", "error", nil, "failed", "the session ended with an error"},
		}
		for _, tc := range cases {
			Convey("when "+tc.name+", then the card is settled and not followed", func() {
				f := setupResume(t)
				card := &lockedCard{}
				asyncResumeCard(f, card, false)
				childRow(f, fixedStatus(tc.status))
				childLastMessage(f, tc.last)

				n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
				So(err, ShouldBeNil)
				So(n, ShouldEqual, 1)
				got := card.load()
				So(got.Status, ShouldEqual, tc.want)
				So(got.FinalText, ShouldEqual, tc.text)
				So(got.Runs, ShouldHaveLength, 1)
				So(got.Runs[0].Status, ShouldEqual, tc.want)
			})
		}
	})
}

func TestSettleOrphanedAgrctlCards_GivenAsyncCard_WhenTheChildSessionIsGone_ThenSettlesCanceled(t *testing.T) {
	withResumePoll(t)
	Convey("given a child session that was deleted while the desktop was away", t, func() {
		f := setupResume(t)
		card := &lockedCard{}
		asyncResumeCard(f, card, false)
		childRow(f, fixedStatus("deleted"))

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 1)
		got := card.load()
		So(got.Status, ShouldEqual, "canceled")
		So(got.Runs[0].Status, ShouldEqual, "canceled")
	})
}

func TestSettleOrphanedAgrctlCards_GivenAsyncCard_WhenTheChildIsStillRunning_ThenFollowsItUntilItEnds(t *testing.T) {
	withResumePoll(t)
	for _, start := range []string{"running", "waiting"} {
		Convey("given a remote-executed child still "+start+" when the desktop restarts", t, func() {
			f := setupResume(t)
			card := &lockedCard{}
			asyncResumeCard(f, card, false)
			card.card.Status = start
			card.card.Runs[0].Status = start
			var status atomic.Value
			status.Store(start)
			childRow(f, func() string { return status.Load().(string) })
			childLastMessage(f, &transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"done"}}]`})

			n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
			So(err, ShouldBeNil)
			So(n, ShouldEqual, 0)
			So(card.load().Status, ShouldEqual, start)

			Convey("when the child turn ends, then the card is settled from its final session row", func() {
				status.Store("idle")
				So(eventually(func() bool { return card.load().Status == "completed" }), ShouldBeTrue)
				So(card.load().FinalText, ShouldEqual, "done")
			})
		})
	}
}

// resumeInjector 记下注入批次;第一次失败由用例确认之后再放行,用来钉住重试路径。
type resumeInjector struct {
	mu       sync.Mutex
	down     bool
	batches  [][]agentruntime.Event
	attempts chan struct{}
}

func newResumeInjector() *resumeInjector {
	return &resumeInjector{down: true, attempts: make(chan struct{}, 1)}
}

func (f *resumeInjector) InjectSubagentEvents(_ context.Context, _ int64, _ string, events []agentruntime.Event) error {
	select {
	case f.attempts <- struct{}{}:
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("daemon disconnected")
	}
	f.batches = append(f.batches, append([]agentruntime.Event(nil), events...))
	return nil
}

func (f *resumeInjector) setDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

func (f *resumeInjector) done() []agentruntime.SubagentDone {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agentruntime.SubagentDone, 0, len(f.batches))
	for _, b := range f.batches {
		out = append(out, countEvents[agentruntime.SubagentDone](b)...)
	}
	return out
}

func TestSettleOrphanedAgrctlCards_GivenRemoteParentAsyncCard_WhenTheChildEnds_ThenSettlesThroughTheInjector(t *testing.T) {
	withResumePoll(t)
	Convey("given the parent transcript lives on agentred and the child's turn ends while the injector is down", t, func() {
		f := setupResume(t)
		card := &lockedCard{}
		asyncResumeCard(f, card, true)
		var status atomic.Value
		status.Store("running")
		childRow(f, func() string { return status.Load().(string) })
		childLastMessage(f, &transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"LGTM"}}]`})

		logs := observeChatLogs(t)
		inj := newResumeInjector()
		withResumePort(t, ctlSendRemotePort{
			resolve: func(context.Context, int64) (ctlSubagentInjector, error) { return inj, nil },
			hold:    func(context.Context, int64) (func(), error) { return func() {}, nil },
			backoff: time.Millisecond, window: 2 * time.Second,
		})

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 0)
		So(card.load().Status, ShouldEqual, "running")
		So(card.load().Status, ShouldNotEqual, "completed")
		So(card.load().Status, ShouldNotEqual, "canceled")

		status.Store("idle")
		select {
		case <-inj.attempts:
		case <-time.After(2 * time.Second):
			t.Fatal("the injector was never called")
		}
		So(inj.done(), ShouldBeEmpty)

		Convey("when the injector is reachable again, then the completion frame including the final text is delivered by the retry", func() {
			inj.setDown(false)
			So(eventually(func() bool { return len(inj.done()) == 1 }), ShouldBeTrue)
			done := inj.done()[0]
			So(done.Info.Status, ShouldEqual, "completed")
			So(done.Info.FinalText, ShouldEqual, "LGTM")
			// 等后台重试真正退出:不把还在跑的 goroutine 留给下一个用例。
			So(retrySettled(logs), ShouldBeTrue)
		})
	})
}

func TestSettleOrphanedAgrctlCards_GivenRemoteParentAsyncCard_WhenTheChildAlreadyEnded_ThenSettlesThroughTheInjector(t *testing.T) {
	withResumePoll(t)
	Convey("given the parent transcript lives on agentred and the child's turn already ended", t, func() {
		f := setupResume(t)
		card := &lockedCard{}
		asyncResumeCard(f, card, true)
		childRow(f, fixedStatus("idle"))
		childLastMessage(f, &transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"LGTM"}}]`})

		inj := newResumeInjector()
		inj.setDown(false)
		withResumePort(t, ctlSendRemotePort{
			resolve: func(context.Context, int64) (ctlSubagentInjector, error) { return inj, nil },
			hold:    func(context.Context, int64) (func(), error) { return func() {}, nil },
			backoff: time.Millisecond, window: 2 * time.Second,
		})

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 1)
		done := inj.done()
		So(done, ShouldHaveLength, 1)
		So(done[0].Info.Status, ShouldEqual, "completed")
		So(done[0].Info.FinalText, ShouldEqual, "LGTM")
		So(card.load().Status, ShouldEqual, "running")
	})
}

// Given 重启后正在跟的一张异步卡 When 用户从卡片(或后台弹层)停掉子会话 Then 卡片收成已停止
// —— 重启后子会话这一轮没有进程内的轮次结果,会话行只会落成 idle,不能因此把它说成完成
// (spec 2026-12-04「收尾」「重启与重载」:被停显示已停止)。
func TestSettleOrphanedAgrctlCards_GivenFollowedAsyncCard_WhenTheChildIsStopped_ThenSettlesStopped(t *testing.T) {
	withResumePoll(t)
	Convey("given a remote-executed child still running when the desktop restarts", t, func() {
		f := setupResume(t)
		card := &lockedCard{}
		asyncResumeCard(f, card, false)
		var status atomic.Value
		status.Store("running")
		childRow(f, func() string { return status.Load().(string) })
		childLastMessage(f, &transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"half way"}}]`})
		// 停止走遗孤路径:这条会话解析不出 agent,没有带外轮可中断,直接把会话行翻回 idle。
		agents := mock_agent_repo.NewMockAgentRepo(gomock.NewController(t))
		agents.EXPECT().Find(gomock.Any(), int64(8)).Return(nil, nil).AnyTimes()
		prevAgents := agent_repo.Agent()
		agent_repo.RegisterAgent(agents)
		t.Cleanup(func() { agent_repo.RegisterAgent(prevAgents) })
		f.session.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, s *chat_entity.Session) error {
				status.Store(s.AgentStatus)
				return nil
			}).AnyTimes()

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 0)

		Convey("when the child is stopped, then the card settles as stopped, not completed", func() {
			resp, err := f.svc.Stop(context.Background(), &StopRequest{SessionID: resumeChildID})
			So(err, ShouldBeNil)
			So(resp.Stopped, ShouldBeTrue)
			So(eventually(func() bool { s := card.load().Status; return s != "running" && s != "waiting" }), ShouldBeTrue)
			So(card.load().Status, ShouldEqual, "canceled")
			So(card.load().Runs[0].Status, ShouldEqual, "canceled")
		})
	})
}

// Given 重启前已镜像了几步的异步卡 When 重启后子会话又走了一步并收尾 Then 步数接着重启前的数,
// 耗时从这次 send 派发算起 —— 不从重启那一刻重新计(spec 2026-12-04「收尾」成功显示
// 「N 步 · 用量 · 耗时」)。
func TestSettleOrphanedAgrctlCards_GivenFollowedAsyncCard_WhenTheChildEnds_ThenStepsAndDurationCoverTheWholeSend(t *testing.T) {
	withResumePoll(t)
	Convey("given an async card that mirrored three steps before the restart", t, func() {
		f := setupResume(t)
		card := &lockedCard{}
		asyncResumeCard(f, card, false)
		card.card.ToolUses = 3
		sentAt := time.Now().Add(-90 * time.Second)
		f.dispatched = []*session_dispatch_entity.SessionDispatch{{
			ID: 1, DispatcherSessionID: 7, DispatchedSessionID: resumeChildID,
			Method: session_dispatch_entity.MethodAgrctlSend, Createtime: sentAt.UnixMilli(),
		}}
		var status atomic.Value
		status.Store("running")
		childRow(f, func() string { return status.Load().(string) })
		childLastMessage(f, &transcript_entity.Message{ID: 991, BlocksJSON: `[{"type":"text","data":{"text":"done"}}]`})
		f.message.EXPECT().AppendSubagentChildren(gomock.Any(), int64(7), "tu1", gomock.Any(), gomock.Any()).
			Return(nil).AnyTimes()

		n, err := SettleOrphanedAgrctlCards(context.Background(), settleCutoff)
		So(err, ShouldBeNil)
		So(n, ShouldEqual, 0)

		Convey("when the child takes one more step and ends, then the card counts four steps and the whole send's duration", func() {
			f.svc.mirrorCtlSendChild(resumeChildID, "", agentruntime.ToolCall{ID: "c-4", Name: "Read"})
			So(eventually(func() bool { return card.load().ToolUses != 3 }), ShouldBeTrue)
			So(card.load().ToolUses, ShouldEqual, 4)
			status.Store("idle")
			So(eventually(func() bool { return card.load().Status == "completed" }), ShouldBeTrue)
			got := card.load()
			So(got.ToolUses, ShouldEqual, 4)
			So(got.DurationMs, ShouldBeGreaterThanOrEqualTo, 90_000)
		})
	})
}
