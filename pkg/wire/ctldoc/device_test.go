package ctldoc_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// deviceSet 是自动化写入时的一张设备清单：本机、一台桌面端、一台 agentred（只能跑会话）。
func deviceSet() []ctldoc.DeviceRef {
	return []ctldoc.DeviceRef{
		{Fingerprint: "sha256:self", Label: "studio", Names: []string{"studio"}, Reserved: []string{"local", "本机", "this desktop"}},
		{Fingerprint: "sha256:box", Label: "build-box", Names: []string{"build-box"}},
		{Fingerprint: "sha256:ci", Label: "ci", Names: []string{"ci"}},
	}
}

// Given 一张设备清单，When 用名字 / 指纹 / 本机写法引用，Then 交回承载者指纹；空引用是「没指定」。
func TestResolveAutomationDevice_GivenEachWayOfNamingADevice(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		ref  string
		want string
	}{
		"一个唯一的名字": {"build-box", "sha256:box"},
		"完整指纹":    {"sha256:ci", "sha256:ci"},
		"本机的保留写法": {"local", "sha256:self"},
		"中文的本机":   {"本机", "sha256:self"},
		"前后空格":    {" build-box\t", "sha256:box"},
		"空引用即没指定": {"  ", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := ctldoc.ResolveAutomationDevice(deviceSet(), c.ref, ctldoc.AutomationSessionDevice)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

// 执行设备的 local / 本机 / auto 交回空串：那是「本机」（未登录时也是唯一可用的写法），不是某个
// 指纹——服务层据此把登录后的本机写成自己的指纹。
func TestResolveAutomationDevice_GivenLocalExecutionDeviceThenNothingToStore(t *testing.T) {
	t.Parallel()
	for _, ref := range []string{"local", "本机", "auto", ""} {
		got, err := ctldoc.ResolveAutomationDevice(deviceSet(), ref, ctldoc.AutomationExecutionDevice)
		require.NoError(t, err)
		assert.Equal(t, "", got, ref)
	}
}

// 不认识的设备名是用法错误：消息里列出可选的设备（名字 + 完整指纹），不猜、也不原样当指纹存下去。
func TestResolveAutomationDevice_GivenUnknownDeviceThenUsageErrorListingTheOptions(t *testing.T) {
	t.Parallel()
	_, err := ctldoc.ResolveAutomationDevice(deviceSet(), "ghost-box", ctldoc.AutomationExecutionDevice)
	var unknown *ctldoc.UnknownDeviceError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t,
		`execution device "ghost-box" is not one of this account's desktops: studio (sha256:self), build-box (sha256:box), ci (sha256:ci); use a name or a full fingerprint`,
		err.Error())

	_, err = ctldoc.ResolveAutomationDevice(deviceSet(), "ghost-box", ctldoc.AutomationSessionDevice)
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t,
		`session device "ghost-box" is not one of the devices a session can run on: studio (sha256:self), build-box (sha256:box), ci (sha256:ci); use a name or a full fingerprint`,
		err.Error())
}

// 一张设备都没有时也要说清楚下一步：执行设备要先登录，会话设备则要有一台能跑的机器。
func TestResolveAutomationDevice_GivenNoCandidatesThenSaysHowToGetOne(t *testing.T) {
	t.Parallel()
	_, err := ctldoc.ResolveAutomationDevice(nil, "build-box", ctldoc.AutomationExecutionDevice)
	var unknown *ctldoc.UnknownDeviceError
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t,
		`execution device "build-box": this account has no desktops to run automations — log in (agrctl login) or use local`,
		err.Error())

	_, err = ctldoc.ResolveAutomationDevice(nil, "build-box", ctldoc.AutomationSessionDevice)
	require.ErrorAs(t, err, &unknown)
	assert.Equal(t,
		`session device "build-box": no device can run a session right now`,
		err.Error())
}

// 名字对上多台是用法错误，列出每一台的完整指纹，不取第一台。
func TestResolveAutomationDevice_GivenASharedNameThenAmbiguous(t *testing.T) {
	t.Parallel()
	candidates := []ctldoc.DeviceRef{
		{Fingerprint: "sha256:a", Label: "twin", Names: []string{"twin"}},
		{Fingerprint: "sha256:b", Label: "twin", Names: []string{"twin"}},
	}
	_, err := ctldoc.ResolveAutomationDevice(candidates, "twin", ctldoc.AutomationSessionDevice)
	var ambiguous *ctldoc.AmbiguousDeviceError
	require.ErrorAs(t, err, &ambiguous)
	assert.Equal(t, `device "twin" is ambiguous — 2 devices match: twin (sha256:a), twin (sha256:b); use its full fingerprint`,
		err.Error())
}

// 共用的解析规则本身：完整指纹优先于名字，候选不被改动。
func TestResolveDevice_GivenAFingerprintThatIsAlsoANameThenTheFingerprintWins(t *testing.T) {
	t.Parallel()
	candidates := []ctldoc.DeviceRef{
		{Fingerprint: "sha256:a", Label: "sha256:b", Names: []string{"sha256:b"}},
		{Fingerprint: "sha256:b", Label: "x", Names: []string{"x"}},
	}
	before := append([]ctldoc.DeviceRef(nil), candidates...)
	i, err := ctldoc.ResolveDevice(candidates, "sha256:b")
	require.NoError(t, err)
	assert.Equal(t, 1, i)
	assert.Equal(t, before, candidates, "候选不能被改动：下标要对得上")

	i, err = ctldoc.ResolveDevice(candidates, "nowhere")
	require.NoError(t, err)
	assert.Equal(t, -1, i, "对不上不是错误，交回 -1")

	var unknown *ctldoc.UnknownDeviceError
	assert.False(t, errors.As(err, &unknown))
}
