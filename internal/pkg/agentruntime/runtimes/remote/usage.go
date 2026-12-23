package remote

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
)

// UsageSink 收执行端转来的、已经在那边入过账的一笔用量。
//
// 它是 PreviewSink 的反面:只收带序号的持久帧,一笔都不能丢。所以同步调用、返回之后游标才
// 推过这一帧 —— 进程在两者之间被杀,重启补齐会再交一次,由去重标识挡住。实现不得回头对同一条
// 连接发 RPC(调用它的是通知读循环)。
type UsageSink interface {
	OnUsageRecorded(ctx context.Context, sessionID int64, conversationID string, ev agentruntime.UsageRecorded)
}

// UsageSinkFunc 是 UsageSink 的函数式实现。
type UsageSinkFunc func(ctx context.Context, sessionID int64, conversationID string, ev agentruntime.UsageRecorded)

// OnUsageRecorded 实现 UsageSink。
func (f UsageSinkFunc) OnUsageRecorded(ctx context.Context, sessionID int64, conversationID string, ev agentruntime.UsageRecorded) {
	f(ctx, sessionID, conversationID, ev)
}

// WithUsageSink 注入用量的记账出口。不接则就地丢弃。
func WithUsageSink(sink UsageSink) Option {
	return func(r *Runtime) { r.usageSink = sink }
}

// WithAccount 声明本机此刻登录的服务器与账号,没登录时交回空串。每一轮随请求带给执行端:
// 执行端登录着就由它自己上报用量,除非本机登录的是另一个账号;执行端没登录时由本机代报。
func WithAccount(account func(ctx context.Context) (serverURL, accountID string)) Option {
	return func(r *Runtime) { r.account = account }
}

// deliverUsage 把一帧用量交给记账出口。本机没有的会话不是本机发起的,记了就与发起它的那台重复。
func (r *Runtime) deliverUsage(ctx context.Context, sid int64, conversationID string, ev agentruntime.UsageRecorded) {
	if r.usageSink == nil || sid == 0 {
		logger.Ctx(ctx).Debug("remote.Runtime.deliverUsage: usage frame not recorded here",
			zap.String("conversationId", conversationID), zap.Int64("sessionId", sid))
		return
	}
	r.usageSink.OnUsageRecorded(ctx, sid, conversationID, ev)
}

func isUsageFrame(params any) bool {
	frame, ok := params.(*wire.EventFrame)
	if !ok {
		return false
	}
	_, ok = frame.Event.(agentruntime.UsageRecorded)
	return ok
}
