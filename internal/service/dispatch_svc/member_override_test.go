package dispatch_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func TestPlan_EngineViewMemberOverride(t *testing.T) {
	ctx := context.Background()

	Convey("给定成员生效的供应商引擎配置（固定模型 m-sonnet，力度 medium）与另一份配置（固定模型 m-haiku，力度 low）", t, func() {
		w := newWorld()
		w.providers["prov-a"] = &llm_provider_entity.LLMProvider{
			ProviderKey: "prov-a", Name: "Anthropic", Type: "anthropic",
			Status: consts.ACTIVE, Enabled: llm_provider_entity.EnabledOn,
			ReachMode: llm_provider_entity.ReachAny,
		}
		memberProf := profile(11, "Standard", "claudecode", "prov-a")
		memberProf.LLMModelKey = "m-sonnet"
		memberProf.ReasoningEffort = "medium"
		otherProf := profile(22, "Fast", "claudecode", "prov-a")
		otherProf.LLMModelKey = "m-haiku"
		otherProf.ReasoningEffort = "low"

		w.effective[1] = memberProf
		w.profiles[11] = memberProf
		w.profiles[22] = otherProf
		w.agents[1].SetMemberOverride(syncwire.MemberOverride{
			Model: &syncwire.ModelOverride{
				Source:      syncwire.ModelOverrideSourceProvider,
				ProviderKey: "prov-a",
				ModelKey:    "m-opus",
			},
			ReasoningEffort: "xhigh",
		})

		Convey("新会话使用成员生效的引擎配置（EngineProfileID=0）：EngineView 带成员覆盖后的模型与力度", func() {
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "m-opus")
			So(p.Engine.ReasoningEffort, ShouldEqual, "xhigh")
		})

		Convey("新会话显式点名成员生效的那份配置：同样应用成员覆盖", func() {
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1, EngineProfileID: 11})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "m-opus")
			So(p.Engine.ReasoningEffort, ShouldEqual, "xhigh")
		})

		Convey("新会话改用另一份引擎配置（决策 4）：EngineView 是那份配置本身的模型与力度", func() {
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1, EngineProfileID: 22})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "m-haiku")
			So(p.Engine.ReasoningEffort, ShouldEqual, "low")
		})

		Convey("成员将供应商模型覆盖为供应商默认（ModelKey 为空）：EngineView.ModelKey 为空而非引擎配置的固定模型", func() {
			w.agents[1].SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source:      syncwire.ModelOverrideSourceProvider,
					ProviderKey: "prov-a",
					ModelKey:    "",
				},
			})
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "")
			So(p.Engine.ReasoningEffort, ShouldEqual, "medium")
		})

		Convey("跟随值取轮次入口那一份解析（固定模型 m-opus 已停用而回落到 m-sonnet）：草稿显示的就是首轮会跑的值", func() {
			w.memberModel = func(*agent_entity.Agent, *engine_profile_entity.EngineProfile) dispatch.MemberModel {
				return dispatch.MemberModel{ProviderKey: "prov-a", ModelKey: "m-sonnet", EffortOverridden: true, ReasoningEffort: "xhigh"}
			}
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "m-sonnet")
			So(p.Engine.ReasoningEffort, ShouldEqual, "xhigh")
		})

		Convey("成员覆盖不适用（记的另一家供应商）：忽略模型覆盖，保留引擎配置模型与适用的力度覆盖", func() {
			w.agents[1].SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source:      syncwire.ModelOverrideSourceProvider,
					ProviderKey: "prov-other",
					ModelKey:    "m-other",
				},
				ReasoningEffort: "max",
			})
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.ModelKey, ShouldEqual, "m-sonnet")
			So(p.Engine.ReasoningEffort, ShouldEqual, "max")
		})
	})

	Convey("给定成员生效的 CLI 登录引擎配置（默认模型 sonnet，力度 high）", t, func() {
		w := newWorld()
		cliProf := profile(11, "Claude CLI", "claudecode", "")
		cliProf.DefaultModel = "sonnet"
		cliProf.ReasoningEffort = "high"
		w.effective[1] = cliProf

		Convey("成员无覆盖：EngineView 透出引擎配置的 CLI 模型与力度", func() {
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.CLIModel, ShouldEqual, "sonnet")
			So(p.Engine.ReasoningEffort, ShouldEqual, "high")
		})

		Convey("成员覆盖了 CLI 模型：EngineView.CLIModel 为成员覆盖值，力度仍跟随引擎配置", func() {
			w.agents[1].SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source:   syncwire.ModelOverrideSourceCLI,
					Runtime:  "claudecode",
					CLIModel: "opus",
				},
			})
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.CLIModel, ShouldEqual, "opus")
			So(p.Engine.ReasoningEffort, ShouldEqual, "high")
		})

		Convey("成员覆盖为 CLI 默认（CLIModel 为空）：EngineView.CLIModel 为空", func() {
			w.agents[1].SetMemberOverride(syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source:   syncwire.ModelOverrideSourceCLI,
					Runtime:  "claudecode",
					CLIModel: "",
				},
			})
			p, err := w.svc(t).Plan(ctx, &dispatch_svc.PlanRequest{AgentID: 1})
			So(err, ShouldBeNil)
			So(p.Engine.CLIModel, ShouldEqual, "")
		})
	})
}
