package chat_svc

import (
	"context"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
)

// claim.go:任何界面把排队中或未发送的消息领走(撤回到输入框、恢复为草稿、删除、丢弃、清空)。
// 每条只交给一处,见 turnhandover.Table.Claim。

// ClaimScope 说明领的是哪一类。
type ClaimScope string

const (
	// ClaimQueued 撤回排队中的:引擎确认撤得回才交出。
	ClaimQueued ClaimScope = turnhandover.ScopeQueued
	// ClaimUndelivered 领走未发送的。
	ClaimUndelivered ClaimScope = turnhandover.ScopeUndelivered
)

// ClaimQueuedMessagesRequest 见 ClaimQueuedMessages。
type ClaimQueuedMessagesRequest struct {
	SessionID int64 `json:"sessionId"`
	// ClaimID 由调用方生成;应答丢了时带同一个重试,拿到同一份。
	ClaimID string     `json:"claimId"`
	Scope   ClaimScope `json:"scope"`
	// IDs 点名要哪几条;空 = 这一类的全部。
	IDs []string `json:"ids,omitempty"`
	// Discard 只移除,不交回内容。
	Discard bool `json:"discard,omitempty"`
}

// ClaimedMessage 是领到的一条消息,Images 可以原样放回 EnqueueRequest / SendRequest。
type ClaimedMessage struct {
	ID     string      `json:"id"`
	Text   string      `json:"text"`
	Images []SendImage `json:"images"`
}

// ClaimQueuedMessagesResponse 按收下的先后列出这一次领到的。
type ClaimQueuedMessagesResponse struct {
	Messages []ClaimedMessage `json:"messages"`
}

// ClaimQueuedMessages 领走一批消息。领到的不会再送达;已经被别处领走的不在结果里,也不算错。
//
// 撤回排队中的几条时,撤得回的照常交回;一条都撤不回才返回错误,错误码同 CancelQueued
// (ChatCancelNotFound:已被 AI 取走;ChatCancelUnsupported;ChatSteerNoActive)。会话在 agentred 上时由
// 那边定;RemoteRunnerConnectionLost 表示不知道领没领到,带同一个 ClaimID 重试即可。
func (s *chatSvc) ClaimQueuedMessages(ctx context.Context, req *ClaimQueuedMessagesRequest) (*ClaimQueuedMessagesResponse, error) {
	if req == nil || req.SessionID <= 0 || !turnhandover.ValidCallerID(req.ClaimID) ||
		(req.Scope != ClaimQueued && req.Scope != ClaimUndelivered) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	sess, err := s.findHosted(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	if sess != nil {
		msgs, err := s.claimAllHosted(ctx, sess, *req)
		if err != nil {
			return nil, err
		}
		return &ClaimQueuedMessagesResponse{Messages: ClaimedMessagesOf(msgs)}, nil
	}
	msgs, err := s.turnHandover.Claim(req.SessionID, req.ClaimID, func() (taken []turnhandover.Message, err error) {
		if taken, err = s.takeClaimed(ctx, req.SessionID, req.Scope, req.IDs); err != nil {
			return nil, err
		}
		logger.Ctx(ctx).Info("chat_svc.ClaimQueuedMessages: claimed",
			zap.Int64("sessionId", req.SessionID), zap.String("scope", string(req.Scope)),
			zap.Bool("discard", req.Discard), zap.Strings("queuedIds", turnhandover.MessageIDs(taken)))
		if req.Discard {
			return nil, nil
		}
		return taken, nil
	})
	if err != nil {
		return nil, err
	}
	return &ClaimQueuedMessagesResponse{Messages: ClaimedMessagesOf(msgs)}, nil
}

// ClaimPeerSessionQueued 同 ClaimQueuedMessages,由附着的对端来领(req.SessionID 不看)。领取号与范围由
// 注册点验过(wireinbound);一个应答装不下的留在原处并标 More,规则同 agentred 的 ClaimQueued。
func (s *chatSvc) ClaimPeerSessionQueued(
	ctx context.Context, conversationID string, req ClaimQueuedMessagesRequest,
) (turnhandover.Claimed, error) {
	sessionID, err := ResolvePeerConversation(ctx, conversationID)
	if err != nil {
		return turnhandover.Claimed{}, err
	}
	sess, err := s.findHosted(ctx, sessionID)
	if err != nil {
		return turnhandover.Claimed{}, err
	}
	if sess != nil {
		return s.claimHosted(ctx, sess, req)
	}
	return s.turnHandover.ClaimPage(sessionID, req.ClaimID, func() (turnhandover.Claimed, error) {
		got, err := protowire.ClaimOneResponse(
			s.turnHandover.Claimable(sessionID, string(req.Scope), req.IDs), req.Discard,
			func(ids []string) ([]turnhandover.Message, error) {
				return s.takeClaimed(ctx, sessionID, req.Scope, ids)
			})
		if err == nil {
			logger.Ctx(ctx).Info("chat_svc.ClaimPeerSessionQueued: claimed",
				zap.Int64("sessionId", sessionID), zap.String("scope", string(req.Scope)),
				zap.Bool("discard", req.Discard), zap.Strings("queuedIds", got.Removed), zap.Bool("more", got.More))
		}
		return got, err
	})
}

// takeClaimed 把 scope 里的几条(ids 空 = 全部)移出队列并交回。
func (s *chatSvc) takeClaimed(ctx context.Context, sessionID int64, scope ClaimScope, ids []string) ([]turnhandover.Message, error) {
	if scope == ClaimUndelivered {
		return s.turnHandover.TakeUndelivered(sessionID, ids...), nil
	}
	return s.claimQueued(ctx, sessionID, ids)
}

// claimQueued 撤回排队中的几条(ids 空 = 全部),交回引擎确认撤掉的。
func (s *chatSvc) claimQueued(ctx context.Context, sessionID int64, ids []string) (taken []turnhandover.Message, err error) {
	queued := turnhandover.MessageIDs(s.turnHandover.Claimable(sessionID, turnhandover.ScopeQueued, ids))
	if len(queued) == 0 {
		return nil, nil
	}
	if len(ids) == 0 {
		queued = []string{""} // 引擎一次撤整条队列
	}
	for _, id := range queued {
		_, got, werr := s.withdrawAndTake(ctx, sessionID, id)
		taken = append(taken, got...)
		if werr != nil && err == nil {
			err = werr
		}
	}
	if len(taken) == 0 {
		return nil, err
	}
	// 撤掉的已经不会送达,哪怕别的几条撤失败了也要交出去。
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.claimQueued: some messages could not be withdrawn",
			zap.Int64("sessionId", sessionID), zap.Error(err))
	}
	return taken, nil
}

// withdrawAndTake 让引擎撤回(queuedID 空 = 全部)并把撤掉的移出队列。出错时可能已经撤掉了几条,
// 它们同样不会再送达,一并交回。
func (s *chatSvc) withdrawAndTake(
	ctx context.Context, sessionID int64, queuedID string,
) (removed []string, taken []turnhandover.Message, err error) {
	removed, _, err = s.withdrawQueued(ctx, sessionID, queuedID)
	return removed, s.turnHandover.Take(sessionID, removed...), err
}

// ClaimedMessagesOf 把领到的几条变成界面用的形状。
func ClaimedMessagesOf(msgs []turnhandover.Message) []ClaimedMessage {
	out := make([]ClaimedMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, claimedMessage(m))
	}
	return out
}

func claimedMessage(m turnhandover.Message) ClaimedMessage {
	out := ClaimedMessage{ID: m.ID, Text: m.Text, Images: []SendImage{}}
	for _, b := range m.Blocks {
		switch img := b.(type) {
		case blocks.ImageBlock:
			out.Images = append(out.Images, SendImage{DataURL: imageDataURL(img)})
		case *blocks.ImageBlock:
			out.Images = append(out.Images, SendImage{DataURL: imageDataURL(*img)})
		}
	}
	return out
}
