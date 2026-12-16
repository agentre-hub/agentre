package automation_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件是自动化的**账号侧**:触发收件箱、运行记录上报与读取、远程立即运行、Webhook 管理、
// 执行设备清单。未登录时这些能力全部不存在(规格硬不变式「未登录账号时,桌面端自动化照常
// 在本机工作」)——收件箱与上报一个请求都不发,本机的工作一条都不少。
//
// 生产端口由 desktop 包接到 server_svc 的 AutomationClient 与仓储单例;单测用 mockgen 替身。

// ErrAccountRequired 是账号侧端口在未登录时的哨兵错误(由 desktop 适配器把
// server_svc.ErrNotLoggedIn 翻成它)。收件箱拉取据此安静退出,本机触发不受影响。
var ErrAccountRequired = errors.New("automation: account login required")

// ErrAccountClientMissing 表示账号已登录但账号侧客户端未装配（接线故障）。
// 它与 ErrAccountRequired（未登录）不同：不能被 PullInbox / ReportRuns 当成未登录静默吞掉，
// 也不该向界面谎报「需要登录账号」。
var ErrAccountClientMissing = errors.New("automation: account client not wired")

// reportDebounce 是运行记录变化后等多久再上报:同一轮触发会连着写几次记录(排队 / 运行中 /
// 收尾),抖成一次请求;失败不阻塞执行,下一轮同步节奏重试。
const reportDebounce = 500 * time.Millisecond

// reportScanLimit 是一次上报最多取多少条待上报记录;剩下的下一轮继续。
const reportScanLimit = 500

// PullInbox 见 AutomationSvc。单飞:拉取期间再来的请求登记一次「结束后再跑」,不并发发起
// 第二次认领。收尾(判断有没有排队的请求 + 清空闲)在同一个临界区里完成,不会把刚好落在
// 中间的那一次请求丢掉。整个拉取跑在调度器的生命周期上,调用方的上下文(登录事件传进来的
// Background、Wails 调用)提前结束也砍不断一次正在进行的触发。
func (s *automationSvc) PullInbox(_ context.Context) error {
	ctx, ok := s.accountRunContext()
	if !ok || s.inbox == nil {
		return nil
	}
	s.inboxMu.Lock()
	if s.inboxBusy {
		s.inboxAgain = true
		s.inboxMu.Unlock()
		return nil
	}
	s.inboxBusy = true
	s.inboxMu.Unlock()

	for {
		err := s.pullInboxOnce(ctx)
		if s.finishInboxPass(err, ctx) {
			continue
		}
		return err
	}
}

// finishInboxPass 在**一个**临界区里决定「再跑一遍」还是「清空闲」。返回 true 表示这次
// 拉取期间来过请求、要立刻再跑一遍（仍持有占用状态）；返回 false 表示交回结果并放开。
// 出错时不清掉排队的标记，也不为了它紧循环：下一次同步节奏 / 推送接手。
func (s *automationSvc) finishInboxPass(err error, ctx context.Context) bool {
	s.inboxMu.Lock()
	defer s.inboxMu.Unlock()
	if err == nil && s.inboxAgain && ctx.Err() == nil {
		s.inboxAgain = false
		return true
	}
	s.inboxBusy = false
	if err == nil || ctx.Err() != nil {
		s.inboxAgain = false
	}
	return false
}

// accountRunContext 是账号侧动作允许使用的上下文:调度器没在跑(非主实例 / 已关停)时返回
// false,调用方什么都不做;否则一律用调度器的长期上下文,不用调用方的。
func (s *automationSvc) accountRunContext() (context.Context, bool) {
	ctx := s.schedulerContext()
	if ctx == nil || ctx.Err() != nil {
		return nil, false
	}
	return ctx, true
}

// pullInboxOnce 认领一轮(可能多页)。没有「当前账号、本机执行」的活跃自动化时一次认领都不发。
func (s *automationSvc) pullInboxOnce(ctx context.Context) error {
	if s.identity == nil {
		return i18n.NewError(ctx, code.OperationFailed)
	}
	loggedIn, err := s.identity.LoggedIn(ctx)
	if err != nil {
		return err
	}
	if !loggedIn {
		return nil
	}
	accountID, err := s.identity.CurrentAccountID(ctx)
	if err != nil {
		return err
	}
	self, err := s.identity.SelfFingerprint(ctx)
	if err != nil {
		return err
	}
	if !s.hasLocalExecutionAutomation(ctx, accountID, self) {
		return nil
	}

	for {
		claim, err := s.inbox.Claim(ctx, syncwire.AutomationInboxClaimLimit)
		if err != nil {
			if errors.Is(err, ErrAccountRequired) {
				return nil
			}
			return err
		}
		if claim == nil || len(claim.Events) == 0 {
			return nil
		}
		if err := s.handleInboxEvents(ctx, self, claim.Events); err != nil {
			return err
		}
		if !claim.More || ctx.Err() != nil {
			return nil //nolint:nilerr // 上下文已取消:安静收工,不把取消当成上报失败。
		}
	}
}

// hasLocalExecutionAutomation 报告当前账号里有没有一条活跃自动化把这台机器当执行设备。
func (s *automationSvc) hasLocalExecutionAutomation(ctx context.Context, accountID int64, self devicefp.Carrier) bool {
	if accountID == 0 || automation_repo.Automation() == nil {
		return false
	}
	rows, err := automation_repo.Automation().List(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.hasLocalExecutionAutomation: list automations failed", zap.Error(err))
		// 读不到清单不能当成「没有」:宁可问一次 server,也不漏事件。
		return true
	}
	for _, a := range rows {
		if a.SyncID == "" || a.SyncAccountID != accountID {
			continue
		}
		if isExecutionDevice(a.ExecutionDeviceFingerprint, self) {
			return true
		}
	}
	return false
}

func (s *automationSvc) ackInbox(ctx context.Context, eventIDs []string) error {
	if len(eventIDs) == 0 {
		return nil
	}
	if err := s.inbox.Ack(ctx, eventIDs); err != nil && !errors.Is(err, ErrAccountRequired) {
		return err
	}
	return nil
}

// handleInboxEvents 按自动化分组触发,每处理完一组就确认这一组:一批里有多条慢脚本时,
// 先处理完的事件不会等到整批结束(可能超过 10 分钟租约)才确认。本地还不认识这条自动化
// (同步下行可能还没到)或它已经不归这台机器执行时**不确认**:租约到期后 server 会重新
// 交回,改派后的新执行设备也能拿到。
func (s *automationSvc) handleInboxEvents(ctx context.Context, self devicefp.Carrier, events []syncwire.AutomationTriggerEvent) error {
	order := make([]string, 0, len(events))
	grouped := make(map[string][]syncwire.AutomationTriggerEvent, len(events))
	for _, event := range events {
		if _, ok := grouped[event.AutomationSyncID]; !ok {
			order = append(order, event.AutomationSyncID)
		}
		grouped[event.AutomationSyncID] = append(grouped[event.AutomationSyncID], event)
	}

	for _, syncID := range order {
		group := grouped[syncID]
		a, err := automation_repo.Automation().FindBySyncID(ctx, syncID)
		if err != nil {
			return err
		}
		if a == nil || !isExecutionDevice(a.ExecutionDeviceFingerprint, self) {
			continue
		}
		source := group[0].Source
		if !automation_entity.IsKnownTriggerSource(source) {
			continue
		}
		result, err := s.Trigger(ctx, &TriggerRequest{
			AutomationID: a.ID,
			Source:       source,
			Events:       triggerEventsOf(group),
		})
		if err != nil {
			// 排队记录已经合并到上限：不是这次事件本身的问题，也不能确认（确认就等于丢
			// 事件）。一条 warning 只说哪条自动化、多少条事件被留下，事件体 / 请求头不进
			// 日志；server 的限流与 24 小时过期规则负责收尾，租约到期后这些事件会再交回。
			if automationQueueFull(err) {
				logger.Ctx(ctx).Warn("automation_svc.pullInbox: queued run is full, leaving the events on the server",
					zap.Int64("automationId", a.ID), zap.String("automationSyncId", syncID), zap.Int("eventCount", len(group)))
				continue
			}
			// 这次没有持久处理(数据库 / 派发还没走到落记录):保持已认领,等租约到期。
			logger.Ctx(ctx).Warn("automation_svc.pullInbox: trigger inbox events failed",
				zap.Int64("automationId", a.ID), zap.String("automationSyncId", syncID), zap.Int("eventCount", len(group)), zap.Error(err))
			continue
		}
		if result == nil {
			continue
		}
		handled := make([]string, 0, len(group))
		for _, event := range group {
			if event.EventID != "" {
				handled = append(handled, event.EventID)
			}
		}
		if err := s.ackInbox(ctx, handled); err != nil {
			return err
		}
	}
	return nil
}

// automationQueueFull 报告这次触发是不是被排队运行的合并上限挡下了（见 queueEvents）。
func automationQueueFull(err error) bool {
	var httpErr *httputils.Error
	return errors.As(err, &httpErr) && httpErr.Code == code.AutomationQueueFull
}

func triggerEventsOf(events []syncwire.AutomationTriggerEvent) []TriggerEvent {
	out := make([]TriggerEvent, 0, len(events))
	for _, event := range events {
		out = append(out, TriggerEvent{
			ID: event.EventID, Source: event.Source, ReceivedAt: event.ReceivedAt,
			Headers: event.Headers, Body: event.Body,
		})
	}
	return out
}

// ReportRuns 见 AutomationSvc。只上报属于当前账号、已经同步过的自动化的运行记录;revision
// 没有前进的、别的账号留下的、本地从未同步的行一律不发。上报失败不标记游标,下一轮重试。
// 与拉取一样:只在调度器运行时工作、跑在调度器上下文上,期间再来的请求在这次结束后再跑一遍。
func (s *automationSvc) ReportRuns(_ context.Context) error {
	ctx, ok := s.accountRunContext()
	if !ok || s.reporter == nil || s.identity == nil {
		return nil
	}
	loggedIn, err := s.identity.LoggedIn(ctx)
	if err != nil {
		return err
	}
	if !loggedIn {
		return nil
	}
	accountID, err := s.identity.CurrentAccountID(ctx)
	if err != nil {
		return err
	}
	if accountID == 0 || automation_repo.AutomationRun() == nil || automation_repo.Automation() == nil {
		return nil
	}

	s.reportMu.Lock()
	if s.reportBusy {
		s.reportAgain = true
		s.reportMu.Unlock()
		return nil
	}
	s.reportBusy = true
	s.reportMu.Unlock()

	for {
		err := s.reportRunsOnce(ctx, accountID)
		if s.finishReportPass(err, ctx) {
			continue
		}
		return err
	}
}

// finishReportPass 与 finishInboxPass 同一套语义：一个临界区里决定再跑一遍还是放开。
func (s *automationSvc) finishReportPass(err error, ctx context.Context) bool {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	if err == nil && s.reportAgain && ctx.Err() == nil {
		s.reportAgain = false
		return true
	}
	s.reportBusy = false
	if err == nil || ctx.Err() != nil {
		s.reportAgain = false
	}
	return false
}

// reportRunsOnce 跑一轮上报。查询本身已经按账号 / 自动化存活 / 已同步过滤，这里只做
// 最后的安全检查与投影。
func (s *automationSvc) reportRunsOnce(ctx context.Context, accountID int64) error {
	rows, err := automation_repo.AutomationRun().ListNeedingReport(ctx, accountID, reportScanLimit)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	automations, err := automation_repo.Automation().List(ctx)
	if err != nil {
		return err
	}
	byID := make(map[int64]*automation_entity.Automation, len(automations))
	for _, a := range automations {
		byID[a.ID] = a
	}

	reports := make([]syncwire.AutomationRunReport, 0, len(rows))
	byUID := make(map[string]*automation_entity.AutomationRun, len(rows))
	for _, row := range rows {
		a := byID[row.AutomationID]
		if a == nil || a.SyncID == "" || a.SyncAccountID != accountID || a.Status != consts.ACTIVE {
			continue
		}
		if row.Revision <= row.LastReportedRevision {
			continue
		}
		report := reportOf(row, a.SyncID)
		reports = append(reports, report)
		byUID[report.RunUID] = row
	}
	if len(reports) == 0 {
		return nil
	}

	for _, batch := range reportBatches(reports) {
		if err := s.reportBatch(ctx, batch, byUID); err != nil {
			return err
		}
	}
	return nil
}

// reportBatch 上报一批。server 把整批判成坏请求（400 / 413 / 422）时拆成逐条重发：一条坏
// 记录不能挡住其它记录。单条仍被拒只记录 run id 与状态并跳过；网络错误、5xx、鉴权、
// 版本不一致与 429 仍然停下这一轮，交给下一个同步节奏重试。
func (s *automationSvc) reportBatch(ctx context.Context, batch []syncwire.AutomationRunReport,
	byUID map[string]*automation_entity.AutomationRun) error {
	result, err := s.reporter.Report(ctx, batch)
	if err != nil {
		if errors.Is(err, ErrAccountRequired) {
			return nil
		}
		var rejected *ServerError
		if errors.As(err, &rejected) && rejected.BadRequest() {
			if len(batch) > 1 {
				for _, report := range batch {
					if splitErr := s.reportBatch(ctx, []syncwire.AutomationRunReport{report}, byUID); splitErr != nil {
						return splitErr
					}
				}
				return nil
			}
			logger.Ctx(ctx).Warn("automation_svc.ReportRuns: run rejected by server, skipping it",
				zap.String("runUid", batch[0].RunUID), zap.String("status", batch[0].Status),
				zap.Int("statusCode", rejected.StatusCode), zap.Int("code", rejected.Code))
			// 游标推进到这一版，下一轮不再发它：坏请求不会因为重试而变好，留着只会
			// 每一轮再撞一次同样的墙。
			if row := byUID[batch[0].RunUID]; row != nil {
				if err := automation_repo.AutomationRun().MarkReported(ctx, row.ID, row.Revision); err != nil {
					logger.Ctx(ctx).Warn("automation_svc.ReportRuns: skip rejected run failed",
						zap.Int64("runId", row.ID), zap.Error(err))
				}
				delete(byUID, batch[0].RunUID)
			}
			return nil
		}
		return err
	}
	if result == nil {
		return nil
	}
	for _, uid := range append(append([]string(nil), result.Accepted...), result.Gone...) {
		row := byUID[uid]
		if row == nil {
			continue
		}
		if err := automation_repo.AutomationRun().MarkReported(ctx, row.ID, row.Revision); err != nil {
			logger.Ctx(ctx).Warn("automation_svc.ReportRuns: advance report cursor failed",
				zap.Int64("runId", row.ID), zap.Int64("revision", row.Revision), zap.Error(err))
		}
		delete(byUID, uid)
	}
	return nil
}

// reportOf 把一条本地记录投影成上报结构:prompt / reason 按共享上限裁剪,条目不回传 payload。
func reportOf(row *automation_entity.AutomationRun, automationSyncID string) syncwire.AutomationRunReport {
	report := syncwire.AutomationRunReport{
		RunUID: row.RunUID, Revision: row.Revision, AutomationSyncID: automationSyncID,
		Status: row.RunStatus, Trigger: row.TriggerSource,
		FiredAt: row.FiredAt, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		DurationMs: row.DurationMs, ItemCount: row.ItemCount,
		Prompt:         syncwire.TruncateAutomationReportText(row.Prompt),
		Reason:         syncwire.TruncateAutomationReportText(row.Reason),
		ConversationID: row.ConversationID, SessionTitle: row.SessionTitle,
		SessionDeviceFingerprint: string(row.SessionDeviceFingerprint), SessionDeviceName: row.SessionDeviceName,
		Items: []syncwire.AutomationRunReportItem{},
	}
	if strings.TrimSpace(row.ItemsJSON) != "" {
		var items []automation_entity.Item
		if err := json.Unmarshal([]byte(row.ItemsJSON), &items); err == nil {
			for _, item := range items {
				report.Items = append(report.Items, syncwire.AutomationRunReportItem{Title: item.Title, DedupeKey: item.DedupeKey})
			}
		}
	}
	return report
}

// reportBatches 按条数与请求正文上限分批;单条本身就超限时独占一批,让 server 明确拒绝,
// 不在客户端无限堆积。
func reportBatches(reports []syncwire.AutomationRunReport) [][]syncwire.AutomationRunReport {
	out := make([][]syncwire.AutomationRunReport, 0, len(reports)/syncwire.AutomationReportMaxRuns+1)
	batch := make([]syncwire.AutomationRunReport, 0, syncwire.AutomationReportMaxRuns)
	size := len(`{"runs":[]}`)
	for _, report := range reports {
		raw, err := json.Marshal(report)
		if err != nil {
			continue
		}
		add := len(raw) + 1
		if len(batch) > 0 && (len(batch) >= syncwire.AutomationReportMaxRuns || size+add > syncwire.AutomationReportRequestLimit) {
			out = append(out, batch)
			batch = make([]syncwire.AutomationRunReport, 0, syncwire.AutomationReportMaxRuns)
			size = len(`{"runs":[]}`)
		}
		batch = append(batch, report)
		size += add
	}
	if len(batch) > 0 {
		out = append(out, batch)
	}
	return out
}

// scheduleReport 在运行记录变化后安排一次防抖上报。调度器没起(还没确认是主实例)时什么都不做:
// 记录留在本地,等调度器起来的那一轮节奏补报。
func (s *automationSvc) scheduleReport() {
	if s.reporter == nil {
		return
	}
	ctx := s.schedulerContext()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	if s.reportTimer != nil {
		s.reportTimer.Stop()
	}
	s.reportTimer = time.AfterFunc(reportDebounce, func() {
		s.reportMu.Lock()
		s.reportTimer = nil
		s.reportMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if err := s.ReportRuns(ctx); err != nil {
			logger.Ctx(ctx).Debug("automation_svc.scheduleReport: report failed, retry on the next cadence", zap.Error(err))
		}
	})
}

// schedulerContext 是调度器的长期上下文;还没启动时返回 nil。
func (s *automationSvc) schedulerContext() context.Context {
	s.sched.mu.Lock()
	defer s.sched.mu.Unlock()
	return s.sched.runCtx
}

// stopReportTimer 停掉防抖定时器(调度器停止时),不再发新请求。
func (s *automationSvc) stopReportTimer() {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	if s.reportTimer != nil {
		s.reportTimer.Stop()
		s.reportTimer = nil
	}
}

// NotifyAccountConnected 在登录成功或账号通道(重)连上时调:调度器在跑就立刻拉一次收件箱并
// 重试一次上报;调度器没起(非主实例)时什么都不做,与调度器的启动门一致。
func NotifyAccountConnected(ctx context.Context) {
	s, ok := defaultSvc.(*automationSvc)
	if !ok || !s.schedulerRunning() {
		return
	}
	go func() {
		if err := s.PullInbox(ctx); err != nil {
			logger.Ctx(ctx).Debug("automation_svc.NotifyAccountConnected: pull inbox failed", zap.Error(err))
		}
		if err := s.ReportRuns(ctx); err != nil {
			logger.Ctx(ctx).Debug("automation_svc.NotifyAccountConnected: report runs failed", zap.Error(err))
		}
	}()
}

// NotifyInbox 是账号通道上「这台设备有自动化收件箱事件待拉取」的提醒口(sync_svc 已经
// 按本机指纹筛过帧)。与其它 Notify* 一样只在调度器运行时工作:退出中 / 非主实例不上手。
// 在这里同步拉取(调用方 sync_svc 已经把提醒放到后台),单飞与登录判定都在 PullInbox 里,
// 不另做一层。
func NotifyInbox(ctx context.Context) {
	s, ok := defaultSvc.(*automationSvc)
	if !ok || !s.schedulerRunning() {
		return
	}
	if err := s.PullInbox(ctx); err != nil {
		logger.Ctx(ctx).Debug("automation_svc.NotifyInbox: pull inbox failed", zap.Error(err))
	}
}

// NotifyCadence 是同步节奏上的兜底口:每个同步周期拉一次收件箱、重试一次上报。它与
// NotifyAccountConnected 一样只在调度器运行时工作。
func NotifyCadence(ctx context.Context) {
	s, ok := defaultSvc.(*automationSvc)
	if !ok || !s.schedulerRunning() {
		return
	}
	if err := s.PullInbox(ctx); err != nil {
		logger.Ctx(ctx).Debug("automation_svc.NotifyCadence: pull inbox failed", zap.Error(err))
	}
	if err := s.ReportRuns(ctx); err != nil {
		logger.Ctx(ctx).Debug("automation_svc.NotifyCadence: report runs failed", zap.Error(err))
	}
}

// schedulerRunning 报告调度器此刻是否在跑。
func (s *automationSvc) schedulerRunning() bool {
	ctx := s.schedulerContext()
	return ctx != nil && ctx.Err() == nil
}

// ListExecDevices 见 AutomationSvc。
func (s *automationSvc) ListExecDevices(ctx context.Context) ([]*AutomationExecutionDevice, error) {
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		return nil, err
	}
	if !vc.loggedIn {
		return nil, nil
	}
	devices, err := s.identity.DesktopDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*AutomationExecutionDevice, 0, len(devices))
	for _, d := range devices {
		out = append(out, &AutomationExecutionDevice{
			Fingerprint: d.Fingerprint, Name: d.Name, Online: d.Online, IsCurrent: d.Fingerprint == vc.self,
		})
	}
	return out, nil
}

// GetWebhook 见 AutomationSvc。
func (s *automationSvc) GetWebhook(ctx context.Context, automationID int64) (*AutomationWebhook, error) {
	a, err := s.webhookTarget(ctx, automationID)
	if err != nil {
		return nil, err
	}
	return s.openWebhook(ctx, a.SyncID)
}

// RotateWebhook 见 AutomationSvc。
func (s *automationSvc) RotateWebhook(ctx context.Context, automationID int64) (*AutomationWebhook, error) {
	a, err := s.webhookTarget(ctx, automationID)
	if err != nil {
		return nil, err
	}
	hook, err := s.remote.RotateWebhook(ctx, a.SyncID)
	if err != nil {
		return nil, s.accountError(ctx, err)
	}
	return webhookView(hook), nil
}

// SetWebhookSecret 见 AutomationSvc。secret 只交给 server,不落本地、不进日志。
func (s *automationSvc) SetWebhookSecret(ctx context.Context, automationID int64, secret string) (*AutomationWebhook, error) {
	a, err := s.webhookTarget(ctx, automationID)
	if err != nil {
		return nil, err
	}
	hook, err := s.remote.SetWebhookSecret(ctx, a.SyncID, secret)
	if err != nil {
		return nil, s.accountError(ctx, err)
	}
	return webhookView(hook), nil
}

func (s *automationSvc) openWebhook(ctx context.Context, syncID string) (*AutomationWebhook, error) {
	hook, err := s.remote.OpenWebhook(ctx, syncID)
	if err != nil {
		return nil, s.accountError(ctx, err)
	}
	return webhookView(hook), nil
}

func webhookView(hook *syncwire.AutomationWebhook) *AutomationWebhook {
	if hook == nil {
		return &AutomationWebhook{}
	}
	return &AutomationWebhook{URL: hook.URL, HasSecret: hook.HasSecret}
}

// webhookTarget 校验 Webhook 管理的前置条件,与远程运行 / 读运行记录共用 accountTarget。
func (s *automationSvc) webhookTarget(ctx context.Context, automationID int64) (*automation_entity.Automation, error) {
	a, _, err := s.accountTarget(ctx, automationID, true)
	if err != nil {
		return nil, err
	}
	if s.remote == nil {
		logger.Ctx(ctx).Error("automation_svc.webhookTarget: RemoteAutomations is not configured")
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}
	return a, nil
}

// accountTarget 是「对另一台设备执行的自动化做账号侧动作」的共同前置条件:登录着、自动化
// 存在，并且已经同步到**当前**账号（换账号之后不能拿上一个账号的同步标识去动别人的对象）。
func (s *automationSvc) accountTarget(ctx context.Context, automationID int64, withDevices bool) (*automation_entity.Automation, *viewContext, error) {
	vc, err := s.loadViewContext(ctx, withDevices)
	if err != nil {
		return nil, nil, err
	}
	if !vc.loggedIn {
		return nil, nil, i18n.NewError(ctx, code.AutomationLoginRequired)
	}
	a, err := s.require(ctx, automationID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.requireSynced(ctx, a); err != nil {
		return nil, nil, err
	}
	return a, vc, nil
}

// requireSynced 校验这条自动化属于当前账号。没同步时交回可重试的专用错误，而不是把
// server 上的 404 直接透给用户。
func (s *automationSvc) requireSynced(ctx context.Context, a *automation_entity.Automation) error {
	if s.identity == nil {
		return i18n.NewError(ctx, code.OperationFailed)
	}
	accountID, err := s.identity.CurrentAccountID(ctx)
	if err != nil {
		return err
	}
	if a.SyncID == "" || accountID == 0 || a.SyncAccountID != accountID {
		return i18n.NewError(ctx, code.AutomationNotSynced)
	}
	return nil
}

// remoteTrigger 把一次「由别的设备执行」的立即运行交给 server 收件箱。
func (s *automationSvc) remoteTrigger(ctx context.Context, a *automation_entity.Automation) (*TriggerResult, error) {
	if s.remote == nil {
		logger.Ctx(ctx).Error("automation_svc.remoteTrigger: RemoteAutomations is not configured",
			zap.Int64("automationId", a.ID))
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}
	if err := s.requireSynced(ctx, a); err != nil {
		return nil, err
	}
	result, err := s.remote.RequestRun(ctx, a.SyncID)
	if err != nil {
		return nil, s.accountError(ctx, err)
	}
	res := &TriggerResult{Outcome: TriggerOutcomeSent, Status: automation_entity.RunStatusQueued}
	if result != nil {
		res.DeviceName = result.Device.Name
		res.DeviceOnline = result.Device.Online
	}
	return res, nil
}

// localizedCause 把本地化错误与原始错误一起保留:界面按本地化错误显示,日志 / errors.Is
// 仍能追到 server 状态或底层网络错误。
type localizedCause struct {
	localized error
	cause     error
}

func (e *localizedCause) Error() string   { return e.localized.Error() }
func (e *localizedCause) Unwrap() []error { return []error{e.localized, e.cause} }

// accountError 是账号侧错误对用户的唯一出口:未登录、server 不可达、server 自己的原话、
// 否则一句通用的「server 拒绝了」。原始错误留在 wrap 里供日志与判定。
func (s *automationSvc) accountError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	logger.Ctx(ctx).Debug("automation_svc.accountError: account request failed", zap.Error(err))
	var localized error
	switch {
	case errors.Is(err, ErrAccountRequired):
		localized = i18n.NewError(ctx, code.AutomationLoginRequired)
	case errors.Is(err, ErrAccountClientMissing):
		localized = i18n.NewError(ctx, code.OperationFailed)
	case errors.Is(err, ErrAccountServerUnreachable):
		localized = i18n.NewError(ctx, code.ServerUnreachable)
	default:
		var rejected *ServerError
		if errors.As(err, &rejected) {
			switch {
			case rejected.StatusCode == http.StatusUnauthorized:
				localized = i18n.NewError(ctx, code.AutomationLoginRequired)
			case strings.TrimSpace(rejected.Message) != "":
				localized = i18n.NewError(ctx, code.AutomationServerRejected, rejected.Message)
			default:
				localized = i18n.NewError(ctx, code.AutomationServerRefused)
			}
		} else {
			localized = i18n.NewError(ctx, code.AutomationServerRefused)
		}
	}
	return &localizedCause{localized: localized, cause: err}
}
