package ctlaccount

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 一组候选设备，When 用各种写法定位，Then 各命令共用的这一条规则选出唯一的一台，或说没有；
// 名字对上多台是用法错误，写出每一台的名字与完整指纹，不取第一台。
func TestResolveDevice(t *testing.T) {
	box := DeviceRef{Fingerprint: "sha256:box", Label: "build-box", Names: []string{"build-box", "ci box"}}
	other := DeviceRef{Fingerprint: "sha256:other", Label: "other", Names: []string{"other"}}
	self := DeviceRef{Fingerprint: "sha256:self", Label: "this desktop", Names: []string{"studio"}, Reserved: []string{"this desktop", "本机", "local"}}
	named := func(fp, name string) DeviceRef { return DeviceRef{Fingerprint: fp, Label: name, Names: []string{name}} }
	byID := func(id int64, d DeviceRef) DeviceRef { d.ID = id; return d }

	for _, c := range []struct {
		name       string
		candidates []DeviceRef
		ref        string
		want       int
		// ambiguous 非空 = 用法错误，消息以它结尾。
		ambiguous string
	}{
		{name: "a unique name", candidates: []DeviceRef{other, box}, ref: "build-box", want: 1},
		{name: "any of its names", candidates: []DeviceRef{other, box}, ref: "ci box", want: 1},
		{name: "spaces around the reference", candidates: []DeviceRef{box}, ref: " build-box\t", want: 0},
		{name: "spaces around a device name are ignored too", candidates: []DeviceRef{named("sha256:a", "box "), named("sha256:b", "box")}, ref: "box",
			ambiguous: "2 devices match: box (sha256:a), box (sha256:b); use its full fingerprint"},
		{name: "a different letter case is another name", candidates: []DeviceRef{named("sha256:a", "Build"), named("sha256:b", "build")}, ref: "build", want: 1},
		{name: "not found", candidates: []DeviceRef{box}, ref: "nowhere", want: -1},
		{name: "a fingerprint prefix is not enough", candidates: []DeviceRef{box}, ref: "sha256:bo", want: -1},
		{name: "an empty reference", candidates: []DeviceRef{{Label: "unnamed"}}, ref: "  ", want: -1},

		{name: "the same name twice, listed in a stable order", candidates: []DeviceRef{named("sha256:z", "twin"), named("sha256:a", "twin")}, ref: "twin",
			ambiguous: "2 devices match: twin (sha256:a), twin (sha256:z); use its full fingerprint"},
		{name: "one device's display name, another's own name", candidates: []DeviceRef{
			{Fingerprint: "sha256:a", Label: "办公室", Names: []string{"办公室", "mac"}}, {Fingerprint: "sha256:b", Label: "家里", Names: []string{"家里", "办公室"}},
		}, ref: "办公室", ambiguous: "2 devices match: 办公室 (sha256:a), 家里 (sha256:b); use its full fingerprint"},
		{name: "the same device listed twice is not ambiguous", candidates: []DeviceRef{other, box, box}, ref: "build-box", want: 1},
		{name: "the same device under two names", candidates: []DeviceRef{named("sha256:a", "old"), named("sha256:a", "new")}, ref: "new", want: 1},
		{name: "devices without a fingerprint are never merged", candidates: []DeviceRef{byID(1, named("", "twin")), named("", "twin")}, ref: "twin",
			ambiguous: "2 devices match: twin (no fingerprint), twin (id 1); use its full fingerprint or id"},

		{name: "a full fingerprint picks one of the twins", candidates: []DeviceRef{named("sha256:a", "twin"), named("sha256:b", "twin")}, ref: "sha256:b", want: 1},
		{name: "a fingerprint wins over a name", candidates: []DeviceRef{named("sha256:a", "sha256:b"), named("sha256:b", "x")}, ref: "sha256:b", want: 1},
		{name: "a fingerprint wins over a reserved word and an id", candidates: []DeviceRef{
			{Fingerprint: "sha256:a", Reserved: []string{"7"}}, byID(7, other), named("7", "x"),
		}, ref: "7", want: 2},

		{name: "an id picks that entry, even when entries share a fingerprint", candidates: []DeviceRef{
			byID(4, named("sha256:a", "old")), byID(9, named("sha256:a", "new")),
		}, ref: "9", want: 1},
		{name: "an id wins over a name", candidates: []DeviceRef{named("sha256:a", "9"), byID(9, other)}, ref: "9", want: 1},
		{name: "a number is a name where ids are not accepted", candidates: []DeviceRef{other, named("sha256:a", "9")}, ref: "9", want: 1},
		{name: "0 is not an id", candidates: []DeviceRef{other}, ref: "0", want: -1},

		{name: "a reserved word means this computer even if another device has that name",
			candidates: []DeviceRef{named("sha256:a", "local"), self}, ref: "local", want: 1},
		{name: "a reserved word finds this computer without a fingerprint",
			candidates: []DeviceRef{named("sha256:a", "studio"), {Label: "studio", Names: []string{"studio"}, Reserved: []string{"local"}}}, ref: "local", want: 1},
		{name: "a device named local, where there is no reserved word", candidates: []DeviceRef{other, named("sha256:a", "local")}, ref: "local", want: 1},
		{name: "the host name is an ordinary name", candidates: []DeviceRef{self, named("sha256:a", "studio")}, ref: "studio",
			ambiguous: "2 devices match: studio (sha256:a), this desktop (sha256:self); use its full fingerprint"},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := append([]DeviceRef(nil), c.candidates...)
			got, err := ResolveDevice(c.candidates, c.ref)
			assert.Equal(t, before, c.candidates, "候选不能被改动：下标要对得上")
			if c.ambiguous == "" {
				require.NoError(t, err)
				assert.Equal(t, c.want, got)
				return
			}
			var usage *UsageError
			require.ErrorAs(t, err, &usage)
			assert.Equal(t, `device "`+c.ref+`" is ambiguous — `+c.ambiguous, usage.Msg)
			assert.Equal(t, -1, got)
		})
	}
}

// Given 设备参数是 id、指纹或名字，When 对到账号里的一台设备，Then 交回的就是那一项；同一台设备有
// 两项时，按 id 选中的是 id 对上的那一项（改名、删除都按它做）。
func TestLocateDevice(t *testing.T) {
	devices := []Device{
		{ID: 4, Name: "old", Fingerprint: "sha256:a"},
		{ID: 9, Name: "new", DisplayName: "办公室", Fingerprint: "sha256:a"},
		{ID: 5, Name: "box", Fingerprint: "sha256:b"},
		{ID: 6, Name: "box", Fingerprint: "sha256:c"},
	}
	for ref, want := range map[string]int64{"9": 9, " 4 ": 4, "sha256:c": 6, "办公室": 9} {
		got, err := LocateDevice(devices, ref)
		require.NoError(t, err, ref)
		assert.Equal(t, want, got.ID, ref)
	}
	var usage *UsageError
	_, err := LocateDevice(devices, "box")
	require.ErrorAs(t, err, &usage)
	assert.Contains(t, usage.Msg, "box (sha256:b), box (sha256:c)")
	_, err = LocateDevice(devices, " ")
	require.ErrorAs(t, err, &usage)
	_, err = LocateDevice(devices, "nowhere")
	require.Error(t, err)
	assert.NotErrorAs(t, err, &usage, "找不到是执行失败")
}
