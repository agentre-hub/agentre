package builtin

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// TestBuiltinCapabilities 钉死 builtin runtime 的能力矩阵 —— 与 Capabilities 描述
// 必须严格一致:steer / cancel_steer / drain_steer / abort 是 in-process 单 provider 模式天生
// 支持的;其它(set_permission / answer_user_ask / tool_permission /
// report_context_window)builtin 都不参与,fork_session 却成立(历史重建 + 转录
// 复制),前端 UI gating 与 chat_svc dispatcher 据此决定要不要走对应路径。
func TestBuiltinCapabilities(t *testing.T) {
	Convey("builtin Capabilities 矩阵", t, func() {
		r := New()
		caps := r.Capabilities()
		So(caps.Has(capability.CapSteer), ShouldBeTrue)
		So(caps.Has(capability.CapCancelSteer), ShouldBeTrue)
		So(caps.Has(capability.CapDrainSteer), ShouldBeTrue)
		So(caps.Has(capability.CapAbort), ShouldBeTrue)
		So(caps.Has(capability.CapImageInput), ShouldBeTrue)
		So(caps.Has(capability.CapSetPermission), ShouldBeFalse)
		So(caps.Has(capability.CapAnswerUserAsk), ShouldBeFalse)
		So(caps.Has(capability.CapToolPermission), ShouldBeFalse)
		// CapForkSession=true:重新生成 / 编辑靠重建历史(转录里就有),分叉只需要
		// 复制到分叉点的转录,内置后端直接用复制过来的历史当上下文(spec 决策 5/6)。
		So(caps.Has(capability.CapForkSession), ShouldBeTrue)
		So(caps.Has(capability.CapReportContextWindow), ShouldBeFalse)
		// CapMCPTools=false:builtin 不支持 RunRequest.MCPServers 注入。
		So(caps.Has(capability.CapMCPTools), ShouldBeFalse)
		// CapReasoningEffort=true:builtin 起 runner 时把 Backend.ReasoningEffort
		// 交给模型(runtime.go 的 reasoning effort 分支)。
		So(caps.Has(capability.CapReasoningEffort), ShouldBeTrue)
		// CapMemory=false:builtin 拿不到 agrctl 端点,只读得到提示词里的摘要。
		So(caps.Has(capability.CapMemory), ShouldBeFalse)
		So(caps.PluginSkillsRoute(), ShouldEqual, capability.PluginSkillsRouteNone)
	})
}
