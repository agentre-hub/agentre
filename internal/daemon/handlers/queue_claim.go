package handlers

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/auth"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/turnhandover"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// queue_claim.go:任何对端把排队中或未发送的消息领走。每条只交给一处,见 turnhandover.Table.ClaimPage;
// 与桌面端 chat_svc.ClaimQueuedMessages 同一口径,另按一帧装得下多少分批。

// ClaimQueued 领走一批消息。claim_id 与 scope 由注册点验过(wireinbound)。领到的不会再送达;已经被
// 别处领走的不在结果里,也不算错。
func (h *RuntimeHandlers) ClaimQueued(ctx context.Context, req *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
	if err := ErrInvalidConversationID(req.GetConversationId()); err != nil {
		return nil, err
	}
	if _, err := ResolveSessionPeer(ctx, devicefp.Initiator(req.GetPeerFingerprint()), h.deps.LoggedInAccountID); err != nil {
		return nil, err
	}
	rid := runtimeSessionID(req.GetConversationId())
	// 领取交回内容,而一轮结束后这里不再经过按连接认下的会话表:个人令牌只能领自己发起的会话。
	if owner, ok := h.queue.ownerOf(rid); ok {
		if err := auth.RequireOwnSession(ctx, string(owner)); err != nil {
			return nil, err
		}
	}
	got, err := h.queue.table.ClaimPage(rid, req.GetClaimId(), func() (turnhandover.Claimed, error) {
		got, err := protowire.ClaimOneResponse(
			h.queue.table.Claimable(rid, req.GetScope(), req.GetQueuedIds()), req.GetDiscard(),
			func(ids []string) ([]turnhandover.Message, error) {
				if req.GetScope() == turnhandover.ScopeUndelivered {
					return h.queue.table.TakeUndelivered(rid, ids...), nil
				}
				return h.withdrawQueued(ctx, rid, req, ids)
			})
		if err == nil {
			logger.Ctx(ctx).Info("handlers.RuntimeHandlers.ClaimQueued: claimed",
				zap.String("conversationId", req.GetConversationId()), zap.String("scope", req.GetScope()),
				zap.Bool("discard", req.GetDiscard()), zap.Strings("queuedIds", got.Removed), zap.Bool("more", got.More))
		}
		return got, err
	})
	if err != nil {
		return nil, err
	}
	return protowire.ClaimResponseOf(got)
}

// withdrawQueued 从引擎里一条一条撤回:不在这一批里的要留着,清空整条队列做不到。撤得回的照常交出,一条都
// 撤不回才返回错误,错误同 CancelSteer。
func (h *RuntimeHandlers) withdrawQueued(
	ctx context.Context, rid int64, req *agentrewire.RuntimeCancelSteerRequest, ids []string,
) (taken []turnhandover.Message, failed error) {
	canceler, _, err := resolveSteerQueue[agentruntime.SteerCanceler](ctx, h, req.GetConversationId(), devicefp.Initiator(req.GetPeerFingerprint()))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		removed, err := canceler.CancelSteer(ctx, rid, id)
		// 半途出错时已经撤掉的同样不会再送达,一并交出。
		taken = append(taken, h.queue.table.Take(rid, removed...)...)
		if err != nil && failed == nil {
			failed = err
		}
	}
	if len(taken) == 0 {
		return nil, failed
	}
	if failed != nil {
		logger.Ctx(ctx).Warn("handlers.RuntimeHandlers.withdrawQueued: some messages could not be withdrawn",
			zap.String("conversationId", req.GetConversationId()), zap.Error(failed))
	}
	return taken, nil
}
