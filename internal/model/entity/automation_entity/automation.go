// Package automation_entity 是自动化（定时 / Webhook / 手动 / 远程触发后调用 Agent）
// 及其运行记录、去重记录的富模型。
package automation_entity

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/robfig/cron/v3"

	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ValidInterpreters 是允许声明的解释器 allowlist（与脚本执行器注册表一致）。
var ValidInterpreters = map[string]struct{}{
	"bash": {}, "sh": {}, "node": {}, "python": {}, "pwsh": {}, "powershell": {}, "cmd": {},
}

// cronParser 与 hook_svc 调度器相同：只接受 5 段（分 时 日 月 周）表达式。
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ParseCron 按调度器同一套规则解析 cron 表达式。
func ParseCron(expr string) (cron.Schedule, error) { return cronParser.Parse(strings.TrimSpace(expr)) }

// EnvVar 是数据源脚本环境变量的一项。Secret 的值只存在执行设备上，不进同步数据。
type EnvVar struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// ParseEnvVars 解析 env JSON（对象数组）。空串视为空数组；键为空或元素不是对象都算非法。
func ParseEnvVars(raw string) ([]EnvVar, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if trimmed[0] != '[' {
		return nil, errEnvNotArray
	}
	var out []EnvVar
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	for _, env := range out {
		if strings.TrimSpace(env.Key) == "" {
			return nil, errEnvKeyRequired
		}
	}
	return out, nil
}

type envError string

func (e envError) Error() string { return string(e) }

const (
	errEnvNotArray    envError = "env must be a JSON array"
	errEnvKeyRequired envError = "env key required"
)

// Automation 一条自动化定义。执行设备是唯一负责触发（定时 / 拉取远程事件 / 跑数据源
// 脚本）的那台桌面端；Agent 会话本身仍按新会话派发规则落到别的设备。
type Automation struct {
	ID   int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Name string `gorm:"column:name;type:text;not null"`
	// 不带 default 标注：gorm 会把零值当成未填并用默认值写回，停用的自动化会被写成启用。
	Enabled int `gorm:"column:enabled;type:int;not null"`
	// ExecutionDeviceFingerprint 执行设备（承载者指纹，空 = 未登录时的本机）。
	ExecutionDeviceFingerprint devicefp.Carrier `gorm:"column:execution_device_fingerprint;type:text;not null;default:''"`

	ScheduleEnabled  int    `gorm:"column:schedule_enabled;type:int;not null"`
	ScheduleCron     string `gorm:"column:schedule_cron;type:text;not null;default:''"`
	ScheduleTimezone string `gorm:"column:schedule_timezone;type:text;not null;default:'Asia/Shanghai'"`

	WebhookEnabled int `gorm:"column:webhook_enabled;type:int;not null"`

	SourceEnabled         int    `gorm:"column:source_enabled;type:int;not null"`
	SourceInterpreter     string `gorm:"column:source_interpreter;type:text;not null;default:'bash'"`
	SourceInterpreterPath string `gorm:"column:source_interpreter_path;type:text;not null;default:''"`
	SourceScript          string `gorm:"column:source_script;type:text;not null;default:''"`
	// SourceEnvJSON 是 []EnvVar 的 JSON；密钥值只在执行设备上，同步载荷另做裁剪。
	SourceEnvJSON string `gorm:"column:source_env_json;type:text;not null;default:'[]'"`
	// StateJSON 是数据源脚本上次保存的 state（只在执行设备上，不参与同步）。
	StateJSON string `gorm:"column:state_json;type:text;not null;default:'{}'"`

	// 执行归属：项目 / Agent / 引擎配置 / 会话设备 / 模型；0 或空 = 跟随派发规则。
	ProjectID       int64  `gorm:"column:project_id;type:bigint;not null;default:0"`
	AgentID         int64  `gorm:"column:agent_id;type:bigint;not null;default:0"`
	EngineProfileID int64  `gorm:"column:engine_profile_id;type:bigint;not null;default:0"`
	LLMProviderKey  string `gorm:"column:llm_provider_key;type:text;not null;default:''"`
	LLMModelKey     string `gorm:"column:llm_model_key;type:text;not null;default:''"`
	// SessionDeviceFingerprint 指派的会话设备（承载者指纹，空 = 按派发规则自动选）。
	SessionDeviceFingerprint devicefp.Carrier `gorm:"column:session_device_fingerprint;type:text;not null;default:''"`
	PermissionMode           string           `gorm:"column:permission_mode;type:text;not null;default:''"`
	Prompt                   string           `gorm:"column:prompt;type:text;not null;default:''"`

	// NextRunAt / LastCheckedAt 是本机运行期状态：不参与同步（spec「同步范围」）。
	NextRunAt     int64 `gorm:"column:next_run_at;type:bigint;not null;default:0"`
	LastCheckedAt int64 `gorm:"column:last_checked_at;type:bigint;not null;default:0"`

	Status     int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
	// SyncMeta 账号级同步元数据：自动化并入账号级同步组。
	syncmeta_entity.SyncMeta `gorm:"embedded"`
}

func (*Automation) TableName() string { return "automations" }

func (a *Automation) IsEnabled() bool         { return a != nil && a.Enabled == 1 }
func (a *Automation) IsScheduleEnabled() bool { return a != nil && a.ScheduleEnabled == 1 }
func (a *Automation) IsSourceEnabled() bool   { return a != nil && a.SourceEnabled == 1 }
func (a *Automation) IsWebhookEnabled() bool  { return a != nil && a.WebhookEnabled == 1 }

// Check 校验可保存的自动化定义（spec「自动化的组成」）。名称唯一性是 service 的职责。
func (a *Automation) Check(ctx context.Context) error {
	if a == nil {
		return i18n.NewError(ctx, code.AutomationNotFound)
	}
	if strings.TrimSpace(a.Name) == "" {
		return i18n.NewError(ctx, code.AutomationNameRequired)
	}
	if a.AgentID <= 0 {
		return i18n.NewError(ctx, code.AutomationAgentRequired)
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return i18n.NewError(ctx, code.AutomationPromptRequired)
	}
	if a.IsScheduleEnabled() {
		sched, err := ParseCron(a.ScheduleCron)
		if err != nil {
			return i18n.NewError(ctx, code.AutomationInvalidSchedule)
		}
		loc, err := time.LoadLocation(strings.TrimSpace(a.ScheduleTimezone))
		if err != nil {
			return i18n.NewError(ctx, code.AutomationInvalidTimezone)
		}
		// 解析得出来但永远不会到点（如 2 月 30 日）的表达式不能保存：它永远不会运行，
		// 却会一直占着「已开启定时」的假象。
		if nextFire(sched, time.Now().UnixMilli(), loc) == 0 {
			return i18n.NewError(ctx, code.AutomationInvalidSchedule)
		}
	}
	if a.IsSourceEnabled() {
		if _, ok := ValidInterpreters[strings.TrimSpace(a.SourceInterpreter)]; !ok {
			return i18n.NewError(ctx, code.AutomationInvalidInterpreter)
		}
		if strings.TrimSpace(a.SourceScript) == "" {
			return i18n.NewError(ctx, code.AutomationScriptRequired)
		}
	}
	if _, err := ParseEnvVars(a.SourceEnvJSON); err != nil {
		return i18n.NewError(ctx, code.AutomationInvalidEnv)
	}
	if err := validateStateJSON(a.StateJSON); err != nil {
		return i18n.NewError(ctx, code.AutomationInvalidState)
	}
	return nil
}

type stateError string

func (e stateError) Error() string { return string(e) }

const errStateNotObject stateError = "state must be a JSON object"

func validateStateJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if trimmed[0] != '{' {
		return errStateNotObject
	}
	var out map[string]any
	return json.Unmarshal([]byte(trimmed), &out)
}

// NextRun 返回严格晚于 nowMs 的下次运行时刻（automation 时区下的 cron），不补跑；
// 关闭定时、表达式 / 时区不可用或永远不会到点时（如 2 月 30 日）为 0。
func (a *Automation) NextRun(nowMs int64) int64 {
	if !a.IsScheduleEnabled() {
		return 0
	}
	sched, err := ParseCron(a.ScheduleCron)
	if err != nil {
		return 0
	}
	loc, err := time.LoadLocation(strings.TrimSpace(a.ScheduleTimezone))
	if err != nil {
		return 0
	}
	return nextFire(sched, nowMs, loc)
}

// nextFire 返回 cron 的下一次触发时刻；解析得出来但永远不会到点的表达式（如 2 月
// 30 日）会让 Next 返回零值时间，这里统一折成 0，不把它当成一个远古时刻。
func nextFire(sched cron.Schedule, nowMs int64, loc *time.Location) int64 {
	next := sched.Next(time.UnixMilli(nowMs).In(loc))
	if next.IsZero() {
		return 0
	}
	return next.UnixMilli()
}

// AutomationRun 是一次运行的记录。RunUID 稳定且跨机唯一，用于向 server 上报同一条记录；
// Revision > LastReportedRevision 表示这次变化还没上报。
//
// 运行状态列叫 RunStatus：status 在本仓是软删标记（int），两者语义不同。
type AutomationRun struct {
	ID            int64  `gorm:"column:id;primaryKey;autoIncrement"`
	AutomationID  int64  `gorm:"column:automation_id;type:bigint;not null"`
	RunUID        string `gorm:"column:run_uid;type:text;not null;default:''"`
	RunStatus     string `gorm:"column:run_status;type:text;not null;default:''"`
	TriggerSource string `gorm:"column:trigger_source;type:text;not null;default:''"`

	FiredAt    int64 `gorm:"column:fired_at;type:bigint;not null;default:0"`
	StartedAt  int64 `gorm:"column:started_at;type:bigint;not null;default:0"`
	FinishedAt int64 `gorm:"column:finished_at;type:bigint;not null;default:0"`
	DurationMs int64 `gorm:"column:duration_ms;type:bigint;not null;default:0"`

	ItemCount int    `gorm:"column:item_count;type:int;not null;default:0"`
	ItemsJSON string `gorm:"column:items_json;type:text;not null;default:'[]'"`
	Prompt    string `gorm:"column:prompt;type:text;not null;default:''"`
	Reason    string `gorm:"column:reason;type:text;not null;default:''"`

	SessionID                int64            `gorm:"column:session_id;type:bigint;not null;default:0"`
	ConversationID           string           `gorm:"column:conversation_id;type:text;not null;default:''"`
	SessionTitle             string           `gorm:"column:session_title;type:text;not null;default:''"`
	SessionDeviceFingerprint devicefp.Carrier `gorm:"column:session_device_fingerprint;type:text;not null;default:''"`
	SessionDeviceName        string           `gorm:"column:session_device_name;type:text;not null;default:''"`

	// PendingEventsJSON 是排队期间合并进来的远程触发事件（排队记录被收为一次运行时写进
	// 脚本 stdin 的那份数组）。
	PendingEventsJSON string `gorm:"column:pending_events_json;type:text;not null;default:'[]'"`

	Revision             int64 `gorm:"column:revision;type:bigint;not null;default:0"`
	LastReportedRevision int64 `gorm:"column:last_reported_revision;type:bigint;not null;default:0"`

	Status     int   `gorm:"column:status;type:int;not null;default:1"`
	Createtime int64 `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime int64 `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

func (*AutomationRun) TableName() string { return "automation_runs" }

// NewRunUID 生成运行记录的稳定上报标识（ULID，与同步标识同一生成器）。
func NewRunUID() string { return syncmeta_entity.NewSyncID() }

// IsTerminal 报告这次运行是否已经收尾（不再变化）。
func (r *AutomationRun) IsTerminal() bool { return r != nil && IsTerminalRunStatus(r.RunStatus) }

// IsActive 报告这次运行是否还在进行（排队中 / 运行中 / 等你处理）。
func (r *AutomationRun) IsActive() bool { return r != nil && IsActiveRunStatus(r.RunStatus) }

// AutomationSeenKey 是「这条自动化之前把哪个 dedupeKey 交给过 Agent」的去重记录，
// 只在派发成功后写入。
type AutomationSeenKey struct {
	ID           int64  `gorm:"column:id;primaryKey;autoIncrement"`
	AutomationID int64  `gorm:"column:automation_id;type:bigint;not null"`
	DedupeKey    string `gorm:"column:dedupe_key;type:text;not null"`
	Status       int    `gorm:"column:status;type:int;not null;default:1"`
	Createtime   int64  `gorm:"column:createtime;type:bigint;not null;default:0"`
	Updatetime   int64  `gorm:"column:updatetime;type:bigint;not null;default:0"`
}

func (*AutomationSeenKey) TableName() string { return "automation_seen_keys" }
