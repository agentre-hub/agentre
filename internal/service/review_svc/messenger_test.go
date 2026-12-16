package review_svc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo/mock_chat_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo/mock_engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/review_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type fakeChatSvc struct {
	chat_svc.ChatSvc
	sendFn         func(ctx context.Context, req *chat_svc.SendRequest) (*chat_svc.SendResponse, error)
	enqueueFn      func(ctx context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error)
	cancelQueuedFn func(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error)
	stopFn         func(ctx context.Context, req *chat_svc.StopRequest) (*chat_svc.StopResponse, error)
	subscribeFn    func(sessionID int64) (<-chan chat_svc.ChatStreamEvent, func())
}

func (f *fakeChatSvc) Send(ctx context.Context, req *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
	return f.sendFn(ctx, req)
}
func (f *fakeChatSvc) Enqueue(ctx context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
	return f.enqueueFn(ctx, req)
}
func (f *fakeChatSvc) CancelQueued(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error) {
	return f.cancelQueuedFn(ctx, req)
}
func (f *fakeChatSvc) Stop(ctx context.Context, req *chat_svc.StopRequest) (*chat_svc.StopResponse, error) {
	return f.stopFn(ctx, req)
}
func (f *fakeChatSvc) SubscribeSessionEvents(sessionID int64) (<-chan chat_svc.ChatStreamEvent, func()) {
	if f.subscribeFn != nil {
		return f.subscribeFn(sessionID)
	}
	ch := make(chan chat_svc.ChatStreamEvent)
	close(ch)
	return ch, func() {}
}

func TestChatMessenger_DeliveryFallbacks_CancelQueued_And_CanRunAgrctl(t *testing.T) {
	Convey("Given NewChatMessenger 基于 chat_svc 的投递、排队回退与能力判定", t, func() {
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)
		mockEng := mock_engine_profile_repo.NewMockEngineProfileRepo(ctrl)

		prevSess := chat_repo.Session()
		prevEng := engine_profile_repo.EngineProfile()
		chat_repo.RegisterSession(mockSess)
		engine_profile_repo.RegisterEngineProfile(mockEng)
		t.Cleanup(func() {
			chat_repo.RegisterSession(prevSess)
			engine_profile_repo.RegisterEngineProfile(prevEng)
		})

		fakeChat := &fakeChatSvc{}
		m := review_svc.NewChatMessenger(fakeChat)

		Convey("When 会话忙（ChatSendInFlight）时，Then 回退到 Enqueue 返回 queued 与 queueID", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2, Title: "T",
			}, nil)
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSendInFlight)
			}
			fakeChat.enqueueFn = func(_ context.Context, req *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				So(req.SessionID, ShouldEqual, int64(10))
				So(req.Text, ShouldEqual, "请改")
				return &chat_svc.EnqueueResponse{QueuedID: "q-9"}, nil
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateQueued)
			So(res.QueueID, ShouldEqual, "q-9")
			So(res.Text, ShouldEqual, "请改")
		})

		Convey("When Send 报忙但 Enqueue 报无活跃轮（刚结束），Then 有界重试 Send 并成功发出", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2,
			}, nil)
			sendCalls := 0
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				sendCalls++
				if sendCalls == 1 {
					return nil, i18n.NewError(ctx, code.ChatSendInFlight)
				}
				return &chat_svc.SendResponse{SessionID: 10}, nil
			}
			fakeChat.enqueueFn = func(ctx context.Context, _ *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSteerNoActive)
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(sendCalls, ShouldEqual, 2)
		})

		Convey("When Send 持续忙且 Enqueue 持续报无活跃轮时，Then 到达重试上界后失败不死循环", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-1", AgentID: 2,
			}, nil)
			sendCalls := 0
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				sendCalls++
				return nil, i18n.NewError(ctx, code.ChatSendInFlight)
			}
			fakeChat.enqueueFn = func(ctx context.Context, _ *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSteerNoActive)
			}

			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-1"}, "请改", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateFailed)
			So(sendCalls, ShouldEqual, 3)
		})

		Convey("When CancelQueued 返回 ChatCancelNotFound 时，Then 映射为 ReviewCommentAlreadyTaken", func() {
			mockSess.EXPECT().FindByConversationID(ctx, "conv-1").Return(&chat_entity.Session{ID: 10, ConversationID: "conv-1"}, nil)
			fakeChat.cancelQueuedFn = func(ctx context.Context, req *chat_svc.CancelQueuedRequest) (*chat_svc.CancelQueuedResponse, error) {
				So(req.SessionID, ShouldEqual, int64(10))
				So(req.QueuedID, ShouldEqual, "q-1")
				return nil, i18n.NewError(ctx, code.ChatCancelNotFound)
			}

			err := m.CancelQueued(ctx, "conv-1", "q-1")
			So(errCodeOf(err), ShouldEqual, code.ReviewCommentAlreadyTaken)
		})

		Convey("When 检查 CanRunAgrctl：Codex read-only 与 builtin 拒绝，workspace-write 放行", func() {
			mockSess.EXPECT().Find(ctx, int64(1)).Return(&chat_entity.Session{ID: 1, EngineProfileID: 100}, nil)
			mockEng.EXPECT().Find(ctx, int64(100)).Return(&engine_profile_entity.EngineProfile{
				ID: 100, Type: string(engine_profile_entity.TypeCodex), Sandbox: "read-only",
			}, nil)
			ok, _, err := m.CanRunAgrctl(ctx, 1)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)

			mockSess.EXPECT().Find(ctx, int64(2)).Return(&chat_entity.Session{ID: 2, EngineProfileID: 101}, nil)
			mockEng.EXPECT().Find(ctx, int64(101)).Return(&engine_profile_entity.EngineProfile{
				ID: 101, Type: string(engine_profile_entity.TypeCodex), Sandbox: "workspace-write",
			}, nil)
			ok, _, err = m.CanRunAgrctl(ctx, 2)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)

			mockSess.EXPECT().Find(ctx, int64(3)).Return(&chat_entity.Session{ID: 3, EngineProfileID: 102}, nil)
			mockEng.EXPECT().Find(ctx, int64(102)).Return(&engine_profile_entity.EngineProfile{
				ID: 102, Type: string(engine_profile_entity.TypeBuiltin),
			}, nil)
			ok, _, err = m.CanRunAgrctl(ctx, 3)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)
		})

		Convey("When 本机桌面会话投递（直发、排队与新开会话）且 ExecDeviceFingerprint 为空时，Then 回填本机设备指纹", func() {
			mockRD := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
			prevRD := remote_device_svc.Default()
			remote_device_svc.SetDefault(mockRD)
			t.Cleanup(func() { remote_device_svc.SetDefault(prevRD) })
			mockRD.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:desktop-self"), nil).AnyTimes()

			// 已有本机会话直发
			mockSess.EXPECT().FindByConversationID(ctx, "conv-local").Return(&chat_entity.Session{
				ID: 11, ConversationID: "conv-local", AgentID: 2, Title: "Local",
			}, nil)
			fakeChat.sendFn = func(_ context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				return &chat_svc.SendResponse{SessionID: 11}, nil
			}
			sent := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-local"}, "请改", nil)
			So(sent.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(sent.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:desktop-self"))

			// 已有本机会话排队
			mockSess.EXPECT().FindByConversationID(ctx, "conv-local-busy").Return(&chat_entity.Session{
				ID: 12, ConversationID: "conv-local-busy", AgentID: 2, Title: "LocalBusy",
			}, nil)
			fakeChat.sendFn = func(ctx context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				return nil, i18n.NewError(ctx, code.ChatSendInFlight)
			}
			fakeChat.enqueueFn = func(_ context.Context, _ *chat_svc.EnqueueRequest) (*chat_svc.EnqueueResponse, error) {
				return &chat_svc.EnqueueResponse{QueuedID: "q-12"}, nil
			}
			queued := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-local-busy"}, "请改", nil)
			So(queued.State, ShouldEqual, review_svc.DeliveryStateQueued)
			So(queued.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:desktop-self"))

			// 新开本机会话
			fakeChat.sendFn = func(_ context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				return &chat_svc.SendResponse{SessionID: 13}, nil
			}
			mockSess.EXPECT().Find(ctx, int64(13)).Return(&chat_entity.Session{
				ID: 13, ConversationID: "conv-new-13", AgentID: 2, Title: "NewLocal",
			}, nil)
			fresh := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleReviewer, AgentID: 2, ProjectID: 3}, "请审阅", nil)
			So(fresh.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(fresh.DeviceFingerprint, ShouldEqual, devicefp.Carrier("sha256:desktop-self"))
		})
	})
}

func TestChatMessenger_WatchesSessionStatusAndEmitsReviewLive(t *testing.T) {
	Convey("Given chatMessenger 投递审阅工作给会话", t, func() {
		ctx := context.Background()
		ctrl := gomock.NewController(t)
		mockSess := mock_chat_repo.NewMockSessionRepo(ctrl)

		prevSess := chat_repo.Session()
		chat_repo.RegisterSession(mockSess)
		t.Cleanup(func() { chat_repo.RegisterSession(prevSess) })

		notifyCh := make(chan []string, 16)
		review_svc.SetLiveEmitter(func() {
			notifyCh <- []string{review_svc.LiveChangedEvent}
		})
		t.Cleanup(func() { review_svc.SetLiveEmitter(nil) })
		// 实时态不是一次写入：不许走 config:changed（侧栏与组织页会整体重拉）。
		var configMu sync.Mutex
		var configKinds [][]string
		sync_svc.SetConfigChangeEmitter(func(kinds []string) {
			configMu.Lock()
			configKinds = append(configKinds, kinds)
			configMu.Unlock()
		})
		t.Cleanup(func() {
			sync_svc.SetConfigChangeEmitter(nil)
			configMu.Lock()
			defer configMu.Unlock()
			if len(configKinds) > 0 {
				t.Errorf("live session changes must not emit config:changed, got %v", configKinds)
			}
		})

		waitForNotify := func() ([]string, bool) {
			select {
			case kinds := <-notifyCh:
				return kinds, true
			case <-time.After(500 * time.Millisecond):
				return nil, false
			}
		}

		Convey("When 新开审阅者会话进入 waiting、应答后恢复 running、最后结束时，Then 实时发出 review_live 通知并清理订阅", func() {
			evCh := make(chan chat_svc.ChatStreamEvent, 16)
			var cancelMu sync.Mutex
			canceled := false
			subCalls := 0
			fakeChat := &fakeChatSvc{
				sendFn: func(_ context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
					return &chat_svc.SendResponse{SessionID: 42}, nil
				},
				subscribeFn: func(sessionID int64) (<-chan chat_svc.ChatStreamEvent, func()) {
					So(sessionID, ShouldEqual, int64(42))
					subCalls++
					return evCh, func() {
						cancelMu.Lock()
						if !canceled {
							canceled = true
							close(evCh)
						}
						cancelMu.Unlock()
					}
				},
			}
			mockSess.EXPECT().Find(ctx, int64(42)).Return(&chat_entity.Session{
				ID: 42, ConversationID: "conv-rev-42", AgentID: 2, Title: "Review",
			}, nil)

			m := review_svc.NewChatMessenger(fakeChat)
			res := m.Deliver(ctx, review_svc.DeliveryTarget{
				Role:      review_svc.DeliveryRoleReviewer,
				AgentID:   2,
				ProjectID: 3,
			}, "请审阅", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateSent)
			So(subCalls, ShouldEqual, 1)

			// 逐 token 文本块不触发 review_live。
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamChunk, Delta: "thinking"}
			select {
			case got := <-notifyCh:
				t.Fatalf("unexpected notification on StreamChunk: %v", got)
			case <-time.After(40 * time.Millisecond):
			}

			// 会话进入 waiting（等待批准 / 提问）→ 发出 review_live。
			evCh <- chat_svc.ChatStreamEvent{
				Kind: chat_svc.StreamSessionStatus,
				SessionStatus: &chat_svc.ChatSessionStatusPatch{
					AgentStatus:    "waiting",
					NeedsAttention: true,
				},
			}
			got, ok := waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			// 用户回答后恢复 running → 再次发出 review_live。
			evCh <- chat_svc.ChatStreamEvent{
				Kind: chat_svc.StreamSessionStatus,
				SessionStatus: &chat_svc.ChatSessionStatusPatch{
					AgentStatus:    "running",
					NeedsAttention: false,
				},
			}
			got, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			// 工具调用完成并 checkpoint 后 → 发出 review_live，让后台审阅活动行刷新当前一步；
			// 同会话 2 秒内的连续 StreamToolResult 被节流，状态/交互/终态事件保持立即发送。
			now := time.Unix(1700000000, 0)
			var clockMu sync.Mutex
			restoreThrottle := review_svc.SetToolResultNotifyThrottleForTest(2*time.Second, func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			})
			t.Cleanup(restoreThrottle)

			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-1"}
			got, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			// 1 秒后再次来 StreamToolResult：在节流窗口内，不应再次触发。
			clockMu.Lock()
			now = now.Add(1 * time.Second)
			clockMu.Unlock()
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-2"}
			select {
			case extra := <-notifyCh:
				t.Fatalf("expected StreamToolResult within throttle window to be throttled, got %v", extra)
			case <-time.After(40 * time.Millisecond):
			}

			// 节流窗口内的交互/状态事件仍须立即发送。
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamAskUserQuestion}
			got, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			// 超过 2 秒后，新的 StreamToolResult 再次触发。
			clockMu.Lock()
			now = now.Add(1500 * time.Millisecond)
			clockMu.Unlock()
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-3"}
			got, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			// 轮次结束 → 发出 review_live 并自动取消订阅（不泄漏 goroutine）。
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamDone}
			got, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})

			deadline := time.Now().Add(500 * time.Millisecond)
			for time.Now().Before(deadline) {
				cancelMu.Lock()
				done := canceled
				cancelMu.Unlock()
				if done {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			cancelMu.Lock()
			So(canceled, ShouldBeTrue)
			cancelMu.Unlock()
		})

		// 窗口内被压下的工具结果不能就此丢掉：之后接着是一条要跑几分钟的工具时，不会再有任何事件，
		// 活动行会一直停在旧的一步。窗口到期补发一次；终态之后不再补发。
		Convey("When 节流窗口内的工具结果被压下且之后没有新事件，Then 窗口到期补发一次 review_live", func() {
			evCh := make(chan chat_svc.ChatStreamEvent, 16)
			var cancelOnce sync.Once
			fakeChat := &fakeChatSvc{
				sendFn: func(_ context.Context, _ *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
					return &chat_svc.SendResponse{SessionID: 43}, nil
				},
				subscribeFn: func(int64) (<-chan chat_svc.ChatStreamEvent, func()) {
					return evCh, func() { cancelOnce.Do(func() { close(evCh) }) }
				},
			}
			mockSess.EXPECT().Find(ctx, int64(43)).Return(&chat_entity.Session{
				ID: 43, ConversationID: "conv-rev-43", AgentID: 2, Title: "Review",
			}, nil)
			restoreThrottle := review_svc.SetToolResultNotifyThrottleForTest(150*time.Millisecond, time.Now)
			t.Cleanup(restoreThrottle)

			m := review_svc.NewChatMessenger(fakeChat)
			res := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleReviewer, AgentID: 2, ProjectID: 3}, "请审阅", nil)
			So(res.State, ShouldEqual, review_svc.DeliveryStateSent)

			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-1"}
			_, ok := waitForNotify()
			So(ok, ShouldBeTrue)
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-2"}
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-3"}
			got, ok := waitForNotify()
			So(ok, ShouldBeTrue)
			So(got, ShouldResemble, []string{review_svc.LiveChangedEvent})
			select {
			case extra := <-notifyCh:
				t.Fatalf("suppressed results must be flushed once, got another %v", extra)
			case <-time.After(300 * time.Millisecond):
			}

			// 压下之后马上结束：终态立即通知，不再有补发。
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-4"}
			_, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamToolResult, ToolCallID: "tu-5"}
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamDone}
			_, ok = waitForNotify()
			So(ok, ShouldBeTrue)
			select {
			case extra := <-notifyCh:
				t.Fatalf("no flush after the turn ended, got %v", extra)
			case <-time.After(300 * time.Millisecond):
			}
		})

		Convey("When 已有会话重复投递与投递失败时，Then 同会话去重订阅且失败不泄漏订阅", func() {
			evCh := make(chan chat_svc.ChatStreamEvent, 8)
			subCalls := 0
			cancelCalls := 0
			var mu sync.Mutex
			fakeChat := &fakeChatSvc{
				subscribeFn: func(sessionID int64) (<-chan chat_svc.ChatStreamEvent, func()) {
					mu.Lock()
					subCalls++
					mu.Unlock()
					ch := evCh
					if sessionID == 99 {
						ch = make(chan chat_svc.ChatStreamEvent, 1)
					}
					var once sync.Once
					return ch, func() {
						once.Do(func() {
							mu.Lock()
							cancelCalls++
							mu.Unlock()
							close(ch)
						})
					}
				},
			}
			mockSess.EXPECT().FindByConversationID(ctx, "conv-dup").Return(&chat_entity.Session{
				ID: 10, ConversationID: "conv-dup", AgentID: 2,
			}, nil).Times(2)
			fakeChat.sendFn = func(_ context.Context, req *chat_svc.SendRequest) (*chat_svc.SendResponse, error) {
				if req.SessionID == 99 {
					return nil, i18n.NewError(ctx, code.OperationFailed)
				}
				return &chat_svc.SendResponse{SessionID: req.SessionID}, nil
			}

			m := review_svc.NewChatMessenger(fakeChat)
			r1 := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-dup"}, "1", nil)
			So(r1.State, ShouldEqual, review_svc.DeliveryStateSent)
			r2 := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-dup"}, "2", nil)
			So(r2.State, ShouldEqual, review_svc.DeliveryStateSent)

			mu.Lock()
			So(subCalls, ShouldEqual, 1)
			mu.Unlock()

			// 失败投递不得留下未关闭的订阅。
			mockSess.EXPECT().FindByConversationID(ctx, "conv-fail").Return(&chat_entity.Session{
				ID: 99, ConversationID: "conv-fail", AgentID: 2,
			}, nil)
			rFail := m.Deliver(ctx, review_svc.DeliveryTarget{Role: review_svc.DeliveryRoleOrigin, Conversation: "conv-fail"}, "x", nil)
			So(rFail.State, ShouldEqual, review_svc.DeliveryStateFailed)

			mu.Lock()
			So(cancelCalls, ShouldEqual, 1)
			mu.Unlock()

			// 清理会话 10 的 watcher。
			evCh <- chat_svc.ChatStreamEvent{Kind: chat_svc.StreamAborted}
			_, ok := waitForNotify()
			So(ok, ShouldBeTrue)
		})
	})
}
