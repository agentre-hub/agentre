package dispatch_svc_test

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 规格「引擎配置」:「测试连接」在一台能运行它的设备上执行:桌面端优先本机,本机不能运行时
// 用派发规则选出的第一台。返回空即本机。
func TestTestDevice(t *testing.T) {
	ctx := context.Background()
	draft := &engine_profile_entity.EngineProfile{Type: "claudecode", Name: "Claude"}
	Convey("引擎配置「测试连接」在哪台设备上跑", t, func() {
		w := newWorld()

		Convey("Given 本机能跑 When 本机优先关着、agentred 排在前面 Then 仍在本机测", func() {
			w.localFirst = false
			w.order = []dispatch_svc.DevicePref{{Fingerprint: selfFP, SortOrder: 1}, {Fingerprint: boxFP, SortOrder: 0}}
			fp, err := w.svc(t).TestDevice(ctx, draft)
			So(err, ShouldBeNil)
			So(fp, ShouldEqual, devicefp.Carrier(""))
		})

		Convey("Given 本机没装 Claude Code、已配对的 agentred 能跑 Then 在 agentred 上测", func() {
			w.reports[selfFP] = runtimeFacts("claudecode", false, "")
			fp, err := w.svc(t).TestDevice(ctx, draft)
			So(err, ShouldBeNil)
			So(fp, ShouldEqual, boxFP)
		})

		Convey("Given 哪台都不能跑 Then 在本机测(本机的测试会报出它自己的原因)", func() {
			w.reports[selfFP] = runtimeFacts("claudecode", false, "")
			w.reports[boxFP] = &syncwire.DeviceFactsReport{}
			fp, err := w.svc(t).TestDevice(ctx, draft)
			So(err, ShouldBeNil)
			So(fp, ShouldEqual, devicefp.Carrier(""))
		})
	})
}
