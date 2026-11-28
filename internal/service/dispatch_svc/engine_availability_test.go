package dispatch_svc_test

import (
	"context"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/llm_provider_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func TestEngineProfileAvailability(t *testing.T) {
	ctx := context.Background()
	Convey("引擎配置「各设备上」：不带成员与项目，按同一份派发判定逐台给结果", t, func() {
		w := newWorld()
		w.profiles[21] = profile(21, "Claude", "claudecode", "")

		Convey("Given 本机装着已登录的 Claude Code、agentred 没装 When 查这份配置 Then 本机能跑并带版本，agentred 写出没装的原因", func() {
			w.reports[selfFP] = &syncwire.DeviceFactsReport{Runtimes: []syncwire.RuntimeFact{{
				Runtime: "claudecode", Found: true, Version: "2.1.0", NativeLogin: syncwire.NativeLoginLoggedIn,
			}}}
			w.reports[boxFP] = runtimeFacts("claudecode", false, "")
			p, err := w.svc(t).EngineProfileAvailability(ctx, 21)
			So(err, ShouldBeNil)
			So(p.Engine.ID, ShouldEqual, int64(21))
			So(fingerprints(p), ShouldResemble, []devicefp.Carrier{selfFP, boxFP})
			So(deviceOf(p, selfFP).Eligible, ShouldBeTrue)
			So(deviceOf(p, selfFP).IsSelf, ShouldBeTrue)
			So(deviceOf(p, selfFP).Version, ShouldEqual, "2.1.0")
			So(deviceOf(p, boxFP).Eligible, ShouldBeFalse)
			So(deviceOf(p, boxFP).Name, ShouldEqual, "机房")
			So(deviceOf(p, boxFP).Reason.Code, ShouldEqual, string(dispatch.ReasonRuntimeMissing))
			So(deviceOf(p, boxFP).Version, ShouldEqual, "")
		})

		Convey("Given 本机 CLI 原生登录已退出 When 配置走原生登录 Then 本机写出没登录", func() {
			w.reports[selfFP] = runtimeFacts("claudecode", true, syncwire.NativeLoginLoggedOut)
			p, err := w.svc(t).EngineProfileAvailability(ctx, 21)
			So(err, ShouldBeNil)
			So(deviceOf(p, selfFP).Reason.Code, ShouldEqual, string(dispatch.ReasonNotLoggedIn))
		})

		Convey("Given 供应商只让本机连到 When 配置经这家供应商 Then agentred 写出供应商连不到并带供应商名", func() {
			w.profiles[21] = profile(21, "Claude", "claudecode", "ollama")
			prov := &llm_provider_entity.LLMProvider{ProviderKey: "ollama", Name: "本地 Ollama"}
			So(prov.SetReach(ctx, llm_provider_entity.ReachDevices, []devicefp.Carrier{selfFP}), ShouldBeNil)
			w.providers["ollama"] = prov
			p, err := w.svc(t).EngineProfileAvailability(ctx, 21)
			So(err, ShouldBeNil)
			So(p.Engine.ModelSource, ShouldEqual, string(dispatch.ModelProvider))
			So(deviceOf(p, selfFP).Eligible, ShouldBeTrue)
			So(deviceOf(p, boxFP).Reason.Code, ShouldEqual, string(dispatch.ReasonProviderUnreachable))
			So(deviceOf(p, boxFP).Reason.Provider, ShouldEqual, "本地 Ollama")
		})

		Convey("Given 某成员限定只在本机跑 When 查配置 Then 成员的「在哪跑」不参与，agentred 仍然能跑", func() {
			w.agents[1] = &agent_entity.Agent{ID: 1, Name: "小王", ExecConstraintJSON: `{"mode":"devices","devices":["sha256:self"]}`}
			p, err := w.svc(t).EngineProfileAvailability(ctx, 21)
			So(err, ShouldBeNil)
			So(deviceOf(p, boxFP).Eligible, ShouldBeTrue)
		})

		Convey("Given 配置不存在或已删除 When 查它 Then 报引擎配置不存在", func() {
			_, err := w.svc(t).EngineProfileAvailability(ctx, 99)
			requireCode(t, err, code.EngineProfileNotFound)

			deleted := profile(22, "Old", "codex", "")
			deleted.Status = consts.DELETE
			w.profiles[22] = deleted
			_, err = w.svc(t).EngineProfileAvailability(ctx, 22)
			requireCode(t, err, code.EngineProfileNotFound)
		})

		Convey("Given 非法 id When 查它 Then 报参数错误", func() {
			_, err := w.svc(t).EngineProfileAvailability(ctx, 0)
			requireCode(t, err, code.InvalidParameter)
		})
	})
}
