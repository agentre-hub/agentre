package chat_svc

import (
	"context"
	"errors"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
)

// TurnEndEvent 是「一轮结束了」在 Wails 事件总线上的名字，载荷是 ChatTurnEnd。
//
// 一轮自己的流靠不住终态：前端拿到流名（Send 的响应，或会话级的 StreamAutonomousStarted）之后
// 才订阅，一开始就失败的一轮在那之前已经发完。会话级流也不够：新会话首发时还没有会话 id 可订，
// 没打开的会话根本没人订。这条应用级事件由前端常驻订阅，先于任何一轮，所以它是终态的可靠通道；
// 这一轮自己的流照发，两条谁先到、到几次，前端都只收口一次。
//
// 载荷有两种：
//
//   - 一轮的终态（announceTurnEnd）：Kind 与这一轮自己流上的终态相同（done / error / aborted），
//     Stream 与 LaunchMessageID（收尾的 assistant 行）指明是哪一轮，SessionStatus 是会话的终态。
//     还没开始流式就结束的一轮另带 UserMessages 与 Message，界面不重取就能画全；已经流出去的
//     正文可能有几 MB，不随它发第二份。
//   - 没能开跑、什么都没保存的一轮（announceTurnRefused）：Kind 是 error，带 UserMessages 与
//     Error，没有 LaunchMessageID、Message 与 SessionStatus —— 会话行与转录都没有变，前端只在
//     内存里显示它。
const TurnEndEvent = "chat:turn-end"

// ChatTurnEnd 见 TurnEndEvent。
type ChatTurnEnd struct {
	SessionID int64 `json:"sessionId"`
	ChatStreamEvent
}

// announceTurnEnd 在一轮自己的流发完终态之后调：msg 是收尾的 assistant 行，end 是它的终态。
func (s *chatSvc) announceTurnEnd(
	ctx context.Context, sess *chat_entity.Session, msg *chat_entity.Message, stream string, end ChatStreamEvent,
) {
	end.Stream, end.LaunchMessageID = stream, msg.ID
	end.SessionStatus = s.turnEndStatus(sess)
	s.emitter.Emit(ctx, TurnEndEvent, ChatTurnEnd{SessionID: sess.ID, ChatStreamEvent: end})
}

// emitUnstreamedTurnEnd 发出还没开始流式就结束的一轮（failTurn / abortTurnBeforeStream）的终态。
// 这时正文是空的，行本身随事件带上；userMsg 为 nil = 这一轮没有自己的用户消息（压缩），或它
// 已经随 steer_consumed 到过前端（自动接续）。
func (s *chatSvc) emitUnstreamedTurnEnd(
	ctx context.Context, sess *chat_entity.Session, userMsg, msg *chat_entity.Message, stream string, end ChatStreamEvent,
) {
	// session_status 必须先于终态 emit:前端 chat-streams-host 收到终态立刻 finishStream 删
	// LiveStream entry → StreamSubscriber 紧接着 unmount,后到的 session_status 收不到。
	s.emitter.Emit(ctx, stream, ChatStreamEvent{Kind: StreamSessionStatus, SessionStatus: s.turnEndStatus(sess)})
	end.Message = chatMessageForEvent(sess, msg)
	s.emitter.Emit(ctx, stream, end)
	end.UserMessages = userMessagesForEvent(sess, userMsg)
	s.announceTurnEnd(ctx, sess, msg, stream, end)
}

func (s *chatSvc) turnEndStatus(sess *chat_entity.Session) *ChatSessionStatusPatch {
	return &ChatSessionStatusPatch{
		AgentStatus:    sess.AgentStatus,
		NeedsAttention: sess.NeedsAttention,
		BgRunning:      s.bgRunningActive(sess.ID),
	}
}

func userMessagesForEvent(sess *chat_entity.Session, userMsg *chat_entity.Message) []ChatMessage {
	if userMsg == nil {
		return nil
	}
	user := chatMessageForEvent(sess, userMsg)
	if user == nil {
		return nil
	}
	return []ChatMessage{*user}
}

// announceTurnRefused 通知「这一轮没能开跑、什么都没保存」。只在发起方不是查看者时发：桌面端
// 界面自己发的，从响应里拿到错误（输入框留着内容，可以重试）。
//
// 三种情况不发 —— 它们都不说明这条会话跑不起来，好好的或正在跑的会话不能因此变成出错：
// 请求只是被拒绝（turnRequestRejected）、发起方自己取消了、会话正在跑另一轮。
//
// 持有轮次锁的调用方要在放锁之前调：之后开的一轮，它的事件一定排在后面。
func (s *chatSvc) announceTurnRefused(
	ctx context.Context, sess *chat_entity.Session, userBlocks []blocks.ContentBlock, extras turnExtras, err error,
) {
	if !extras.emitTurnStartedBypass || sess == nil || sess.ID <= 0 || ctx.Err() != nil || turnRequestRejected(err) {
		return
	}
	// 会话行上的 running 覆盖本进程还没接回来的远端轮（应用重启之后）。
	if s.anyTurnOpen(sess.ID) || sess.AgentStatus == "running" {
		return
	}
	userMsg, buildErr := newUserMessage(sess, userBlocks, extras.peerSource, extras.cardAnswer, extras.origin)
	if buildErr != nil {
		logger.Ctx(ctx).Warn("chat_svc.announceTurnRefused: encode the message failed",
			zap.Int64("sessionId", sess.ID), zap.Error(buildErr))
		return
	}
	logger.Ctx(ctx).Warn("chat_svc.announceTurnRefused: turn did not start, nothing was saved",
		append([]zap.Field{zap.Int64("sessionId", sess.ID)}, chatRuntimeErrorLogFields(err)...)...)
	refusalText := turnRefusalText(err)
	s.emitter.Emit(ctx, TurnEndEvent, ChatTurnEnd{SessionID: sess.ID, ChatStreamEvent: ChatStreamEvent{
		Kind:         StreamError,
		Error:        refusalText,
		UserMessages: userMessagesForEvent(sess, userMsg),
	}})
	s.emitTurnFailedEvent(ctx, sess, nil, nil, refusalText, extras.eventOrigin)
}

// turnRequestRejected 判断起轮失败只是请求被拒绝：会话正忙、请求的内容或设置不被接受、会话不在了。
// 其余（无处可跑、没有引擎配置、供应商不可用、钉不上、写库失败…）都是这一轮没能开跑。
func turnRequestRejected(err error) bool {
	var appErr *httputils.Error
	if !errors.As(err, &appErr) {
		return false
	}
	switch appErr.Code {
	case code.ChatSendInFlight, code.ChatSessionNotFound, code.InvalidParameter, code.EngineProfileTypeUnsupported,
		code.ChatPermissionModeInvalid, code.ChatPermissionModeUnsupported:
		return true
	}
	return false
}

// turnRefusalText 是交给界面的原因，与桌面端自己发送失败时看到的同一句。对端预检给错误包的那层
// 英文说明是给对端分类用的，不给人看。
func turnRefusalText(err error) string {
	var appErr *httputils.Error
	if errors.Is(err, ErrPeerExecutionUnavailable) && errors.As(err, &appErr) {
		return appErr.Error()
	}
	return err.Error()
}
