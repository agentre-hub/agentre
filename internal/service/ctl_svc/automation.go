package ctl_svc

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 自动化的生产读网关与写网关。读经 automation_svc（列表裁剪、详情完整、密钥已脱敏），
// 写只走它的 Create / Update / Delete——校验、重名、执行设备与同步通知都留在服务层
// （spec 2026-12-10「agrctl」）。触发与运行记录不在这里：agrctl 的 automation 资源只管定义。

// automationRecentRuns 是 get automation 带回的最近运行记录条数。
const automationRecentRuns = 5

type automationSvcResources struct{ devices DeviceCatalog }

// automationService 每次调用现取服务单例（构造期还不存在）。
func automationService(ctx context.Context) (automation_svc.AutomationSvc, error) {
	svc := automation_svc.Automation()
	if svc == nil {
		logger.Ctx(ctx).Error("ctl_svc.automationService: automation_svc is not configured")
		return nil, errNotReady("control service not ready")
	}
	return svc, nil
}

// ListAutomations 是裁剪后的列表：没有脚本正文、提示词与环境变量（列表是扫一眼的视图）。
func (r automationSvcResources) ListAutomations(ctx context.Context) ([]*agentrewire.CtlAutomation, error) {
	svc, err := automationService(ctx)
	if err != nil {
		return nil, err
	}
	items, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	ids, err := loadKeyIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*agentrewire.CtlAutomation, 0, len(items))
	for _, it := range items {
		out = append(out, automationDocFrom(it, ids, false))
	}
	r.fillDeviceNames(ctx, out)
	return out, nil
}

// GetAutomation 是完整定义，外加最近 5 条运行记录。运行记录读不到（由别的设备执行且没登录、
// server 不可达）只记日志：定义本身仍然有用，不能因为记录读不到就整条 get 失败。
func (r automationSvcResources) GetAutomation(ctx context.Context, id int64) (*agentrewire.CtlAutomation, error) {
	svc, err := automationService(ctx)
	if err != nil {
		return nil, err
	}
	item, err := svc.Get(ctx, id)
	if err != nil {
		if automationNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	ids, err := loadKeyIndex(ctx)
	if err != nil {
		return nil, err
	}
	doc := automationDocFrom(item, ids, true)
	runs, err := svc.ListRuns(ctx, id, automationRecentRuns)
	if err != nil {
		logger.Ctx(ctx).Warn("ctl_svc.GetAutomation: read recent runs failed",
			zap.Int64("automationId", id), zap.Error(err))
		return doc, nil
	}
	if len(runs) > automationRecentRuns {
		runs = runs[:automationRecentRuns]
	}
	for _, run := range runs {
		doc.RecentRuns = append(doc.RecentRuns, automationRunFrom(run))
	}
	r.fillDeviceNames(ctx, []*agentrewire.CtlAutomation{doc})
	return doc, nil
}

// fillDeviceNames 给两个设备字段填显示名：会话设备可能是只在派发清单里的 agentred，执行设备
// 在未登录时就是本机。名字只是装饰——清单读不到就留着空，读本身照常返回。
func (r automationSvcResources) fillDeviceNames(ctx context.Context, docs []*agentrewire.CtlAutomation) {
	if r.devices == nil {
		return
	}
	names := map[string]string{}
	collect := func(refs []ctldoc.DeviceRef, err error) {
		if err != nil {
			logger.Ctx(ctx).Debug("ctl_svc.fillDeviceNames: device inventory unavailable", zap.Error(err))
			return
		}
		for _, d := range refs {
			if d.Fingerprint == "" {
				continue
			}
			names[d.Fingerprint] = cmp.Or(strings.TrimSpace(d.Label), d.Fingerprint)
		}
	}
	collect(r.devices.SessionDevices(ctx))
	collect(r.devices.ExecutionDevices(ctx))
	for _, d := range docs {
		if d == nil {
			continue
		}
		if name := names[d.GetExecutionDevice()]; name != "" {
			d.ExecutionDeviceName = name
		}
		if name := names[d.GetDevice()]; name != "" {
			d.DeviceName = name
		}
	}
}

// resolveAutomationDevices 把自动化里的两个设备引用（名字 / 指纹 / local）解析成承载者指纹。
// 只解析本次写入的字段：没提到的字段沿用当前值，一台设备下线不该挡住别的修改。没指定、本机与
// 写回当前那台的指纹都不需要设备清单（账号服务不可达时也成立）；点名别的设备而清单读不到，
// 是暂时的解析不了（errDeviceInventoryUnavailable），不是名字写错了。
func (h *ctlHandler) resolveAutomationDevices(ctx context.Context, a, cur *agentrewire.CtlAutomation, fields map[string]bool) error {
	catalog := h.resources.Devices
	if a == nil || catalog == nil {
		return nil
	}
	// 两个字段的差异只有清单、种类与落到哪个字段。
	type deviceField struct {
		inventory func(context.Context) ([]ctldoc.DeviceRef, error)
		kind      ctldoc.AutomationDeviceKind
		ref       func() string
		// current 是当前落库的引用：写回它不需要清单。
		current func() string
		set     func(string)
	}
	for name, f := range map[string]deviceField{
		"executionDevice": {
			catalog.ExecutionDevices, ctldoc.AutomationExecutionDevice,
			a.GetExecutionDevice, func() string { return cur.GetExecutionDevice() },
			func(v string) { a.ExecutionDevice = v },
		},
		"device": {
			catalog.SessionDevices, ctldoc.AutomationSessionDevice,
			a.GetDevice, func() string { return cur.GetDevice() },
			func(v string) { a.Device = v },
		},
	} {
		if !fields[name] {
			continue
		}
		if ctldoc.AutomationDeviceIsUnset(f.ref(), f.kind) {
			f.set("") // 本机 / 没指定：清单读不到也不该挡住它
			continue
		}
		if current := strings.TrimSpace(f.current()); current != "" && strings.TrimSpace(f.ref()) == current {
			f.set(current) // 写回当前那台：同一个指纹不需要清单
			continue
		}
		refs, err := f.inventory(ctx)
		if err != nil {
			if f.kind == ctldoc.AutomationExecutionDevice {
				return errDeviceInventoryUnavailable{ref: strings.TrimSpace(f.ref()), err: err}
			}
			return err
		}
		fingerprint, err := ctldoc.ResolveAutomationDevice(refs, f.ref(), f.kind)
		if err != nil {
			return errInvalidDevice{err}
		}
		f.set(fingerprint)
	}
	return nil
}

// automationNotFound 报告服务层给的是「自动化不存在」，执行者据此写 404。
func automationNotFound(err error) bool {
	var httpErr *httputils.Error
	return errors.As(err, &httpErr) && httpErr.Code == code.AutomationNotFound
}

// automationDocFrom 把界面 DTO 投影成 ctl 文档。full 为 true 时才带脚本、提示词、环境变量
// （值已是服务层的占位 / 明文划分）。引用换成 ctl 的数字 id。
func automationDocFrom(it *automation_svc.AutomationItem, ids keyIndex, full bool) *agentrewire.CtlAutomation {
	if it == nil {
		return nil
	}
	doc := &agentrewire.CtlAutomation{
		Id: it.ID, Name: it.Name, Enabled: it.Enabled, SyncId: it.SyncID,
		ScheduleEnabled: it.Schedule.Enabled, Cron: it.Schedule.Cron, Timezone: it.Schedule.Timezone,
		WebhookEnabled: it.WebhookEnabled,
		SourceEnabled:  it.Source.Enabled, Interpreter: it.Source.Interpreter, InterpreterPath: it.Source.InterpreterPath,
		ProjectId: it.Action.ProjectID, AgentId: it.Action.AgentID, EngineId: it.Action.EngineProfileID,
		Device:         string(it.Action.DeviceFingerprint),
		ProviderId:     ids.providers[it.Action.LLMProviderKey],
		ModelId:        ids.models[it.Action.LLMModelKey],
		PermissionMode: it.Action.PermissionMode,
		NextRunAt:      it.NextRunAt, LastCheckedAt: it.LastCheckedAt,
	}
	if it.ExecutionDevice != nil {
		doc.ExecutionDevice = string(it.ExecutionDevice.Fingerprint)
		doc.ExecutionDeviceName = it.ExecutionDevice.Name
	}
	if it.LastRun != nil {
		doc.LastRunStatus, doc.LastRunAt = it.LastRun.Status, it.LastRun.At
	}
	if full {
		doc.Script = it.Source.Script
		doc.Prompt = it.Action.Prompt
		for _, env := range it.Source.Env {
			doc.Env = append(doc.Env, &agentrewire.CtlAutomationEnv{Key: env.Key, Value: env.Value, Secret: env.Secret})
		}
	}
	return doc
}

// automationRunFrom 是运行记录摘要：只给状态、来源、时间、条目数、原因与会话，提示词不重复
// 下发（spec「agrctl」：最近 5 条运行记录带原因、不带提示词）。
func automationRunFrom(run *automation_svc.AutomationRunItem) *agentrewire.CtlAutomationRun {
	if run == nil {
		return nil
	}
	out := &agentrewire.CtlAutomationRun{
		Status: run.Status, Trigger: run.Trigger, FiredAt: run.FiredAt,
		DurationMs: run.DurationMs, ItemCount: int32(run.ItemCount), Reason: run.Reason,
	}
	if run.Session != nil {
		out.ConversationId = run.Session.ConversationID
		out.SessionTitle = run.Session.Title
	}
	return out
}

// ---- 写 ----

type automationWriter struct{ p servicePorts }

func (w automationWriter) Create(ctx context.Context, wr Write) (int64, error) {
	req, err := w.request(ctx, nil, wr.Next.GetAutomation(), wr.Fields)
	if err != nil {
		return 0, err
	}
	item, err := w.p.automations().Create(ctx, req)
	if err != nil {
		return 0, err
	}
	return item.ID, nil
}

func (w automationWriter) Update(ctx context.Context, wr Write) error {
	id := wr.Cur.GetAutomation().GetId()
	cur, err := w.p.automations().Get(ctx, id)
	if err != nil {
		return err
	}
	if cur == nil {
		return errNotFound{kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, id: id}
	}
	req, err := w.request(ctx, cur, wr.Next.GetAutomation(), wr.Fields)
	if err != nil {
		return err
	}
	req.ID = id
	_, err = w.p.automations().Update(ctx, req)
	return err
}

func (w automationWriter) Delete(ctx context.Context, wr Write) error {
	return w.p.automations().Delete(ctx, wr.Cur.GetAutomation().GetId())
}

// request 把 ctl 文档翻译成服务层的整份保存请求。update 时 provider / model 的 key 没写就
// 沿用服务里现有的（悬空引用不经过一次 id 往返被改写）；Webhook 开关原样带回读到的值，
// create 时恒为关——打开它只在界面里做。
func (w automationWriter) request(ctx context.Context, cur *automation_svc.AutomationItem,
	a *agentrewire.CtlAutomation, fields map[string]bool) (*automation_svc.SaveAutomationRequest, error) {
	var webhookEnabled bool
	if cur != nil {
		webhookEnabled = cur.WebhookEnabled
	}
	req := &automation_svc.SaveAutomationRequest{
		Name: a.GetName(), Enabled: a.GetEnabled(),
		ExecutionDeviceFingerprint: devicefp.Carrier(a.GetExecutionDevice()),
		Schedule: automation_svc.AutomationSchedule{
			Enabled: a.GetScheduleEnabled(), Cron: a.GetCron(), Timezone: a.GetTimezone(),
		},
		WebhookEnabled: webhookEnabled,
		Source: automation_svc.AutomationSource{
			Enabled: a.GetSourceEnabled(), Interpreter: a.GetInterpreter(), InterpreterPath: a.GetInterpreterPath(),
			Script: a.GetScript(), Env: automationEnvs(a),
		},
		Action: automation_svc.AutomationAction{
			ProjectID: a.GetProjectId(), AgentID: a.GetAgentId(), EngineProfileID: a.GetEngineId(),
			DeviceFingerprint: devicefp.Carrier(a.GetDevice()),
			PermissionMode:    a.GetPermissionMode(), Prompt: a.GetPrompt(),
		},
	}
	if cur != nil {
		req.Action.LLMProviderKey, req.Action.LLMModelKey = cur.Action.LLMProviderKey, cur.Action.LLMModelKey
	}
	if cur == nil || fields["providerId"] {
		key, err := w.p.providerKey(ctx, a.GetProviderId())
		if err != nil {
			return nil, err
		}
		req.Action.LLMProviderKey = key
	}
	if cur == nil || fields["modelId"] {
		key, err := w.p.modelKey(ctx, a.GetModelId())
		if err != nil {
			return nil, err
		}
		req.Action.LLMModelKey = key
	}
	return req, nil
}

// automationEnvs 是提交给服务层的环境变量：密钥的值可以是占位（保留原值）或本次写入的
// 明文，判断在服务层（mergeEnv）——这里不猜。
func automationEnvs(a *agentrewire.CtlAutomation) []automation_svc.EnvVar {
	env := make([]automation_svc.EnvVar, 0, len(a.GetEnv()))
	for _, e := range a.GetEnv() {
		env = append(env, automation_svc.EnvVar{Key: e.GetKey(), Value: e.GetValue(), Secret: e.GetSecret()})
	}
	return env
}
