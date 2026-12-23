package dispatch_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// Given 一台设备的身份与它上报的情况,When DeviceFromFacts,Then 运行时、ACP 可解析与
// 服务型凭据摊进判定用的 Device,身份字段原样保留。
func TestDeviceFromFacts_GivenAReport_ThenFactsAreSpreadIntoTheDevice(t *testing.T) {
	base := dispatch.Device{Fingerprint: "fp-1", Kind: dispatch.KindAgentred, Online: true, Labels: []string{"gpu"}}
	report := &syncwire.DeviceFactsReport{
		Runtimes: []syncwire.RuntimeFact{
			{Runtime: "claudecode", Found: true, Version: "2.1.0", NativeLogin: syncwire.NativeLoginLoggedIn},
			{Runtime: "codex", Found: true, Version: "0.1", BelowMinimum: true, NativeLogin: syncwire.NativeLoginLoggedOut},
		},
		ACPEngines:     []syncwire.ACPEngineFact{{EngineSyncID: "acp-1", Resolvable: true}, {EngineSyncID: "acp-2"}},
		ServiceEngines: []syncwire.ServiceEngineFact{{EngineSyncID: "her-1", Runtime: "hermes", CredentialPresent: true}},
	}

	got := dispatch.DeviceFromFacts(base, report)

	assert.Equal(t, "fp-1", got.Fingerprint)
	assert.Equal(t, dispatch.KindAgentred, got.Kind)
	assert.True(t, got.Online)
	assert.Equal(t, []string{"gpu"}, got.Labels)
	assert.Equal(t, map[string]dispatch.RuntimeFact{
		"claudecode": {Found: true, Version: "2.1.0", NativeLogin: syncwire.NativeLoginLoggedIn},
		"codex":      {Found: true, Version: "0.1", BelowMinimum: true, NativeLogin: syncwire.NativeLoginLoggedOut},
	}, got.Runtimes)
	assert.Equal(t, map[string]bool{"acp-1": true, "acp-2": false}, got.ACPResolvable)
	assert.Equal(t, map[string]bool{"her-1": true}, got.Credentials)
}

// Given 没有上报,Then 运行时一项也没有(Evaluate 判没装),身份字段不变。
func TestDeviceFromFacts_GivenNoReport_ThenNoRuntimeIsKnown(t *testing.T) {
	base := dispatch.Device{Fingerprint: "fp-1", Kind: dispatch.KindDesktop, AppRunning: true}

	got := dispatch.DeviceFromFacts(base, nil)

	assert.Equal(t, base, got)
	res := dispatch.Evaluate(dispatch.Input{
		Devices: []dispatch.Device{{Fingerprint: "fp-1", Kind: dispatch.KindDesktop, Online: true, AppRunning: true}},
		Engine:  dispatch.EngineProfile{Runtime: "claudecode", ModelSource: dispatch.ModelNative},
	})
	assert.Equal(t, dispatch.ReasonRuntimeMissing, res.Devices[0].Reason.Code)
}

// 约束读取:先按同步载荷的规则规范化,不合法(清单为空、模式不认识)读作任意设备。
func TestConstraintFrom(t *testing.T) {
	cases := []struct {
		name string
		in   syncwire.ExecConstraintPayload
		want dispatch.Constraint
	}{
		{"Given any, Then any", syncwire.ExecConstraintPayload{Mode: "any"}, dispatch.Constraint{}},
		{"Given empty mode, Then any", syncwire.ExecConstraintPayload{}, dispatch.Constraint{}},
		{
			"Given labels, Then the normalized labels",
			syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{" gpu", "gpu"}},
			dispatch.Constraint{Kind: dispatch.ConstraintLabels, Labels: []string{"gpu"}},
		},
		{
			"Given devices, Then the normalized devices",
			syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{"fp-1", "fp-1 "}},
			dispatch.Constraint{Kind: dispatch.ConstraintDevices, Devices: []string{"fp-1"}},
		},
		{
			"Given devices with an empty list, Then any device (not every device fails)",
			syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{}},
			dispatch.Constraint{},
		},
		{"Given an unknown mode, Then any", syncwire.ExecConstraintPayload{Mode: "nearest"}, dispatch.Constraint{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, dispatch.ConstraintFrom(tc.in))
		})
	}
}

// 原因的界面投影:码加参数,LastSeen 是 Unix 毫秒,没有时为 0。
func TestReason_View(t *testing.T) {
	seenAt := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	got := dispatch.Reason{
		Code: dispatch.ReasonOffline, LastSeen: seenAt, Runtime: "codex", Labels: []string{"gpu"},
		Project: "agentre", Provider: "Anthropic", Engine: "main",
	}.View()
	assert.Equal(t, dispatch.ReasonView{
		Code: "offline", LastSeen: seenAt.UnixMilli(), Runtime: "codex", Labels: []string{"gpu"},
		Project: "agentre", Provider: "Anthropic", Engine: "main",
	}, got)

	assert.Equal(t, dispatch.ReasonView{Code: "not_paired"}, dispatch.Reason{Code: dispatch.ReasonNotPaired}.View())
}

// 端点不需要凭据(本机回环地址上的 Hermes serve)时,没存凭据也能派。
func TestDeviceFromFacts_GivenAnEndpointThatNeedsNoCredential_ThenItCanBeDispatched(t *testing.T) {
	device := dispatch.DeviceFromFacts(
		dispatch.Device{Fingerprint: "fp-1", Kind: dispatch.KindDesktop, Online: true, AppRunning: true},
		&syncwire.DeviceFactsReport{ServiceEngines: []syncwire.ServiceEngineFact{
			{EngineSyncID: "her-1", Runtime: "hermes", CredentialOptional: true},
		}})

	res := dispatch.Evaluate(dispatch.Input{
		Devices: []dispatch.Device{device},
		Engine:  dispatch.EngineProfile{SyncID: "her-1", Name: "main", Runtime: "hermes", ModelSource: dispatch.ModelNative},
	})

	assert.Equal(t, dispatch.ReasonNone, res.Devices[0].Reason.Code)
}
