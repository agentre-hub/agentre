package fakes

import (
	"context"
	"slices"

	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// fakeClaudeCodeFact 是本机假 claudecode 运行时在设备情况里的样子：装着、读得出版本、已登录。
var fakeClaudeCodeFact = syncwire.RuntimeFact{
	Runtime: "claudecode", Found: true, Version: "2.1.0", Path: "e2e-fake-runtime",
	NativeLogin: syncwire.NativeLoginLoggedIn,
}

// localRuntimeFacts 包住生产的设备情况服务，只改这台桌面端自己那份里的 claudecode 一项。
//
// E2E 组合把本机 claudecode 运行时换成了确定性的假 runtime（不起子进程、不要登录），可生产
// 的本机探测仍去 PATH 上找真 claude CLI、读它的登录态：CI 机器上没有，派发就判本机「没装」，
// 新会话无处可跑。这里让本机的情况说出被替换后的真相；其它设备（已配对的假 agentred 由它
// 自己的 device.facts 回答）原样交出，生产缓存里的那份也不被改动。
type localRuntimeFacts struct {
	device_facts_svc.DeviceFactsSvc
}

// WithFakeLocalRuntime 返回包好的设备情况服务。
func WithFakeLocalRuntime(inner device_facts_svc.DeviceFactsSvc) device_facts_svc.DeviceFactsSvc {
	return localRuntimeFacts{DeviceFactsSvc: inner}
}

func (f localRuntimeFacts) List(ctx context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	views, err := f.DeviceFactsSvc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*device_facts_svc.DeviceFactsView, len(views))
	for i, v := range views {
		out[i] = withFakeClaudeCode(v)
	}
	return out, nil
}

func (f localRuntimeFacts) Refresh(ctx context.Context, fingerprint devicefp.Carrier) (*device_facts_svc.DeviceFactsView, error) {
	v, err := f.DeviceFactsSvc.Refresh(ctx, fingerprint)
	if err != nil {
		return nil, err
	}
	return withFakeClaudeCode(v), nil
}

// withFakeClaudeCode 本机那一行换成带假 claudecode 的副本；别的行原样返回。
func withFakeClaudeCode(v *device_facts_svc.DeviceFactsView) *device_facts_svc.DeviceFactsView {
	if v == nil || !v.IsSelf {
		return v
	}
	view := *v
	report := syncwire.DeviceFactsReport{}
	if v.Facts != nil {
		report = *v.Facts
	}
	report.Runtimes = slices.DeleteFunc(slices.Clone(report.Runtimes), func(rt syncwire.RuntimeFact) bool {
		return rt.Runtime == fakeClaudeCodeFact.Runtime
	})
	report.Runtimes = append(report.Runtimes, fakeClaudeCodeFact)
	view.Facts = &report
	return &view
}
