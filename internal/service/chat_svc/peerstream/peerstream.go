// Package peerstream 持有「把本机会话交给已鉴权的账号对端」这一套:只读的会话清单/
// 计数投影,以及每条会话那一份**唯一有序的通知宇宙**(历史帧 + 订阅者 + 编号台账)。
//
// 它从 chat_svc 拆出来的判据与 remotepool 一样是自足性:整套状态就是一张
// sessionID → *publication 的表,对外只认 (会话, 订阅者) 这一组键,不认识 turn 队列、
// activeCancels、前端 Wails 流。宿主(chat_svc)在轮里单向调 PublishEvent /
// PublishMessageFrames / PublishTurnDone 把帧交进来,本包不回调宿主。
//
// 生命周期不变量(每一条都对应过一次真实事故,改前先读 publication / peerFlushLoop 的注释):
//   - 一条会话只有一份通知宇宙,持久转录做前缀、实时帧接在后面,重连共用同一套去重编号;
//   - 投递由每条 publication 一条 worker goroutine 串行化,绝不在轮的事件循环里内联
//     阻塞 Notify;
//   - 每个订阅者一条有界队列,写不动的对端只丢自己的帧,靠 seq 跳号自己发起补齐。
//
// Publisher 由 chat_svc 惰性构造并持有一份(不是进程单例):通知宇宙的寿命跟的是
// 那个 chatSvc 实例,与拆分前逐字一致。
package peerstream

import (
	"context"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/bgwork"
	"github.com/agentre-hub/agentre/internal/pkg/svcerr"
)

// SessionOriginLookup 按 conversationID 批量查询由应用或插件发起的会话来源。
// 通过端口注入以保持 peerstream 不反向依赖 app/plugin 域。
type SessionOriginLookup func(ctx context.Context, conversationIDs []string) map[string]*agentruntime.TurnOrigin

// Publisher 是一台桌面端对账号对端的会话出口。零值可用;chat_svc 用 New 构造。
type Publisher struct {
	// peerPublications keeps remote account peers in a separate ordered stream,
	// so attachment adds presence without replacing the desktop Wails emitter.
	peerPublications sync.Map

	// originLookup 可选：批量查询会话由哪个应用或插件发起；nil 时摘要的 Origin 留空。
	originLookup SessionOriginLookup

	// work 可选：会话在主对话之外还在跑的工作；nil 时摘要与通知都不带它。
	work BackgroundWork

	// queue 可选，见 WithMessageQueue。
	queue MessageQueue

	// now / afterFunc 是预览文本合帧的时钟与尾巴定时器,零值走真实时钟,单测注入假的。
	now       func() time.Time
	afterFunc func(d time.Duration, f func()) previewTimer
}

// New 构造一个空的出口。
func New() *Publisher { return &Publisher{} }

// WithOriginLookup 注入会话来源批量查询端口。
func (s *Publisher) WithOriginLookup(fn SessionOriginLookup) *Publisher {
	s.originLookup = fn
	return s
}

// BackgroundWork 是本机会话的后台工作（规格 2026-12-22），由 chat_svc 汇总。
type BackgroundWork interface {
	Counts(sessionID int64) bgwork.Counts
	// SessionsWorkingOutsideTurns 数主对话那一轮已经结束、但还有 AI 在干活的会话。
	SessionsWorkingOutsideTurns(ctx context.Context) (int64, error)
}

// WithBackgroundWork 注入会话后台工作的来源。
func (s *Publisher) WithBackgroundWork(work BackgroundWork) *Publisher {
	s.work = work
	return s
}

// peerstreamErrors 是本包的错误报告口。CallerSkip=1 抵消下面那层薄 wrapper,
// 让日志的 caller 字段仍然指向真正的业务调用点。
var peerstreamErrors = svcerr.Reporter{LogMessage: "chat_svc.peerstream: operation failed", CallerSkip: 1}

func operationFailedWithCause(ctx context.Context, cause error, fields ...zap.Field) error {
	return peerstreamErrors.OperationFailedWithCause(ctx, cause, fields...)
}
