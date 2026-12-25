package syncwire

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
)

// 本文件是插件界面部分的契约：清单里的界面声明（随 PluginManifest 同步），以及安装、
// 启用、登记与取文件的端点。
//
// 端点由桌面端（设备凭据，带同步版本头）与控制台（浏览器会话）共用；除取文件外都用标准
// {"code","msg","data"} 信封，账号取自凭据。带界面的插件，来源、版本、清单与启用只能经
// 这些端点修改；停用、卸载、授权、工具设置与配置仍走原有的同步与控制台接口。

// ── 清单的界面部分 ──────────────────────────────────────────────────────────

// PluginUIAPIVersion 是本构建支持的界面接口版本；清单要求更高版本的界面不运行。
const PluginUIAPIVersion = 1

// 接管位置（PluginUIClaim.Placement）：正文标签与代码块。
const (
	PluginUIPlacementTag   = "tag"
	PluginUIPlacementFence = "fence"
)

// 界面可以声明的动作（PluginManifestUI.Actions）；没有声明的一律拒绝。
// 报告高度与错误是显示所必需的，始终允许，不在此列。
const (
	PluginUIActionMessage  = "message"   // 发一条用户消息
	PluginUIActionOpenLink = "open-link" // 打开外部链接
	PluginUIActionCall     = "call"      // 调用同一插件的设备部分
	PluginUIActionExpand   = "expand"    // 临时放大
	PluginUIActionDraft    = "draft"     // 保存未发送的值
	// PluginUIActionRemoteImages 显示任意 HTTPS 网站的图片；只放宽图片，别的请求仍按 Domains。
	PluginUIActionRemoteImages = "remote-images"
)

// PluginManifestUI 是清单声明的界面部分。
type PluginManifestUI struct {
	// API 是插件要求的界面接口版本，见 APISupported。
	API int `json:"api"`
	// Entry 是入口网页，Assets 是附带文件（按路径排序）。
	Entry  PluginUIFile   `json:"entry"`
	Assets []PluginUIFile `json:"assets,omitempty"`
	// Claims 是接管的内容，只含当前版本认识的位置。
	Claims []PluginUIClaim `json:"claims,omitempty"`
	// Actions 是需要的动作，取值见 PluginUIAction*；接口版本更高的清单里可能有不认识的。
	Actions []string `json:"actions,omitempty"`
	// Domains 是允许访问的网站，规范化为小写的 https://host[:port]。
	Domains []string `json:"domains,omitempty"`
	// UnsupportedPlacements 是清单里写了、当前版本不认识因而忽略的接管位置，供安装确认说明。
	UnsupportedPlacements []string `json:"unsupported_placements,omitempty"`
}

// PluginUIFile 是界面部分的一个文件。附带文件用列表而不是以路径为键的对象：路径由作者
// 起名，作键会撞上载荷守卫的敏感键名。
type PluginUIFile struct {
	// Path 是相对插件目录的路径，用 / 分隔。
	Path string `json:"path"`
	// SHA256 是内容哈希（小写十六进制），也是取文件的标识。
	SHA256 string `json:"sha256"`
	// Size 是字节数。
	Size int64 `json:"size"`
}

// PluginUIClaim 是一项接管：位置加名称。代码块的语言名一律小写。
type PluginUIClaim struct {
	Placement string `json:"placement"`
	Name      string `json:"name"`
}

// APISupported 报告本构建能否运行这份界面。
func (u *PluginManifestUI) APISupported() bool {
	return u.API <= PluginUIAPIVersion
}

// Files 返回界面部分的全部文件，入口在前、附带文件在后。
func (u *PluginManifestUI) Files() []PluginUIFile {
	if u == nil {
		return nil
	}
	return append([]PluginUIFile{u.Entry}, u.Assets...)
}

// Clone 返回一份深拷贝。
func (u *PluginManifestUI) Clone() *PluginManifestUI {
	if u == nil {
		return nil
	}
	out := *u
	out.Assets = slices.Clone(u.Assets)
	out.Claims = slices.Clone(u.Claims)
	out.Actions = slices.Clone(u.Actions)
	out.Domains = slices.Clone(u.Domains)
	out.UnsupportedPlacements = slices.Clone(u.UnsupportedPlacements)
	return &out
}

// ── 每一种内容由谁显示 ───────────────────────────────────────────────────────

// PluginUIHolder 是一个启用中的界面插件，参与决定内容由谁显示。
type PluginUIHolder struct {
	SyncID string
	UI     *PluginManifestUI
	// ClaimedAt 见 PluginPayload.ClaimedAt。
	ClaimedAt int64
	// Local 表示它来自这台设备上的目录，在这台设备上总是优先。
	Local bool
}

// PluginUIOwners 记着每一项内容此刻由哪个插件显示。
type PluginUIOwners map[PluginUIClaim]string

// ResolvePluginUIOwners 决定每一项内容由谁显示：本机目录的优先，其余归最近一次由用户安装或启用的，
// 时间相同时取同步标识靠前的。各端都用这一份，不会各有一套优先规则。
func ResolvePluginUIOwners(holders []PluginUIHolder) PluginUIOwners {
	ranked := slices.DeleteFunc(slices.Clone(holders), func(h PluginUIHolder) bool {
		return h.UI == nil || !h.UI.APISupported() || h.UI.Entry.SHA256 == ""
	})
	slices.SortStableFunc(ranked, func(a, b PluginUIHolder) int {
		switch {
		case a.Local != b.Local && a.Local:
			return -1
		case a.Local != b.Local:
			return 1
		}
		return cmp.Or(cmp.Compare(b.ClaimedAt, a.ClaimedAt), strings.Compare(a.SyncID, b.SyncID))
	})
	owners := PluginUIOwners{}
	for _, h := range ranked {
		for _, claim := range h.UI.Claims {
			if _, taken := owners[claim.normalized()]; !taken {
				owners[claim.normalized()] = h.SyncID
			}
		}
	}
	return owners
}

// Of 返回显示这一项内容的插件；没有时为空。
func (o PluginUIOwners) Of(claim PluginUIClaim) string { return o[claim.normalized()] }

// Shown 从 claims 里选出由 syncID 显示的。
func (o PluginUIOwners) Shown(syncID string, claims []PluginUIClaim) []PluginUIClaim {
	var out []PluginUIClaim
	for _, claim := range claims {
		if o.Of(claim) == syncID {
			out = append(out, claim)
		}
	}
	return out
}

// ShownByOthers 把 claims 里由别的插件显示的按那个插件分组，按同步标识排序；nameOf 给出插件名。
func (o PluginUIOwners) ShownByOthers(syncID string, claims []PluginUIClaim, nameOf func(syncID string) string) []PluginTakeover {
	var out []PluginTakeover
	for _, claim := range claims {
		owner := o.Of(claim)
		if owner == "" || owner == syncID {
			continue
		}
		i := slices.IndexFunc(out, func(t PluginTakeover) bool { return t.SyncID == owner })
		if i < 0 {
			i, out = len(out), append(out, PluginTakeover{SyncID: owner, Name: nameOf(owner)})
		}
		out[i].Claims = append(out[i].Claims, claim)
	}
	slices.SortFunc(out, func(a, b PluginTakeover) int { return strings.Compare(a.SyncID, b.SyncID) })
	return out
}

// PluginUITakeovers 列出 candidate 加入（或换成新版本）之后改由它显示、现在由别的插件显示的内容。
// holders 是现在启用着的插件，可以含 candidate 自己的旧版本。
func PluginUITakeovers(holders []PluginUIHolder, candidate PluginUIHolder, nameOf func(syncID string) string) []PluginTakeover {
	if candidate.UI == nil {
		return nil
	}
	after := append(slices.DeleteFunc(slices.Clone(holders), func(h PluginUIHolder) bool { return h.SyncID == candidate.SyncID }), candidate)
	gained := ResolvePluginUIOwners(after).Shown(candidate.SyncID, candidate.UI.Claims)
	return ResolvePluginUIOwners(holders).ShownByOthers(candidate.SyncID, gained, nameOf)
}

// NextPluginClaimedAt 是用户此刻选择一个插件要记的时间：总比已有的都晚，时钟回拨也不例外。
func NextPluginClaimedAt(nowMs int64, holders []PluginUIHolder) int64 {
	for _, h := range holders {
		nowMs = max(nowMs, h.ClaimedAt+1)
	}
	return nowMs
}

func (c PluginUIClaim) normalized() PluginUIClaim {
	c.Name = strings.ToLower(c.Name)
	return c
}

// ── 更新时的能力差异 ────────────────────────────────────────────────────────

// PluginChangeKind 是更新时需要用户重新确认的能力增量类别。
type PluginChangeKind string

const (
	PluginChangePermissionAdded     PluginChangeKind = "permission_added"
	PluginChangeServerChanged       PluginChangeKind = "server_changed"
	PluginChangeDomainAdded         PluginChangeKind = "domain_added"
	PluginChangeEventAdded          PluginChangeKind = "event_added"
	PluginChangeEventBodyEnabled    PluginChangeKind = "event_body_enabled"
	PluginChangeCallbackAdded       PluginChangeKind = "callback_added"
	PluginChangeRequiredConfigAdded PluginChangeKind = "required_config_added"
	// 界面部分新增的接管内容（Target 为「位置:名称」）、动作与可访问的网站。
	PluginChangeClaimAdded    PluginChangeKind = "claim_added"
	PluginChangeActionAdded   PluginChangeKind = "action_added"
	PluginChangeUIDomainAdded PluginChangeKind = "ui_domain_added"
)

// PluginChange 描述新版本相对旧版本的一条需要重新确认的能力变化。
type PluginChange struct {
	Kind   PluginChangeKind `json:"kind"`
	Target string           `json:"target,omitempty"`
	Old    string           `json:"old,omitempty"`
	New    string           `json:"new,omitempty"`
}

// ── 端点 ────────────────────────────────────────────────────────────────────

const (
	// PathPluginPreview 预览一次安装或更新：POST PluginPreviewRequest，应答 PluginPreview；
	// 只下载与核对，不落库。
	PathPluginPreview = "/v1/plugins/preview"
	// PathPluginInstall 确认安装或更新：POST PluginInstallRequest，应答 PluginInstallResult。
	PathPluginInstall = "/v1/plugins/install"
	// PathPluginEnable 启用带界面的插件：POST PluginEnableRequest，应答 PluginEnableResult。
	PathPluginEnable = "/v1/plugins/enable"
	// PathPluginUIs 列出启用中的界面插件：GET，应答 PluginUIList。
	PathPluginUIs = "/v1/plugins/ui"
	// PathPluginFile 按内容哈希取界面文件：GET，应答是文件原文（不套信封），可长期缓存；
	// 本账号没有引用这个哈希时 404。
	PathPluginFile = "/v1/plugins/files/:sha256"
)

// PluginFilePath 构造取指定哈希的界面文件的请求路径。
func PluginFilePath(sha256 string) string {
	return "/v1/plugins/files/" + url.PathEscape(sha256)
}

// 预览、安装与更新失败时的业务码。界面按码说明原因，不展示 msg 原文。
const (
	// CodePluginSourceRefused 来源地址不被接受：不是不含账号信息的 HTTPS，或指向（含跳转到）
	// 本机、内网或云元数据。
	CodePluginSourceRefused = 31603
	// CodePluginSourceUnavailable 取不到来源：连不上、超时、需要凭据或指定版本不存在；可重试。
	CodePluginSourceUnavailable = 31604
	// CodePluginSourceTooLarge 下载或解压后超过上限。
	CodePluginSourceTooLarge = 31605
	// CodePluginChecksumMismatch 压缩包与市场给出的校验值不符。
	CodePluginChecksumMismatch = 31606
	// CodePluginManifestInvalid 清单不合法、文件缺失、路径越界或界面文件超限；data 是
	// PluginManifestProblem。
	CodePluginManifestInvalid = 31607
	// CodePluginPreviewStale 来源与预览时不同，没有安装；需要重新预览。
	CodePluginPreviewStale = 31608
	// CodePluginStorageFull 账号的界面文件合计超过上限。
	CodePluginStorageFull = 31609
)

// PluginManifestProblem 指出清单里不合法的那一项。
type PluginManifestProblem struct {
	// Path 是出错的清单文件，Field 是其中的字段，Detail 是出错的值或说明。
	Path   string `json:"path,omitempty"`
	Field  string `json:"field,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// PluginPreviewRequest 请求预览一次安装或更新。
type PluginPreviewRequest struct {
	// SyncID 是要更新的插件；空表示新安装。
	SyncID string `json:"sync_id,omitempty" binding:"max=128"`
	// Key 是市场条目标识，Source.Type 为 index 时必填；给出时来源里的插件必须是它。
	Key string `json:"key,omitempty" binding:"max=128"`
	// Source 是要读取的来源；带提交或校验值时取那个版本，否则取最新。
	Source PluginSourceRef `json:"source" binding:"required"`
}

// PluginPreview 是确认安装或更新所需的信息。
type PluginPreview struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	// Icon 是图标的 data URI。
	Icon string `json:"icon,omitempty"`
	// Source 是钉到具体提交或校验值的来源，确认时原样带回。
	Source PluginSourceRef `json:"source"`
	// Manifest 是规范化后的清单；UI 为 nil 表示这个版本没有界面。
	Manifest PluginManifest `json:"manifest"`
	// Changes 是更新时新增或扩大的能力；新安装时为空。
	Changes []PluginChange `json:"changes,omitempty"`
	// Takeovers 是装好之后改由它显示的内容，现在各由哪个插件显示。
	Takeovers []PluginTakeover `json:"takeovers,omitempty"`
}

// PluginTakeover 是某个插件的一部分内容此刻或即将由另一个插件显示。
type PluginTakeover struct {
	SyncID string          `json:"sync_id"`
	Name   string          `json:"name"`
	Claims []PluginUIClaim `json:"claims"`
}

// PluginInstallRequest 确认安装或更新。Key、Source 与 Files 取自预览结果；来源此时已不是
// 这些内容时不安装，答 CodePluginPreviewStale。
type PluginInstallRequest struct {
	// SyncID 是插件的同步标识：账号里已有就更新它，没有就以它新建（登录合并时保留本机
	// 标识，密钥与数据目录按它存放），已删除的不复活；空表示新安装，由 server 分配。
	SyncID string          `json:"sync_id,omitempty" binding:"max=128"`
	Key    string          `json:"key"               binding:"required,max=128"`
	Source PluginSourceRef `json:"source"            binding:"required"`
	// Files 是预览清单的 PluginManifestUI.Files()；没有界面时为空。
	Files []PluginUIFile `json:"files,omitempty"`
	// Placement 是设备部分的运行位置；省略时更新保持原样，新安装按清单取默认。
	Placement *PluginPlacement `json:"placement,omitempty"`
	// Disabled 表示新安装后不启用；更新时忽略，保持原来的启停。
	Disabled bool `json:"disabled,omitempty"`
	// ClaimedAt 是登录合并时本机记着的选择时间，见 PluginPayload.ClaimedAt；省略按此刻算，比
	// server 的时间晚的也按此刻算。更新时忽略。
	ClaimedAt int64 `json:"claimed_at,omitempty"`
}

// PluginInstallResult 是安装或更新的结果。
type PluginInstallResult struct {
	SyncID string `json:"sync_id,omitempty"`
	// Version 是这条插件定义新的同步版本号，Payload 是它的完整内容。
	Version int64          `json:"version,omitempty"`
	Payload *PluginPayload `json:"payload,omitempty"`
}

// PluginEnableRequest 启用一个带界面的插件，它接管的内容都改由它显示；已经启用着、但有内容
// 由别的插件显示时同样改回来。
type PluginEnableRequest struct {
	SyncID string `json:"sync_id" binding:"required,max=128"`
}

// PluginEnableResult 是启用的结果。
type PluginEnableResult struct {
	// Version 是这条插件定义的同步版本号。
	Version int64 `json:"version,omitempty"`
}

// PluginUIList 是账号里启用中的界面插件，每次都是整份。
type PluginUIList struct {
	Plugins []EnabledPluginUI `json:"plugins"`
}

// EnabledPluginUI 是一个启用中的界面插件；UI.Claims 只含此刻由它显示的，任意两个不重叠。
type EnabledPluginUI struct {
	SyncID  string           `json:"sync_id"`
	Key     string           `json:"key"`
	Name    string           `json:"name"`
	Version string           `json:"version"`
	UI      PluginManifestUI `json:"ui"`
	// Config 是用户填写的普通配置，交给界面使用；不含密钥。
	Config map[string]string `json:"config,omitempty"`
}
