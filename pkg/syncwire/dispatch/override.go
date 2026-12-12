package dispatch

import (
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ── 成员覆盖 ────────────────────────────────────────────────────────────────
//
// 生效顺序是 会话 > 成员 > 引擎配置;这里只管中间那一层:成员的模型 / 力度覆盖落到一份引擎
// 配置上时,哪一项适用、这一层之后实际跑什么。会话那一层由宿主叠在结果之上。
//
// 覆盖只能在引擎配置的同一个模型来源里选,因而不改变派发看的「模型来源」与凭据租用;不适用
// 的那一项在运行时视为没设(保留在成员上,界面标为不适用),按引擎配置跑。

// memberOverrideRuntimes 是支持成员模型覆盖的运行时:模型由 Agentre 选并下发(antigravity 经
// 网关按所选模型改写)。openclaw / hermes / acp 的模型由对端决定,两项覆盖都不支持;不认识的
// 运行时也不支持。
var memberOverrideRuntimes = []string{
	runtimeAntigravity, runtimeBuiltin, runtimeClaudeCode, runtimeCodex, runtimePiAgent,
}

// reasoningEffortRuntimes 是会把思考力度真的下发给引擎的运行时,与桌面端带
// capability.CapReasoningEffort 的 runtime 一致(那边的守卫测试按注册表逐个比对)。
var reasoningEffortRuntimes = []string{runtimeBuiltin, runtimeClaudeCode, runtimeCodex, runtimePiAgent}

// MemberOverrideSupported 报告运行时是否支持成员覆盖;不支持时界面不显示模型与力度两行。
func MemberOverrideSupported(runtime string) bool {
	return slices.Contains(memberOverrideRuntimes, runtime)
}

// ReasoningEffortSupported 报告运行时是否下发思考力度,即成员的力度覆盖是否适用。支持它的
// 运行时都支持成员覆盖,反之不然(antigravity)。
func ReasoningEffortSupported(runtime string) bool {
	return slices.Contains(reasoningEffortRuntimes, runtime)
}

// OverrideProfile 是判定成员覆盖要看的那份引擎配置的几项。
type OverrideProfile struct {
	Runtime string
	// ProviderKey 是绑定的供应商;空 = 走 CLI 自身的登录。
	ProviderKey string
	// ModelKey 是供应商来源时的模型;空 = 供应商默认。
	ModelKey string
	// CLIDefaultModel 是 CLI 来源时交给 CLI 的默认模型(config.defaultModel);空 = CLI 默认。
	CLIDefaultModel string
	ReasoningEffort string
}

// OverrideProfileFrom 把引擎配置载荷换成判定用的那几项(server 与 agentred 手里是载荷;
// 桌面端从自己的引擎配置行直接填 OverrideProfile)。
func OverrideProfileFrom(p syncwire.EngineProfilePayload) OverrideProfile {
	return OverrideProfile{
		Runtime:         p.Type,
		ProviderKey:     strings.TrimSpace(p.ProviderKey),
		ModelKey:        p.ModelKey,
		CLIDefaultModel: p.Config.DefaultModel,
		ReasoningEffort: p.ReasoningEffort,
	}
}

// MemberModel 是成员这一层之后实际跑的值。ModelOverridden / EffortOverridden 报告该项是否
// 用了成员的覆盖;成员设了覆盖而它为 false,即该项「不适用」——或者 ModelTargetUnavailable
// 为 true:来源对得上,但覆盖指向的固定模型已失效(见 WithUnavailableModelTarget)。
//
// 供应商来源看 ProviderKey + ModelKey(ModelKey 空 = 供应商默认),CLI 来源看 CLIModel
// (空 = CLI 默认,不下发模型参数);另一来源的字段原样是引擎配置的值,不用于这一轮。
type MemberModel struct {
	ModelOverridden        bool
	ModelTargetUnavailable bool
	ProviderKey            string
	ModelKey               string
	CLIModel               string
	EffortOverridden       bool
	ReasoningEffort        string
}

// HasModelTarget 报告模型覆盖是否指向一个要在宿主目录里核对的固定模型:只有供应商来源且选了
// 具体模型的才有;「该供应商默认」与 CLI 来源(自由文本)没有可失效的目标。
func HasModelTarget(o *syncwire.ModelOverride) bool {
	return o != nil && o.Source == syncwire.ModelOverrideSourceProvider && o.ModelKey != ""
}

// WithUnavailableModelTarget 落下「覆盖指向的固定模型已被停用 / 删除 / 不再属于所选供应商」
// (规格「不适用的判定」末段,与会话模型选择的失效目标同一处理):这一轮的模型回落到引擎配置
// p 的值,ModelOverridden 为 false、ModelTargetUnavailable 为 true;力度覆盖照用。目标可不可用
// 由宿主按自己的目录判定(HasModelTarget 的那一类才需要);模型覆盖本就没用上时原样交回。
func (m MemberModel) WithUnavailableModelTarget(p OverrideProfile) MemberModel {
	if !m.ModelOverridden {
		return m
	}
	m.ModelOverridden = false
	m.ModelTargetUnavailable = true
	m.ModelKey, m.CLIModel = p.ModelKey, p.CLIDefaultModel
	return m
}

// ApplyMemberOverride 把成员覆盖落到一份引擎配置上,两项各自判定:
//
//   - 供应商覆盖:引擎配置绑的是同一个供应商时适用;
//   - CLI 覆盖:引擎配置走 CLI 自身登录、且运行时类型与选它时相同时适用;
//   - 力度覆盖:运行时支持思考力度时适用;
//   - 运行时不支持成员覆盖(openclaw / hermes / acp / 不认识的)时两项都不适用。
//
// 调用前先用 SessionUsesMemberEngine 确认这一轮跑的就是成员生效的那份配置。
func ApplyMemberOverride(o syncwire.MemberOverride, p OverrideProfile) MemberModel {
	out := MemberModel{
		ProviderKey:     p.ProviderKey,
		ModelKey:        p.ModelKey,
		CLIModel:        p.CLIDefaultModel,
		ReasoningEffort: p.ReasoningEffort,
	}
	if m := o.Model; m != nil && modelOverrideApplies(*m, p) {
		out.ModelOverridden = true
		switch m.Source {
		case syncwire.ModelOverrideSourceProvider:
			out.ModelKey = m.ModelKey
		case syncwire.ModelOverrideSourceCLI:
			out.CLIModel = m.CLIModel
		}
	}
	if o.ReasoningEffort != "" && ReasoningEffortSupported(p.Runtime) {
		out.EffortOverridden = true
		out.ReasoningEffort = o.ReasoningEffort
	}
	return out
}

func modelOverrideApplies(m syncwire.ModelOverride, p OverrideProfile) bool {
	if !MemberOverrideSupported(p.Runtime) {
		return false
	}
	bound := strings.TrimSpace(p.ProviderKey)
	switch m.Source {
	case syncwire.ModelOverrideSourceProvider:
		return bound != "" && strings.TrimSpace(m.ProviderKey) == bound
	case syncwire.ModelOverrideSourceCLI:
		return bound == "" && m.Runtime == p.Runtime
	default:
		return false
	}
}

// SessionUsesMemberEngine 报告成员覆盖是否轮得到这一轮(规格决策 4):只有会话用的正是成员
// 生效的那份引擎配置时才用;会话改用了另一份,就完全按那份配置跑。任一方没有引擎配置
// (K 的零值)都不算。K 是宿主的标识类型(同步标识或本地 id),与 ResolveEngine 同理。
func SessionUsesMemberEngine[K comparable](session, member K) bool {
	var none K
	return session != none && session == member
}
