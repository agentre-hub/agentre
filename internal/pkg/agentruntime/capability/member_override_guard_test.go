package capability_test

import (
	"sort"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"

	// 每个 runtime 包在 init() 里把自己登记进 agentruntime 注册表。
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/acp"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/builtin"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/codex"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/hermes"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/openclaw"
	_ "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/piagent"
)

// knownBackendTypes 是桌面端认识的全部后端类型(engine_profile_entity 的 Type* 常量)。
var knownBackendTypes = []engine_profile_entity.BackendType{
	engine_profile_entity.TypeBuiltin,
	engine_profile_entity.TypeClaudeCode,
	engine_profile_entity.TypeCodex,
	engine_profile_entity.TypePiAgent,
	engine_profile_entity.TypeOpenClaw,
	engine_profile_entity.TypeHermes,
	engine_profile_entity.TypeACP,
	engine_profile_entity.TypeAntigravity,
}

// 成员覆盖的运行时词表写在共享的 pkg/syncwire/dispatch 里(server 也用,不能 import 桌面端),
// 而「这个运行时真的下发思考力度」的事实在这里的 capability 矩阵上。两份必须一致:
// 给某个 runtime 加上或去掉 CapReasoningEffort、或新增一种后端,而不改共享规则,这里就红。
func TestMemberOverrideRule_MatchesTheRuntimeCapabilities(t *testing.T) {
	Convey("Given every backend type the desktop knows", t, func() {
		registered := agentruntime.RegisteredRuntimes()

		Convey("Then each one is registered and the list covers the whole registry", func() {
			var missing []string
			for _, bt := range knownBackendTypes {
				if registered[bt] == nil {
					missing = append(missing, string(bt))
				}
			}
			So(missing, ShouldBeEmpty)
			So(len(registered), ShouldEqual, len(knownBackendTypes))
		})

		Convey("Then the shared effort rule equals the runtime's CapReasoningEffort", func() {
			var drift []string
			for _, bt := range knownBackendTypes {
				rt := registered[bt]
				if rt == nil {
					continue
				}
				if dispatch.ReasoningEffortSupported(string(bt)) != rt.Capabilities().Has(capability.CapReasoningEffort) {
					drift = append(drift, string(bt))
				}
			}
			So(drift, ShouldBeEmpty)
		})

		Convey("Then exactly openclaw, hermes and acp support no member override", func() {
			var unsupported []string
			for _, bt := range knownBackendTypes {
				if !dispatch.MemberOverrideSupported(string(bt)) {
					unsupported = append(unsupported, string(bt))
				}
			}
			sort.Strings(unsupported)
			So(unsupported, ShouldResemble, []string{"acp", "hermes", "openclaw"})
		})
	})
}
