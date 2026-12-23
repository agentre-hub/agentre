package syncwiretest

import (
	_ "embed"
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// UsageCase 是「同一批用量两端算出同一份答复」的共用输入(UsageCaseInput):每日用量、模型资料、
// 自定义单价,以及账号里现存的 Agent、项目、供应商与设备。
//
// server 用它算出的必须正好是 UsageOverview(range = 30d)与 UsageBill(month = 2026-12);桌面端
// 用同一批用量算「本机」,除了没有设备、项目的键是本机主键,其余逐项相同。
//
//go:embed testdata/usage_case.json
var UsageCase string

// UsageOverview 是 syncwire.UsageOverviewAnswer 的应答(信封里的 data)。
//
//go:embed testdata/usage_overview.json
var UsageOverview string

// UsageBill 是 syncwire.UsageBillAnswer 的应答。
//
//go:embed testdata/usage_bill.json
var UsageBill string

// UsageNotEnabled 是没开启活跃统计时的应答,两条端点相同。
//
//go:embed testdata/usage_not_enabled.json
var UsageNotEnabled string

// UsageCaseInput 是 UsageCase 的形状。
type UsageCaseInput struct {
	// Today 是切日用的时区里的今天。
	Today string `json:"today"`
	// Catalog 是 usagekit.Catalog 的 JSON:官方价(models)与账号的自定义单价(custom)。本包
	// 零外部依赖,由用它的一端解码。
	Catalog   json.RawMessage     `json:"catalog"`
	Agents    []UsageCaseObject   `json:"agents"`
	Projects  []UsageCaseObject   `json:"projects"`
	Providers []UsageCaseObject   `json:"providers"`
	Devices   []UsageCaseObject   `json:"devices"`
	Usage     []UsageCaseReported `json:"usage"`
}

// UsageCaseObject 是账号里现存的一个对象;不在名单里的就是已删除。
type UsageCaseObject struct {
	Key         string                `json:"key"`
	Name        string                `json:"name"`
	AvatarColor string                `json:"avatar_color,omitempty"`
	AvatarIcon  string                `json:"avatar_icon,omitempty"`
	AvatarHash  string                `json:"avatar_hash,omitempty"`
	Device      *syncwire.UsageDevice `json:"device,omitempty"`
}

// UsageCaseReported 是一台设备上报的一格每日用量;模型名是记账时的原名。
type UsageCaseReported struct {
	Day         string `json:"day"`
	DeviceKey   string `json:"device_key"`
	AgentSyncID string `json:"agent_sync_id"`
	ProjectSync string `json:"project_sync_id"`
	ProviderKey string `json:"provider_key"`
	Model       string `json:"model"`
	Subagent    bool   `json:"subagent"`

	Input        int64 `json:"input"`
	Output       int64 `json:"output"`
	CacheRead    int64 `json:"cache_read"`
	CacheWrite5m int64 `json:"cache_write_5m"`
	CacheWrite1h int64 `json:"cache_write_1h"`
}
