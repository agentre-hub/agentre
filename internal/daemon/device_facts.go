package daemon

import (
	"context"

	"github.com/agentre-hub/agentre/internal/daemon/devicefactsreport"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// agentredRuntimeProbe 按运行时探本机 CLI:账号给这台设备设了 CLI 路径覆盖时探覆盖指向
// 的那个(与 runtime.run 实际会跑的一致,规格决策 13),否则按 PATH 找。resolve 是引擎快照
// 的 ResolveCLIPath。
func agentredRuntimeProbe(resolve func(runtime string) (string, bool)) func(context.Context) []syncwire.RuntimeFact {
	return devicefacts.DefaultRuntimeProbe(func(runtime string) string {
		path, _ := resolve(runtime)
		return path
	}).Probe
}

// newDeviceFactsReporter 组装这台 agentred 的设备情况:运行时按本机 PATH 探(账号设的 CLI
// 路径覆盖优先);账号引擎
// 来自引擎快照(未登录时为空);Hermes / OpenClaw 凭据看 state.json 里的槽位在不在;
// agentred 没有本机项目路径。登录了账号才向 server 上报,未登录时只供已配对桌面端
// 经 device.facts 直读。
func (d *Daemon) newDeviceFactsReporter() *devicefacts.Reporter {
	runtimes := d.opts.DeviceFactsRuntimes
	if runtimes == nil {
		runtimes = agentredRuntimeProbe(d.engineSnapshot.ResolveCLIPath)
	}
	sources := devicefacts.Sources{
		Runtimes: runtimes,
		Engines: func(context.Context) ([]devicefacts.Engine, error) {
			return d.engineSnapshot.Engines(), nil
		},
		ResolveCommand: devicefacts.ResolveCommand,
		HasCredential: func(_ context.Context, e devicefacts.Engine) bool {
			slot := devicefacts.CredentialSlot(e)
			if slot == "" {
				return false
			}
			_, ok := d.state.BackendCredential(slot)
			return ok
		},
		// 与 BackendCredentialHandlers 的连接测试记在同一份进程级记录里。
		LastConnection: devicefacts.DefaultConnections().Last,
		SkillPacks:     devicefacts.DiscoverSkillPacks,
	}
	uploader := devicefactsreport.Uploader{
		LoggedIn:    d.state.IsLoggedIn,
		ServerURL:   d.relayServerURL,
		AccessToken: d.currentAccessToken,
	}
	return devicefacts.NewReporter(
		func(ctx context.Context) (syncwire.DeviceFactsReport, error) {
			return devicefacts.Collect(ctx, sources)
		},
		uploader.Upload,
		devicefacts.WithUploadGate(d.state.IsLoggedIn),
	)
}
