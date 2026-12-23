package chat_svc

import (
	"context"
	"os"
	"testing"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/engine_profile_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/internal/service/chat_svc/sessionengine"
	"github.com/agentre-hub/agentre/internal/service/dispatch_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// TestMain 给整个测试二进制（本包与 chat_svc_test）装四样默认：
//
//   - 空的用量账本：打开会话要读一次合计，绝大多数用例不关心它；写口没有实现，写一下就红。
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
	usage_repo.RegisterUsage(emptyUsageLedger{})
	installFixtureEngineDefaults()
	code := m.Run()
	// 整包共用的真 git 仓库夹具（见 placeGitRepos）：跑完再删，不能挂在某个用例的
	// t.Cleanup 上 —— 那样第一个用例结束就把后面还在用的仓库删了。
	cleanupPlaceGitRepos()
	os.Exit(code)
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

type emptyUsageLedger struct{ usage_repo.UsageRepo }

func (emptyUsageLedger) SessionTotals(context.Context, string) (usage.Tokens, error) {
	return usage.Tokens{}, nil
}

// memberOwnProfile 成员生效的引擎配置 = 它自己引用的那份；没引用时没有。
func memberOwnProfile(ctx context.Context, a *agent_entity.Agent) (*engine_profile_entity.EngineProfile, error) {
	if a == nil || a.EngineProfileID <= 0 {
		return nil, nil
	}
	return engine_profile_repo.EngineProfile().Find(ctx, a.EngineProfileID)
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

func (f fixtureDispatch) SessionPlace(ctx context.Context, sess *chat_entity.Session) (*dispatch_svc.SessionPlace, error) {
	return fixturePlaces(f.Plan).SessionPlace(ctx, sess)
}

func (f fixtureDispatch) SessionCwd(ctx context.Context, sess *chat_entity.Session, device devicefp.Carrier) (string, error) {
	return fixturePlaces(f.Plan).SessionCwd(ctx, sess, device)
}

// fixturePlaces 是生产那份会话位置规则（dispatch_svc.SessionPlaces），只换掉派发与本机目录的来源。
func fixturePlaces(plan func(context.Context, *dispatch_svc.PlanRequest) (*dispatch_svc.Plan, error)) dispatch_svc.SessionPlaces {
	return dispatch_svc.SessionPlaces{Self: dispatch_svc.SelfOnce(), Plan: plan, Projects: fixtureProjects{}}
}

// fixtureProjects 从用例注册的仓储读项目路径，本机目录由 RegisterCwdResolver 指定。
type fixtureProjects struct{ dispatch_svc.Projects }

func (fixtureProjects) Locations(ctx context.Context, projectID int64) ([]*project_location_entity.ProjectLocation, error) {
	return project_location_repo.ProjectLocation().ListByProject(ctx, projectID)
}

func (fixtureProjects) SelfCwd(ctx context.Context, sess *chat_entity.Session) (string, error) {
	if fixtureCwd != nil {
		return fixtureCwd(ctx, sess)
	}
	return agentruntime.AgentCwd(sess.AgentID)
}

// CwdResolver 是本机会话工作目录的来源（生产里是 project_svc，由 bootstrap 交给 dispatch_svc）。
type CwdResolver func(ctx context.Context, sess *chat_entity.Session) (string, error)

var fixtureCwd CwdResolver

// RegisterCwdResolver 指定本机目录的来源；nil 时用 Agent 默认目录。
func RegisterCwdResolver(fn CwdResolver) { fixtureCwd = fn }

// CurrentCwdResolver 供用例保存并还原。
func CurrentCwdResolver() CwdResolver { return fixtureCwd }

func (fixtureDispatch) Plan(_ context.Context, req *dispatch_svc.PlanRequest) (*dispatch_svc.Plan, error) {
	device := fixtureDevices[req.EngineProfileID]
	if req.ManualDevice != "" {
		device = req.ManualDevice
	}
	return &dispatch_svc.Plan{Found: true, Chosen: device, Devices: []*dispatch_svc.DeviceResult{{
		Fingerprint: device, IsSelf: !remote_device_svc.TargetsAnotherMachine(device), Eligible: true, Chosen: true,
	}}}, nil
}
