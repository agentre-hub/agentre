package automation_svc

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

const (
	// maxConcurrentScripts 是全局同时跑数据源脚本的上限：不同自动化可以并行，但不能无限开进程。
	maxConcurrentScripts = 4
	// remoteEventScanLimit 是远程事件去重时回看多少条最近运行记录。
	remoteEventScanLimit = 200
	// scriptTailMaxBytes 是脚本失败原因里保留的 stderr / stdout 尾部字节数。
	scriptTailMaxBytes = 4096
	// terminalWriteMaxAttempts / terminalWriteBaseDelay 是收尾状态写库失败时的有界重试。
	terminalWriteMaxAttempts = 5
	terminalWriteBaseDelay   = 100 * time.Millisecond
	// maxQueuedEvents / maxQueuedEventBytes 是一条排队运行能合并的触发事件上限（条数 /
	// 落库的 JSON 字节）。上一次运行的会话可能挂着等人过夜，期间每个 Webhook 都被收下并
	// 并进同一条排队记录：一条泄露的 Webhook 地址按 server 的限流（60 次/分、每次 256 KiB）
	// 能往本地库里写上好几个 GB，而每次合并都要重写整个数组。两个数字都只在这里出现，
	// 超限的那次触发整批拒绝（见 queueEvents），事件留在 server 上按它自己的 429 与 24 小时
	// 过期规则收尾 —— 不丢事件。
	maxQueuedEvents     = 200
	maxQueuedEventBytes = 8 << 20
)

// automationLocks 是「按自动化串行决策」的键控锁：同一自动化同时只允许一个触发在跑，
// 不同自动化之间互不阻塞。用完即释放，不留下长期存在的锁对象。
type automationLocks struct {
	mu    sync.Mutex
	locks map[int64]*automationLock
}

type automationLock struct {
	mu   sync.Mutex
	refs int
}

func (l *automationLocks) acquire(id int64) func() {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = map[int64]*automationLock{}
	}
	entry := l.locks[id]
	if entry == nil {
		entry = &automationLock{}
		l.locks[id] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.locks, id)
		}
		l.mu.Unlock()
	}
}

// Trigger 触发一次运行。只有执行设备能触发；非执行设备上的调用改走 server 收件箱，
// 这里交回一个专用错误让上层分流。
func (s *automationSvc) Trigger(ctx context.Context, req *TriggerRequest) (*TriggerResult, error) {
	if req == nil || req.AutomationID <= 0 || !automation_entity.IsKnownTriggerSource(req.Source) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, req.AutomationID)
	if err != nil {
		return nil, err
	}
	if !isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
		return nil, i18n.NewError(ctx, code.AutomationNotExecutionDevice)
	}
	if s.starter == nil {
		logger.Ctx(ctx).Error("automation_svc.Trigger: SessionStarter is not configured",
			zap.Int64("automationId", a.ID))
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}

	unlock := s.locks.acquire(req.AutomationID)
	defer unlock()
	// 等锁期间定义 / 执行设备可能已经变了（上一次运行刚保存了新的 state、用户改了提示词、
	// 或者自动化被删除 / 换到别的设备）：拿到锁之后重新读一次，不用排队前那份。
	a, err = s.require(ctx, req.AutomationID)
	if err != nil {
		return nil, err
	}
	if !isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
		return nil, i18n.NewError(ctx, code.AutomationNotExecutionDevice)
	}
	return s.triggerLocked(ctx, a, req)
}

// RunNow 是界面的「立即运行」：本机是执行设备时走本机触发管线，否则交给 server 收件箱
// （连同执行设备的名字与在线状态一起交回，界面据此写「已发送给 <设备名>」）。
func (s *automationSvc) RunNow(ctx context.Context, automationID int64) (*TriggerResult, error) {
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, automationID)
	if err != nil {
		return nil, err
	}
	if isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
		return s.Trigger(ctx, &TriggerRequest{AutomationID: automationID, Source: automation_entity.TriggerManual})
	}
	if !vc.loggedIn {
		return nil, i18n.NewError(ctx, code.AutomationLoginRequired)
	}
	return s.remoteTrigger(ctx, a)
}

// triggerLocked 在「这条自动化的锁」里做完全部决定：忙不忙、跳过 / 排队 / 合并、跑脚本
// 与派发。持有锁到会话真正开始（或失败）为止，所以两个同时到达的触发不会都开一轮。
func (s *automationSvc) triggerLocked(ctx context.Context, a *automation_entity.Automation, req *TriggerRequest) (*TriggerResult, error) {
	now := s.clock.Now()
	events, err := s.freshEvents(ctx, a.ID, req.Events)
	if err != nil {
		return nil, err
	}
	// 收件箱至少投递一次：全部事件都已经落进最近记录 = 这次投递已经处理过，直接算已确认。
	if len(req.Events) > 0 && len(events) == 0 {
		res := &TriggerResult{Outcome: TriggerOutcomeNoItems, Status: automation_entity.RunStatusNoItems}
		s.logOutcome(ctx, a.ID, 0, req.Source, res, 0)
		return res, nil
	}

	active, queued, err := s.unfinishedFor(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	if active != nil || queued != nil {
		return s.deferRun(ctx, a, req, events, active, queued, now)
	}
	return s.startRun(ctx, a, nil, req.Source, events, now)
}

// deferRun 处理「上一次运行还没收尾」：定时直接记跳过，其他来源排队；已经有一条排队
// 记录时把事件并进去（超出合并上限的那次整批拒绝），不新增记录。
func (s *automationSvc) deferRun(ctx context.Context, a *automation_entity.Automation, req *TriggerRequest,
	events []TriggerEvent, active, queued *automation_entity.AutomationRun, now int64) (*TriggerResult, error) {
	if req.Source == automation_entity.TriggerSchedule {
		reason := s.busyReason(ctx, active, queued)
		run := newRun(a.ID, req.Source, now)
		run.RunStatus = automation_entity.RunStatusSkipped
		run.FinishedAt = now
		run.Reason = reason
		if err := automation_repo.AutomationRun().Create(ctx, run); err != nil {
			return nil, err
		}
		s.publish(a.ID)
		res := &TriggerResult{Outcome: TriggerOutcomeSkipped, RunID: run.ID, Status: run.RunStatus, Reason: reason}
		s.logOutcome(ctx, a.ID, run.ID, req.Source, res, 0)
		if active == nil && queued != nil {
			// 只有一条排队记录、没有在跑的运行：它可能上次启动失败卡住了，顺手再启动。
			go s.startQueuedRun(s.lifetime(), queued.AutomationID, queued.ID)
		}
		return res, nil
	}

	var pending []TriggerEvent
	if queued != nil {
		pending = parseEvents(queued.PendingEventsJSON)
	}
	// 合并前先量一次：超上限就整批拒绝，一个字节都不写（事件还在 server 的收件箱里，
	// 收件箱拉取据此不确认这一组）。只合并零条事件的本机触发永远不会撞上上限。
	eventsJSON, ok := queueEvents(pending, events)
	if !ok {
		return nil, i18n.NewError(ctx, code.AutomationQueueFull)
	}

	if queued != nil {
		queued.PendingEventsJSON = eventsJSON
		if err := automation_repo.AutomationRun().Update(ctx, queued); err != nil {
			return nil, err
		}
		s.publish(a.ID)
		res := &TriggerResult{Outcome: TriggerOutcomeMerged, RunID: queued.ID, Status: queued.RunStatus}
		s.logOutcome(ctx, a.ID, queued.ID, req.Source, res, len(events))
		if active == nil {
			// 排队记录没有在跑的运行挡着：它可能上次启动失败卡住了，这里把它再启动一次。
			// startQueuedRun 会在锁里重新确认状态，所以并发触发 / 下一轮 tick 不会启动两次。
			go s.startQueuedRun(s.lifetime(), queued.AutomationID, queued.ID)
		}
		return res, nil
	}

	run := newRun(a.ID, req.Source, now)
	run.RunStatus = automation_entity.RunStatusQueued
	run.PendingEventsJSON = eventsJSON
	if err := automation_repo.AutomationRun().Create(ctx, run); err != nil {
		return nil, err
	}
	s.publish(a.ID)
	res := &TriggerResult{Outcome: TriggerOutcomeQueued, RunID: run.ID, Status: run.RunStatus}
	s.logOutcome(ctx, a.ID, run.ID, req.Source, res, len(events))
	return res, nil
}

// queueEvents 把这次到的触发事件并进排队记录的事件数组，并交回要落库的那份 JSON；超出
// maxQueuedEvents / maxQueuedEventBytes 时交回 false，调用方在写任何东西之前就拒绝这次触发。
// 上限按合并后的整份数组算（记录里已有的 + 这次的），所以一条快满的记录不会被一个事件写成
// 无限大；数组只序列化这一次，合并与上限量的是同一份字节。
func queueEvents(pending, incoming []TriggerEvent) (string, bool) {
	// 没有新事件（本机手动 / MCP / agrctl 的触发）不会让数组变大，也就不算合并：
	// 旧版本写下的、已经超出上限的排队记录也照样让这些触发继续。
	if len(incoming) == 0 {
		return string(marshalEvents(pending)), true
	}
	merged := make([]TriggerEvent, 0, len(pending)+len(incoming))
	merged = append(merged, pending...)
	merged = append(merged, incoming...)
	if len(merged) > maxQueuedEvents {
		return "", false
	}
	raw := marshalEvents(merged)
	if len(raw) > maxQueuedEventBytes {
		return "", false
	}
	return string(raw), true
}

// startRun 跑数据源、渲染提示词并派发一次会话。run 为 nil 表示全新触发（按结果决定要不要
// 建记录）；非 nil 是已经开始执行的排队记录（沿用同一个 id）。
func (s *automationSvc) startRun(ctx context.Context, a *automation_entity.Automation,
	run *automation_entity.AutomationRun, source string, events []TriggerEvent, firedAt int64) (*TriggerResult, error) {
	res, err := s.runSource(ctx, a, source, events)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()

	if res.Failed {
		if run == nil {
			run = newRun(a.ID, source, firedAt)
		}
		run.RunStatus = automation_entity.RunStatusScriptFailed
		run.FinishedAt = now
		run.DurationMs = res.DurationMs
		run.Reason = scriptFailureReason(ctx, res)
		run.ItemsJSON = "[]"
		run.ItemCount = 0
		run.PendingEventsJSON = string(marshalEvents(events))
		if err := s.saveRun(ctx, run); err != nil {
			return nil, err
		}
		s.touchChecked(ctx, a.ID, now)
		s.publish(a.ID)
		result := &TriggerResult{Outcome: TriggerOutcomeScriptFailed, RunID: run.ID, Status: run.RunStatus, Reason: run.Reason}
		s.logOutcome(ctx, a.ID, run.ID, source, result, 0)
		return result, nil
	}

	// 没有新条目：不写记录、不调用 Agent，只更新上次检查。
	// 包含两种情形：开启了数据源但脚本没有产出新条目；未开启数据源但到来的远程 / Webhook
	// 事件全部已被去重（例如 GitHub 重投同一个 X-GitHub-Delivery）。未开数据源的定时 / 手动
	// 触发本来就没有事件，仍直接调用 Agent。
	allEventsDeduped := len(res.Items) > 0 &&
		source != automation_entity.TriggerManual &&
		source != automation_entity.TriggerSchedule
	if (res.Ran || allEventsDeduped) && len(res.NewItems) == 0 {
		if err := automation_repo.Automation().TouchLastChecked(ctx, a.ID, now); err != nil {
			return nil, err
		}
		s.publish(a.ID)
		result := &TriggerResult{Outcome: TriggerOutcomeNoItems, Status: automation_entity.RunStatusNoItems}
		if run != nil {
			run.RunStatus = automation_entity.RunStatusNoItems
			run.FinishedAt = now
			run.ItemsJSON = "[]"
			run.ItemCount = 0
			run.PendingEventsJSON = string(marshalEvents(events))
			if err := automation_repo.AutomationRun().Update(ctx, run); err != nil {
				return nil, err
			}
			s.publish(a.ID)
			result.RunID = run.ID
		}
		s.logOutcome(ctx, a.ID, result.RunID, source, result, 0)
		return result, nil
	}

	items := res.NewItems
	if run == nil {
		run = newRun(a.ID, source, firedAt)
	}
	run.RunStatus = automation_entity.RunStatusRunning
	run.StartedAt = now
	run.ItemsJSON = marshalRunItems(items)
	run.ItemCount = len(items)
	run.Prompt = automation_entity.RenderPrompt(a.Prompt, entityItems(items), firedAt, a.ScheduleTimezone)
	run.PendingEventsJSON = string(marshalEvents(events))
	// 先把记录写成「运行中」再派发：进程在派发中途挂掉时，重启只会把它收为出错，
	// 不会因为看不到记录而再开一轮。
	if err := s.saveRun(ctx, run); err != nil {
		return nil, err
	}
	s.publish(a.ID)
	logger.Ctx(ctx).Info("automation_svc.startRun: run started",
		zap.Int64("automationId", a.ID), zap.Int64("runId", run.ID),
		zap.String("trigger", source), zap.Int("itemCount", run.ItemCount))

	title := sessionTitle(a.Name, firedAt, a.ScheduleTimezone)
	started, startErr := s.starter.Start(ctx, StartRequest{
		AgentID:           a.AgentID,
		ProjectID:         a.ProjectID,
		EngineProfileID:   a.EngineProfileID,
		DeviceFingerprint: a.SessionDeviceFingerprint,
		LLMProviderKey:    a.LLMProviderKey,
		LLMModelKey:       a.LLMModelKey,
		PermissionMode:    a.PermissionMode,
		Title:             title,
		Prompt:            run.Prompt,
	})
	if startErr != nil {
		run.RunStatus = automation_entity.RunStatusDispatchFailed
		run.Reason = startErr.Error()
		failedAt := s.clock.Now()
		run.FinishedAt = failedAt
		if run.StartedAt > 0 && failedAt > run.StartedAt {
			run.DurationMs = failedAt - run.StartedAt
		}
		bookCtx := context.WithoutCancel(ctx)
		if err := automation_repo.AutomationRun().Update(bookCtx, run); err != nil {
			logger.Ctx(ctx).Error("automation_svc.startRun: record dispatch failure failed",
				zap.Int64("automationId", a.ID), zap.Int64("runId", run.ID), zap.Error(err))
		}
		// 脚本已真实跑过，即便派发失败也要更新「上次检查」（去重与 state 仍不落库）。
		if res.Ran {
			s.touchChecked(bookCtx, a.ID, now)
		}
		s.publish(a.ID)
		result := &TriggerResult{Outcome: TriggerOutcomeDispatchFailed, RunID: run.ID, Status: run.RunStatus, Reason: run.Reason}
		s.logOutcome(ctx, a.ID, run.ID, source, result, len(items))
		return result, nil
	}

	run.SessionID = started.SessionID
	run.ConversationID = started.ConversationID
	run.SessionTitle = orDefault(started.Title, title)
	run.SessionDeviceFingerprint = started.DeviceFingerprint
	run.SessionDeviceName = started.DeviceName
	// 会话已经起来了：后面这些记账必须落库，调用方的上下文刚被取消（关停 / 请求取消）
	// 也不能跳过，否则恢复会把活着的会话收成出错、下一次触发又会把同样的条目再发一遍。
	bookCtx := context.WithoutCancel(ctx)
	// 记录写失败只记日志，绝不因为写失败再开一轮。
	if err := automation_repo.AutomationRun().Update(bookCtx, run); err != nil {
		logger.Ctx(ctx).Error("automation_svc.startRun: record session failed",
			zap.Int64("automationId", a.ID), zap.Int64("runId", run.ID), zap.Error(err))
	}
	s.publish(a.ID)
	// 派发成功后才写去重与 state；这两步失败也只记日志，跟随照常。
	if err := automation_repo.AutomationSeenKey().InsertIgnore(bookCtx, a.ID, dedupeKeys(items)); err != nil {
		logger.Ctx(ctx).Error("automation_svc.startRun: write seen keys failed",
			zap.Int64("automationId", a.ID), zap.Int64("runId", run.ID), zap.Error(err))
	}
	if err := automation_repo.Automation().UpdateSourceState(bookCtx, a.ID, now, res.State); err != nil {
		logger.Ctx(ctx).Error("automation_svc.startRun: write state failed",
			zap.Int64("automationId", a.ID), zap.Int64("runId", run.ID), zap.Error(err))
	}
	s.publish(a.ID)

	result := &TriggerResult{Outcome: TriggerOutcomeStarted, RunID: run.ID, Status: run.RunStatus}
	s.logOutcome(ctx, a.ID, run.ID, source, result, len(items))
	if started.Outcome != nil {
		go s.follow(s.lifetime(), run, started.Outcome)
	}
	return result, nil
}

// follow 跟随一次会话直到终态。通道没交终态就关闭 = 进程关停：记录保持未收尾，交给下次
// 启动恢复；上下文取消（调度器停止）同样不写任何终态。
func (s *automationSvc) follow(ctx context.Context, run *automation_entity.AutomationRun, outcome <-chan SessionState) {
	if outcome == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case state, ok := <-outcome:
			if !ok {
				return
			}
			if ctx.Err() != nil {
				return
			}
			if state.Phase.IsTerminal() {
				s.finishRun(ctx, run, state)
				return
			}
			if state.Phase != SessionPhaseRunning && state.Phase != SessionPhaseWaiting {
				continue
			}
			s.updateRunPhase(ctx, run, state.Phase)
		}
	}
}

// updateRunPhase 只记「运行中 / 等你处理」的来回切换。
func (s *automationSvc) updateRunPhase(ctx context.Context, run *automation_entity.AutomationRun, phase SessionPhase) {
	if run.RunStatus == string(phase) {
		return
	}
	run.RunStatus = string(phase)
	if err := automation_repo.AutomationRun().Update(ctx, run); err != nil {
		logger.Ctx(ctx).Warn("automation_svc.updateRunPhase: update failed",
			zap.Int64("automationId", run.AutomationID), zap.Int64("runId", run.ID), zap.Error(err))
		return
	}
	s.publish(run.AutomationID)
}

// finishRun 收尾一条运行，并在同一条自动化的锁里检查有没有排队记录：有就在释放锁后
// 启动它（同一个 id、事件进脚本 stdin）。锁保证「收尾」与「新的触发看到忙」不会交错。
func (s *automationSvc) finishRun(ctx context.Context, run *automation_entity.AutomationRun, state SessionState) {
	unlock := s.locks.acquire(run.AutomationID)
	defer unlock()
	// 调度器已经取消 / 记录已经收尾：不写终态（关停时留下的记录交给下次启动恢复）。
	if ctx.Err() != nil || run.IsTerminal() {
		return
	}

	now := s.clock.Now()
	run.RunStatus = string(state.Phase)
	run.FinishedAt = now
	if state.Phase == SessionPhaseFailed {
		run.Reason = state.Error
	}
	if run.StartedAt > 0 && now > run.StartedAt {
		run.DurationMs = now - run.StartedAt
	}
	if err := s.updateTerminalState(ctx, run); err != nil {
		logger.Ctx(ctx).Warn("automation_svc.finishRun: terminal state write failed",
			zap.Int64("automationId", run.AutomationID), zap.Int64("runId", run.ID), zap.Error(err))
		return
	}
	s.publish(run.AutomationID)
	s.logOutcome(ctx, run.AutomationID, run.ID, run.TriggerSource,
		&TriggerResult{Outcome: run.RunStatus, Status: run.RunStatus, Reason: run.Reason}, run.ItemCount)

	_, queued, err := s.unfinishedFor(ctx, run.AutomationID)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.finishRun: list unfinished failed",
			zap.Int64("automationId", run.AutomationID), zap.Error(err))
		return
	}
	if queued != nil {
		go s.startQueuedRun(s.lifetime(), queued.AutomationID, queued.ID)
	}
}

// updateTerminalState 把收尾状态写进运行记录，写失败时有界重试：数据库短暂不可用时
// 不需要重启应用就能把记录收尾；等待可被上下文取消（关停时留下的记录仍算未收尾）。
func (s *automationSvc) updateTerminalState(ctx context.Context, run *automation_entity.AutomationRun) error {
	delay := terminalWriteBaseDelay
	for attempt := 1; ; attempt++ {
		err := automation_repo.AutomationRun().Update(ctx, run)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt >= terminalWriteMaxAttempts {
			return err
		}
		wait := s.retryWait
		if wait == nil {
			wait = sleepRetry
		}
		if !wait(ctx, delay) {
			return ctx.Err()
		}
		delay *= 2
	}
}

// sleepRetry 是默认的重试等待：定时器与上下文取消二选一。
func sleepRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// startQueuedRun 开始一条排队记录：重新在锁里确认它还在排队，然后把它的合并事件交给
// 脚本。任何失败都只记日志、让它留在排队里，由下一次触发或调度器 tick 再试。
func (s *automationSvc) startQueuedRun(ctx context.Context, automationID, runID int64) {
	unlock := s.locks.acquire(automationID)
	defer unlock()
	if ctx.Err() != nil {
		return
	}
	a, err := automation_repo.Automation().Find(ctx, automationID)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.startQueuedRun: find automation failed",
			zap.Int64("automationId", automationID), zap.Error(err))
		return
	}
	if a == nil {
		return
	}
	run, err := automation_repo.AutomationRun().Find(ctx, runID)
	if err != nil || run == nil {
		if err != nil {
			logger.Ctx(ctx).Warn("automation_svc.startQueuedRun: find run failed",
				zap.Int64("runId", runID), zap.Error(err))
		}
		return
	}
	if run.RunStatus != automation_entity.RunStatusQueued {
		return
	}
	if _, err := s.startRun(ctx, a, run, run.TriggerSource, parseEvents(run.PendingEventsJSON), run.FiredAt); err != nil {
		logger.Ctx(ctx).Warn("automation_svc.startQueuedRun: start queued run failed",
			zap.Int64("automationId", automationID), zap.Int64("runId", runID), zap.Error(err))
	}
}

// unfinishedFor 取这条自动化未收尾的记录：运行中 / 等你处理的那条与排队的那条（最多各一条）。
func (s *automationSvc) unfinishedFor(ctx context.Context, automationID int64) (
	active, queued *automation_entity.AutomationRun, err error) {
	rows, err := automation_repo.AutomationRun().ListUnfinished(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		if row.AutomationID != automationID {
			continue
		}
		if row.RunStatus == automation_entity.RunStatusQueued {
			if queued == nil {
				queued = row
			}
			continue
		}
		if active == nil {
			active = row
		}
	}
	return active, queued, nil
}

// freshEvents 丢掉最近记录里已经出现过的远程事件（至少一次投递），并保持到达顺序。
func (s *automationSvc) freshEvents(ctx context.Context, automationID int64, events []TriggerEvent) ([]TriggerEvent, error) {
	if len(events) == 0 {
		return nil, nil
	}
	rows, err := automation_repo.AutomationRun().ListByAutomation(ctx, automationID, remoteEventScanLimit)
	if err != nil {
		return nil, err
	}
	known := map[string]struct{}{}
	for _, row := range rows {
		for _, ev := range parseEvents(row.PendingEventsJSON) {
			if ev.ID != "" {
				known[ev.ID] = struct{}{}
			}
		}
	}
	out := make([]TriggerEvent, 0, len(events))
	for _, ev := range events {
		if ev.ID != "" {
			if _, seen := known[ev.ID]; seen {
				continue
			}
			known[ev.ID] = struct{}{}
		}
		out = append(out, ev)
	}
	return out, nil
}

func (s *automationSvc) busyReason(ctx context.Context, active, queued *automation_entity.AutomationRun) string {
	if active != nil {
		name := strings.TrimSpace(active.SessionTitle)
		if name == "" {
			name = strconv.FormatInt(active.ID, 10)
		}
		return i18n.T(ctx, code.AutomationSkippedRunning, name)
	}
	if queued != nil {
		return i18n.T(ctx, code.AutomationSkippedQueued)
	}
	return ""
}

func (s *automationSvc) saveRun(ctx context.Context, run *automation_entity.AutomationRun) error {
	if run.ID == 0 {
		run.Status = consts.ACTIVE
		return automation_repo.AutomationRun().Create(ctx, run)
	}
	return automation_repo.AutomationRun().Update(ctx, run)
}

func (s *automationSvc) touchChecked(ctx context.Context, automationID, at int64) {
	if err := automation_repo.Automation().TouchLastChecked(ctx, automationID, at); err != nil {
		logger.Ctx(ctx).Warn("automation_svc.touchChecked: update failed",
			zap.Int64("automationId", automationID), zap.Error(err))
	}
}

func (s *automationSvc) publish(automationID int64) {
	// 运行记录的变化同时要上报 server；定义的变化也顺手安排一次（没有待上报行时是空操作）。
	s.scheduleReport()
	if s.publisher == nil || automationID <= 0 {
		return
	}
	s.publisher.AutomationChanged(automationID)
}

func (s *automationSvc) logOutcome(ctx context.Context, automationID, runID int64, trigger string,
	result *TriggerResult, itemCount int) {
	logger.Ctx(ctx).Info("automation_svc.Trigger: run outcome",
		zap.Int64("automationId", automationID),
		zap.Int64("runId", runID),
		zap.String("trigger", trigger),
		zap.String("outcome", result.Outcome),
		zap.String("status", result.Status),
		zap.Int("itemCount", itemCount))
}

func newRun(automationID int64, source string, firedAt int64) *automation_entity.AutomationRun {
	return &automation_entity.AutomationRun{
		AutomationID:      automationID,
		TriggerSource:     source,
		FiredAt:           firedAt,
		Status:            consts.ACTIVE,
		PendingEventsJSON: "[]",
		ItemsJSON:         "[]",
	}
}

func parseEvents(raw string) []TriggerEvent {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return nil
	}
	var events []TriggerEvent
	if err := json.Unmarshal([]byte(raw), &events); err != nil {
		return nil
	}
	return events
}

// marshalRunItems 是运行记录里的条目数组（标题 / 去重键 / payload）；坏 payload 丢弃，
// 不因为一条坏数据丢掉整条记录的条目。
func marshalRunItems(items []SourceItem) string {
	out := make([]automation_entity.Item, 0, len(items))
	for _, item := range items {
		out = append(out, automation_entity.Item{Title: item.Title, DedupeKey: item.DedupeKey, Payload: item.Payload})
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func entityItems(items []SourceItem) []automation_entity.Item {
	out := make([]automation_entity.Item, 0, len(items))
	for _, item := range items {
		out = append(out, automation_entity.Item{Title: item.Title, DedupeKey: item.DedupeKey, Payload: item.Payload})
	}
	return out
}

// sessionTitle 是自动化开出的会话标题「<名称> · MM-DD」，日期取触发时刻在自动化时区下的那天。
func sessionTitle(name string, at int64, timezone string) string {
	loc, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		loc = time.UTC
	}
	return strings.TrimSpace(name) + " · " + time.UnixMilli(at).In(loc).Format("01-02")
}

// scriptFailureReason 在可读原因之后附上 stderr（为空时用 stdout）的尾部，并限制长度：
// 运行记录里要能看出脚本为什么失败，但不能塞进任意大的输出。
func scriptFailureReason(ctx context.Context, res *SourceResult) string {
	tail := strings.TrimSpace(res.Stderr)
	label := code.AutomationScriptStderrTail
	if tail == "" {
		tail = strings.TrimSpace(res.Stdout)
		label = code.AutomationScriptStdoutTail
	}
	if tail == "" {
		return res.Reason
	}
	if len(tail) > scriptTailMaxBytes {
		tail = tail[len(tail)-scriptTailMaxBytes:]
		// 按字节截断可能切开一个多字节字符：只修切点附近的非法字节，输出中间偶尔出现的
		// 非法字节不能把切点之前的正常内容一起丢掉。
		for i := 0; i < 3 && len(tail) > 0; i++ {
			r, size := utf8.DecodeRuneInString(tail)
			if r != utf8.RuneError || size != 1 {
				break
			}
			tail = tail[1:]
		}
	}
	return res.Reason + "\n\n" + i18n.T(ctx, label, tail)
}

// ListRuns 读一条自动化的运行记录（新的在前）：本机执行的在本地读，别的设备执行的从
// server 读；两条路径投影成同一份 Wails 绑定 DTO。
func (s *automationSvc) ListRuns(ctx context.Context, automationID int64, limit int) ([]*AutomationRunItem, error) {
	if automationID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, automationID)
	if err != nil {
		return nil, err
	}
	if !isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
		return s.remoteRuns(ctx, a, limit)
	}
	rows, err := automation_repo.AutomationRun().ListByAutomation(ctx, automationID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*AutomationRunItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, runItemOf(row))
	}
	return out, nil
}

// remoteRuns 从 server 读别的执行设备产生的运行记录。
func (s *automationSvc) remoteRuns(ctx context.Context, a *automation_entity.Automation, limit int) ([]*AutomationRunItem, error) {
	if _, _, err := s.accountTarget(ctx, a.ID, false); err != nil {
		return nil, err
	}
	if s.reporter == nil {
		logger.Ctx(ctx).Error("automation_svc.remoteRuns: RunReporter is not configured",
			zap.Int64("automationId", a.ID))
		return nil, i18n.NewError(ctx, code.OperationFailed)
	}
	reports, err := s.reporter.ListRuns(ctx, a.SyncID, limit)
	if err != nil {
		return nil, s.accountError(ctx, err)
	}
	out := make([]*AutomationRunItem, 0, len(reports))
	for i := range reports {
		out = append(out, runItemOfReport(&reports[i]))
	}
	return out, nil
}

// runItemOf 把本地运行记录投影成界面 DTO。
func runItemOf(row *automation_entity.AutomationRun) *AutomationRunItem {
	item := &AutomationRunItem{
		ID: row.ID, Status: row.RunStatus, Trigger: row.TriggerSource,
		FiredAt: row.FiredAt, StartedAt: row.StartedAt, FinishedAt: row.FinishedAt,
		DurationMs: row.DurationMs, ItemCount: row.ItemCount, Prompt: row.Prompt, Reason: row.Reason,
		Items: []RunItem{},
	}
	if strings.TrimSpace(row.ItemsJSON) != "" {
		var items []automation_entity.Item
		if err := json.Unmarshal([]byte(row.ItemsJSON), &items); err == nil {
			for _, it := range items {
				item.Items = append(item.Items, RunItem{Title: it.Title, DedupeKey: it.DedupeKey})
			}
		}
	}
	if row.SessionID > 0 || row.ConversationID != "" {
		item.Session = &RunSession{
			ID: row.SessionID, ConversationID: row.ConversationID, Title: row.SessionTitle,
			DeviceFingerprint: row.SessionDeviceFingerprint, DeviceName: row.SessionDeviceName,
		}
	}
	return item
}

// runItemOfReport 把 server 上的一份运行记录投影成同一份界面 DTO：ID 是本地主键，跨端记录
// 没有它（0），会话按对话标识打开。
func runItemOfReport(report *syncwire.AutomationRunReport) *AutomationRunItem {
	item := &AutomationRunItem{
		Status: report.Status, Trigger: report.Trigger,
		FiredAt: report.FiredAt, StartedAt: report.StartedAt, FinishedAt: report.FinishedAt,
		DurationMs: report.DurationMs, ItemCount: report.ItemCount, Prompt: report.Prompt, Reason: report.Reason,
		Items: []RunItem{},
	}
	for _, it := range report.Items {
		item.Items = append(item.Items, RunItem{Title: it.Title, DedupeKey: it.DedupeKey})
	}
	if report.ConversationID != "" || report.SessionDeviceFingerprint != "" {
		item.Session = &RunSession{
			ConversationID: report.ConversationID, Title: report.SessionTitle,
			DeviceFingerprint: devicefp.Carrier(report.SessionDeviceFingerprint), DeviceName: report.SessionDeviceName,
		}
	}
	return item
}

// acquireScript 拿一个全局脚本执行槽；ctx 取消时不再等。
func (s *automationSvc) acquireScript(ctx context.Context) error {
	if s.scriptSem == nil {
		return nil
	}
	select {
	case s.scriptSem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *automationSvc) releaseScript() {
	if s.scriptSem == nil {
		return
	}
	<-s.scriptSem
}
