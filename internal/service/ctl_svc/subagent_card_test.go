package ctl_svc

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// subagent_card_test.go 钉住 serveSend 与子代理卡端口(SubagentCards)之间的契约
// (spec 2026-10-27 / 2026-12-04「Binding」):会话 token 新建子会话的 send 一律登记并绑定,
// 带不带 --wait 都绑(异步的卡片带 Async);登记先于起轮,绑定以起轮成功为准,--wait 的收尾
// 先于响应写出,异步的收尾在响应之后跟着子轮;其余情况(握手 token、--session 续写)一律
// 不碰端口并记 info 日志;send 的请求、响应、状态码与「断开即停止子会话」都与今天逐字相同。

// fakeCards 记下 serveSend 对端口的每一次调用。
type fakeCards struct {
	mu      sync.Mutex
	watched []int64
	watch   *fakeCardWatch
	// sentBeforeWatch 登记那一刻 chat.Send 是否已经被调过(必须为 false:登记先于起轮)。
	chat            *fakeChat
	sentBeforeWatch bool
	// pending 让下一次登记出来的卡片端口模拟绑定待定(shell 调用还没登记)。
	pending bool
}

func (f *fakeCards) WatchCtlSend(childSessionID int64) chat_svc.CtlSendWatch {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = append(f.watched, childSessionID)
	if f.chat != nil && f.chat.lastSend != nil {
		f.sentBeforeWatch = true
	}
	f.watch = &fakeCardWatch{settled: make(chan struct{}, 1), closedCh: make(chan struct{}, 1), pending: f.pending}
	return f.watch
}

type fakeCardWatch struct {
	// mu 守 rec:响应头由请求那条 goroutine 写下,异步 send 的收尾在后台 goroutine 上读它。
	mu       sync.Mutex
	binds    []chat_svc.CtlSendBindRequest
	finishes []chat_svc.CtlSendOutcome
	closed   bool
	// rec 在响应头写出那一刻才被挂上:Finish 时它已非 nil,说明收尾晚于响应。
	rec                 *httptest.ResponseRecorder
	finishedAfterHeader bool
	// boundAfterHeader 绑定判定时响应已经写出(必须为 false:绑定先于响应)。
	boundAfterHeader bool
	// pending 模拟绑定待定(shell 调用还没登记):Bind 交回 false,卡片仍跟到子轮收尾。
	pending bool
	// settled / closedCh 在 Finish / Close 时各发一次,异步(后台收尾)的用例据此等
	// 收尾落定,不与后台 goroutine 抢着读字段。
	settled  chan struct{}
	closedCh chan struct{}
}

func (w *fakeCardWatch) Bind(_ context.Context, req chat_svc.CtlSendBindRequest) bool {
	w.mu.Lock()
	w.binds = append(w.binds, req)
	w.boundAfterHeader = w.rec != nil
	w.mu.Unlock()
	return !w.pending
}

func (w *fakeCardWatch) Finish(_ context.Context, out chat_svc.CtlSendOutcome) {
	w.mu.Lock()
	if w.rec != nil {
		w.finishedAfterHeader = true
	}
	w.finishes = append(w.finishes, out)
	w.mu.Unlock()
	w.settled <- struct{}{}
}

func (w *fakeCardWatch) Close() {
	w.closed = true
	w.closedCh <- struct{}{}
}

// attachRecorder 在响应头写出那一刻挂上 recorder。
func (w *fakeCardWatch) attachRecorder(rec *httptest.ResponseRecorder) {
	w.mu.Lock()
	w.rec = rec
	w.mu.Unlock()
}

// observeLogs 把全局 logger 换成可观测的 core,用例结束还原。
func observeLogs(t *testing.T) *observer.ObservedLogs {
	core, logs := observer.New(zapcore.InfoLevel)
	old := logger.Default()
	logger.SetLogger(zap.New(core))
	t.Cleanup(func() { logger.SetLogger(old) })
	return logs
}

// awaitCardSettled 等异步 send 的后台收尾把卡片落定(Finish)。
func awaitCardSettled(w *fakeCardWatch) bool {
	select {
	case <-w.settled:
		return true
	case <-time.After(3 * time.Second):
		return false
	}
}

// awaitCardClosed 等后台收尾把卡片释放(Close,晚于 Finish)。
func awaitCardClosed(w *fakeCardWatch) bool {
	select {
	case <-w.closedCh:
		return true
	case <-time.After(3 * time.Second):
		return false
	}
}

func notBoundReasons(logs *observer.ObservedLogs) []string {
	entries := logs.FilterMessage("ctl_svc.serveSend: subagent card not bound").All()
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ContextMap()["reason"].(string))
	}
	return out
}

type sendRig struct {
	h      *ctlHandler
	chat   *fakeChat
	cards  *fakeCards
	signer *agenttool.TokenSigner
	turnCh chan chat_svc.TurnResult
}

func newSendRig() *sendRig {
	turnCh := make(chan chat_svc.TurnResult, 1)
	chat := &fakeChat{
		ensured:   &chat_svc.EnsureSessionResponse{SessionID: 100, Created: true},
		sendResp:  &chat_svc.SendResponse{SessionID: 100, AssistantMessageID: 200, Stream: "chat:100:200"},
		turnCh:    turnCh,
		finalText: "the answer",
	}
	cards := &fakeCards{chat: chat}
	signer := agenttool.NewTokenSigner()
	agents := &fakeAgents{
		byName: map[string]*agent_entity.Agent{"reviewer": {ID: 9, Name: "reviewer"}},
		byID:   map[int64]*agent_entity.Agent{9: {ID: 9, Name: "reviewer"}},
	}
	return &sendRig{
		h: &ctlHandler{
			token: testToken, sessions: signer, agents: agents, projects: &fakeProjects{},
			chat: chat, cards: cards, conversations: cardConversations(),
		},
		chat: chat, cards: cards, signer: signer, turnCh: turnCh,
	}
}

// cardConversations:新建的子会话是 100(空闲,最后一轮 assistant 消息 200)。
func cardConversations() *fakeConversations {
	c := conv(100, convA, chat_svc.CtlStatusIdle)
	c.LastAssistantMessageID = 200
	return newFakeConversations(c, conv(42, convB, chat_svc.CtlStatusRunning))
}

func (r *sendRig) sessionToken() string { return r.signer.MintToken(7, 42) }

// post 发一条 send,并让 Finish 能看到响应是否已写出。
func (r *sendRig) post(token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/ctl/v1/send", bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.cards.mu.Lock()
	r.cards.watch = nil
	r.cards.mu.Unlock()
	hooked := &recHook{rec: rec, cards: r.cards}
	r.h.ServeHTTP(hooked, req)
	return rec
}

// recHook 在第一次写响应前把 recorder 交给 fake watch,供 Finish 判断先后。
type recHook struct {
	rec   *httptest.ResponseRecorder
	cards *fakeCards
}

func (h *recHook) Header() http.Header { return h.rec.Header() }
func (h *recHook) Write(b []byte) (int, error) {
	return h.rec.Write(b)
}
func (h *recHook) WriteHeader(code int) {
	h.cards.mu.Lock()
	w := h.cards.watch
	h.cards.mu.Unlock()
	if w != nil {
		w.attachRecorder(h.rec)
	}
	h.rec.WriteHeader(code)
}

func TestServeSend_SubagentCard(t *testing.T) {
	Convey("serveSend 与子代理卡端口", t, func() {
		logs := observeLogs(t)

		Convey("Given 会话 token + --wait 按名字派发, When 子轮正常结束, Then 起轮前登记一次、起轮后绑定恰好一次、收尾先于响应、响应与握手 token 逐字相同", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"审一下 PR 42","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watched, ShouldResemble, []int64{100})
			So(rig.cards.sentBeforeWatch, ShouldBeFalse)
			w := rig.cards.watch
			So(w.binds, ShouldResemble, []chat_svc.CtlSendBindRequest{{
				CallerSessionID: 42, AgentName: "reviewer", Task: "审一下 PR 42",
			}})
			So(w.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
				Status: chat_svc.CtlSendCompleted, FinalText: "the answer", AssistantMessageID: 200,
			}})
			So(w.finishedAfterHeader, ShouldBeFalse)
			So(w.closed, ShouldBeTrue)

			baseline := newSendRig()
			baseline.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			want := baseline.post(testToken, `{"agent":"reviewer","text":"审一下 PR 42","wait":true}`)
			So(rec.Body.String(), ShouldEqual, want.Body.String())
		})

		Convey("Given 按 --agent-id 派发且 --isolated, Then 绑定请求带 id、解析出的名字与 isolated", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			rec := rig.post(rig.sessionToken(), `{"agentId":9,"text":"跑测试","wait":true,"isolated":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watch.binds, ShouldResemble, []chat_svc.CtlSendBindRequest{{
				CallerSessionID: 42, AgentName: "reviewer", AgentID: 9, Task: "跑测试", Isolated: true,
			}})
		})

		Convey("Given agentred 转来的 send 带着它在父转录里绑定的 shell 调用, Then 绑定请求原样带上调用 ID 与后台标记,响应不变", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			req := httptest.NewRequest(http.MethodPost, "/ctl/v1/send",
				bytes.NewReader([]byte(`{"agent":"reviewer","text":"审一下 PR 42","wait":true}`)))
			req.Header.Set("Authorization", "Bearer "+rig.sessionToken())
			req.Header.Set(HostBindToolCallHeader, "toolu_sh-1")
			req.Header.Set(HostBindBackgroundHeader, "true")
			rec := httptest.NewRecorder()
			rig.h.ServeHTTP(rec, req)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watch.binds, ShouldResemble, []chat_svc.CtlSendBindRequest{{
				CallerSessionID: 42, AgentName: "reviewer", Task: "审一下 PR 42",
				HostToolCallID: "toolu_sh-1", HostBackground: true,
			}})
		})

		Convey("Given 子轮以错误收场, Then 卡片收成失败(带原因)且先于响应,响应报 status failed 与原因", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200, Err: errors.New("boom")}
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rec.Body.String(), ShouldContainSubstring, `"status":"failed"`)
			So(rec.Body.String(), ShouldContainSubstring, `"error":"boom"`)
			w := rig.cards.watch
			So(w.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
				Status: chat_svc.CtlSendFailed, FinalText: "boom", AssistantMessageID: 200,
			}})
			So(w.finishedAfterHeader, ShouldBeFalse)
		})

		Convey("Given 子轮被中止(无错误), Then 卡片收成已取消,响应仍带最终文本", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200, Aborted: true}
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watch.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
				Status: chat_svc.CtlSendCanceled, FinalText: "the answer", AssistantMessageID: 200,
			}})
		})

		Convey("Given agrctl 在等待时断开, Then 子会话照旧被停止,卡片收成已取消,响应仍是 408", func() {
			rig := newSendRig()
			ctx, cancel := context.WithCancel(context.Background())
			req := httptest.NewRequest(http.MethodPost, "/ctl/v1/send",
				bytes.NewReader([]byte(`{"agent":"reviewer","text":"x","wait":true}`))).WithContext(ctx)
			req.Header.Set("Authorization", "Bearer "+rig.sessionToken())
			rec := httptest.NewRecorder()
			cancel()
			rig.h.ServeHTTP(rec, req)

			So(rec.Code, ShouldEqual, http.StatusRequestTimeout)
			So(rig.chat.stopped, ShouldBeTrue)
			So(rig.chat.lastStop.SessionID, ShouldEqual, 100)
			So(rig.cards.watch.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{Status: chat_svc.CtlSendCanceled}})
			So(rig.cards.watch.closed, ShouldBeTrue)
		})

		Convey("Given send 起轮失败, Then 登记被释放、从不绑定,响应仍是今天的 500", func() {
			rig := newSendRig()
			rig.chat.sendErr = errors.New("no backend")
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusInternalServerError)
			So(rec.Body.String(), ShouldContainSubstring, "start turn failed")
			So(rig.cards.watch.binds, ShouldBeEmpty)
			So(rig.cards.watch.finishes, ShouldBeEmpty)
			So(rig.cards.watch.closed, ShouldBeTrue)
		})

		Convey("Given 目标 agent 不存在, Then 不登记不绑定,响应仍是 404", func() {
			rig := newSendRig()
			rec := rig.post(rig.sessionToken(), `{"agent":"ghost","text":"x","wait":true}`)
			So(rec.Code, ShouldEqual, http.StatusNotFound)
			So(rig.cards.watched, ShouldBeEmpty)
		})

		Convey("Given 握手 token + --wait, Then 不碰端口,记 info 日志 handshake_token,响应照旧", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			rec := rig.post(testToken, `{"agent":"reviewer","text":"x","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watched, ShouldBeEmpty)
			So(notBoundReasons(logs), ShouldResemble, []string{"handshake_token"})
		})

		Convey("Given 会话 token 的异步 send(无 --wait)按名字派发, When 子轮正常结束, Then 绑定先于响应写出并带 Async、子轮收尾后卡片才收尾一次、响应与不升级卡片时逐字相同", func() {
			rig := newSendRig()
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"审一下 PR 42"}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watched, ShouldResemble, []int64{100})
			So(rig.cards.sentBeforeWatch, ShouldBeFalse)
			w := rig.cards.watch
			So(w.binds, ShouldResemble, []chat_svc.CtlSendBindRequest{{
				CallerSessionID: 42, AgentName: "reviewer", Task: "审一下 PR 42", Async: true,
			}})
			So(w.boundAfterHeader, ShouldBeFalse) // 绑定判定先于响应写出
			So(w.finishes, ShouldBeEmpty)         // 响应不等子轮收尾
			So(notBoundReasons(logs), ShouldBeEmpty)

			baseline := newSendRig()
			baseline.h.cards = nil // 不升级卡片时的那一份响应
			want := baseline.post(baseline.sessionToken(), `{"agent":"reviewer","text":"审一下 PR 42"}`)
			So(rec.Body.String(), ShouldEqual, want.Body.String())

			Convey("When 子轮正常结束, Then 卡片收成完成态并带最终文本,收尾晚于响应", func() {
				rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
				So(awaitCardSettled(w), ShouldBeTrue)
				So(w.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
					Status: chat_svc.CtlSendCompleted, FinalText: "the answer", AssistantMessageID: 200,
				}})
				So(w.finishedAfterHeader, ShouldBeTrue)
				So(awaitCardClosed(w), ShouldBeTrue)
				So(w.closed, ShouldBeTrue)
			})
		})

		Convey("Given 异步 send 的子轮以错误收场, Then 卡片在响应之后收成失败并带原因", func() {
			rig := newSendRig()
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x"}`)
			So(rec.Code, ShouldEqual, http.StatusOK)
			w := rig.cards.watch

			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200, Err: errors.New("boom")}
			So(awaitCardSettled(w), ShouldBeTrue)
			So(w.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
				Status: chat_svc.CtlSendFailed, FinalText: "boom", AssistantMessageID: 200,
			}})
			So(w.finishedAfterHeader, ShouldBeTrue)
		})

		Convey("Given 异步 send 的子轮被中止, Then 卡片在响应之后收成已停止", func() {
			rig := newSendRig()
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x"}`)
			So(rec.Code, ShouldEqual, http.StatusOK)
			w := rig.cards.watch

			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200, Aborted: true}
			So(awaitCardSettled(w), ShouldBeTrue)
			So(w.finishes, ShouldResemble, []chat_svc.CtlSendOutcome{{
				Status: chat_svc.CtlSendCanceled, FinalText: "the answer", AssistantMessageID: 200,
			}})
		})

		Convey("Given 异步 send 的 shell 调用还没登记进父轮(绑定待定), Then 响应照常立即写出,卡片仍跟到子轮收尾", func() {
			rig := newSendRig()
			rig.cards.pending = true
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x"}`)
			So(rec.Code, ShouldEqual, http.StatusOK)
			w := rig.cards.watch
			So(w.binds, ShouldHaveLength, 1)
			So(w.boundAfterHeader, ShouldBeFalse)
			So(w.closed, ShouldBeFalse) // 绑定待定时卡片不能被释放

			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			So(awaitCardSettled(w), ShouldBeTrue)
			So(w.finishes, ShouldHaveLength, 1)
		})

		Convey("Given 会话 token 的异步 send 续写既有会话(--session), Then 不碰端口,记 info 日志 existing_session", func() {
			rig := newSendRig()
			rec := rig.post(rig.sessionToken(), `{"conversationId":"`+convA+`","text":"x"}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rec.Body.String(), ShouldContainSubstring, `"done":false`)
			So(rig.cards.watched, ShouldBeEmpty)
			So(notBoundReasons(logs), ShouldResemble, []string{"existing_session"})
		})

		Convey("Given 握手 token 的异步 send, Then 不碰端口,记 info 日志 handshake_token,响应照旧", func() {
			rig := newSendRig()
			rec := rig.post(testToken, `{"agent":"reviewer","text":"x"}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rec.Body.String(), ShouldContainSubstring, `"done":false`)
			So(rig.cards.watched, ShouldBeEmpty)
			So(notBoundReasons(logs), ShouldResemble, []string{"handshake_token"})
		})

		Convey("Given 会话 token + --wait 但续写既有会话, Then 不碰端口,记 info 日志 existing_session", func() {
			rig := newSendRig()
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			rec := rig.post(rig.sessionToken(), `{"conversationId":"`+convA+`","text":"x","wait":true}`)

			So(rec.Code, ShouldEqual, http.StatusOK)
			So(rig.cards.watched, ShouldBeEmpty)
			So(notBoundReasons(logs), ShouldResemble, []string{"existing_session"})
		})

		Convey("Given 端口未接线, Then send 照旧完成", func() {
			rig := newSendRig()
			rig.h.cards = nil
			rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
			rec := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"x","wait":true}`)
			So(rec.Code, ShouldEqual, http.StatusOK)
		})
	})
}

// 异步 send 的卡片与派发行由同一个后台收尾:派发行只落一次终态(不跑两遍收尾)。
func TestServeSend_NoWaitFinishesCardAndDispatchExactlyOnce(t *testing.T) {
	Convey("Given 会话 token 的异步 send 同时登记了派发关系, When 子轮收尾, Then 派发行与卡片各收尾一次", t, func() {
		rig, rec := newDispatchSendRig(t)
		done := make(chan struct{}, 1)
		rec.EXPECT().Begin(gomock.Any(), gomock.Any()).Return(dispatchID)
		rec.EXPECT().Started(gomock.Any(), dispatchID)
		rec.EXPECT().Finish(gomock.Any(), dispatchID, chat_svc.DispatchOutcome{
			Status: chat_svc.CtlSendCompleted, ReplyMessageID: 200,
		}).Do(finishSignal(done)) // 默认 Times(1):再收尾一次就是意外调用

		resp := rig.post(rig.sessionToken(), `{"agent":"reviewer","text":"写文档"}`)
		So(resp.Code, ShouldEqual, http.StatusOK)
		w := rig.cards.watch
		So(w.binds, ShouldHaveLength, 1)
		So(w.binds[0].Async, ShouldBeTrue)

		rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}
		awaitDone(t, done)
		So(awaitCardSettled(w), ShouldBeTrue)
		So(w.finishes, ShouldHaveLength, 1)
	})
}

// 回归:ControlHandler 每次请求现读端口,后接线的 RegisterSubagentCards 必须生效。
func TestControlHandler_SeesSubagentCardsRegisteredAfterMount(t *testing.T) {
	Convey("Given handler 先挂上、端口后接线, When 会话 token 发 send --wait, Then 用的是后接线的端口", t, func() {
		svc := newCtlSvc()
		svc.token = testToken
		mounted := svc.ControlHandler()
		rig := newSendRig()
		svc.RegisterDeps(rig.h.agents, &fakeProjects{}, rig.chat)
		svc.RegisterSubagentCards(rig.cards)
		svc.RegisterConversations(rig.h.conversations)
		rig.turnCh <- chat_svc.TurnResult{SessionID: 100, AssistantMessageID: 200}

		rec := do(t, mounted, http.MethodPost, "/ctl/v1/send", svc.SessionToken(7, 42),
			`{"agent":"reviewer","text":"x","wait":true}`)
		So(rec.Code, ShouldEqual, http.StatusOK)
		So(rig.cards.watched, ShouldResemble, []int64{100})
	})
}
