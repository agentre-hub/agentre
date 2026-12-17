package automation_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/agent_repo"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre/internal/repository/llm_provider_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func (s *automationSvc) List(ctx context.Context) ([]*AutomationItem, error) {
	rows, err := automation_repo.Automation().List(ctx)
	if err != nil {
		return nil, err
	}
	vc, err := s.loadViewContext(ctx, true)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, a := range rows {
		ids = append(ids, a.ID)
	}
	// 「上次运行」按自动化批量取一次：列表不能为每条自动化各查一次。
	last, err := automation_repo.AutomationRun().LatestByAutomationIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]*AutomationItem, 0, len(rows))
	for _, a := range rows {
		items = append(items, toItem(a, vc, last[a.ID]))
	}
	s.applyRemoteLastRuns(ctx, rows, items, vc)
	return items, nil
}

// applyRemoteLastRuns 给「由别的设备执行」的自动化补上 server 上的上次运行：本机看不到那台
// 设备的运行记录。取不到时保留本地值（列表不因为一次网络失败而不可用）。
func (s *automationSvc) applyRemoteLastRuns(ctx context.Context, rows []*automation_entity.Automation,
	items []*AutomationItem, vc *viewContext) {
	if !vc.loggedIn || s.reporter == nil {
		return
	}
	hasRemote := false
	for _, a := range rows {
		if !isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
			hasRemote = true
			break
		}
	}
	if !hasRemote {
		return
	}
	lastRuns, err := s.reporter.ListLastRuns(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.List: read remote last runs failed", zap.Error(err))
		return
	}
	bySyncID := make(map[string]syncwire.AutomationLastRun, len(lastRuns))
	for _, run := range lastRuns {
		bySyncID[run.AutomationSyncID] = run
	}
	for i, a := range rows {
		if isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self) {
			continue
		}
		run, ok := bySyncID[a.SyncID]
		if !ok {
			items[i].LastRun = nil
			continue
		}
		items[i].LastRun = &AutomationLastRun{Status: run.Status, At: run.FiredAt}
	}
}

func (s *automationSvc) Get(ctx context.Context, id int64) (*AutomationItem, error) {
	vc, err := s.loadViewContext(ctx, true)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.item(ctx, a, vc)
}

func (s *automationSvc) Create(ctx context.Context, req *SaveAutomationRequest) (*AutomationItem, error) {
	if req == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	name := strings.TrimSpace(req.Name)
	if err := s.ensureNameFree(ctx, name, 0); err != nil {
		return nil, err
	}
	vc, err := s.loadViewContext(ctx, true)
	if err != nil {
		return nil, err
	}
	execFP, err := resolveExecutionDevice(ctx, vc, req.ExecutionDeviceFingerprint, "")
	if err != nil {
		return nil, err
	}
	if req.WebhookEnabled && !vc.loggedIn {
		return nil, i18n.NewError(ctx, code.AutomationLoginRequired)
	}
	env := mergeEnv(nil, req.Source.Env, isExecutionDevice(execFP, vc.self))
	now := s.clock.Now()
	a := &automation_entity.Automation{
		Name:                       name,
		Enabled:                    boolInt(req.Enabled),
		ExecutionDeviceFingerprint: execFP,
		ScheduleEnabled:            boolInt(req.Schedule.Enabled),
		ScheduleCron:               strings.TrimSpace(req.Schedule.Cron),
		ScheduleTimezone:           orDefault(req.Schedule.Timezone, defaultTimezone),
		WebhookEnabled:             boolInt(req.WebhookEnabled),
		SourceEnabled:              boolInt(req.Source.Enabled),
		SourceInterpreter:          orDefault(req.Source.Interpreter, "bash"),
		SourceInterpreterPath:      strings.TrimSpace(req.Source.InterpreterPath),
		SourceScript:               req.Source.Script,
		SourceEnvJSON:              marshalEnv(env),
		StateJSON:                  "{}",
		ProjectID:                  req.Action.ProjectID,
		AgentID:                    req.Action.AgentID,
		EngineProfileID:            req.Action.EngineProfileID,
		SessionDeviceFingerprint:   req.Action.DeviceFingerprint,
		LLMProviderKey:             strings.TrimSpace(req.Action.LLMProviderKey),
		LLMModelKey:                strings.TrimSpace(req.Action.LLMModelKey),
		PermissionMode:             strings.TrimSpace(req.Action.PermissionMode),
		Prompt:                     req.Action.Prompt,
		Status:                     consts.ACTIVE,
		Createtime:                 now,
		Updatetime:                 now,
	}
	if err := s.validate(ctx, a, "", ""); err != nil {
		return nil, err
	}
	a.NextRunAt = nextRunOf(a, now)
	// 同步标识在写之前就地补齐：通知层按它指认这一行，不能等仓储层悄悄生成。
	a.EnsureSyncID()
	if err := automation_repo.Automation().Create(ctx, a); err != nil {
		return nil, err
	}
	s.notify(ctx, "created", a.SyncID)
	s.publish(a.ID)
	logger.Ctx(ctx).Info("automation_svc.Create: automation created",
		zap.Int64("automationId", a.ID), zap.String("syncId", a.SyncID))
	return s.item(ctx, a, vc)
}

func (s *automationSvc) Update(ctx context.Context, req *SaveAutomationRequest) (*AutomationItem, error) {
	if req == nil || req.ID <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	vc, err := s.loadViewContext(ctx, true)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	prevProviderKey, prevModelKey := a.LLMProviderKey, a.LLMModelKey
	name := strings.TrimSpace(req.Name)
	if name != a.Name {
		if err := s.ensureNameFree(ctx, name, a.ID); err != nil {
			return nil, err
		}
	}
	execFP, err := resolveExecutionDevice(ctx, vc, req.ExecutionDeviceFingerprint, a.ExecutionDeviceFingerprint)
	if err != nil {
		return nil, err
	}
	// 只拒绝「这次保存把 Webhook 打开」：已经开着的一条在登出后仍可改名 / 改提示词。
	if req.WebhookEnabled && !a.IsWebhookEnabled() && !vc.loggedIn {
		return nil, i18n.NewError(ctx, code.AutomationLoginRequired)
	}
	env := mergeEnv(parseEnv(a.SourceEnvJSON), req.Source.Env, isExecutionDevice(execFP, vc.self))
	// 下一次运行只在「会发生什么」变了时从「现在」重算：停用 / 启用、定时开关 / 表达式 /
	// 时区、执行设备；只改提示词不该把下次运行时间拍成从这次编辑起算。
	scheduleChanged := a.Enabled != boolInt(req.Enabled) ||
		a.ScheduleEnabled != boolInt(req.Schedule.Enabled) ||
		strings.TrimSpace(req.Schedule.Cron) != a.ScheduleCron ||
		orDefault(req.Schedule.Timezone, defaultTimezone) != a.ScheduleTimezone ||
		execFP != a.ExecutionDeviceFingerprint

	a.Name = name
	a.Enabled = boolInt(req.Enabled)
	a.ExecutionDeviceFingerprint = execFP
	a.ScheduleEnabled = boolInt(req.Schedule.Enabled)
	a.ScheduleCron = strings.TrimSpace(req.Schedule.Cron)
	a.ScheduleTimezone = orDefault(req.Schedule.Timezone, defaultTimezone)
	a.WebhookEnabled = boolInt(req.WebhookEnabled)
	a.SourceEnabled = boolInt(req.Source.Enabled)
	a.SourceInterpreter = orDefault(req.Source.Interpreter, "bash")
	a.SourceInterpreterPath = strings.TrimSpace(req.Source.InterpreterPath)
	a.SourceScript = req.Source.Script
	a.SourceEnvJSON = marshalEnv(env)
	a.ProjectID = req.Action.ProjectID
	a.AgentID = req.Action.AgentID
	a.EngineProfileID = req.Action.EngineProfileID
	a.SessionDeviceFingerprint = req.Action.DeviceFingerprint
	a.LLMProviderKey = strings.TrimSpace(req.Action.LLMProviderKey)
	a.LLMModelKey = strings.TrimSpace(req.Action.LLMModelKey)
	a.PermissionMode = strings.TrimSpace(req.Action.PermissionMode)
	a.Prompt = req.Action.Prompt
	a.Updatetime = s.clock.Now()

	if err := s.validate(ctx, a, prevProviderKey, prevModelKey); err != nil {
		return nil, err
	}
	if err := automation_repo.Automation().Update(ctx, a); err != nil {
		return nil, err
	}
	// 定义已经落库：先通知同步层，再写本地的下次运行时间（它不参与同步）。
	s.notify(ctx, "updated", a.SyncID)
	s.publish(a.ID)
	if scheduleChanged {
		next := nextRunOf(a, a.Updatetime)
		if err := automation_repo.Automation().UpdateNextRunAt(ctx, a.ID, next); err != nil {
			logger.Ctx(ctx).Error("automation_svc.Update: recompute next run failed",
				zap.Int64("automationId", a.ID), zap.Error(err))
			return nil, err
		}
		a.NextRunAt = next
	}
	logger.Ctx(ctx).Info("automation_svc.Update: automation updated",
		zap.Int64("automationId", a.ID), zap.Bool("scheduleChanged", scheduleChanged))
	return s.item(ctx, a, vc)
}

func (s *automationSvc) Delete(ctx context.Context, id int64) error {
	a, err := s.require(ctx, id)
	if err != nil {
		return err
	}
	if err := automation_repo.Automation().Delete(ctx, id); err != nil {
		return err
	}
	s.notify(ctx, "deleted", a.SyncID)
	s.publish(a.ID)
	logger.Ctx(ctx).Info("automation_svc.Delete: automation deleted",
		zap.Int64("automationId", a.ID), zap.String("syncId", a.SyncID))
	return nil
}

func (s *automationSvc) SetEnabled(ctx context.Context, id int64, enabled bool) (*AutomationItem, error) {
	vc, err := s.loadViewContext(ctx, true)
	if err != nil {
		return nil, err
	}
	a, err := s.require(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.Enabled == boolInt(enabled) {
		// 没有变化：不写、不重算、也不通知（重复点同一个开关不该把下次运行往后推）。
		return s.item(ctx, a, vc)
	}
	a.Enabled = boolInt(enabled)
	a.Updatetime = s.clock.Now()
	if err := automation_repo.Automation().Update(ctx, a); err != nil {
		return nil, err
	}
	s.notify(ctx, "updated", a.SyncID)
	s.publish(a.ID)
	next := nextRunOf(a, a.Updatetime)
	if err := automation_repo.Automation().UpdateNextRunAt(ctx, a.ID, next); err != nil {
		logger.Ctx(ctx).Error("automation_svc.SetEnabled: recompute next run failed",
			zap.Int64("automationId", a.ID), zap.Error(err))
		return nil, err
	}
	a.NextRunAt = next
	logger.Ctx(ctx).Info("automation_svc.SetEnabled: automation enabled flag changed",
		zap.Int64("automationId", a.ID), zap.Bool("enabled", enabled))
	return s.item(ctx, a, vc)
}

// require 取一条活着的自动化；不存在时交回可读的 i18n 错误。
func (s *automationSvc) require(ctx context.Context, id int64) (*automation_entity.Automation, error) {
	if id <= 0 {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	a, err := automation_repo.Automation().Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, i18n.NewError(ctx, code.AutomationNotFound)
	}
	return a, nil
}

// ensureNameFree 保证名称在活着的自动化里唯一；excludeID 是正在编辑的那一条。
func (s *automationSvc) ensureNameFree(ctx context.Context, name string, excludeID int64) error {
	dup, err := automation_repo.Automation().FindByName(ctx, name)
	if err != nil {
		return err
	}
	if dup != nil && dup.ID != excludeID {
		return i18n.NewError(ctx, code.AutomationNameDuplicated)
	}
	return nil
}

// validate 是实体校验（名称 / Agent / 提示词 / cron 语义 / 解释器 / env / state）加上
// 「引用的 Agent 还在不在」「供应商与模型是不是一对」这两条跨实体约束。供应商 / 模型只在
// 这次写入真的动了它们时校验：过去留下的悬空组合不该挡住只改提示词或改名的保存。
func (s *automationSvc) validate(ctx context.Context, a *automation_entity.Automation,
	prevProviderKey, prevModelKey string) error {
	if err := a.Check(ctx); err != nil {
		return err
	}
	agent, err := agent_repo.Agent().Find(ctx, a.AgentID)
	if err != nil {
		return err
	}
	if agent == nil {
		return i18n.NewError(ctx, code.AutomationAgentNotFound)
	}
	if a.LLMProviderKey != strings.TrimSpace(prevProviderKey) ||
		a.LLMModelKey != strings.TrimSpace(prevModelKey) {
		if err := s.validateModelPair(ctx, a.LLMProviderKey, a.LLMModelKey); err != nil {
			return err
		}
	}
	return nil
}

// validateModelPair 保证落库的 (供应商, 模型) 成立：模型必须存在且属于这个供应商。
// 只有模型没有供应商时模型无处可放，同样拒绝；模型为空表示跟随引擎配置，不在这里校验。
func (s *automationSvc) validateModelPair(ctx context.Context, providerKey, modelKey string) error {
	providerKey = strings.TrimSpace(providerKey)
	modelKey = strings.TrimSpace(modelKey)
	if modelKey == "" {
		return nil
	}
	if providerKey == "" {
		return i18n.NewError(ctx, code.LLMProviderModelNotOwned)
	}
	provider, err := llm_provider_repo.LLMProvider().FindByKey(ctx, providerKey)
	if err != nil {
		return err
	}
	if provider == nil {
		return i18n.NewError(ctx, code.LLMProviderNotFound)
	}
	model, err := llm_provider_repo.LLMProvider().FindModelByKey(ctx, modelKey)
	if err != nil {
		return err
	}
	if model == nil {
		return i18n.NewError(ctx, code.LLMProviderModelNotFound)
	}
	if model.ProviderID != provider.ID {
		return i18n.NewError(ctx, code.LLMProviderModelNotOwned)
	}
	return nil
}

// item 给一条刚写过 / 刚读到的自动化补上「上次运行」。
func (s *automationSvc) item(ctx context.Context, a *automation_entity.Automation, vc *viewContext) (*AutomationItem, error) {
	last, err := automation_repo.AutomationRun().LatestByAutomationIDs(ctx, []int64{a.ID})
	if err != nil {
		return nil, err
	}
	item := toItem(a, vc, last[a.ID])
	s.applyRemoteLastRuns(ctx, []*automation_entity.Automation{a}, []*AutomationItem{item}, vc)
	return item, nil
}

// toItem 把实体投影成 Wails 绑定用的 DTO：密钥只回占位、执行设备按这台机器的视角解释。
func toItem(a *automation_entity.Automation, vc *viewContext, last *automation_entity.AutomationRun) *AutomationItem {
	if a == nil {
		return nil
	}
	item := &AutomationItem{
		ID: a.ID, SyncID: a.SyncID, Name: a.Name, Enabled: a.IsEnabled(),
		Schedule: AutomationSchedule{
			Enabled: a.IsScheduleEnabled(), Cron: a.ScheduleCron, Timezone: a.ScheduleTimezone,
		},
		WebhookEnabled: a.IsWebhookEnabled(),
		Source: AutomationSource{
			Enabled: a.IsSourceEnabled(), Interpreter: a.SourceInterpreter,
			InterpreterPath: a.SourceInterpreterPath, Script: a.SourceScript,
			Env: projectEnv(a, vc),
		},
		Action: AutomationAction{
			ProjectID: a.ProjectID, AgentID: a.AgentID, EngineProfileID: a.EngineProfileID,
			DeviceFingerprint: a.SessionDeviceFingerprint,
			LLMProviderKey:    a.LLMProviderKey, LLMModelKey: a.LLMModelKey,
			PermissionMode: a.PermissionMode, Prompt: a.Prompt,
		},
		NextRunAt: a.NextRunAt, LastCheckedAt: a.LastCheckedAt,
	}
	if vc.loggedIn {
		fp := effectiveExecutionDevice(a.ExecutionDeviceFingerprint, vc.self)
		dev := vc.devices[fp]
		item.ExecutionDevice = &AutomationExecutionDevice{
			Fingerprint: fp, Name: dev.Name, NameKnown: vc.devicesKnown,
			Online: dev.Online, IsCurrent: fp == vc.self,
		}
	}
	if last != nil {
		item.LastRun = &AutomationLastRun{Status: last.RunStatus, At: last.FiredAt}
	}
	return item
}

// projectEnv 把落库的 env 投影给界面：密钥值只回占位；缺值标记只出现在执行设备上。
func projectEnv(a *automation_entity.Automation, vc *viewContext) []EnvVar {
	stored := parseEnv(a.SourceEnvJSON)
	out := make([]EnvVar, 0, len(stored))
	onExec := isExecutionDevice(a.ExecutionDeviceFingerprint, vc.self)
	for _, env := range stored {
		item := EnvVar{Key: env.Key, Secret: env.Secret}
		if env.Secret {
			if env.Value != "" {
				item.Value = readPlaceholder
			} else if onExec {
				item.Missing = true
			}
		} else {
			item.Value = env.Value
		}
		out = append(out, item)
	}
	return out
}

// resolveExecutionDevice 把请求里的执行设备归一化成要落库的指纹：本机在登录时写成
// 本机指纹、未登录时写空；换设备必须登录且那台机器是账号里的桌面端（agentred 不在
// 这份清单里，于是被拒）。
func resolveExecutionDevice(ctx context.Context, vc *viewContext, requested, current devicefp.Carrier) (devicefp.Carrier, error) {
	req := devicefp.Carrier(strings.TrimSpace(string(requested)))
	reqEff := effectiveExecutionDevice(req, vc.self)
	curEff := effectiveExecutionDevice(current, vc.self)
	if reqEff == curEff {
		// 没改：登录时把「本机」写成本机指纹（同步出去别的机器才不会把它认成自己）。
		if vc.loggedIn {
			return reqEff, nil
		}
		return current, nil
	}
	if !vc.loggedIn {
		return "", i18n.NewError(ctx, code.AutomationLoginRequired)
	}
	if reqEff != vc.self {
		if _, ok := vc.devices[reqEff]; !ok {
			return "", i18n.NewError(ctx, code.AutomationExecutionDeviceInvalid)
		}
	}
	return reqEff, nil
}
