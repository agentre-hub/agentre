package daemon

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/devicefactsreport"
	"github.com/agentre-hub/agentre/internal/daemon/syncgate"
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
// 经 device.facts 直读。与账号 server 的同步契约版本不一致时(syncgate)不上报,也不为
// 上报去采集;被读时照常采集,只是不含账号的引擎与 CLI 路径。
func (d *Daemon) newDeviceFactsReporter() *accountDeviceFacts {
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
	facts := &accountDeviceFacts{
		gate: d.syncGate,
		fastPlugins: func() []syncwire.DevicePlugin {
			if d.plugins != nil && d.state.IsLoggedIn() {
				return d.plugins.DeviceFactsPlugins()
			}
			return nil
		},
		fastApps: func() []syncwire.DeviceApp {
			if d.apps != nil {
				return d.apps.DeviceFactsApps()
			}
			return nil
		},
	}
	uploader := devicefactsreport.Uploader{
		LoggedIn:    d.state.IsLoggedIn,
		ServerURL:   d.relayServerURL,
		AccessToken: d.currentAccessToken,
		Gate:        d.syncGate,
		CollectedIn: facts.collectedEpoch,
	}
	facts.Reporter = devicefacts.NewReporter(
		func(ctx context.Context) (syncwire.DeviceFactsReport, error) {
			epoch := d.syncGate.Epoch()
			report, err := devicefacts.Collect(ctx, sources)
			if err == nil {
				report.Plugins = facts.fastPlugins()
				report.Apps = facts.fastApps()
				facts.collected.Store(&collectedFacts{epoch: epoch, report: report})
			}
			return report, err
		},
		func(ctx context.Context, report *syncwire.DeviceFactsReport) error {
			err := uploader.Upload(ctx, report)
			var mismatch *syncwire.VersionMismatchError
			if errors.As(err, &mismatch) {
				// 两端版本由 syncgate 记一次,Reporter 每次失败都会记它收到的错误。
				return errFactsPaused
			}
			return err
		},
		devicefacts.WithUploadGate(func() bool { return d.state.IsLoggedIn() && d.syncGate.Refusal() == nil }),
		devicefacts.WithFastSections(
			func(context.Context) []syncwire.DevicePlugin { return facts.fastPlugins() },
			func(context.Context) []syncwire.DeviceApp { return facts.fastApps() },
		),
	)
	return facts
}

var errFactsPaused = errors.New("device facts report paused: sync versions differ")

// accountDeviceFacts 是 Reporter 加上「手上这份情况还算不算数」:情况里有账号的引擎与 CLI
// 路径,换了账号连接、开始或解除版本暂停之后,之前采集的那份不再交出去。
type accountDeviceFacts struct {
	*devicefacts.Reporter
	gate        *syncgate.Gate
	collected   atomic.Pointer[collectedFacts]
	fastPlugins func() []syncwire.DevicePlugin
	fastApps    func() []syncwire.DeviceApp
}

// collectedFacts 是一份采好的情况与它开始采集时的段。两者一起换:采集要好几秒,期间手上的
// 旧情况不能被当成新一段的。
type collectedFacts struct {
	epoch  uint64
	report syncwire.DeviceFactsReport
}

// Current 交回最近一次的情况;那份已经不算数时当场重新采集。
// 命中有效缓存时顺带叠加当前内存中的插件与应用段，使直读 device.facts 立刻可见
// 最新的应用状态与 pending 授权请求，且不触发 CLI 探测子进程。
func (f *accountDeviceFacts) Current(ctx context.Context) (syncwire.DeviceFactsReport, error) {
	if report, ok := f.usable(); ok {
		if f.fastPlugins != nil {
			report.Plugins = f.fastPlugins()
		}
		if f.fastApps != nil {
			report.Apps = f.fastApps()
		}
		return report, nil
	}
	if _, ok := f.Latest(); ok {
		return f.Refresh(ctx)
	}
	return f.Reporter.Current(ctx)
}

// usable 交回手上那份还算数的情况。
func (f *accountDeviceFacts) usable() (syncwire.DeviceFactsReport, bool) {
	facts := f.collected.Load()
	if facts == nil || facts.epoch != f.gate.Epoch() {
		return syncwire.DeviceFactsReport{}, false
	}
	return facts.report, true
}

// collectedEpoch 是刚采好的那份所在的段;采集与上报在 Reporter 的同一把锁里,中间不会换。
func (f *accountDeviceFacts) collectedEpoch() uint64 {
	if facts := f.collected.Load(); facts != nil {
		return facts.epoch
	}
	return 0
}

// runAccountChecks 按设备情况的检查周期走:平时检查情况变了没有;版本不一致而暂停时,这一拍
// 用来核对版本。中继重连与账号信号也会核对,但 server 换版本不一定断开中继(多副本时,中继
// 连着的与答请求的不是同一个),所以不能只靠它们。
func (d *Daemon) runAccountChecks(ctx context.Context, tick <-chan time.Time) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			if d.syncGate.Refusal() != nil {
				d.engineSnapshot.PullAsync(ctx, "facts_check")
				continue
			}
			_ = d.deviceFacts.CheckForChange(ctx) // 失败由 Reporter 记过,下一拍重试
		}
	}
}
