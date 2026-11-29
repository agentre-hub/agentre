package chat_svc

import (
	"context"
	"os"
	"testing"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_backend_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/repository/agent_backend_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// TestMain 给整个测试二进制（本包与 chat_svc_test）装三样默认：
//
//   - 没有任何 CLI 路径覆盖的仓储：每一轮都按（运行时, 设备）读一次覆盖，绝大多数用例不关心
//     它；要验证覆盖的用例自己注册 mock（cli_overlay_test.go）。
//   - 成员生效的引擎配置 = 成员自己引用的那份（memberOwnProfile）：按 Agent.EngineProfileID
//     从当前注册的 EngineProfile 仓储读。这正是生产继承链「成员 › 部门链 › 账号默认」的第一段；
//     用例的夹具因此是 Agent{EngineProfileID: X} + 仓储 mock 里的那份 EngineProfile。
//   - 派发（fixtureDispatch）：手动指定了设备就是那台，否则是用例用 dispatchProfileTo 指给
//     那份配置的设备，没指定就是本机。验证派发与钉住本身的用例在 engine_pin_test.go 里注册
//     自己的派发与生效配置，结束时把这里的默认装回来。
func TestMain(m *testing.M) {
	device_pref_repo.RegisterCLIPath(noCLIPathOverrides{})
	installFixtureEngineDefaults()
	os.Exit(m.Run())
}

// installFixtureEngineDefaults 装回本测试二进制的引擎与派发默认（见 TestMain）。
func installFixtureEngineDefaults() {
	sessionengine.RegisterEffective(memberOwnProfile)
	sessionengine.RegisterEffectiveBatch(nil)
	dispatch_svc.RegisterDispatch(fixtureDispatch{})
}

type noCLIPathOverrides struct{ device_pref_repo.CLIPathRepo }

func (noCLIPathOverrides) Find(context.Context, string, devicefp.Carrier) (*device_pref_entity.CLIPathOverride, error) {
	return nil, nil
}

// memberOwnProfile 成员生效的引擎配置 = 它自己引用的那份；没引用时没有。
func memberOwnProfile(ctx context.Context, a *agent_entity.Agent) (*agent_backend_entity.EngineProfile, error) {
	if a == nil || a.EngineProfileID <= 0 {
		return nil, nil
	}
	return agent_backend_repo.EngineProfile().Find(ctx, a.EngineProfileID)
}

// fixtureDevices 是 dispatchProfileTo 记下的「这份配置派发到哪台设备」。用例不并行。
var fixtureDevices = map[int64]devicefp.Carrier{}

// dispatchProfileTo 让第一轮派发把引擎配置 profileID 落到 device 上（用例结束时撤掉）。
func dispatchProfileTo(t testing.TB, profileID int64, device devicefp.Carrier) {
	t.Helper()
	fixtureDevices[profileID] = device
	t.Cleanup(func() { delete(fixtureDevices, profileID) })
}

// fixtureDispatch 把第一轮派发答成「手动指定的那台，否则 dispatchProfileTo 指的那台，否则本机」。
type fixtureDispatch struct{ dispatch_svc.DispatchSvc }

// ValidateManual：夹具里的设备都算通过（要验复核本身的用例注册自己的派发）。
func (fixtureDispatch) ValidateManual(context.Context, *dispatch_svc.PlanRequest) error { return nil }

// Availability：与不带项目、不手动指定的 Plan 同一份应答。
func (f fixtureDispatch) Availability(ctx context.Context, agentID int64) (*dispatch_svc.Plan, error) {
	return f.Plan(ctx, &dispatch_svc.PlanRequest{AgentID: agentID})
}

func (fixtureDispatch) Plan(_ context.Context, req *dispatch_svc.PlanRequest) (*dispatch_svc.Plan, error) {
	device := fixtureDevices[req.EngineProfileID]
	if req.ManualDevice != "" {
		device = req.ManualDevice
	}
	return &dispatch_svc.Plan{Found: true, Chosen: device, Devices: []*dispatch_svc.DeviceResult{{
		Fingerprint: device, IsSelf: !remote_device_svc.TargetsAnotherMachine(device), Eligible: true, Chosen: true,
	}}}, nil
}
