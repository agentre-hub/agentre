package automation_svc

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
)

// DryRun 在执行设备上用编辑中的草稿跑一次数据源脚本。它什么也不写：不改 state、不写
// 去重、不写运行记录、不调用 Agent；占位密钥与 state 取自已保存的那份定义。
func (s *automationSvc) DryRun(ctx context.Context, req *DryRunRequest) (*DryRunResult, error) {
	if req == nil || req.Draft == nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	draft := req.Draft
	vc, err := s.loadViewContext(ctx, false)
	if err != nil {
		return nil, err
	}
	if effectiveExecutionDevice(draft.ExecutionDeviceFingerprint, vc.self) != vc.self {
		return nil, i18n.NewError(ctx, code.AutomationDryRunNotExecutionDevice)
	}
	interpreter := orDefault(draft.Source.Interpreter, "bash")
	script := draft.Source.Script
	if !draft.Source.Enabled || strings.TrimSpace(script) == "" {
		return nil, i18n.NewError(ctx, code.AutomationScriptRequired)
	}
	if _, ok := automation_entity.ValidInterpreters[interpreter]; !ok {
		return nil, i18n.NewError(ctx, code.AutomationInvalidInterpreter)
	}

	// 已保存的那份只用来解析占位密钥与 state；草稿没保存过时两者都为空。
	stateJSON := "{}"
	var storedEnv []automation_entity.EnvVar
	if req.AutomationID > 0 {
		stored, err := automation_repo.Automation().Find(ctx, req.AutomationID)
		if err != nil {
			return nil, err
		}
		if stored == nil {
			return nil, i18n.NewError(ctx, code.AutomationNotFound)
		}
		stateJSON = stored.StateJSON
		storedEnv = parseEnv(stored.SourceEnvJSON)
	}

	source, err := s.runScript(ctx, req.AutomationID, strings.TrimSpace(draft.Name),
		automation_entity.TriggerManual, nil, scriptRun{
			interpreter:     interpreter,
			interpreterPath: strings.TrimSpace(draft.Source.InterpreterPath),
			script:          script,
			// 试运行恒在执行设备上：密钥用已保存的值，交回占位即保留。
			env:       mergeEnv(storedEnv, draft.Source.Env, true),
			stateJSON: stateJSON,
		})
	if err != nil {
		return nil, err
	}

	res := &DryRunResult{
		ExitCode: source.ExitCode, DurationMs: source.DurationMs, TimedOut: source.TimedOut,
		Failed: source.Failed, Reason: source.Reason,
		Stdout: source.Stdout, Stderr: source.Stderr, ParseError: source.ParseError,
		Truncated: source.Truncated, Items: source.Items, NewCount: len(source.NewItems),
	}
	items := make([]automation_entity.Item, 0, len(source.NewItems))
	for _, item := range source.NewItems {
		items = append(items, automation_entity.Item{
			Title: item.Title, DedupeKey: item.DedupeKey, Payload: item.Payload,
		})
	}
	res.Prompt = automation_entity.RenderPrompt(draft.Action.Prompt, items, s.clock.Now(), draft.Schedule.Timezone)
	logger.Ctx(ctx).Debug("automation_svc.DryRun: dry run finished",
		zap.Int64("automationId", req.AutomationID), zap.Bool("failed", res.Failed),
		zap.Int("newItems", res.NewCount))
	return res, nil
}
