// Package dispatch 是「会话用哪份引擎配置、跑在哪台设备」的共享规则:桌面端派发服务与
// agentre-server(控制台、agrctl 账号模式、租约)调用同一份。
//
// 它刻意只依赖标准库与同 module 的 syncwire 载荷类型(所在 module 零外部依赖),不认识宿主的
// 实体、本地 id 与数据库,也不带任何界面文案:对每台设备返回稳定的原因码 ReasonCode 与参数
// (上次在线时间、运行时名、标签、项目名、供应商名、引擎配置名),各宿主自行渲染本地化文本
// (Reason.View 是两端共用的界面投影)。
//
// 三条规则各有一处实现,宿主只负责取数:
//
//   - 生效引擎(engine.go):ResolveEngine 逐级读取,AccountEngines.Resolve 给一批成员解析;
//   - 设备顺序(order.go):OrderDevices;
//   - 供应商可用(provider.go):CheckProvider,租约也用它。
//
// 输入里由同步载荷换来的几项也只有一份换法:引擎配置用 EngineFrom,设备上报的情况用
// DeviceFromFacts 摊进 Device,成员约束用 ConstraintFrom 规范化后读出。
//
// Evaluate 的用法:填 Input(设备情况、账号设备位次、本机优先开关与本机指纹、成员约束、
// 生效的引擎配置与它用到的供应商、用途、项目 id/名称与默认设备、手动指定设备),得 Result:
//
//   - Result.Devices:参与派发的每台设备(只含 desktop 与 agentred,cli/web/mobile
//     永不出现),按优先级排好序,每项带 Eligible 与未通过时的 Reason;
//   - Result.Chosen / Found / ChosenBy:排序后第一台全部通过的设备及它因何排在前面
//     (ByManual / ByProjectDefault / ByAccountOrder);全部不通过时 Found=false。
//
// 排序:手动指定设备 › 项目默认设备 › 账号设备顺序(OrderDevices;LocalFirst 且
// SelfFingerprint 在参与设备里时,本机提到账号顺序最前)。手动或项目默认设备未通过检查时
// 自动退回下一级,不阻塞。
//
// 检查按下列顺序,第一条不满足的作为原因:在线 › 桌面端 Agentre 在运行 › 本机配对了
// 这台 agentred(RequiresPairing) › 成员约束 › 设备类型支持该运行时(builtin、hermes、
// openclaw 仅桌面端:agentred 能存后两者的凭据、测连接,但不跑这两种运行时) › 装了
// 运行时且版本够(acp 看该引擎配置的命令能否解析;builtin、hermes、openclaw 没有本机
// CLI,跳过) › 模型来源可用(原生登录:没有明确未登录即可用;供应商:EngineProfile 的
// ProviderKeys 每一家都通过 CheckProvider) › hermes/openclaw 存有该引擎配置的凭据 ›
// 绑定项目时有项目路径。技能包是否装齐不参与判定。
package dispatch

import (
	"slices"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// DeviceKind 是设备类型。只有 KindDesktop 与 KindAgentred 参与派发,其它值(cli、web、
// mobile ...)在 Evaluate 中被忽略。
type DeviceKind string

const (
	KindDesktop  DeviceKind = "desktop"
	KindAgentred DeviceKind = "agentred"
)

// RuntimeFact 是设备上报的某运行时情况。
type RuntimeFact struct {
	Found        bool
	Version      string
	BelowMinimum bool
	// NativeLogin 是 syncwire.NativeLogin* 之一。只有明确的未登录才判不可用:空值、未知
	// 与不认识的值都视为可用。
	NativeLogin string
}

// Device 是一台设备的事实。
type Device struct {
	Fingerprint string
	Kind        DeviceKind
	Online      bool
	LastSeen    time.Time
	// AppRunning 仅对桌面端有意义:那台电脑上的 Agentre 是否在运行。
	AppRunning bool
	// RequiresPairing 为真时(从桌面端派发到 agentred),Paired 必须为真。
	RequiresPairing bool
	Paired          bool
	Labels          []string
	// Runtimes 以运行时类型名为键。
	Runtimes map[string]RuntimeFact
	// ACPResolvable 以引擎配置 sync id 为键:该引擎配置的 ACP 命令在此设备上能否解析。
	ACPResolvable map[string]bool
	// Credentials 以引擎配置 sync id 为键:此设备是否存有 Hermes/OpenClaw 端点凭据,或者那个
	// 端点不需要凭据。
	Credentials map[string]bool
	// ProjectPaths 以项目 id 为键:此设备上是否有该项目的路径。
	ProjectPaths map[string]bool
}

// ModelSource 是引擎配置的模型来源。
type ModelSource string

const (
	ModelNative   ModelSource = "native"
	ModelProvider ModelSource = "provider"
)

// EngineProfile 是生效的引擎配置里派发关心的部分。
type EngineProfile struct {
	SyncID      string
	Name        string
	Runtime     string
	ModelSource ModelSource
	// ProviderKeys 是 ModelSource=provider 时用到的全部供应商 key,按检查顺序排列、不重复
	// (主供应商在前,见 EngineFrom)。一家都没有即按找不到供应商判。
	ProviderKeys []string
}

// ConstraintKind 是成员「在哪跑」约束的种类。
type ConstraintKind string

const (
	ConstraintAny     ConstraintKind = "" // 零值:任意设备
	ConstraintLabels  ConstraintKind = "labels"
	ConstraintDevices ConstraintKind = "devices"
)

// Constraint 是成员约束。Labels 要求设备带齐全部标签。
type Constraint struct {
	Kind    ConstraintKind
	Labels  []string
	Devices []string
}

// Input 是 Evaluate 的全部输入。
type Input struct {
	Devices []Device
	Engine  EngineProfile
	// Providers 以供应商 key 为键;Engine.ProviderKeys 里有而这里没有的就是找不到。
	Providers map[string]Provider
	// Purpose 是 syncwire.LeasePurpose* 之一,空即开一轮;只影响停用的供应商能不能用(见
	// CheckProvider)。
	Purpose    string
	Constraint Constraint
	// AccountOrder 是账号设备顺序里的位次,先后不限(见 OrderDevices)。
	AccountOrder    []DevicePlace
	LocalFirst      bool
	SelfFingerprint string
	// ProjectID 为空表示无项目,跳过路径检查。
	ProjectID            string
	ProjectName          string
	ProjectDefaultDevice string
	ManualDevice         string
}

// ReasonCode 是稳定的原因码,宿主据此渲染本地化文本。取值只在这里定义,agentre-ui 的那份由
// vocabulary_test.go 生成。
type ReasonCode string

const (
	ReasonNone                ReasonCode = ""
	ReasonOffline             ReasonCode = "offline"              // LastSeen
	ReasonAppNotRunning       ReasonCode = "app_not_running"      //
	ReasonNotPaired           ReasonCode = "not_paired"           //
	ReasonLabelMissing        ReasonCode = "label_missing"        // Labels(缺的标签)
	ReasonNotInDevices        ReasonCode = "not_in_devices"       //
	ReasonRuntimeDesktopOnly  ReasonCode = "runtime_desktop_only" // Runtime
	ReasonRuntimeMissing      ReasonCode = "runtime_missing"      // Runtime
	ReasonRuntimeTooOld       ReasonCode = "runtime_too_old"      // Runtime
	ReasonNotLoggedIn         ReasonCode = "not_logged_in"        // Runtime
	ReasonProviderNotFound    ReasonCode = "provider_not_found"   // Provider
	ReasonProviderDisabled    ReasonCode = "provider_disabled"    // Provider
	ReasonProviderUnreachable ReasonCode = "provider_unreachable" // Provider
	ReasonNoCredential        ReasonCode = "no_credential"        //nolint:gosec // Engine. G101: a reason code naming the missing check, not a credential.
	ReasonNoProjectPath       ReasonCode = "no_project_path"      // Project
)

// ReasonCodes 列出全部原因码(不含 ReasonNone)。宿主的测试用它确认每个码都有自己的文案。
func ReasonCodes() []ReasonCode {
	return []ReasonCode{
		ReasonOffline, ReasonAppNotRunning, ReasonNotPaired, ReasonLabelMissing, ReasonNotInDevices,
		ReasonRuntimeDesktopOnly, ReasonRuntimeMissing, ReasonRuntimeTooOld, ReasonNotLoggedIn,
		ReasonProviderNotFound, ReasonProviderDisabled, ReasonProviderUnreachable,
		ReasonNoCredential, ReasonNoProjectPath,
	}
}

// Reason 是原因码加参数;只填与该码相关的字段。
type Reason struct {
	Code     ReasonCode
	LastSeen time.Time
	Runtime  string
	Labels   []string
	Project  string
	Provider string
	Engine   string
}

// DeviceResult 是一台设备的判定结果。
type DeviceResult struct {
	Fingerprint string
	Kind        DeviceKind
	Eligible    bool
	Reason      Reason // Eligible 时为零值
}

// Basis 说明选中设备因何排在前面。
type Basis string

const (
	ByManual         Basis = "manual"
	ByProjectDefault Basis = "project_default"
	ByAccountOrder   Basis = "account_order"
)

// Result 是 Evaluate 的输出。
type Result struct {
	Found    bool
	Chosen   string // Found 时为选中设备指纹
	ChosenBy Basis  // Found 时有效
	// Devices 按优先级排序,含每台参与设备的结果。
	Devices []DeviceResult
}

// 运行时类型名(与引擎配置 runtime 类型一致)。
const (
	runtimeACP         = engineruntime.ACP
	runtimeAntigravity = engineruntime.Antigravity
	runtimeBuiltin     = engineruntime.Builtin
	runtimeClaudeCode  = engineruntime.ClaudeCode
	runtimeCodex       = engineruntime.Codex
	runtimeHermes      = engineruntime.Hermes
	runtimeOpenClaw    = engineruntime.OpenClaw
	runtimePiAgent     = engineruntime.PiAgent
)

// Evaluate 对每台参与派发的设备做检查、排序并选出第一台全部通过的设备。
func Evaluate(in Input) Result {
	var res Result
	ordered := order(in)
	for _, o := range ordered {
		r := check(in, o.device)
		res.Devices = append(res.Devices, DeviceResult{
			Fingerprint: o.device.Fingerprint, Kind: o.device.Kind,
			Eligible: r.Code == ReasonNone, Reason: r,
		})
		if !res.Found && r.Code == ReasonNone {
			res.Found, res.Chosen, res.ChosenBy = true, o.device.Fingerprint, o.basis
		}
	}
	return res
}

type ranked struct {
	device Device
	basis  Basis
}

// order 取出参与派发的设备并按优先级排序。
func order(in Input) []ranked {
	byFP := map[string]Device{}
	var fingerprints []string
	for _, d := range in.Devices {
		if d.Kind != KindDesktop && d.Kind != KindAgentred {
			continue
		}
		if _, dup := byFP[d.Fingerprint]; dup {
			continue
		}
		byFP[d.Fingerprint] = d
		fingerprints = append(fingerprints, d.Fingerprint)
	}
	first := ""
	if in.LocalFirst {
		first = in.SelfFingerprint
	}

	var out []ranked
	placed := map[string]bool{}
	push := func(fp string, b Basis) {
		if d, ok := byFP[fp]; ok && !placed[fp] {
			placed[fp] = true
			out = append(out, ranked{d, b})
		}
	}
	push(in.ManualDevice, ByManual)
	push(in.ProjectDefaultDevice, ByProjectDefault)
	for _, fp := range OrderDevices(fingerprints, in.AccountOrder, first) {
		push(fp, ByAccountOrder)
	}
	return out
}

// check 按顺序做检查,返回第一条不满足的原因;全部满足返回零值 Reason。
func check(in Input, d Device) Reason {
	rt := in.Engine.Runtime
	if !d.Online {
		return Reason{Code: ReasonOffline, LastSeen: d.LastSeen}
	}
	if d.Kind == KindDesktop && !d.AppRunning {
		return Reason{Code: ReasonAppNotRunning}
	}
	if d.Kind == KindAgentred && d.RequiresPairing && !d.Paired {
		return Reason{Code: ReasonNotPaired}
	}
	if r := checkConstraint(in.Constraint, d); r.Code != ReasonNone {
		return r
	}
	info, _ := engineruntime.Lookup(rt)
	// 只在桌面端跑的运行时不看设备上装了什么。
	external := info.DesktopOnly
	if d.Kind != KindDesktop && external {
		return Reason{Code: ReasonRuntimeDesktopOnly, Runtime: rt}
	}
	if !external {
		if rt == runtimeACP {
			if !d.ACPResolvable[in.Engine.SyncID] {
				return Reason{Code: ReasonRuntimeMissing, Runtime: rt}
			}
		} else {
			f, ok := d.Runtimes[rt]
			if !ok || !f.Found {
				return Reason{Code: ReasonRuntimeMissing, Runtime: rt}
			}
			if f.BelowMinimum {
				return Reason{Code: ReasonRuntimeTooOld, Runtime: rt}
			}
		}
	}
	switch in.Engine.ModelSource {
	case ModelNative:
		if !external && d.Runtimes[rt].NativeLogin == syncwire.NativeLoginLoggedOut {
			return Reason{Code: ReasonNotLoggedIn, Runtime: rt}
		}
	case ModelProvider:
		if len(in.Engine.ProviderKeys) == 0 {
			return Reason{Code: ReasonProviderNotFound}
		}
		if r := CheckProviders(in.Engine.ProviderKeys, in.Providers, d.Fingerprint, in.Purpose); r.Code != ReasonNone {
			return r
		}
	}
	if (rt == runtimeHermes || rt == runtimeOpenClaw) && !d.Credentials[in.Engine.SyncID] {
		return Reason{Code: ReasonNoCredential, Engine: in.Engine.Name}
	}
	if in.ProjectID != "" && !d.ProjectPaths[in.ProjectID] {
		return Reason{Code: ReasonNoProjectPath, Project: in.ProjectName}
	}
	return Reason{}
}

func checkConstraint(c Constraint, d Device) Reason {
	switch c.Kind {
	case ConstraintLabels:
		var missing []string
		for _, l := range c.Labels {
			if !slices.Contains(d.Labels, l) {
				missing = append(missing, l)
			}
		}
		if len(missing) > 0 {
			return Reason{Code: ReasonLabelMissing, Labels: missing}
		}
	case ConstraintDevices:
		if !slices.Contains(c.Devices, d.Fingerprint) {
			return Reason{Code: ReasonNotInDevices}
		}
	}
	return Reason{}
}

// DeviceFromFacts 把设备上报的情况摊进判定用的 Device:base 的身份、在线态、标签与项目
// 路径原样保留,运行时、ACP 可解析与服务型凭据换成上报里的那一份。没有上报(r 为 nil)
// 时 base 原样返回 —— 运行时一项也没有,Evaluate 判没装。
func DeviceFromFacts(base Device, r *syncwire.DeviceFactsReport) Device {
	if r == nil {
		return base
	}
	base.Runtimes = make(map[string]RuntimeFact, len(r.Runtimes))
	for _, rt := range r.Runtimes {
		base.Runtimes[rt.Runtime] = RuntimeFact{
			Found: rt.Found, Version: rt.Version, BelowMinimum: rt.BelowMinimum,
			NativeLogin: rt.NativeLogin,
		}
	}
	base.ACPResolvable = make(map[string]bool, len(r.ACPEngines))
	for _, e := range r.ACPEngines {
		base.ACPResolvable[e.EngineSyncID] = e.Resolvable
	}
	base.Credentials = make(map[string]bool, len(r.ServiceEngines))
	for _, e := range r.ServiceEngines {
		base.Credentials[e.EngineSyncID] = e.CredentialPresent || e.CredentialOptional
	}
	return base
}

// ConstraintFrom 读成员的「在哪跑」约束:先按 ExecConstraintPayload.Normalize 规范化,
// 不合法(labels / devices 清单为空、模式不认识)读作任意设备 —— 一份坏约束不能把成员
// 判成「哪台设备都不行」。
func ConstraintFrom(c syncwire.ExecConstraintPayload) Constraint {
	n, ok := c.Normalize()
	if !ok {
		return Constraint{}
	}
	switch n.Mode {
	case syncwire.ExecConstraintLabels:
		return Constraint{Kind: ConstraintLabels, Labels: n.Labels}
	case syncwire.ExecConstraintDevices:
		return Constraint{Kind: ConstraintDevices, Devices: n.Devices}
	default:
		return Constraint{}
	}
}

// ReasonView 是 Reason 的界面投影:码加参数,LastSeen 为 Unix 毫秒(没有时为 0)。宿主
// 把它原样交给界面,本地化文本由界面按码渲染。
type ReasonView struct {
	Code     string   `json:"code"`
	LastSeen int64    `json:"lastSeen"`
	Runtime  string   `json:"runtime"`
	Labels   []string `json:"labels"`
	Project  string   `json:"project"`
	Provider string   `json:"provider"`
	Engine   string   `json:"engine"`
}

// View 是这条原因的界面投影。
func (r Reason) View() ReasonView {
	v := ReasonView{
		Code: string(r.Code), Runtime: r.Runtime, Labels: r.Labels,
		Project: r.Project, Provider: r.Provider, Engine: r.Engine,
	}
	if !r.LastSeen.IsZero() {
		v.LastSeen = r.LastSeen.UnixMilli()
	}
	return v
}
