package data_svc

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// BundleFormat 是 bundle JSON 的固定标识。
const BundleFormat = "agentre-data-bundle"

// BundleVersion 当前 bundle 格式版本。
const BundleVersion = 1

// BundleV1 是 v1 版导出 JSON 的顶层结构。
type BundleV1 struct {
	Format          string       `json:"format"`
	Version         int          `json:"version"`
	ExportedAt      string       `json:"exportedAt"`
	ExportedFrom    BundleOrigin `json:"exportedFrom"`
	Scopes          []string     `json:"scopes"`
	SecretsIncluded bool         `json:"secretsIncluded"`
	Items           BundleItems  `json:"items"`
}

// BundleOrigin 描述导出来源的 App 元信息。
type BundleOrigin struct {
	AppVersion string `json:"appVersion"`
	Commit     string `json:"commit"`
}

// BundleItems 按 scope 分组的实际数据。
type BundleItems struct {
	LLMProviders  []BundleLLMProvider  `json:"llmProviders,omitempty"`
	Departments   []BundleDepartment   `json:"departments,omitempty"`
	Agents        []BundleAgent        `json:"agents,omitempty"`
	RemoteDevices []BundleRemoteDevice `json:"remoteDevices,omitempty"`
	// EngineProfiles 引擎配置；DevicePrefs / DeviceCLIPaths 设备标签、顺序与按运行时的
	// CLI 路径覆盖。
	EngineProfiles []BundleEngineProfile `json:"engineProfiles,omitempty"`
	DevicePrefs    []BundleDevicePref    `json:"devicePrefs,omitempty"`
	DeviceCLIPaths []BundleDeviceCLIPath `json:"deviceCLIPaths,omitempty"`
}

// BundleLLMProvider 一条 LLM 供应商记录：连接配置加它的全部模型。
//
// Models 逐条携带稳定 ModelKey、ModelID 与 token 元数据；DefaultModelKey
// 指回 Provider 默认启用的子模型。APIKey 只在 includeSecrets 时写入。
type BundleLLMProvider struct {
	ProviderKey     string                   `json:"providerKey"`
	Type            string                   `json:"type"`
	Name            string                   `json:"name"`
	BaseURL         string                   `json:"baseURL"`
	Enabled         bool                     `json:"enabled"`
	DefaultModelKey string                   `json:"defaultModelKey"`
	APIKey          string                   `json:"apiKey"`
	Models          []BundleLLMProviderModel `json:"models"`
	// Reach 「谁能连到」：不是任何设备时带出，缺席 = 任何设备。
	Reach *BundleReach `json:"reach,omitempty"`
}

// BundleReach 供应商可达范围：Mode 取 any / devices，Devices 是设备指纹。
type BundleReach struct {
	Mode    string   `json:"mode"`
	Devices []string `json:"devices,omitempty"`
}

// BundleEngineProfile 一条引擎配置：账号级「用什么、怎么干活」，没有设备也没有 CLI 路径。
// 类型专属设置整份放在 Config（与同步载荷同一个形状）。AccountDefault 只随包带出供
// 查看——账号默认是本机的决定，导入不会改它。
type BundleEngineProfile struct {
	ExportKey       string                       `json:"exportKey"`
	Type            string                       `json:"type"`
	Name            string                       `json:"name"`
	LLMProviderKey  string                       `json:"llmProviderKey"`
	LLMModelKey     string                       `json:"llmModelKey"`
	EnvJSON         string                       `json:"envJSON"`
	ReasoningEffort string                       `json:"reasoningEffort"`
	Config          syncwire.EngineProfileConfig `json:"config"`
	AccountDefault  bool                         `json:"accountDefault,omitempty"`
}

// BundleExecConstraint 成员「在哪跑」约束：Mode 取 any / labels / devices。
type BundleExecConstraint struct {
	Mode    string   `json:"mode"`
	Labels  []string `json:"labels,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

// BundleDevicePref 一台设备的标签与它在账号设备顺序里的位置。
type BundleDevicePref struct {
	DeviceFingerprint string   `json:"deviceFingerprint"`
	Labels            []string `json:"labels"`
	SortOrder         int      `json:"sortOrder"`
}

// BundleDeviceCLIPath 某种运行时在某台设备上的 CLI 路径覆盖。
type BundleDeviceCLIPath struct {
	RuntimeType       string `json:"runtimeType"`
	DeviceFingerprint string `json:"deviceFingerprint"`
	CLIPath           string `json:"cliPath"`
}

// BundleLLMProviderModel 一条稳定模型记录。
// ModelKey 是不可变的跨实体稳定引用（引擎配置 / Session / Route 都指向它），
// 导入时原样保留；ContextWindow / MaxOutput 是该模型的 token 元数据。
type BundleLLMProviderModel struct {
	ModelKey      string `json:"modelKey"`
	ModelID       string `json:"modelId"`
	Name          string `json:"name"`
	ContextWindow int    `json:"contextWindow"`
	MaxOutput     int    `json:"maxOutput"`
	Enabled       bool   `json:"enabled"`
	// TextOnly 为 true 表示该模型仅支持文本输入（不支持图片）；缺省 false 表示支持图片。
	TextOnly bool `json:"textOnly,omitempty"`
}

// BundleDepartment 一条部门记录。
type BundleDepartment struct {
	ExportKey    string `json:"exportKey"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Icon         string `json:"icon"`
	AccentColor  string `json:"accentColor"`
	ParentKey    string `json:"parentKey"`
	LeadAgentKey string `json:"leadAgentKey"`
	SortOrder    int    `json:"sortOrder"`
	// DefaultEngineKey 成员默认引擎（BundleEngineProfile.ExportKey）；空 = 跟随上级。
	DefaultEngineKey string `json:"defaultEngineKey,omitempty"`
}

// BundleAgent 一条 Agent 记录。
type BundleAgent struct {
	ExportKey      string `json:"exportKey"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	AvatarColor    string `json:"avatarColor"`
	AvatarIcon     string `json:"avatarIcon"`
	AvatarDataURL  string `json:"avatarDataURL"`
	SystemBadge    string `json:"systemBadge"`
	DepartmentKey  string `json:"departmentKey"`
	ParentAgentKey string `json:"parentAgentKey"`
	SortOrder      int    `json:"sortOrder"`
	PromptJSON     string `json:"promptJSON"`
	// 成员的执行设置：引擎配置引用、「在哪跑」约束（缺席 = 任意设备）、技能授权与
	// 模型 / 力度覆盖（缺席 = 跟随引擎配置）。
	EngineKey               string                `json:"engineKey,omitempty"`
	ExecConstraint          *BundleExecConstraint `json:"execConstraint,omitempty"`
	SkillGrantsRuntime      string                `json:"skillGrantsRuntime,omitempty"`
	SkillGrantsJSON         string                `json:"skillGrantsJSON,omitempty"`
	ModelOverride           *BundleModelOverride  `json:"modelOverride,omitempty"`
	ReasoningEffortOverride string                `json:"reasoningEffortOverride,omitempty"`
}

// BundleModelOverride 成员的模型覆盖，与同步载荷的 ModelOverride 同义：供应商来源记
// providerKey / modelKey（modelKey 空 = 供应商默认），CLI 来源记 runtime / cliModel
// （cliModel 空 = CLI 默认）。
type BundleModelOverride struct {
	Source      string `json:"source"`
	ProviderKey string `json:"providerKey,omitempty"`
	ModelKey    string `json:"modelKey,omitempty"`
	Runtime     string `json:"runtime,omitempty"`
	CLIModel    string `json:"cliModel,omitempty"`
}

// BundleRemoteDevice 一条远端设备记录。
type BundleRemoteDevice struct {
	InstanceUUID      string           `json:"instanceUUID"`
	Name              string           `json:"name"`
	URL               string           `json:"url"`
	DaemonFingerprint devicefp.Carrier `json:"daemonFingerprint"`
	TLSMode           string           `json:"tlsMode"`
	TLSCertPEM        string           `json:"tlsCertPEM"`
	PairedAt          int64            `json:"pairedAt"`
}

// ExportRequest 导出请求。
type ExportRequest struct {
	Scopes         []string `json:"scopes"`
	IncludeSecrets bool     `json:"includeSecrets"`
}

// ExportResult 导出结果。JSON 字段是 base64,因为 wails 的 IPC
// 走 JSON,直接传 []byte 会自动 base64,前端再解。
type ExportResult struct {
	JSON    []byte         `json:"json"`
	Summary map[string]int `json:"summary"`
}

// ItemAction 一条导入条目的处理动作。
type ItemAction string

const (
	ActionCreate    ItemAction = "create"
	ActionOverwrite ItemAction = "overwrite"
	ActionSkip      ItemAction = "skip"
	ActionDuplicate ItemAction = "duplicate"
)

// ImportItem 预览阶段的逐条 diff 信息。
type ImportItem struct {
	Scope         string     `json:"scope"`
	SourceKey     string     `json:"sourceKey"`
	Name          string     `json:"name"`
	Conflict      bool       `json:"conflict"`
	LocalID       int64      `json:"localID,omitempty"`
	LocalName     string     `json:"localName,omitempty"`
	Dangling      bool       `json:"dangling,omitempty"`
	DanglingHint  string     `json:"danglingHint,omitempty"`
	DefaultAction ItemAction `json:"defaultAction"`
}

// ImportPreview 预览返回。
type ImportPreview struct {
	Format          string       `json:"format"`
	Version         int          `json:"version"`
	SecretsIncluded bool         `json:"secretsIncluded"`
	Items           []ImportItem `json:"items"`
}

// ApplyImportRequest 应用导入。
type ApplyImportRequest struct {
	Raw              []byte                `json:"raw"`
	Actions          map[string]ItemAction `json:"actions"`
	FallbackStrategy ItemAction            `json:"fallbackStrategy"`
}

// ApplyImportResult 应用导入返回。
type ApplyImportResult struct {
	Counts map[string]int `json:"counts"`
}
