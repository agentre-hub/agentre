package automationtool_svc

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agenttool"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/blocks"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
)

// recentRunLimit 是 automation_get 附带的最近运行记录条数(记录里的提示词不回传)。
const recentRunLimit = 5

// newMCPServer 把自动化工具接到共享的 MCP server 骨架(挂在 gateway /mcp/automation/)。
// 令牌签发与校验、JSON-RPC 信封与方法分支、GET 405、bootstrap 窗口 503、工具开关实时
// 校验、写工具审批闸门全部归 internal/pkg/agenttool;本包只提供 schema、两个只读处理器
// 与写工具分派。
func (s *automationtoolSvc) newMCPServer() *agenttool.Server {
	return agenttool.NewServer(agenttool.ServerConfig{
		ToolKey:    agenttool.KeyHook,
		ServerName: "agentre-automation",
		Schemas:    automationToolSchemas(),
		// bootstrap 窗口期(RegisterDeps 未执行)未就绪 → 503
		Ready: func() bool { return s.agentLookup != nil && s.automations != nil },
		LookupAgent: func(ctx context.Context, agentID int64) (*agent_entity.Agent, error) {
			return s.agentLookup.Find(ctx, agentID)
		},
		Read: map[string]agenttool.ReadHandler{
			"automation_list": s.handleList,
			"automation_get":  s.handleGet,
		},
		Write: &agenttool.WriteGate{
			Begin: func(ctx context.Context, sessionID int64, requestID, tool string, input map[string]any) (<-chan agenttool.Decision, error) {
				return s.approval.BeginToolApproval(ctx, sessionID, &blocks.ToolApprovalBlock{
					ToolKey: agenttool.KeyHook, RequestID: requestID, ToolName: tool, ToolInput: input, Status: "pending",
				})
			},
			Finish: func(ctx context.Context, sessionID int64, requestID, status, result string, decision agenttool.Decision) error {
				return s.approval.FinishToolApproval(ctx, sessionID, requestID, status, result, decision)
			},
			// 审批卡不该看到密钥明文:卡片只显示占位,执行仍拿原始参数。
			RedactInput: redactWriteInput,
			Exec:        s.execWriteTool,
		},
	})
}

// ---- 读工具 ----

// handleList 列全部自动化的精简行:有名称 / 触发 / 执行归属 / 上次运行,但不带脚本正文、
// 环境变量与提示词(省 token,也避免把密钥位与提示词摊在列表里)。
func (s *automationtoolSvc) handleList(ctx context.Context, _ agenttool.Ref, _ json.RawMessage) (string, error) {
	items, err := s.automations.List(ctx)
	if err != nil {
		return "", toolFailure(err)
	}
	rows := make([]automationListRow, 0, len(items))
	for _, item := range items {
		if item == nil {
			continue
		}
		rows = append(rows, automationListRow{
			ID: item.ID, Name: item.Name, Enabled: item.Enabled,
			Schedule: item.Schedule, WebhookEnabled: item.WebhookEnabled,
			ExecutionDevice: item.ExecutionDevice,
			AgentID:         item.Action.AgentID, ProjectID: item.Action.ProjectID,
			LastRun: item.LastRun, NextRunAt: item.NextRunAt, LastCheckedAt: item.LastCheckedAt,
		})
	}
	b, err := json.Marshal(map[string]any{"automations": rows})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// handleGet 取单条自动化的完整定义(脚本正文 + 密钥占位 + Webhook 开关,不给地址)+ 最近
// 5 条运行记录(记录里发送的提示词不回传)。
func (s *automationtoolSvc) handleGet(ctx context.Context, _ agenttool.Ref, rawArgs json.RawMessage) (string, error) {
	var args getAutomationArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", agenttool.InvalidParams("参数非法: " + err.Error())
		}
	}
	if args.ID <= 0 {
		return "", agenttool.InvalidParams("缺少 id")
	}
	item, err := s.automations.Get(ctx, args.ID)
	if err != nil {
		return "", toolFailure(err)
	}
	// 运行记录可能是由别的设备执行、从 server 读的：读不到时定义照常交回，记录折成空列表
	// 并带上可读原因，而不是让整条 get 失败。
	runs, runsErr := s.automations.ListRuns(ctx, args.ID, recentRunLimit)
	if runsErr != nil {
		logger.Ctx(ctx).Warn("automationtool_svc.handleGet: read recent runs failed",
			zap.Int64("automationId", args.ID), zap.Error(runsErr))
	}
	rows := make([]automationRunRow, 0, len(runs))
	for _, run := range runs {
		if run == nil {
			continue
		}
		rows = append(rows, automationRunRow{
			ID: run.ID, Status: run.Status, Trigger: run.Trigger,
			FiredAt: run.FiredAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
			DurationMs: run.DurationMs, Items: run.Items, ItemCount: run.ItemCount,
			Reason: run.Reason, Session: run.Session,
		})
	}
	out := map[string]any{"automation": item, "runs": rows}
	if runsErr != nil {
		out["runsError"] = runsErr.Error()
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// toolFailure 把服务层的可读错误交成「工具执行失败」结果(agent 读得到原因),
// 而不是一次 JSON-RPC 协议错误。
func toolFailure(err error) error {
	var toolErr *agenttool.ToolError
	if errors.As(err, &toolErr) {
		return err
	}
	return agenttool.ToolFailure(err.Error())
}

// automationListRow 是列表精简行(剔除脚本正文、env 与提示词)。
type automationListRow struct {
	ID              int64                                     `json:"id"`
	Name            string                                    `json:"name"`
	Enabled         bool                                      `json:"enabled"`
	Schedule        automation_svc.AutomationSchedule         `json:"schedule"`
	WebhookEnabled  bool                                      `json:"webhookEnabled"`
	ExecutionDevice *automation_svc.AutomationExecutionDevice `json:"executionDevice"`
	AgentID         int64                                     `json:"agentId"`
	ProjectID       int64                                     `json:"projectId"`
	LastRun         *automation_svc.AutomationLastRun         `json:"lastRun"`
	NextRunAt       int64                                     `json:"nextRunAt"`
	LastCheckedAt   int64                                     `json:"lastCheckedAt"`
}

// automationRunRow 是一条运行记录(不含发送的提示词)。
type automationRunRow struct {
	ID         int64                      `json:"id"`
	Status     string                     `json:"status"`
	Trigger    string                     `json:"trigger"`
	FiredAt    int64                      `json:"firedAt"`
	StartedAt  int64                      `json:"startedAt"`
	FinishedAt int64                      `json:"finishedAt"`
	DurationMs int64                      `json:"durationMs"`
	Items      []automation_svc.RunItem   `json:"items"`
	ItemCount  int                        `json:"itemCount"`
	Reason     string                     `json:"reason"`
	Session    *automation_svc.RunSession `json:"session"`
}

// automationToolSchemas 返回本 server 暴露的 6 个 MCP 工具 schema。写工具(create /
// update / delete / run)的描述都注明需要用户审批、调用会挂起。
func automationToolSchemas() []any {
	const approvalNote = "（需要用户审批,调用会挂起直至批准/拒绝）"
	const envDesc = "环境变量条目;secret=true 的值只存在执行设备上,读取时脱敏为 ********,交回 ******** 表示保留已存的值"
	scheduleProps := map[string]any{
		"enabled":  map[string]any{"type": "boolean", "description": "是否定时触发"},
		"cron":     map[string]any{"type": "string", "description": "5 段 cron 表达式,如 0 9 * * 1-5"},
		"timezone": map[string]any{"type": "string", "description": "cron 时区,默认 Asia/Shanghai"},
	}
	sourceProps := map[string]any{
		"enabled":         map[string]any{"type": "boolean", "description": "是否开数据源脚本(关掉则没有条目,直接调用 Agent)"},
		"interpreter":     map[string]any{"type": "string", "description": "解释器,取值之一:bash|sh|node|python|pwsh|powershell|cmd"},
		"interpreterPath": map[string]any{"type": "string", "description": "可选:解释器的自定义二进制路径;留空按 interpreter 自动解析"},
		"script": map[string]any{"type": "string", "description": "脚本正文。须向 stdout 打印 {\"items\":[{\"title\":\"必填\",\"dedupeKey\":\"可选去重键\",\"payload\":{...}}],\"state\":{...}};" +
			"可从环境变量读 AUTOMATION_ID / AUTOMATION_NAME / AUTOMATION_STATE / AUTOMATION_TRIGGER,stdin 是本次合并的远程触发事件数组"},
		"env": map[string]any{
			"type":        "array",
			"description": envDesc,
			"items": map[string]any{
				"type":     "object",
				"required": []string{"key", "value"},
				"properties": map[string]any{
					"key":    map[string]any{"type": "string"},
					"value":  map[string]any{"type": "string"},
					"secret": map[string]any{"type": "boolean"},
				},
			},
		},
	}
	actionProps := map[string]any{
		"projectId":         map[string]any{"type": "integer", "description": "可选:会话所属项目"},
		"agentId":           map[string]any{"type": "integer", "description": "必填:调用哪个 Agent"},
		"engineProfileId":   map[string]any{"type": "integer", "description": "可选:引擎配置,留空跟随 Agent"},
		"deviceFingerprint": map[string]any{"type": "string", "description": "可选:会话落在哪台设备,留空按派发规则"},
		"llmProviderKey":    map[string]any{"type": "string", "description": "可选:模型提供方,留空跟随引擎配置"},
		"llmModelKey":       map[string]any{"type": "string", "description": "可选:模型,留空跟随引擎配置"},
		"permissionMode":    map[string]any{"type": "string", "description": "可选:权限模式,留空跟随引擎配置默认档"},
		"prompt":            map[string]any{"type": "string", "description": "必填:提示词模板,支持 {{items}} / {{itemCount}} / {{date}}"},
	}
	return []any{
		map[string]any{
			"name":        "automation_list",
			"description": "列出全部自动化(名称/触发/执行设备/调用哪个 Agent/上次运行),不含脚本正文与提示词。无参数。",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		map[string]any{
			"name":        "automation_get",
			"description": "取单条自动化的完整定义:定时、Webhook 是否开启(不给地址)、数据源脚本与 env(密钥脱敏为 ********)、调用 Agent 的归属与提示词,外加最近 5 条运行记录(不含发送的提示词)。",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "integer", "description": "自动化 id(必填)"},
				},
			},
		},
		map[string]any{
			"name": "automation_create",
			"description": "新建一条自动化:定时 / Webhook 触发时在它的执行设备上(可选先跑数据源脚本取新条目)调用指定 Agent 开新会话。已登录账号时可开 Webhook(地址在界面上查看)。" +
				"没有新条目时不会调用 Agent。" + approvalNote,
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name", "action"},
				"properties": map[string]any{
					"name":                       map[string]any{"type": "string", "description": "自动化名称(唯一)"},
					"enabled":                    map[string]any{"type": "boolean", "description": "是否启用,省略=启用"},
					"executionDeviceFingerprint": map[string]any{"type": "string", "description": "可选:执行设备指纹(账号里的桌面端),留空=本机"},
					"schedule":                   map[string]any{"type": "object", "properties": scheduleProps},
					"webhookEnabled":             map[string]any{"type": "boolean", "description": "是否开启 Webhook(需登录账号)"},
					"source":                     map[string]any{"type": "object", "properties": sourceProps},
					"action":                     map[string]any{"type": "object", "properties": actionProps},
				},
			},
		},
		map[string]any{
			"name": "automation_update",
			"description": "更新自动化;只传要改的字段,没传的字段(含 schedule / source / action 里的子字段)沿用现值。env 传入即整体替换,值为 ******** 的密钥保留已存的值。" +
				approvalNote,
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":                         map[string]any{"type": "integer", "description": "自动化 id(必填)"},
					"name":                       map[string]any{"type": "string", "description": "名称(唯一)"},
					"enabled":                    map[string]any{"type": "boolean"},
					"executionDeviceFingerprint": map[string]any{"type": "string", "description": "执行设备指纹(账号里的桌面端)"},
					"schedule":                   map[string]any{"type": "object", "properties": scheduleProps},
					"webhookEnabled":             map[string]any{"type": "boolean"},
					"source":                     map[string]any{"type": "object", "properties": sourceProps},
					"action":                     map[string]any{"type": "object", "properties": actionProps},
				},
			},
		},
		map[string]any{
			"name":        "automation_delete",
			"description": "删除自动化;它开出的会话保留为普通会话。" + approvalNote,
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "integer", "description": "自动化 id(必填)"},
				},
			},
		},
		map[string]any{
			"name": "automation_run",
			"description": "立即运行一次自动化:dryRun=true 等同界面上的试运行(只在执行设备上可用:跑脚本、回条目与渲染后的提示词,不保存、不写运行记录、不调用 Agent);" +
				"否则等同「立即运行」——本机是执行设备就直接触发并回运行记录状态,否则经 server 收件箱交给执行设备(回「已发送给 <设备名>」)。" + approvalNote,
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":     map[string]any{"type": "integer", "description": "自动化 id(必填)"},
					"dryRun": map[string]any{"type": "boolean", "description": "省略=false(真运行);true=试运行"},
				},
			},
		},
	}
}
