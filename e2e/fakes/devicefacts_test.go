package fakes

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// stubFacts 是生产设备情况服务的替身：交出一份写死的 List / Refresh。
type stubFacts struct {
	device_facts_svc.DeviceFactsSvc
	views []*device_facts_svc.DeviceFactsView
}

func (s stubFacts) List(context.Context) ([]*device_facts_svc.DeviceFactsView, error) {
	return s.views, nil
}

func (s stubFacts) Refresh(_ context.Context, fp devicefp.Carrier) (*device_facts_svc.DeviceFactsView, error) {
	for _, v := range s.views {
		if v.Fingerprint == fp || (fp == "" && v.IsSelf) {
			return v, nil
		}
	}
	return nil, nil
}

func claudeFact(report *syncwire.DeviceFactsReport) *syncwire.RuntimeFact {
	if report == nil {
		return nil
	}
	for i := range report.Runtimes {
		if report.Runtimes[i].Runtime == "claudecode" {
			return &report.Runtimes[i]
		}
	}
	return nil
}

// Given 这台桌面端的真实探测说 claudecode 没装（CI 机器上没有 claude CLI），When 经
// E2E 的设备情况替身读，Then 本机报 claudecode 装着且已登录 —— 它的 claudecode 运行时就是
// 确定性的假 runtime；其它设备的情况与生产缓存里的那份原样不动。
func TestFakeLocalRuntimeFacts_GivenSelfWithoutClaudeCLI_ThenSelfReportsTheFakeRuntimeAndOthersAreUntouched(t *testing.T) {
	selfReport := &syncwire.DeviceFactsReport{Runtimes: []syncwire.RuntimeFact{
		{Runtime: "claudecode", Found: false, NativeLogin: syncwire.NativeLoginLoggedOut},
		{Runtime: "codex", Found: false},
	}}
	remoteReport := &syncwire.DeviceFactsReport{Runtimes: []syncwire.RuntimeFact{{Runtime: "claudecode", Found: false}}}
	inner := stubFacts{views: []*device_facts_svc.DeviceFactsView{
		{Fingerprint: "sha256:self", IsSelf: true, Facts: selfReport},
		{Fingerprint: "sha256:box", Facts: remoteReport},
	}}
	facts := WithFakeLocalRuntime(inner)

	views, err := facts.List(context.Background())
	require.NoError(t, err)
	require.Len(t, views, 2)
	self := claudeFact(views[0].Facts)
	require.NotNil(t, self)
	assert.True(t, self.Found)
	assert.NotEmpty(t, self.Version)
	assert.Equal(t, syncwire.NativeLoginLoggedIn, self.NativeLogin)
	assert.False(t, claudeFact(views[1].Facts).Found, "another device's facts are not the fake's to change")
	assert.False(t, claudeFact(selfReport).Found, "the production cache's report must not be mutated")

	refreshed, err := facts.Refresh(context.Background(), "")
	require.NoError(t, err)
	assert.True(t, claudeFact(refreshed.Facts).Found)
}

// Given 本机还没采集出任何情况，When 经替身读，Then 本机至少报出假 claudecode 运行时。
func TestFakeLocalRuntimeFacts_GivenSelfNotCollectedYet_ThenSelfStillReportsTheFakeRuntime(t *testing.T) {
	facts := WithFakeLocalRuntime(stubFacts{views: []*device_facts_svc.DeviceFactsView{
		{Fingerprint: "sha256:self", IsSelf: true},
	}})

	views, err := facts.List(context.Background())
	require.NoError(t, err)
	require.NotNil(t, claudeFact(views[0].Facts))
	assert.True(t, claudeFact(views[0].Facts).Found)
}
