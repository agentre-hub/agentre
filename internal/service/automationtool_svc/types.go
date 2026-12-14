package automationtool_svc

import (
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 写工具参数 struct。create 用 DTO 同形(全量提供);update 全部用指针区分「没给(沿用
// 现值)」与「显式置空」,嵌套块(定时 / 数据源 / 调用 Agent)也一样逐字段合并,所以
// `{"schedule":{"cron":"*/5 * * * *"}}` 不会把定时的开关与时区抹掉。

type createAutomationArgs struct {
	Name                       string                            `json:"name"`
	Enabled                    *bool                             `json:"enabled"` // 省略=启用
	ExecutionDeviceFingerprint devicefp.Carrier                  `json:"executionDeviceFingerprint"`
	Schedule                   automation_svc.AutomationSchedule `json:"schedule"`
	WebhookEnabled             bool                              `json:"webhookEnabled"`
	Source                     automation_svc.AutomationSource   `json:"source"`
	Action                     automation_svc.AutomationAction   `json:"action"`
}

type updateAutomationArgs struct {
	ID                         int64           `json:"id"`
	Name                       *string         `json:"name"`
	Enabled                    *bool           `json:"enabled"`
	ExecutionDeviceFingerprint *string         `json:"executionDeviceFingerprint"`
	Schedule                   *updateSchedule `json:"schedule"`
	WebhookEnabled             *bool           `json:"webhookEnabled"`
	Source                     *updateSource   `json:"source"`
	Action                     *updateAction   `json:"action"`
}

type updateSchedule struct {
	Enabled  *bool   `json:"enabled"`
	Cron     *string `json:"cron"`
	Timezone *string `json:"timezone"`
}

type updateSource struct {
	Enabled         *bool                    `json:"enabled"`
	Interpreter     *string                  `json:"interpreter"`
	InterpreterPath *string                  `json:"interpreterPath"`
	Script          *string                  `json:"script"`
	Env             *[]automation_svc.EnvVar `json:"env"` // 非 nil=整体替换;值为 ******** 的密钥保留已存值
}

type updateAction struct {
	ProjectID         *int64  `json:"projectId"`
	AgentID           *int64  `json:"agentId"`
	EngineProfileID   *int64  `json:"engineProfileId"`
	DeviceFingerprint *string `json:"deviceFingerprint"`
	LLMProviderKey    *string `json:"llmProviderKey"`
	LLMModelKey       *string `json:"llmModelKey"`
	PermissionMode    *string `json:"permissionMode"`
	Prompt            *string `json:"prompt"`
}

type deleteAutomationArgs struct {
	ID int64 `json:"id"`
}

// runAutomationArgs 的 dryRun 省略即「真运行」(等同界面上的立即运行,写与运行都走审批);
// 只有显式 dryRun=true 才是试运行。
type runAutomationArgs struct {
	ID     int64 `json:"id"`
	DryRun *bool `json:"dryRun"`
}

type getAutomationArgs struct {
	ID int64 `json:"id"`
}
