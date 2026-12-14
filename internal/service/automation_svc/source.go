package automation_svc

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/scriptexec"
	"github.com/agentre-hub/agentre/internal/repository/automation_repo"
)

// scriptOutput 是数据源脚本 stdout 的契约：{"items": [...], "state": {...}}。
type scriptOutput struct {
	Items []automation_entity.Item `json:"items"`
	State json.RawMessage          `json:"state"`
}

// scriptRun 描述一次数据源执行的全部输入：RunSource 用已保存的定义，DryRun 用草稿。
type scriptRun struct {
	interpreter     string
	interpreterPath string
	script          string
	env             []automation_entity.EnvVar
	stateJSON       string
}

// runSource 跑一次数据源脚本。它只读：去重判定是一次查询，state / 去重 / 运行记录
// 都由触发管线在派发成功之后自己落。只有触发管线调用它，所以不放进 AutomationSvc 契约。
func (s *automationSvc) runSource(ctx context.Context, a *automation_entity.Automation, trigger string, events []TriggerEvent) (*SourceResult, error) {
	if a == nil {
		return nil, i18n.NewError(ctx, code.AutomationNotFound)
	}
	if !a.IsSourceEnabled() {
		return s.eventItems(ctx, a, events)
	}
	logger.Ctx(ctx).Debug("automation_svc.RunSource: running data source script",
		zap.Int64("automationId", a.ID), zap.String("trigger", trigger), zap.Int("events", len(events)))
	return s.runScript(ctx, a.ID, a.Name, trigger, events, scriptRun{
		interpreter:     a.SourceInterpreter,
		interpreterPath: a.SourceInterpreterPath,
		script:          a.SourceScript,
		env:             parseEnv(a.SourceEnvJSON),
		stateJSON:       a.StateJSON,
	})
}

// runScript 执行一次脚本并把结果翻译成「能不能派发」。
func (s *automationSvc) runScript(ctx context.Context, automationID int64, name, trigger string, events []TriggerEvent, run scriptRun) (*SourceResult, error) {
	if err := s.acquireScript(ctx); err != nil {
		return nil, err
	}
	defer s.releaseScript()
	out := &SourceResult{Ran: true, State: orEmptyObject(run.stateJSON)}
	res, runErr := s.runner.Run(ctx, scriptexec.RunSpec{
		Interpreter:     run.interpreter,
		InterpreterPath: run.interpreterPath,
		Command:         run.script,
		Env:             buildScriptEnv(automationID, name, trigger, run.stateJSON, run.env),
		Stdin:           marshalEvents(events),
		Timeout:         runTimeout,
		MaxOutputBytes:  runMaxOutputBytes,
	})
	if res != nil {
		out.ExitCode = res.ExitCode
		out.TimedOut = res.TimedOut
		out.DurationMs = res.Duration.Milliseconds()
		out.Stdout = string(res.Stdout)
		out.Stderr = string(res.Stderr)
		out.Truncated = res.StdoutTruncated
	}
	// 撞上输出上限时手里这份是不完整的：即使截断后的片段恰好能解析也不能派发，
	// 否则会拿着半条 JSON 去开会话。
	if out.Truncated {
		return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationOutputTruncated).Error())
	}
	switch {
	case runErr != nil:
		return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationScriptStartFailed, runErr.Error()).Error())
	case out.TimedOut:
		return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationScriptTimedOut).Error())
	case out.ExitCode != 0:
		return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationScriptExitNonZero, out.ExitCode).Error())
	}

	var parsed scriptOutput
	if err := json.Unmarshal([]byte(out.Stdout), &parsed); err != nil {
		out.ParseError = err.Error()
		return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationScriptBadOutput).Error())
	}
	if state := strings.TrimSpace(string(parsed.State)); state != "" && state != "null" {
		if !json.Valid([]byte(state)) || !strings.HasPrefix(state, "{") {
			out.ParseError = "state must be a JSON object"
			return s.scriptFailed(ctx, out, i18n.NewError(ctx, code.AutomationScriptBadOutput).Error())
		}
		out.State = state
	}

	items := normalizeItems(parsed.Items)
	newItems, err := s.markSeen(ctx, automationID, items)
	if err != nil {
		return nil, err
	}
	out.Items = items
	out.NewItems = newItems
	logger.Ctx(ctx).Debug("automation_svc.runScript: data source finished",
		zap.Int64("automationId", automationID), zap.Int("items", len(items)), zap.Int("newItems", len(newItems)))
	return out, nil
}

// scriptFailed 记一次失败（原因已是 i18n 渲染好的那句话），并留一条 Warn 日志：
// stdout / stderr 不进日志，只给退出码与布尔标记。
func (s *automationSvc) scriptFailed(ctx context.Context, out *SourceResult, reason string) (*SourceResult, error) {
	out.Failed = true
	out.Reason = reason
	out.Items = nil
	out.NewItems = nil
	logger.Ctx(ctx).Warn("automation_svc.runScript: data source failed",
		zap.Int("exitCode", out.ExitCode), zap.Bool("timedOut", out.TimedOut),
		zap.Bool("truncated", out.Truncated), zap.String("reason", reason))
	return out, nil
}

// eventItems 是没有数据源时的条目推导：每个合并进来的事件成为一条条目（标题与去重键
// 按 spec「数据源脚本」），没有事件就没有条目。条目的来源看事件自己，不看这次运行的
// 整体触发：排队的手动运行会吸收 Webhook / 远程事件，按整体触发判定会把它们丢掉或标错。
func (s *automationSvc) eventItems(ctx context.Context, a *automation_entity.Automation, events []TriggerEvent) (*SourceResult, error) {
	out := &SourceResult{State: orEmptyObject(a.StateJSON)}
	items := make([]SourceItem, 0, len(events))
	for _, ev := range events {
		key := headerValue(ev.Headers, "X-GitHub-Delivery")
		if key == "" {
			key = ev.ID
		}
		items = append(items, SourceItem{
			Title:     eventTitle(ctx, a.ScheduleTimezone, ev),
			DedupeKey: key,
			Payload:   eventPayload(ev),
		})
	}
	newItems, err := s.markSeen(ctx, a.ID, items)
	if err != nil {
		return nil, err
	}
	out.Items = items
	out.NewItems = newItems
	return out, nil
}

// markSeen 按「之前交给过 Agent 的 dedupeKey」与「同一批里更早出现过的 key」判新条目；
// 不带 key 的条目每次都算新。它只查一次，不写任何去重记录。
func (s *automationSvc) markSeen(ctx context.Context, automationID int64, items []SourceItem) ([]SourceItem, error) {
	keys := dedupeKeys(items)
	existing := map[string]struct{}{}
	// automationID = 0 是还没保存过的草稿：没有可对照的去重记录，也就没有这次查询。
	if automationID > 0 && len(keys) > 0 {
		found, err := automation_repo.AutomationSeenKey().ExistingKeys(ctx, automationID, keys)
		if err != nil {
			return nil, err
		}
		for key := range found {
			existing[key] = struct{}{}
		}
	}
	newItems := make([]SourceItem, 0, len(items))
	for i := range items {
		if key := items[i].DedupeKey; key != "" {
			if _, seen := existing[key]; seen {
				items[i].Seen = true
				continue
			}
			existing[key] = struct{}{}
		}
		newItems = append(newItems, items[i])
	}
	return newItems, nil
}

func dedupeKeys(items []SourceItem) []string {
	seen := make(map[string]struct{}, len(items))
	keys := make([]string, 0, len(items))
	for _, item := range items {
		if item.DedupeKey == "" {
			continue
		}
		if _, ok := seen[item.DedupeKey]; ok {
			continue
		}
		seen[item.DedupeKey] = struct{}{}
		keys = append(keys, item.DedupeKey)
	}
	return keys
}

// normalizeItems 丢掉标题为空的条目，并剔除不可用的 payload（非法 JSON / null）。
func normalizeItems(in []automation_entity.Item) []SourceItem {
	out := make([]SourceItem, 0, len(in))
	for _, item := range in {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			continue
		}
		entry := SourceItem{Title: title, DedupeKey: item.DedupeKey}
		if len(item.Payload) > 0 && string(item.Payload) != "null" && json.Valid(item.Payload) {
			entry.Payload = item.Payload
		}
		out = append(out, entry)
	}
	return out
}

// buildScriptEnv 是脚本的环境变量：用户配置的那些，加 AUTOMATION_*（同名时以后者为准）。
func buildScriptEnv(automationID int64, name, trigger, stateJSON string, env []automation_entity.EnvVar) map[string]string {
	out := make(map[string]string, len(env)+4)
	for _, item := range env {
		if key := strings.TrimSpace(item.Key); key != "" {
			out[key] = item.Value
		}
	}
	out["AUTOMATION_ID"] = strconv.FormatInt(automationID, 10)
	out["AUTOMATION_NAME"] = name
	out["AUTOMATION_STATE"] = orEmptyObject(stateJSON)
	out["AUTOMATION_TRIGGER"] = trigger
	return out
}

// marshalEvents 把本次合并的事件序列化成 stdin；没有事件时是 `[]`。事件体不是合法
// JSON 时按字符串交给脚本（与 server 存请求体的规则一致），不因为一条体就丢掉整批事件。
func marshalEvents(events []TriggerEvent) []byte {
	if len(events) == 0 {
		return []byte("[]")
	}
	normalized := make([]TriggerEvent, len(events))
	copy(normalized, events)
	for i := range normalized {
		normalized[i].Body = normalizedBody(normalized[i].Body)
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		return []byte("[]")
	}
	return raw
}

// eventTitle 推导事件条目的标题：远程运行是固定文案，Webhook 用事件类型、没有类型时
// 用接收时刻（自动化时区下的 HH:mm:ss）。来源取事件自己的，不看整体触发。
func eventTitle(ctx context.Context, timezone string, ev TriggerEvent) string {
	if !strings.EqualFold(strings.TrimSpace(ev.Source), automation_entity.TriggerWebhook) {
		return i18n.T(ctx, code.AutomationRemoteItemTitle)
	}
	kind := eventKind(ev.Headers)
	if kind == "" {
		kind = eventClock(timezone, ev.ReceivedAt)
	}
	return i18n.T(ctx, code.AutomationWebhookItemTitle, kind)
}

// normalizedBody 保证事件体是一段合法 JSON：server 会把非 JSON 的请求体按字符串存，
// 这里同样把它变成 JSON 字符串，而不是让整批事件序列化失败。
func normalizedBody(body json.RawMessage) json.RawMessage {
	if len(body) == 0 || json.Valid(body) {
		return body
	}
	quoted, err := json.Marshal(string(body))
	if err != nil {
		return nil
	}
	return quoted
}

// eventPayload 是事件条目的 payload：{headers, body}，原样给 Agent 看。
func eventPayload(ev TriggerEvent) json.RawMessage {
	raw, err := json.Marshal(struct {
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	}{Headers: ev.Headers, Body: normalizedBody(ev.Body)})
	if err != nil {
		return nil
	}
	return raw
}

// headerValue 按大小写不敏感的方式取一个请求头（HTTP 头本身不区分大小写）。
func headerValue(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// eventKind 取事件类型：优先 X-GitHub-Event，其次任意 *-Event 头（按名字排序取第一个，
// 保证同一份事件标题稳定）。
func eventKind(headers map[string]string) string {
	if kind := headerValue(headers, "X-GitHub-Event"); kind != "" {
		return kind
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.HasSuffix(strings.ToLower(key), "-event") {
			if value := strings.TrimSpace(headers[key]); value != "" {
				return value
			}
		}
	}
	return ""
}

// eventClock 把接收时刻按自动化时区写成 HH:mm:ss。
func eventClock(timezone string, receivedAt int64) string {
	loc, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		loc = time.UTC
	}
	return time.UnixMilli(receivedAt).In(loc).Format("15:04:05")
}
