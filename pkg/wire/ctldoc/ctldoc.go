// Package ctldoc 是 ctl 资源文档里**成员模型 / 思考力度覆盖**那一部分的执行端规则：变更清单
// 怎么把模型覆盖写成可读的值，写请求怎么把两项覆盖合并进写入后的文档（含「缺席 = 清除」）。
//
// 它住在这个 module 里是因为桌面端与 agentre-server 两个 ctl 执行端都要用同一句话(同
// portforwardhost:**不是契约,是契约的消费者**)。通用的 ctl 执行端(可写字段表、字段合并、
// 变更清单、写网关)仍是两仓库各一份,这里只收成员覆盖。
//
// 本包只依赖 agentrewire:宿主的存储(供应商 / 模型名字)经参数注入,也不依赖 pkg/syncwire
// (这个 module 不新增对它的模块依赖),CLI 来源的取值在本地定义,由桌面端测试对照
// syncwire.ModelOverrideSourceCLI。
package ctldoc

import (
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// ModelOverrideSourceCLI 是模型覆盖走 CLI 自身登录的来源值，与同步契约
// syncwire.ModelOverrideSourceCLI 相同；其余来源（供应商）按供应商 / 模型 id 写。
const ModelOverrideSourceCLI = "cli"

// CtlAgent 里两项覆盖字段的 JSON 名（与 agrctl / 写请求 fields 的约定一致）。
const (
	FieldModelOverride           = "modelOverride"
	FieldReasoningEffortOverride = "reasoningEffortOverride"
)

// RefName 是宿主对被引用资源的名字查找：模型写 ModelID、其它写名字，找不到由宿主决定写法。
type RefName func(kind agentrewire.CtlKind, id int64) string

// ModelOverrideLabel 把成员的模型覆盖写成 来源/值，取值的写法与 agrctl 的 flag 一致：
// 供应商/ModelID、供应商/provider-default、运行时/CLI 模型、运行时/cli-default。
func ModelOverrideLabel(o *agentrewire.CtlModelOverride, refName RefName) string {
	if o.GetSource() == ModelOverrideSourceCLI {
		model := o.GetCliModel()
		if model == "" {
			model = "cli-default"
		}
		return o.GetRuntime() + "/" + model
	}
	model := "provider-default"
	if o.GetModelId() != 0 {
		model = refName(agentrewire.CtlKind_CTL_KIND_MODEL, o.GetModelId())
	}
	return refName(agentrewire.CtlKind_CTL_KIND_PROVIDER, o.GetProviderId()) + "/" + model
}

// MergeAgentOverride 把写请求 req 里的一项成员覆盖（field 为 JSON 名）合并进写入后的文档 next，
// 返回 field 是否是覆盖字段；不是时什么都不动，交回通用合并。模型覆盖在请求里缺席即清除
// （跟随引擎配置），力度覆盖为空串即清除。字段可不可写由调用方的可写字段表先判。
func MergeAgentOverride(next, req *agentrewire.CtlAgent, field string) bool {
	if next == nil {
		return false
	}
	switch field {
	case FieldModelOverride:
		next.ModelOverride = nil
		if o := req.GetModelOverride(); o != nil {
			next.ModelOverride = proto.Clone(o).(*agentrewire.CtlModelOverride)
		}
		return true
	case FieldReasoningEffortOverride:
		next.ReasoningEffortOverride = req.GetReasoningEffortOverride()
		return true
	}
	return false
}
