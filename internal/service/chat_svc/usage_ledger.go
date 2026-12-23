package chat_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/httpgateway"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/chat_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/projectsync"
	"github.com/agentre-hub/agentre/internal/service/gateway_svc"
	"github.com/agentre-hub/agentre/internal/service/usage_svc"
)

// turnUsage 把一轮事件流里的用量上报记进账本。用户轮、自主续轮与后台子代理活动共用它,
// 三处只差归属从哪来。
//
// 它在事件循环入口取走 agentruntime.UsageReported:这种事件不进 dispatcher、不推界面、不发
// 给对端,也就不会改变任何既有的显示与分段时机。
type turnUsage struct {
	svc         *chatSvc
	sess        *chat_entity.Session
	be          *engine_profile_entity.Backend
	pid         agentruntime.ProcessID
	attribution *usage_svc.Attribution
}

// userTurnUsage 建用户轮的记账口。归属取自这一轮的请求 —— 起轮时就解析好了,之后 Agent 被
// 删也不影响。供应商、Agent 都是进程的启动身份,所以按进程留一份给它的自主续轮用。
func (s *chatSvc) userTurnUsage(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, pid agentruntime.ProcessID, req agentruntime.RunRequest,
) *turnUsage {
	by := userTurnAttribution(sess, be, req)
	if pid != 0 {
		s.usageByProcess.Store(processWatcherKey{sessionID: sess.ID, pid: pid}, by)
	}
	return &turnUsage{svc: s, sess: sess, be: be, pid: pid, attribution: &by}
}

// userTurnAttribution 从这一轮的请求取归属。
func userTurnAttribution(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, req agentruntime.RunRequest,
) usage_svc.Attribution {
	return usage_svc.Attribution{
		ConversationID: sess.ConversationID,
		AgentSyncID:    req.AgentSyncID,
		ProjectSyncID:  req.ProjectSyncID,
		ProjectID:      sess.ProjectID,
		BackendType:    be.Type,
		ProviderKey:    req.EffectiveProviderKey(),
	}
}

// meterGatewayUsage 在开跑之前把这一轮的网关流量认到会话上;哪些后端从网关记由 gateway_svc
// 决定。远端执行的轮次没有本机 token,由那台 agentred 自己认。
func (s *chatSvc) meterGatewayUsage(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, req agentruntime.RunRequest,
) {
	if meter, ok := s.gateway.(httpgateway.UsageMeter); ok {
		gateway_svc.MeterTurn(ctx, meter, req.GatewayToken, userTurnAttribution(sess, be, req),
			func(ctx context.Context, by usage_svc.Attribution, entries []usage.Entry) error {
				return bookSessionUsage(ctx, sess.ID, by, entries)
			})
	}
}

// bookSessionUsage 把会话的几笔用量记进账本。归属在起轮时就定下了,唯独项目按记账这一刻会话
// 所在的算:一轮可以跑很久,其间项目被合并,之后的用量要记在保留下来的那个名下 —— 合并只改挂
// 当时已经在账上的。读不出会话时用起轮时的项目。
func bookSessionUsage(ctx context.Context, sessionID int64, by usage_svc.Attribution, entries []usage.Entry) error {
	sess, err := chat_repo.Session().FindAnyStatus(ctx, sessionID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.bookSessionUsage: reload session failed; keeping the project the turn started with",
			zap.Int64("sessionId", sessionID), zap.Error(err))
	}
	if sess != nil && sess.ProjectID != by.ProjectID {
		by.ProjectID = sess.ProjectID
		// 失败已由 projectsync 记日志;项目标识留空。
		by.ProjectSyncID, _ = projectsync.OfSession(ctx, sess)
	}
	return usage_svc.Ledger().Record(ctx, by, entries)
}

// processTurnUsage 建没有请求的那几种轮(自主续轮、后台子代理活动)的记账口,归属在第一笔
// 用量到来时才解析。launch 是订阅这条事件流的那一轮用户轮的归属:runner 不报进程(pid 为 0,
// 如 codex)时没有别处能认出它,流又只属于那一轮的进程,就用它;没有可给时传 nil。
func (s *chatSvc) processTurnUsage(
	sess *chat_entity.Session, be *engine_profile_entity.Backend, pid agentruntime.ProcessID, launch *usage_svc.Attribution,
) *turnUsage {
	u := &turnUsage{svc: s, sess: sess, be: be, pid: pid}
	if pid == 0 {
		u.attribution = launch
	}
	return u
}

// take 在 ev 是用量上报时记账并交回 true,调用方不再处理这条事件。记账失败只留日志。
func (u *turnUsage) take(ctx context.Context, ev agentruntime.Event) bool {
	report, ok := ev.(agentruntime.UsageReported)
	if !ok {
		return false
	}
	// 用户点停止会取消 ctx,而这些 token 已经花掉了。
	ctx = context.WithoutCancel(ctx)
	if err := bookSessionUsage(ctx, u.sess.ID, u.resolve(ctx), report.Entries); err != nil {
		logger.Ctx(ctx).Error("chat_svc.turnUsage.take: record usage failed; turn continues",
			zap.Int64("sessionId", u.sess.ID), zap.Int("entries", len(report.Entries)), zap.Error(err))
	}
	return true
}

// drain 抽干一条不会再有人处理的事件流,只留下其中的用量。
func (u *turnUsage) drain(ctx context.Context, events <-chan agentruntime.Event) {
	for ev := range events {
		u.take(ctx, ev)
	}
}

// drainKeepingUsage 抽干一条没有地方展示的事件流(会话已删除、发起消息已不在……):内容丢弃,
// 花掉的 token 照记。必须抽干,否则底层 Session reader 会因为出口没人收而卡住,活跃槽位
// 不释放,后续的用户轮也跑不起来。会话只在真有用量时才读,已删除的也认。
func (s *chatSvc) drainKeepingUsage(
	ctx context.Context, sessionID int64, be *engine_profile_entity.Backend, pid agentruntime.ProcessID,
	events <-chan agentruntime.Event, launch *usage_svc.Attribution,
) {
	var ledger *turnUsage
	for ev := range events {
		if _, ok := ev.(agentruntime.UsageReported); !ok {
			continue
		}
		if ledger == nil {
			sess, err := chat_repo.Session().FindAnyStatus(ctx, sessionID)
			if err != nil || sess == nil {
				logger.Ctx(ctx).Error("chat_svc.drainKeepingUsage: load session failed; usage not recorded",
					zap.Int64("sessionId", sessionID), zap.Error(err))
				continue
			}
			ledger = s.processTurnUsage(sess, be, pid, launch)
		}
		ledger.take(ctx, ev)
	}
}

// resolve 交回这一轮的归属,只解析一次。
func (u *turnUsage) resolve(ctx context.Context) usage_svc.Attribution {
	if u.attribution != nil {
		return *u.attribution
	}
	by := u.svc.processAttribution(ctx, u.sess, u.be, u.pid)
	u.attribution = &by
	return by
}

// processAttribution 解析进程 pid 自己跑起来的一轮归谁:先认起它的那一轮用户轮留下的归属;
// 没有留下(runner 不报进程)时按会话此刻的配置取。查不到的那一格留空 —— 用量照记,不猜归属。
// 项目由 bookSessionUsage 在记账时再核一次。
func (s *chatSvc) processAttribution(
	ctx context.Context, sess *chat_entity.Session, be *engine_profile_entity.Backend, pid agentruntime.ProcessID,
) usage_svc.Attribution {
	if pid != 0 {
		if v, ok := s.usageByProcess.Load(processWatcherKey{sessionID: sess.ID, pid: pid}); ok {
			return v.(usage_svc.Attribution)
		}
	}
	by := usage_svc.Attribution{
		ConversationID: sess.ConversationID, BackendType: be.Type, ProviderKey: effectiveProviderKey(sess, be),
		ProjectID: sess.ProjectID,
	}
	// 失败已由 projectsync 记日志;项目标识留空。
	by.ProjectSyncID, _ = projectsync.OfSession(ctx, sess)
	agent, err := agent_repo.Agent().Find(ctx, sess.AgentID)
	if err != nil {
		logger.Ctx(ctx).Warn("chat_svc.processAttribution: load agent failed; usage booked without it",
			zap.Int64("sessionId", sess.ID), zap.Int64("agentId", sess.AgentID), zap.Error(err))
	}
	if agent != nil {
		by.AgentSyncID = agent.SyncID
	}
	return by
}

// applySessionUsage 填这条会话至今花掉的 token。读不出来时留空,不影响打开会话。
func applySessionUsage(ctx context.Context, sess *chat_entity.Session, detail *ChatSessionDetail) {
	if sess.ConversationID == "" {
		return
	}
	total, err := usage_svc.Ledger().SessionTotals(ctx, sess.ConversationID)
	if err != nil {
		logger.Ctx(ctx).Error("chat_svc.applySessionUsage: read session usage failed; row left empty",
			zap.Int64("sessionId", sess.ID), zap.Error(err))
		return
	}
	detail.UsageInput, detail.UsageOutput, detail.UsageCacheRead = total.Input, total.Output, total.CacheRead
}
