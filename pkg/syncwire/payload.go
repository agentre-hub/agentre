package syncwire

import (
	"encoding/json"
	"reflect"
	"strings"
)

// 同步载荷的形状:一个 kind 一个类型,整个工作区只有这一份定义。
//
// server 同时是这些对象的一等写入方(CreateOrgObject / UpdateOrgObject / SetProjectLocation
// 与看板写入)。载荷类型要是只活在某一端的私有结构体里,另一端就只能拿字符串字面量读写
// 同一份 JSON —— 加一个字段要改好几处,漏一处不报错,只是那一列在某一端静默变空。所以
// 载荷类型归契约所有,两个宿主消费同一份定义。
//
// **JSON 标签是承重的,不是命名风格。** 这些载荷已经躺在真实账号的
// sync_objects.payload 里,接收端按键名取值:
//
//   - 改一个键名 = 一次静默的数据不兼容,老载荷里那个键从此没人认领;
//   - 改一个 omitempty = 改「这个字段没值」在线上的表示(键不在 / 键在且值为零),
//     那对接收端不是同一件事。
//
// 两者都不会有编译错误。payload_test.go 用零值与满值两份 golden JSON 把每个字段的
// 键名、次序与 omitempty 逐字钉住。
//
// ── 跨机引用规则 ────────────────────────────────────────────────────────────
//
// **载荷里不出现任何本地自增 ID。** 数值主键是某台机器的本地键,在别的机器上指向
// 完全不同的对象。跨机引用一律用三种字符串之一表达:
//
//   - 同步组里的另一个对象 → 它的**同步标识**(`*_sync_id`);
//   - 一台 agentred → 它的**设备指纹**,而且不在载荷里 —— 它走上行/下行项自己的
//     agentred_fingerprint 列(决策 14);
//   - 一个 LLM 供应商 → 它的 **provider_key**(决策 6:llm_providers 整表不出本机,
//     跨机只传这个稳定字符串键)。
//
// GuardPayload 强制执行这条边界:键名以 id 结尾且取值是数字的一律拒。
//
// 同理,**账号内自然键不在载荷里,在列上**:project_location 的(项目同步标识,
// agentred 指纹)与 device_cli_path 的(运行时类型, agentred 指纹)走
// ScopeSyncID / AgentredFingerprint 两列,R4b 的合并与那个部分唯一索引认的都是列。
//
// 载荷也**不带本机独有状态**:项目的本机路径(决策 6、R9)、任务的会话与运行态、
// backend 的 cli_path(每设备覆盖,自成一个 kind)、头像正文(R16a,只传内容哈希)。

// ── 项目 ────────────────────────────────────────────────────────────────────

// ProjectPayload 是 kind=project 的载荷。
//
// **没有 path**:本机路径住在桌面端的 projects.path,只上报、不同步(决策 6、R9);
// 同步进来的项目在接收端是「未配置路径」状态(R10)。也没有 status —— 存活 / 墓碑
// 由上行/下行项的 DeletedAt 表达,本地 status 是它的本机投影。
type ProjectPayload struct {
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Color       string `json:"color"`
	Description string `json:"description"`
	// ParentSyncID 为空即根项目。项目树的父引用,跨机用同步标识表达。
	ParentSyncID string `json:"parent_sync_id,omitempty"`
	// SortOrder 是同一层内的手工排序位次。
	SortOrder int `json:"sort_order"`
	// DefaultDeviceFingerprint 是项目的默认设备(设备指纹字符串,空串 = 没有)。必填:
	// 空串是明确的「没有」,键不在是损坏的载荷。
	DefaultDeviceFingerprint string `json:"default_device_fingerprint"`
}

// ProjectAgentPayload 是 kind=project_agent 的载荷:项目 ↔ Agent 的成员关系。
// 关系表的主键是两个本地自增值,因此两端都只能用同步标识表达。
type ProjectAgentPayload struct {
	ProjectSyncID string `json:"project_sync_id"`
	AgentSyncID   string `json:"agent_sync_id"`
	// JoinedAt 是加入时刻(Unix 毫秒)。成员关系没有别的可改内容:它要么在、要么不在。
	JoinedAt int64 `json:"joined_at"`
}

// ProjectLocationPayload 是 kind=project_location 的载荷:某个项目在某台 agentred
// 上的路径。
//
// 只带路径正文。账号内自然键(项目同步标识, agentred 指纹)**在列上**——
// ScopeSyncID 装项目、AgentredFingerprint 装机器,server 据此按 R4b 合并。
type ProjectLocationPayload struct {
	Path string `json:"path"`
}

// ── 组织 ────────────────────────────────────────────────────────────────────

// DepartmentPayload 是 kind=department 的载荷。
type DepartmentPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Icon        string `json:"icon"`
	AccentColor string `json:"accent_color"`
	// ParentSyncID 为空即根部门。
	ParentSyncID string `json:"parent_sync_id,omitempty"`
	// LeadAgentSyncID 是部门负责人的同步标识。
	//
	// 它与 department ↔ agent 之间存在**引用环**:负责人必须是本部门成员,所以那个
	// Agent 的落地又等着这个部门。接收端因此不能把它当成阻塞引用 —— 两边都阻塞就是
	// 死锁,两行一起躺到过期(桌面端 sync_svc/adapter_org.go 的 refs 注释与
	// adapter_refcycle_test.go 是那道守卫)。
	LeadAgentSyncID string `json:"lead_agent_sync_id,omitempty"`
	SortOrder       int    `json:"sort_order"`
	// DefaultEngineProfileSyncID 是部门的成员默认引擎(引擎配置的同步标识,空串 = 跟随
	// 上级)。必填:空串是明确的「跟随上级」,键不在是损坏的载荷。
	DefaultEngineProfileSyncID string `json:"default_engine_profile_sync_id"`
}

// AgentPayload 是 kind=agent 的载荷。
//
// 里面只有 AvatarHash 而没有头像正文:正文按内容哈希单独走一条路(R16a),
// 一律不进同步载荷(GuardPayload 挡住 avatar_data_url 这个键)。技能授权在 Engine
// 里,与授权时的运行时类型一起带。
type AgentPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	AvatarColor string `json:"avatar_color"`
	AvatarIcon  string `json:"avatar_icon"`
	// AvatarHash 是自定义头像正文的内容哈希;空串 = 没有自定义头像。正文按这个哈希
	// 单独取(R16a),取不到时接收端保留本机已有的那份,不阻塞这一行落地。
	AvatarHash string `json:"avatar_hash,omitempty"`
	// SystemBadge 非空即那一个系统 Agent(唯一合法的「既不属于部门也没有上级」)。
	SystemBadge string `json:"system_badge"`
	// DepartmentSyncID 与 ParentAgentSyncID 是归属的二选一,两个都要如实带出:
	// 接收端的归属选择器靠这两个键决定自己停在哪一组上,不能只带推导后的结果。
	DepartmentSyncID  string `json:"department_sync_id,omitempty"`
	ParentAgentSyncID string `json:"parent_agent_sync_id,omitempty"`
	SortOrder         int    `json:"sort_order"`
	// PromptJSON / ToolsJSON 是两份 JSON 字符串,形状归桌面端所有,契约只搬运不解析
	// —— 解析它就等于在两个宿主里各维护一份同一个结构。
	PromptJSON string `json:"prompt_json"`
	ToolsJSON  string `json:"tools_json"`
	Pinned     bool   `json:"pinned"`
	// MemoryEnabled 是 Agent 的记忆开关。必填:false 是明确的「关」,键不在是损坏的载荷。
	MemoryEnabled bool `json:"memory_enabled"`
	// Engine 是成员的执行设置:引擎配置引用、「在哪跑」约束与技能授权。必填,
	// 其中 exec_constraint.mode 也必填:键不在是损坏的载荷,不能当成「任意设备」。
	Engine AgentEnginePayload `json:"engine"`
}

// AgentEnginePayload 是 Agent 的执行设置。引用走同步标识;技能授权的正文形状归桌面端
// 所有,契约只搬运(与 PromptJSON 同理),它授权时对应的运行时类型一并带上。
type AgentEnginePayload struct {
	// EngineProfileSyncID 为空 = 没有指定引擎配置(沿部门链走账号默认)。
	EngineProfileSyncID string                `json:"engine_profile_sync_id,omitempty"`
	ExecConstraint      ExecConstraintPayload `json:"exec_constraint"`
	SkillGrantsRuntime  string                `json:"skill_grants_runtime,omitempty"`
	SkillGrantsJSON     string                `json:"skill_grants_json,omitempty"`
	// MemberOverride 是成员的模型 / 力度覆盖(内嵌,线上与上面是同一层的键)。键不在即没有覆盖。
	MemberOverride
}

// 模型覆盖的来源(ModelOverride.Source):在引擎配置的哪一种模型来源上选的。
const (
	ModelOverrideSourceProvider = "provider" // 供应商:记供应商 key
	ModelOverrideSourceCLI      = "cli"      // CLI 自身登录:记当时的运行时类型
)

// MemberOverride 是成员在引擎配置之上的两项覆盖,各自独立,缺席 = 跟随引擎配置。成员载荷
// 与账号快照的成员一节共用这一组键;它适不适用于某份引擎配置由 dispatch.ApplyMemberOverride
// 判定,这里只定形状。
type MemberOverride struct {
	// Model 为 nil = 没有模型覆盖。
	Model *ModelOverride `json:"model_override,omitempty"`
	// ReasoningEffort 为空 = 没有力度覆盖;取值与引擎配置的 reasoning_effort 同一词表。
	ReasoningEffort string `json:"reasoning_effort_override,omitempty"`
}

// ModelOverride 是成员的模型覆盖,记着它是在哪个来源上选的(规格「不适用」的判定):
//
//   - Source=provider:ProviderKey 是所选的供应商,ModelKey 是它的某个模型;ModelKey 为空 =
//     该供应商的「默认模型」(每轮按供应商当前默认解析)。
//   - Source=cli:Runtime 是选它时的运行时类型(Claude Code 与 Codex 的模型目录互不通用),
//     CLIModel 是交给 CLI 的模型值;CLIModel 为空 = 「CLI 默认」(不下发模型参数)。
//
// 没有一个键以 id 结尾:跨机引用只用 provider_key 与运行时类型名这样的字符串。
type ModelOverride struct {
	Source      string `json:"source"`
	ProviderKey string `json:"provider_key,omitempty"`
	ModelKey    string `json:"model_key,omitempty"`
	Runtime     string `json:"runtime,omitempty"`
	CLIModel    string `json:"cli_model,omitempty"`
}

// 成员「在哪跑」约束的模式(ExecConstraintPayload.Mode)。约束只做过滤,不做排序 ——
// 顺序属于用户和项目。
const (
	ExecConstraintAny     = "any"     // 任意设备(默认)
	ExecConstraintLabels  = "labels"  // 设备须带全部所选标签
	ExecConstraintDevices = "devices" // 只在这几台设备上
)

// ExecConstraintPayload 是成员「在哪跑」的约束:Mode 取 ExecConstraint* 之一。Labels
// 只在 labels 模式有值,Devices(设备指纹)只在 devices 模式有值。
type ExecConstraintPayload struct {
	Mode    string   `json:"mode"`
	Labels  []string `json:"labels,omitempty"`
	Devices []string `json:"devices,omitempty"`
}

// Normalize 是约束唯一的一套规范化,桌面端读写库与 server 写入核对、派发读取共用:
// 标签 / 设备去空白、去重;空模式读作任意设备,任意设备丢掉残留的清单。第二个返回值
// 为 false 即不合法:labels 模式没有标签、devices 模式没有设备、模式不认识。
func (c ExecConstraintPayload) Normalize() (ExecConstraintPayload, bool) {
	switch c.Mode {
	case "", ExecConstraintAny:
		return ExecConstraintPayload{Mode: ExecConstraintAny}, true
	case ExecConstraintLabels:
		labels := dedupeTrimmed(c.Labels)
		return ExecConstraintPayload{Mode: ExecConstraintLabels, Labels: labels}, len(labels) > 0
	case ExecConstraintDevices:
		devices := dedupeTrimmed(c.Devices)
		return ExecConstraintPayload{Mode: ExecConstraintDevices, Devices: devices}, len(devices) > 0
	default:
		return ExecConstraintPayload{}, false
	}
}

// dedupeTrimmed 去掉每项首尾空白,丢掉空串与重复项,保留首次出现的顺序。
func dedupeTrimmed(in []string) []string {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// EngineProfileConfig 是引擎配置**单类型独占设置**的唯一键表:桌面端 engine_profiles.config_json
// 列、同步载荷的 config 对象与 web API 用的是同一个形状、同一组 camelCase 键。
//
// **EnvJSON 是用户自填的透传环境变量表,按设计随引擎配置上行,在账号下明文存放。**
// App 自管的那批保留键(ANTHROPIC_API_KEY 等)由桌面端的实体校验拒绝入库,但用户
// 自己往里放的任何别的密钥都会原样过机 —— GuardPayload 不是凭据扫描器,挡不住以
// JSON 字符串形式携带的正文(见它的文档)。
//
// 每个键都 omitempty:「没配」在线上就是键不在,全空编成 {}。这里的零值都是合法取值
// (空 sandbox = 走 CLI 默认,空网关地址 = 还没配),哪个键属于哪种后端类型由桌面端的
// 后端实体校验,契约只定形状。
type EngineProfileConfig struct {
	// ModelRoutes 是嵌套的 JSON 对象而不是字符串:套一层字符串会把
	// `{"OPUS":{…}}` 转义成 `"{\"OPUS\":…}"`,人读不了,工具也进不去。
	ModelRoutes           json.RawMessage `json:"modelRoutes,omitempty"`
	Sandbox               string          `json:"sandbox,omitempty"`
	Approval              string          `json:"approval,omitempty"`
	DefaultPermissionMode string          `json:"defaultPermissionMode,omitempty"`
	DefaultModel          string          `json:"defaultModel,omitempty"`
	OpenClawGatewayURL    string          `json:"openclawGatewayUrl,omitempty"`
	OpenClawAgentID       string          `json:"openclawAgentId,omitempty"`
	OpenClawDefaultModel  string          `json:"openclawDefaultModel,omitempty"`
	OpenClawSessionMode   string          `json:"openclawSessionMode,omitempty"`
	HermesURL             string          `json:"hermesUrl,omitempty"`
	// HermesAuthProvider / HermesUserID 是 gated serve 的非敏感展示字段。refresh
	// token 绝不进这里(它只在桌面端 keychain 里)。
	HermesAuthProvider string `json:"hermesAuthProvider,omitempty"`
	HermesUserID       string `json:"hermesUserId,omitempty"`
	// ACPCommand / ACPArgs 仅 acp 使用:外部 ACP Agent 的可执行文件与附加 argv。
	// 它们是账号级身份(与 hermesUrl 同形),没有每设备覆盖通路 —— acp 没有
	// 「已知 CLI」的概念,可执行文件由 backend 自己声明。
	ACPCommand string   `json:"acpCommand,omitempty"`
	ACPArgs    []string `json:"acpArgs,omitempty"`
}

// EngineProfilePayload 是 kind=engine_profile 的载荷:引擎配置,即去掉设备的后端。
//
// 供应商配置自成一个对象(kind=llm_provider),这里只带 ProviderKey 这个稳定字符串键。
// **没有设备**(设备不属于配置)也**没有 cli_path**(每设备覆盖,自成 device_cli_path;
// GuardPayload 对本 kind 挡住它)。Config 是单类型独占设置,整份过机:接收端用它**整体
// 替换**本地那一份,缺席的键即为空(缺整个 config 等同 {})。
// AccountDefault 是「账号默认」标记:永远至多一份配置带它,接收端据此经窄口改默认。
type EngineProfilePayload struct {
	Type            string              `json:"type"`
	Name            string              `json:"name"`
	ProviderKey     string              `json:"provider_key"`
	ModelKey        string              `json:"model_key"`
	EnvJSON         string              `json:"env_json"`
	ReasoningEffort string              `json:"reasoning_effort"`
	Config          EngineProfileConfig `json:"config"`
	AccountDefault  bool                `json:"account_default,omitempty"`
}

// DevicePrefPayload 是 kind=device_pref 的载荷:一台设备的标签与它在账号设备顺序里的
// 位次。设备指纹在列(AgentredFingerprint)上,不在载荷里。
type DevicePrefPayload struct {
	Labels    []string `json:"labels"`
	SortOrder int      `json:"sort_order"`
}

// DeviceCLIPathPayload 是 kind=device_cli_path 的载荷:某种运行时在某台设备上的 CLI
// 路径。(运行时类型, 设备指纹)在列上:ScopeSyncID 装运行时类型,AgentredFingerprint
// 装设备;空路径不上行(「空 = 自动探测」就是没有这一行)。
type DeviceCLIPathPayload struct {
	CLIPath string `json:"cli_path"`
}

// ── LLM 供应商 ──────────────────────────────────────────────────────────────

// LLMProviderPayload 是 kind=llm_provider 的载荷,**唯一携带 API Key 的对象**
// (GuardPayload 只对这一个 kind 放行 api_key 这个键)。
//
// 它的同步标识就是 ProviderKey 本身:别的对象跨机引用供应商时只传这个稳定字符串键
// (决策 6),因此这个对象没有第二套标识。
//
// 模型行**内嵌**而不另起一个 kind:model_key 由此保持稳定,又不必为一张从属表再造
// 一整套同步对象。
type LLMProviderPayload struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	// DefaultModelKey 指向 Models 里某一项的 ModelKey。
	DefaultModelKey string             `json:"default_model_key"`
	Enabled         bool               `json:"enabled"`
	Models          []LLMProviderModel `json:"models"`
	// Reach 是「谁能连到」。必填,其中 mode 也必填:键不在是损坏的载荷,不能当成
	// 「任何设备」。
	Reach LLMProviderReach `json:"reach"`
}

// 供应商「谁能连到」的模式(LLMProviderReach.Mode)。
const (
	ReachAny     = "any"     // 任何设备(默认)
	ReachDevices = "devices" // 只有 Devices 里列出的设备
)

// LLMProviderReach 是供应商的可达范围:Mode 取 ReachAny(任何设备)/ ReachDevices(只有
// Devices 里的设备指纹)。空的或不认识的 Mode 是坏数据,不是「任何设备」;判断一律用
// dispatch.Reachable / dispatch.CheckProvider。
type LLMProviderReach struct {
	Mode    string   `json:"mode"`
	Devices []string `json:"devices,omitempty"`
}

// LLMProviderModel 是内嵌在 LLMProviderPayload 里的一行模型。它**不是**一个 kind:
// 模型跟着供应商整行走。
type LLMProviderModel struct {
	// ModelKey 是账号内稳定的模型键,别的对象(后端、任务)按它引用模型。
	ModelKey string `json:"model_key"`
	// ModelID 是发给供应商 API 的那个字符串。它以 id 结尾但**是字符串**,因此不落进
	// GuardPayload 的本地自增 ID 那一条。
	ModelID string `json:"model_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// ContextWindow / MaxOutput 为 0 = 未知,带 omitempty 一并缺席:线上「没填」与
	// 「填了 0」不该长成同一个样子。
	ContextWindow int `json:"context_window,omitempty"`
	MaxOutput     int `json:"max_output,omitempty"`
	// TextOnly 为 true 表示该模型仅支持文本输入（不支持图片）；缺省 false 表示支持图片，
	// 带 omitempty 使支持图片的模型在线上省略该键，旧载荷缺席时亦解为支持。
	TextOnly bool `json:"text_only,omitempty"`
}

// ── 看板 ────────────────────────────────────────────────────────────────────

// LabelPayload 是 kind=label 的载荷。
//
// Status 在载荷里,而别的对象的存活 / 墓碑只靠 DeletedAt 表达:server 没有本地行,
// 它的看板读路径把 sync_objects 的载荷直接拼成响应,没有这一列就判不出一个标签还
// 在不在。桌面端落地时**不**读它 —— 一条活着的下行项按定义就是活的(决策 20)。
type LabelPayload struct {
	Name   string `json:"name"`
	Tone   string `json:"tone"`
	Status int    `json:"status"`
}

// IssuePayload 是 kind=issue 的载荷。
//
// 载荷里**没有运行态**:agent_status、session_id 与 source 是某一台机器上这一轮跑
// 成什么样,跨机没有意义,也不该让另一端的界面显示一个它并不持有的会话。也没有
// state —— 它完全由 Stage 推导(stage=done 即已完成),两端各自算。
//
// 执行归属的四个字段里,Agent 与引擎配置是账号级对象、用同步标识表达;供应商与模型
// 本来就是稳定的字符串键。
type IssuePayload struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Stage       string `json:"stage"`
	// Position 是同一列内的排序位置,取浮点是为了在两张卡之间插入而不重排整列。
	Position      float64 `json:"position"`
	ProjectSyncID string  `json:"project_sync_id,omitempty"`
	AgentSyncID   string  `json:"agent_sync_id,omitempty"`
	// EngineProfileSyncID 是任务指定的引擎配置(空 = 跟随执行 Agent 生效的那份)。
	EngineProfileSyncID string `json:"engine_profile_sync_id,omitempty"`
	LLMProviderKey      string `json:"llm_provider_key"`
	LLMModelKey         string `json:"llm_model_key"`
	// ClosedAt 是完成时刻(Unix 毫秒),0 = 未完成。
	ClosedAt int64 `json:"closed_at"`
	// DeviceFingerprint 是任务指定的设备(承载者指纹,空串 = 不指定,从任务开会话时按派发
	// 规则自动选)。必填:空串是明确的「清除」(与 ProjectPayload.DefaultDeviceFingerprint
	// 同一口径),键不在是损坏的载荷。
	DeviceFingerprint string `json:"device_fingerprint"`
}

// IssueLabelPayload 是 kind=issue_label 的载荷:任务 ↔ 标签的关联。
// 关联表的主键是 (issue_id, label_id) 两个本地自增值,在另一台机器上指向完全不同的
// 两行,因此两端都只能用同步标识表达。
type IssueLabelPayload struct {
	IssueSyncID string `json:"issue_sync_id"`
	LabelSyncID string `json:"label_sync_id"`
}

// ── 记忆 ────────────────────────────────────────────────────────────────────

// MemoryPayload 是 kind=memory 的载荷:一条 Agent 记忆,含状态、置顶与上一版。
//
// 归属用 OwnerKind + OwnerSyncID 表达:全局层没有同步标识(OwnerSyncID 缺席),其余
// 三层是对应部门 / Agent / 项目的同步标识。没有会话号与 Agent 本地 ID —— 创建者与最近
// 变更者只带种类(user / ai),具体是哪个会话只在产生它的那台机器上有意义。
type MemoryPayload struct {
	OwnerKind   string `json:"owner_kind"`
	OwnerSyncID string `json:"owner_sync_id,omitempty"`
	Summary     string `json:"summary"`
	Detail      string `json:"detail"`
	PrevSummary string `json:"prev_summary"`
	PrevDetail  string `json:"prev_detail"`
	Pinned      bool   `json:"pinned"`
	// State 是 normal / archived。彻底删除是墓碑,不走这个字段。
	State       string `json:"state"`
	CreatorKind string `json:"creator_kind"`
	// ChangeAction / ChangeActorKind / ChangedAt 是最近一次变更;「最近变更」页与预算
	// 取舍里的「最近修改」都读 ChangedAt(Unix 毫秒)。
	ChangeAction    string `json:"change_action"`
	ChangeActorKind string `json:"change_actor_kind"`
	ChangedAt       int64  `json:"changed_at"`
}

// ── 审阅 ────────────────────────────────────────────────────────────────────

// ReviewReviewerPayload 是审阅里的单个审阅者条目（用户或某个 agent）。
// Verdict 与 VerdictRound 仅用于 agent 审阅者；用户的结论记在 ReviewPayload 顶层。
type ReviewReviewerPayload struct {
	Kind              string `json:"kind"`
	AgentSyncID       string `json:"agent_sync_id,omitempty"`
	Conversation      string `json:"conversation,omitempty"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	Verdict           string `json:"verdict,omitempty"`
	VerdictRound      int    `json:"verdict_round,omitempty"`
}

// ReviewAttachmentPayload 是交付物或评论里的附件引用。附件正文永不进入同步载荷。
type ReviewAttachmentPayload struct {
	SHA256 string `json:"sha256"`
	Name   string `json:"name"`
	MIME   string `json:"mime,omitempty"`
	Size   int64  `json:"size"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

// ReviewChecklistEvidencePayload 是完成清单条目的一条依据引用（附件名、文件路径或提交哈希）。
type ReviewChecklistEvidencePayload struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Label string `json:"label,omitempty"`
}

// ReviewChecklistItemPayload 是某一轮交付物里的单条完成清单项。
type ReviewChecklistItemPayload struct {
	ID       string                           `json:"id"`
	Title    string                           `json:"title"`
	Note     string                           `json:"note,omitempty"`
	State    string                           `json:"state"`
	Reason   string                           `json:"reason,omitempty"`
	Evidence []ReviewChecklistEvidencePayload `json:"evidence,omitempty"`
}

// ReviewPayload 是 kind=review 的载荷。
// 跨机引用全部使用同步标识与设备指纹，不含本机自增编号（#N 仅在桌面端本地有意义）。
// 交付说明属于每一轮（ReviewActivityPayload.Note），审阅本身不单设描述字段。
type ReviewPayload struct {
	ProjectSyncID           string                  `json:"project_sync_id"`
	Title                   string                  `json:"title"`
	SourceBranch            string                  `json:"source_branch,omitempty"`
	BaseBranch              string                  `json:"base_branch,omitempty"`
	OriginKind              string                  `json:"origin_kind"`
	OriginAgentSyncID       string                  `json:"origin_agent_sync_id,omitempty"`
	OriginConversation      string                  `json:"origin_conversation,omitempty"`
	OriginTitle             string                  `json:"origin_title,omitempty"`
	OriginDeviceFingerprint string                  `json:"origin_device_fingerprint,omitempty"`
	Reviewers               []ReviewReviewerPayload `json:"reviewers,omitempty"`
	HumanVerdict            string                  `json:"human_verdict,omitempty"`
	// HumanVerdictRound 记录用户最近一次给出结论的轮次，用于判定同轮内审阅 agent
	// 的结论是否应改变审阅状态。
	HumanVerdictRound     int    `json:"human_verdict_round,omitempty"`
	HostKind              string `json:"host_kind,omitempty"`
	HostDeviceFingerprint string `json:"host_device_fingerprint,omitempty"`
	HostPath              string `json:"host_path,omitempty"`
	IssueSyncID           string `json:"issue_sync_id,omitempty"`
	Status                string `json:"status"`
	Round                 int    `json:"round"`
	HeadSHA               string `json:"head_sha,omitempty"`
	ApprovedHead          string `json:"approved_head,omitempty"`
	MergedSHA             string `json:"merged_sha,omitempty"`
	MergeMethod           string `json:"merge_method,omitempty"`
	UpstreamState         string `json:"upstream_state,omitempty"`
	UpstreamError         string `json:"upstream_error,omitempty"`
	Createtime            int64  `json:"createtime"`
	Updatetime            int64  `json:"updatetime"`
}

// ReviewCommitPayload 是审阅轮次里记录的一条提交摘要。
type ReviewCommitPayload struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
}

// ReviewActivityPayload 是 kind=review_activity 的载荷（仅追加）。
type ReviewActivityPayload struct {
	ReviewSyncID     string                       `json:"review_sync_id"`
	Kind             string                       `json:"kind"`
	ActorKind        string                       `json:"actor_kind"`
	ActorAgentSyncID string                       `json:"actor_agent_sync_id,omitempty"`
	At               int64                        `json:"at"`
	Round            int                          `json:"round"`
	Note             string                       `json:"note,omitempty"`
	Attachments      []ReviewAttachmentPayload    `json:"attachments,omitempty"`
	Checklist        []ReviewChecklistItemPayload `json:"checklist,omitempty"`
	HeadSHA          string                       `json:"head_sha,omitempty"`
	BaseSHA          string                       `json:"base_sha,omitempty"`
	Commits          []ReviewCommitPayload        `json:"commits,omitempty"`
	Verdict          string                       `json:"verdict,omitempty"`
	Summary          string                       `json:"summary,omitempty"`
	CommentCount     int                          `json:"comment_count,omitempty"`
	// ThreadSyncIDs 是随这次 submitted 一起发布的对话串：时间线据此把讨论排在这次提交下面。
	// 草稿可能几小时前就写好，按时间猜会归错。
	ThreadSyncIDs  []string `json:"thread_sync_ids,omitempty"`
	FixAgentSyncID string   `json:"fix_agent_sync_id,omitempty"`
	ToAgentSyncID  string   `json:"to_agent_sync_id,omitempty"`
	MergeMethod    string   `json:"merge_method,omitempty"`
	MergedSHA      string   `json:"merged_sha,omitempty"`
	OK             bool     `json:"ok"`
	Reason         string   `json:"reason,omitempty"`
}

// ReviewThreadPayload 是 kind=review_thread 的载荷：锚定在代码行、文本行、图片坐标、
// 整个附件或完成清单项上的对话串。
type ReviewThreadPayload struct {
	ReviewSyncID          string  `json:"review_sync_id"`
	Round                 int     `json:"round"`
	Anchor                string  `json:"anchor"`
	Path                  string  `json:"path,omitempty"`
	AttachmentSHA256      string  `json:"attachment_sha256,omitempty"`
	Side                  string  `json:"side,omitempty"`
	StartLine             int     `json:"start_line,omitempty"`
	EndLine               int     `json:"end_line,omitempty"`
	X                     float64 `json:"x,omitempty"`
	Y                     float64 `json:"y,omitempty"`
	ItemID                string  `json:"item_id,omitempty"`
	Snippet               string  `json:"snippet,omitempty"`
	Resolved              bool    `json:"resolved"`
	Draft                 bool    `json:"draft"`
	ChatReplyConversation string  `json:"chat_reply_conversation,omitempty"`
	ChatReplyMessage      string  `json:"chat_reply_message,omitempty"`
	ChatReplyAgentSyncID  string  `json:"chat_reply_agent_sync_id,omitempty"`
	ChatReplyAt           int64   `json:"chat_reply_at,omitempty"`
	Createtime            int64   `json:"createtime"`
	Updatetime            int64   `json:"updatetime"`
}

// ReviewCommentPayload 是 kind=review_comment 的载荷：挂在对话串下的一条评论，或
// ThreadSyncID 为空时表示概览时间线上的普通评论。
type ReviewCommentPayload struct {
	ReviewSyncID          string                    `json:"review_sync_id"`
	ThreadSyncID          string                    `json:"thread_sync_id,omitempty"`
	ActorKind             string                    `json:"actor_kind"`
	ActorAgentSyncID      string                    `json:"actor_agent_sync_id,omitempty"`
	Body                  string                    `json:"body,omitempty"`
	Attachments           []ReviewAttachmentPayload `json:"attachments,omitempty"`
	ToAgentSyncIDs        []string                  `json:"to_agent_sync_ids,omitempty"`
	DeliveredConversation string                    `json:"delivered_conversation,omitempty"`
	DeliveredQueueID      string                    `json:"delivered_queue_id,omitempty"`
	Createtime            int64                     `json:"createtime"`
}

// ReviewMarkPayload 是 kind=review_mark 的载荷：某个审阅者在某一轮对单条完成清单项
// 的「认可 / 要改」标记（草稿允许为空串表示显式清除）。
type ReviewMarkPayload struct {
	ReviewSyncID     string `json:"review_sync_id"`
	Round            int    `json:"round"`
	ItemID           string `json:"item_id"`
	ActorKind        string `json:"actor_kind"`
	ActorAgentSyncID string `json:"actor_agent_sync_id,omitempty"`
	Mark             string `json:"mark"`
	Draft            bool   `json:"draft"`
	Createtime       int64  `json:"createtime"`
	Updatetime       int64  `json:"updatetime"`
}

// ── 自动化 ──────────────────────────────────────────────────────────────────

// AutomationPayload 是 kind=automation 的载荷。
//
// 规格「同步范围」：除密钥类环境变量的值、数据源 state、去重记录、下次 / 上次检查
// 时间与运行记录之外，定义的其余部分都随账号同步。那些本机列不进载荷（StateJSON /
// NextRunAt / LastCheckedAt / runs / seen keys），密钥值也不进。
//
// 执行归属与任务同一套写法：项目 / Agent / 引擎配置用同步标识，会话设备用承载者
// 指纹，供应商与模型是稳定字符串键。ExecutionDeviceFingerprint 是这条自动化的执行
// 设备（定时、拉取远程触发、跑数据源脚本的那台桌面端）；空串是上行前就消掉的——
// 上行端会把「未登录时创建」解释成本机指纹，不让一个空值在别的设备上变成「谁都能跑」。
//
// SourceEnv 是结构化数组而不是 JSON 字符串：密钥项只带 key 与 secret，value 在线上
// 缺席（omitempty）。GuardPayload 把「secret 为真却带着非空值」单独拒掉。
type AutomationPayload struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// ExecutionDeviceFingerprint 是执行设备（承载者指纹）。必填：空串是明确的「用
	// 本机」，键不在是损坏的载荷。
	ExecutionDeviceFingerprint string `json:"execution_device_fingerprint"`

	ScheduleEnabled  bool   `json:"schedule_enabled"`
	ScheduleCron     string `json:"schedule_cron"`
	ScheduleTimezone string `json:"schedule_timezone"`

	WebhookEnabled bool `json:"webhook_enabled"`

	SourceEnabled         bool               `json:"source_enabled"`
	SourceInterpreter     string             `json:"source_interpreter"`
	SourceInterpreterPath string             `json:"source_interpreter_path"`
	SourceScript          string             `json:"source_script"`
	SourceEnv             []AutomationEnvVar `json:"source_env"`

	ProjectSyncID       string `json:"project_sync_id,omitempty"`
	AgentSyncID         string `json:"agent_sync_id,omitempty"`
	EngineProfileSyncID string `json:"engine_profile_sync_id,omitempty"`
	// SessionDeviceFingerprint 是自动化开出的会话指派的设备（承载者指纹，空 = 按
	// 派发规则自动选）。必填：空串是明确的「自动」，键不在是损坏的载荷。
	SessionDeviceFingerprint string `json:"session_device_fingerprint"`
	LLMProviderKey           string `json:"llm_provider_key"`
	LLMModelKey              string `json:"llm_model_key"`
	PermissionMode           string `json:"permission_mode"`
	Prompt                   string `json:"prompt"`
}

// AutomationEnvVar 是数据源脚本环境变量的一项。Secret 为真时 Value 只存在于执行
// 设备上，线上缺席。
type AutomationEnvVar struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret"`
}

// ── 插件、市场来源与网页应用 ─────────────────────────────────────────────────

// MaxWebAppHTMLBytes 是 kind=web_app 载荷中 html 字段允许的最大字节数（1 MiB）。
const MaxWebAppHTMLBytes = 1 << 20

// 插件来源类型（PluginSourceRef.Type）。
const (
	PluginSourceRemote  = "remote"
	PluginSourceCommand = "command"
	PluginSourceGit     = "git"
	PluginSourceIndex   = "index"
)

// 插件运行位置模式（PluginPlacement.Mode）。
const (
	PluginPlacementSession = "session"
	PluginPlacementDevice  = "device"
)

// PluginSourcePayload 是 kind=plugin_source 的载荷：自定义插件市场来源（git 仓库或 HTTPS 索引）。
type PluginSourcePayload struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Ref  string `json:"ref,omitempty"`
}

// PluginPayload 是 kind=plugin 的载荷：已安装插件的同步定义（不含任何密钥值）。
type PluginPayload struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Enabled     bool   `json:"enabled"`
	// ClaimedAt 是用户最近一次安装或启用它的时间（毫秒），决定几个插件接管同一项内容时由谁显示，见
	// ResolvePluginUIOwners；0 表示用户没有选择过，例如预装的。由 server 写入，只增不减。
	ClaimedAt            int64             `json:"claimed_at,omitempty"`
	Source               PluginSourceRef   `json:"source"`
	Manifest             PluginManifest    `json:"manifest"`
	Config               map[string]string `json:"config,omitempty"`
	Placement            PluginPlacement   `json:"placement"`
	ToolModes            map[string]string `json:"tool_modes,omitempty"`
	AgentSyncIDs         []string          `json:"agent_sync_ids,omitempty"`
	AutoGrant            bool              `json:"auto_grant,omitempty"`
	ExcludedAgentSyncIDs []string          `json:"excluded_agent_sync_ids,omitempty"`
	Link                 *PluginLink       `json:"link,omitempty"`
}

// PluginSourceRef 描述插件的安装来源；跨机引用市场来源用 SourceSyncID。
//
// SHA256 是 index 来源的归档校验值。git 来源只有随程序附带的版本带它，是那个版本的内容哈希（见
// pluginspec/bundled）；此时没有 Commit 表示这个版本还没有在来源里发布，联网取不到。
type PluginSourceRef struct {
	Type         string `json:"type"`
	URL          string `json:"url,omitempty"`
	Ref          string `json:"ref,omitempty"`
	Commit       string `json:"commit,omitempty"`
	Path         string `json:"path,omitempty"`
	Archive      string `json:"archive,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	SourceSyncID string `json:"source_sync_id,omitempty"`
}

// PluginManifest 是规范化后的插件清单，手动添加的 remote / command 来源同样用此结构
// （它们的环境变量名与请求头名作为 secret=true 的配置项声明在 Config 中，值不进同步）。
type PluginManifest struct {
	Servers     []PluginManifestServer `json:"servers,omitempty"`
	Config      []PluginConfigItem     `json:"config,omitempty"`
	Events      []string               `json:"events,omitempty"`
	EventBody   bool                   `json:"event_body,omitempty"`
	Callbacks   []string               `json:"callbacks,omitempty"`
	Domains     []string               `json:"domains,omitempty"`
	Permissions []string               `json:"permissions,omitempty"`
	DisplayName string                 `json:"display_name,omitempty"`
	Publisher   string                 `json:"publisher,omitempty"`
	Categories  []string               `json:"categories,omitempty"`
	Homepage    string                 `json:"homepage,omitempty"`
	Placement   string                 `json:"placement,omitempty"`
	Skills      []string               `json:"skills,omitempty"`
	// UI 是界面部分；nil 表示插件没有界面。
	UI *PluginManifestUI `json:"ui,omitempty"`
}

// PluginManifestServer 是清单声明的单个 MCP 服务（不含任何密钥值，只记录环境变量与请求头的键名）。
type PluginManifestServer struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Command    string   `json:"command,omitempty"`
	Args       []string `json:"args,omitempty"`
	URL        string   `json:"url,omitempty"`
	EnvKeys    []string `json:"env_keys,omitempty"`
	HeaderKeys []string `json:"header_keys,omitempty"`
}

// PluginConfigItem 是清单声明的单个配置项。
type PluginConfigItem struct {
	Key         string              `json:"key"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Type        string              `json:"type,omitempty"`
	Options     []string            `json:"options,omitempty"`
	Secret      bool                `json:"secret,omitempty"`
	Required    bool                `json:"required,omitempty"`
	Default     string              `json:"default,omitempty"`
	Header      *PluginConfigHeader `json:"header,omitempty"`
}

// PluginConfigHeader 是配置项映射到 HTTP 请求头的规则。
type PluginConfigHeader struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix,omitempty"`
}

// PluginPlacement 是插件的运行位置：跟随会话所在设备（session）或固定在一台设备上（device）。
type PluginPlacement struct {
	Mode              string `json:"mode"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
}

// PluginLink 是插件的事件订阅、回调权限与绑定人员设置。
type PluginLink struct {
	Events             map[string]bool        `json:"events,omitempty"`
	IncludeBody        bool                   `json:"include_body,omitempty"`
	Can                PluginLinkCapabilities `json:"can"`
	CreateAgentSyncIDs []string               `json:"create_agent_sync_ids,omitempty"`
	DefaultAgentSyncID string                 `json:"default_agent_sync_id,omitempty"`
	People             []PluginBoundPerson    `json:"people,omitempty"`
}

// PluginLinkCapabilities 是插件允许执行的回调能力开关。
type PluginLinkCapabilities struct {
	Reply   bool `json:"reply"`
	Approve bool `json:"approve"`
	Create  bool `json:"create"`
}

// PluginBoundPerson 是插件绑定的一名外部账号人员；BoundAt 为 Unix 毫秒。
type PluginBoundPerson struct {
	ExternalID string `json:"external_id"`
	Name       string `json:"name"`
	BoundAt    int64  `json:"bound_at"`
}

// WebAppPayload 是 kind=web_app 的载荷：用户保存的单文件网页应用（html 不超过 1 MiB）。
type WebAppPayload struct {
	Name                 string `json:"name"`
	Icon                 string `json:"icon,omitempty"`
	HTML                 string `json:"html"`
	OriginConversationID string `json:"origin_conversation_id,omitempty"`
	// Panel 对应清单的 panel；不是从清单装来的网页应用用 DefaultAppPanel。
	Panel AppPanel `json:"panel"`
	// Shareable 为 false 时应用不能分享：不建新链接，已有的链接也不放行。
	Shareable bool `json:"shareable"`
}

// UnmarshalJSON 把没写的 panel 与 shareable 当成清单没写：默认面板、可以分享。
func (p *WebAppPayload) UnmarshalJSON(raw []byte) error {
	type plain WebAppPayload
	out := plain{Panel: DefaultAppPanel(), Shareable: true}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*p = WebAppPayload(out)
	return nil
}

// ── kind ↔ 载荷类型 ─────────────────────────────────────────────────────────

// payloadTypes 是「哪种 kind 对应哪个载荷类型」这件事的唯一答案。
//
// kind 与载荷类型的对应要是只散落在各 adapter 的 kind() 方法里,sync_svc 之外就没有
// 任何地方说得出来。收进契约之后,新增一个 kind 却忘了给它载荷类型,payload_test.go
// 当场红 —— 而不是等到某一端解出一片空值。
var payloadTypes = map[string]reflect.Type{
	KindProject:         reflect.TypeOf(ProjectPayload{}),
	KindDepartment:      reflect.TypeOf(DepartmentPayload{}),
	KindAgent:           reflect.TypeOf(AgentPayload{}),
	KindEngineProfile:   reflect.TypeOf(EngineProfilePayload{}),
	KindDevicePref:      reflect.TypeOf(DevicePrefPayload{}),
	KindDeviceCLIPath:   reflect.TypeOf(DeviceCLIPathPayload{}),
	KindProjectAgent:    reflect.TypeOf(ProjectAgentPayload{}),
	KindProjectLocation: reflect.TypeOf(ProjectLocationPayload{}),
	KindPluginSource:    reflect.TypeOf(PluginSourcePayload{}),
	KindPlugin:          reflect.TypeOf(PluginPayload{}),
	KindWebApp:          reflect.TypeOf(WebAppPayload{}),
	KindAutomation:      reflect.TypeOf(AutomationPayload{}),
	KindMemory:          reflect.TypeOf(MemoryPayload{}),
	KindLLMProvider:     reflect.TypeOf(LLMProviderPayload{}),
	KindModelPrice:      reflect.TypeOf(ModelPricePayload{}),
	KindLabel:           reflect.TypeOf(LabelPayload{}),
	KindIssue:           reflect.TypeOf(IssuePayload{}),
	KindIssueLabel:      reflect.TypeOf(IssueLabelPayload{}),
	KindReview:          reflect.TypeOf(ReviewPayload{}),
	KindReviewActivity:  reflect.TypeOf(ReviewActivityPayload{}),
	KindReviewThread:    reflect.TypeOf(ReviewThreadPayload{}),
	KindReviewComment:   reflect.TypeOf(ReviewCommentPayload{}),
	KindReviewMark:      reflect.TypeOf(ReviewMarkPayload{}),

	KindSessionIssueLink: reflect.TypeOf(SessionIssueLinkPayload{}),
	KindSessionDispatch:  reflect.TypeOf(SessionDispatchPayload{}),
}

// PayloadFor 按对象类型造一份新的空载荷,返回的是**指针**,可以直接交给
// json.Unmarshal。不认识的类型返回 (nil, false) —— 取值域与 Kinds 一样是闭合的。
//
// 知道自己在解什么的调用方直接用具体类型(`var p syncwire.IssuePayload`)更清楚;
// 这个口子是给按 kind 分发、拿不到静态类型的那几处用的。
//
// **它不是写路径的工具。** sync_objects 是整行 last-write-wins,把一份载荷解进
// 结构体再 marshal 回去,会把这个类型当下不认识的键(对端新版本刚加的)静默抹掉。
// 写一个键就走 map[string]any 往返,只覆盖这次真的涉及的键。
func PayloadFor(kind string) (any, bool) {
	t, ok := payloadTypes[kind]
	if !ok {
		return nil, false
	}
	return reflect.New(t).Interface(), true
}
