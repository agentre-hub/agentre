package automationtool_svc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// secretPlaceholder 与 automation_svc 的读取占位一致:密钥值读出来就是它,交回去表示
// 保留已存的值。
const secretPlaceholder = "********"

// execWriteTool 把已批准的写工具分发到 automation_svc。每分支只解参数 + 调 deps 接口,
// 不写业务逻辑;update 先读现值再逐字段合并。错误原样上抛(由审批闸门转成给 agent 的
// 可读结果)。
func (s *automationtoolSvc) execWriteTool(ctx context.Context, _ agenttool.Ref, tool string, rawArgs json.RawMessage) (string, error) {
	switch tool {
	case "automation_create":
		return s.createAutomation(ctx, rawArgs)
	case "automation_update":
		return s.updateAutomation(ctx, rawArgs)
	case "automation_delete":
		return s.deleteAutomation(ctx, rawArgs)
	case "automation_run":
		return s.runAutomation(ctx, rawArgs)
	default:
		return "", fmt.Errorf("未知写工具: %s", tool)
	}
}

func (s *automationtoolSvc) createAutomation(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var args createAutomationArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", err
	}
	enabled := true
	if args.Enabled != nil {
		enabled = *args.Enabled
	}
	item, err := s.automations.Create(ctx, &automation_svc.SaveAutomationRequest{
		Name:                       args.Name,
		Enabled:                    enabled,
		ExecutionDeviceFingerprint: args.ExecutionDeviceFingerprint,
		Schedule:                   args.Schedule,
		WebhookEnabled:             args.WebhookEnabled,
		Source:                     args.Source,
		Action:                     args.Action,
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("已创建自动化「%s」(id=%d)", item.Name, item.ID), nil
}

func (s *automationtoolSvc) updateAutomation(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var args updateAutomationArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", err
	}
	if args.ID <= 0 {
		return "", agenttool.InvalidParams("缺少 id")
	}
	// 没给的字段沿用现值:先读一份当前定义(密钥已是占位,交回服务即保留原值)。
	cur, err := s.automations.Get(ctx, args.ID)
	if err != nil {
		return "", err
	}
	if cur == nil {
		return "", fmt.Errorf("自动化(id=%d)不存在", args.ID)
	}
	req := saveRequestOf(cur)
	if args.Name != nil {
		req.Name = *args.Name
	}
	if args.Enabled != nil {
		req.Enabled = *args.Enabled
	}
	if args.ExecutionDeviceFingerprint != nil {
		req.ExecutionDeviceFingerprint = devicefp.Carrier(*args.ExecutionDeviceFingerprint)
	}
	if args.WebhookEnabled != nil {
		req.WebhookEnabled = *args.WebhookEnabled
	}
	mergeSchedule(req, args.Schedule)
	mergeSource(req, args.Source)
	mergeAction(req, args.Action)

	item, err := s.automations.Update(ctx, req)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("已更新自动化「%s」(id=%d)", item.Name, item.ID), nil
}

func (s *automationtoolSvc) deleteAutomation(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var args deleteAutomationArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", err
	}
	if args.ID <= 0 {
		return "", agenttool.InvalidParams("缺少 id")
	}
	if err := s.automations.Delete(ctx, args.ID); err != nil {
		return "", err
	}
	return fmt.Sprintf("已删除自动化(id=%d)", args.ID), nil
}

// runAutomation 走两条路:dryRun=true 在编辑中的草稿上试运行一次(零副作用);否则等同
// 界面上的「立即运行」,本机是执行设备就直接触发,否则经收件箱交给执行设备。
func (s *automationtoolSvc) runAutomation(ctx context.Context, rawArgs json.RawMessage) (string, error) {
	var args runAutomationArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", err
	}
	if args.ID <= 0 {
		return "", agenttool.InvalidParams("缺少 id")
	}
	if args.DryRun != nil && *args.DryRun {
		return s.dryRunAutomation(ctx, args.ID)
	}
	res, err := s.automations.RunNow(ctx, args.ID)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	if res.Outcome != automation_svc.TriggerOutcomeSent {
		return string(b), nil
	}
	device := res.DeviceName
	if device == "" {
		device = "执行设备"
	}
	hint := "已发送给 " + device
	if !res.DeviceOnline {
		hint += "(设备离线,上线后执行)"
	}
	return hint + "\n" + string(b), nil
}

// dryRunAutomation 用已保存的定义拼出草稿再试运行:试运行只认草稿,占位密钥由服务按
// 已存的值保留,state 与去重都不落库。
func (s *automationtoolSvc) dryRunAutomation(ctx context.Context, id int64) (string, error) {
	cur, err := s.automations.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if cur == nil {
		return "", fmt.Errorf("自动化(id=%d)不存在", id)
	}
	res, err := s.automations.DryRun(ctx, &automation_svc.DryRunRequest{
		AutomationID: id,
		Draft:        saveRequestOf(cur),
	})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(res)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// saveRequestOf 把已保存的定义折成保存请求同形的草稿。
func saveRequestOf(item *automation_svc.AutomationItem) *automation_svc.SaveAutomationRequest {
	req := &automation_svc.SaveAutomationRequest{
		ID: item.ID, Name: item.Name, Enabled: item.Enabled,
		Schedule: item.Schedule, WebhookEnabled: item.WebhookEnabled,
		Source: item.Source, Action: item.Action,
	}
	if item.ExecutionDevice != nil {
		req.ExecutionDeviceFingerprint = item.ExecutionDevice.Fingerprint
	}
	return req
}

func mergeSchedule(req *automation_svc.SaveAutomationRequest, patch *updateSchedule) {
	if patch == nil {
		return
	}
	if patch.Enabled != nil {
		req.Schedule.Enabled = *patch.Enabled
	}
	if patch.Cron != nil {
		req.Schedule.Cron = *patch.Cron
	}
	if patch.Timezone != nil {
		req.Schedule.Timezone = *patch.Timezone
	}
}

func mergeSource(req *automation_svc.SaveAutomationRequest, patch *updateSource) {
	if patch == nil {
		return
	}
	if patch.Enabled != nil {
		req.Source.Enabled = *patch.Enabled
	}
	if patch.Interpreter != nil {
		req.Source.Interpreter = *patch.Interpreter
	}
	if patch.InterpreterPath != nil {
		req.Source.InterpreterPath = *patch.InterpreterPath
	}
	if patch.Script != nil {
		req.Source.Script = *patch.Script
	}
	if patch.Env != nil {
		// 整体替换;值为占位符的密钥由 automation_svc 按已存的值保留。
		req.Source.Env = *patch.Env
	}
}

func mergeAction(req *automation_svc.SaveAutomationRequest, patch *updateAction) {
	if patch == nil {
		return
	}
	if patch.ProjectID != nil {
		req.Action.ProjectID = *patch.ProjectID
	}
	if patch.AgentID != nil {
		req.Action.AgentID = *patch.AgentID
	}
	if patch.EngineProfileID != nil {
		req.Action.EngineProfileID = *patch.EngineProfileID
	}
	if patch.DeviceFingerprint != nil {
		req.Action.DeviceFingerprint = devicefp.Carrier(*patch.DeviceFingerprint)
	}
	if patch.LLMProviderKey != nil {
		req.Action.LLMProviderKey = *patch.LLMProviderKey
	}
	if patch.LLMModelKey != nil {
		req.Action.LLMModelKey = *patch.LLMModelKey
	}
	if patch.PermissionMode != nil {
		req.Action.PermissionMode = *patch.PermissionMode
	}
	if patch.Prompt != nil {
		req.Action.Prompt = *patch.Prompt
	}
}

// redactWriteInput 把审批卡入参里 secret=true 的环境变量值换成占位:卡片是给人看的
// 「这次要写什么」,密钥明文只该在执行时交给服务。它只改卡片,执行拿到的仍是原始参数。
func redactWriteInput(_ string, input map[string]any) map[string]any {
	source, ok := input["source"].(map[string]any)
	if !ok {
		return input
	}
	envs, ok := source["env"].([]any)
	if !ok {
		return input
	}
	redacted := make([]any, 0, len(envs))
	for _, raw := range envs {
		entry, ok := raw.(map[string]any)
		if !ok {
			redacted = append(redacted, raw)
			continue
		}
		if secret, _ := entry["secret"].(bool); !secret {
			redacted = append(redacted, entry)
			continue
		}
		clone := make(map[string]any, len(entry))
		for k, v := range entry {
			clone[k] = v
		}
		clone["value"] = secretPlaceholder
		redacted = append(redacted, clone)
	}
	clonedSource := make(map[string]any, len(source))
	for k, v := range source {
		clonedSource[k] = v
	}
	clonedSource["env"] = redacted
	clonedInput := make(map[string]any, len(input))
	for k, v := range input {
		clonedInput[k] = v
	}
	clonedInput["source"] = clonedSource
	return clonedInput
}
