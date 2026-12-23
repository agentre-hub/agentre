// Package gateway_svc 把本机网关读到的用量认到会话上。桌面端与 agentred 共用。
package gateway_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

// BookFunc 记下一条会话的几笔用量;usage_svc.Ledger().Record 就是一个。
type BookFunc func(ctx context.Context, by usage_svc.Attribution, entries []usage.Entry) error

// MeterTurn 把 token 上的模型流量认到 by 名下,每次调用结束记一笔。宿主在**每一轮开跑之前**
// 调它:归属按轮更新,换过后端的会话也随之摘掉。
//
// 记不记由 usage_svc.Attribution.MeteredByProxy 定,账本用同一条判断丢掉后端自己报的那一份,
// 同一次调用因此只记一次。没有会话的 token(探针、模型测试)不记。
//
// 记账不随这一轮结束:停止之后才断开的请求、轮次之间的旁路请求,都照样记到这条会话。
func MeterTurn(
	ctx context.Context, meter httpgateway.UsageMeter, token string, by usage_svc.Attribution, book BookFunc,
) {
	if token == "" {
		return
	}
	if !by.MeteredByProxy() || by.ConversationID == "" {
		meter.MeterUsage(token, nil)
		return
	}
	bound := meter.MeterUsage(token, func(ctx context.Context, providerKey string, entry usage.Entry) {
		by := by
		by.ProviderKey = providerKey
		entry.Source = usage.SourceProxy
		if err := book(ctx, by, []usage.Entry{entry}); err != nil {
			logger.Ctx(ctx).Error("gateway_svc.MeterTurn: record usage failed; turn continues",
				zap.String("conversationId", by.ConversationID), zap.Error(err))
		}
	})
	if !bound {
		logger.Ctx(ctx).Warn("gateway_svc.MeterTurn: session token missing from gateway; usage not recorded",
			zap.String("conversationId", by.ConversationID))
	}
}
