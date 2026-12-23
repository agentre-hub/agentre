package handlers

import (
	"cmp"
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/daemon/connection"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/service/gateway_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// 用量记账(spec 2026-12-22-token-usage「记录规则」)。谁执行谁记:后端在这台机器上报出的每一笔
// 先进 agentred 自己的账本(UsagePort),再以带序号的 UsageRecorded 帧转给发起会话的桌面端,
// 断线时随补齐取回。事件循环在入口就把 agentruntime.UsageReported 取走,它不进转录、不当预览帧。

// usageOwner 是一轮花掉的 token 记在谁名下。跑这一轮的进程之后自己起的活动(自主续轮、后台
// 子代理、轮次之间的子线程)也记在它名下 —— 那些没有请求。
type usageOwner struct {
	// by 的 ReportedBy 留空:谁上报取决于入账那一刻两边的登录状态,见 bookUsage。
	by usage_svc.Attribution
	// callerAccountID 是经账号通道连上来的调用方的账号;直连配对的连接上没有。
	callerAccountID string
	// serverURL / accountID 是发起方在请求里报出的登录账号,直连时靠它判断。
	serverURL, accountID string
}

func usageOwnerOf(ctx context.Context, request *agentrewire.RuntimeRunRequest, req agentruntime.RunRequest) *usageOwner {
	owner := &usageOwner{
		by: usage_svc.Attribution{
			ConversationID: req.ConversationID,
			AgentSyncID:    req.AgentSyncID,
			ProjectSyncID:  req.ProjectSyncID,
			BackendType:    req.Backend.Type,
			ProviderKey:    req.EffectiveProviderKey(),
		},
		serverURL: strings.TrimSpace(request.GetOriginatorServerUrl()),
		accountID: strings.TrimSpace(request.GetOriginatorAccountId()),
	}
	if c := connection.FromContext(ctx); c != nil {
		owner.callerAccountID = c.Auth().AccountID
	}
	return owner
}

// goalUsageOwner 是目标让后端自己开的轮花掉的 token 记在谁名下:沿用这条会话最近一轮的归属,
// 供应商按这次解析的算;还没有哪一轮时用请求里有的。
func goalUsageOwner(ctx context.Context, em *sessionEmitter, req *agentruntime.GoalRequest) *usageOwner {
	owner := *latestTurnOrigins.get(em.rid).usageOwner(em, engine_profile_entity.BackendType(req.Backend.Type))
	owner.by.ProviderKey = ""
	if req.Provider != nil {
		owner.by.ProviderKey = req.Provider.ProviderKey
	}
	owner.by.AgentSyncID = cmp.Or(owner.by.AgentSyncID, req.AgentSyncID)
	if c := connection.FromContext(ctx); c != nil && owner.callerAccountID == "" {
		owner.callerAccountID = c.Auth().AccountID
	}
	return &owner
}

// reportsItself 报这一笔是不是由这台 agentred 自己向账号上报。谁执行谁上报,所以登录着就是它,
// 唯一的例外是发起方登录在**另一个**账号里;发起方没登录(没报出任何账号)不算另一个账号 ——
// 没有别人会上报这份用量。agentred 自己没登录时由发起方代报。
func (h *RuntimeHandlers) reportsItself(owner *usageOwner) bool {
	if h.deps.LoggedInAccountID == nil {
		return false
	}
	own := h.deps.LoggedInAccountID()
	switch {
	case own == "":
		return false
	case owner.callerAccountID == own:
		return true
	case owner.accountID != "":
		return h.deps.SharesAccount != nil && h.deps.SharesAccount(owner.serverURL, owner.accountID)
	default:
		return owner.callerAccountID == ""
	}
}

// bookUsage 记下 owner 名下的几笔并转给会话的对端。失败只留日志,不影响这一轮。
func (h *RuntimeHandlers) bookUsage(ctx context.Context, em *sessionEmitter, owner *usageOwner, entries []usage.Entry) error {
	if h.deps.Usage == nil || len(entries) == 0 {
		return nil
	}
	by := owner.by
	by.ReportedBy = usage_svc.ReporterOnExecutor(em.peer, h.reportsItself(owner))
	return h.deps.Usage.Book(ctx, by, entries, func(frame wire.EventFrame) { em.emit(wire.NotifyEvent, &frame) })
}

// takeUsage 在 ev 是用量上报时记账并交回 true,调用方不再处理这条事件。
func (h *RuntimeHandlers) takeUsage(em *sessionEmitter, owner *usageOwner, ev agentruntime.Event) bool {
	report, ok := ev.(agentruntime.UsageReported)
	if !ok {
		return false
	}
	if err := h.bookUsage(em.ctx, em, owner, report.Entries); err != nil {
		logger.Ctx(em.ctx).Error("handlers.RuntimeHandlers.takeUsage: record usage failed; turn continues",
			zap.String("conversationId", em.conversationID), zap.Int("entries", len(report.Entries)), zap.Error(err))
	}
	return true
}

// drainKeepingUsage 抽干一条没有人再看的事件流:内容丢弃,花掉的 token 照记。必须抽干,否则
// 后端的读循环会卡在出口上。
func (h *RuntimeHandlers) drainKeepingUsage(em *sessionEmitter, owner *usageOwner, events <-chan agentruntime.Event) {
	for ev := range events {
		h.takeUsage(em, owner, ev)
	}
}

// meterGatewayUsage 在开跑之前把这一轮的网关流量认到会话上;哪些后端从网关记由 gateway_svc
// 决定。它可能在这一轮结束之后才记到,照样入账并转发。
func (h *RuntimeHandlers) meterGatewayUsage(em *sessionEmitter, token string, owner *usageOwner) {
	if h.deps.Gateway == nil {
		return
	}
	gateway_svc.MeterTurn(em.ctx, h.deps.Gateway, token, owner.by,
		func(ctx context.Context, by usage_svc.Attribution, entries []usage.Entry) error {
			metered := *owner
			metered.by = by
			return h.bookUsage(ctx, em, &metered, entries)
		})
}

// followProcessUsage 记住进程 pid 花的 token 归谁,并开始收它在轮次之间的用量。要在 rt.Run
// 返回之后同步调:此刻订阅拿到的才是这个进程的流。
func (h *RuntimeHandlers) followProcessUsage(em *sessionEmitter, rt agentruntime.Runtime, pid agentruntime.ProcessID, owner *usageOwner) {
	key := processKey{rid: em.rid, pid: pid}
	h.procs.setUsageOwner(key, owner)
	src, ok := rt.(agentruntime.SubagentActivitySource)
	if !ok || !h.procs.subscribeActivity(key) {
		return
	}
	activities := src.SubagentActivity(em.rid)
	h.background.Go(func() {
		defer h.procs.unsubscribeActivity(key)
		for activity := range activities {
			h.drainKeepingUsage(em, h.procs.usageOwner(key, owner), activity.Events)
		}
	})
}

// processUsageOwner 交回进程 pid 自己跑起来的一轮归谁:认起它的那一轮留下的归属,没有留下
// (runtime 不报进程、或这个 agentred 没见过它的用户轮)时取这条会话最近那一轮的。都没有时
// 只剩会话与运行时可记 —— 用量照记,不猜归属。
func (h *RuntimeHandlers) processUsageOwner(em *sessionEmitter, pid agentruntime.ProcessID) *usageOwner {
	return h.procs.usageOwner(processKey{rid: em.rid, pid: pid},
		latestTurnOrigins.get(em.rid).usageOwner(em, ""))
}

// usageOwner 是这一轮花掉的 token 记在谁名下。
func (o *turnOrigin) usageOwner(em *sessionEmitter, backendType engine_profile_entity.BackendType) *usageOwner {
	if o != nil && o.usage != nil {
		return o.usage
	}
	return &usageOwner{by: usage_svc.Attribution{ConversationID: em.conversationID, BackendType: string(backendType)}}
}
