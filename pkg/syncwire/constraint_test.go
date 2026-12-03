package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 成员「在哪跑」约束的规范化:桌面端写库与读库、server 写入核对与派发读取用的是这一份。
func TestExecConstraintPayload_Normalize(t *testing.T) {
	cases := []struct {
		name string
		in   syncwire.ExecConstraintPayload
		want syncwire.ExecConstraintPayload
		ok   bool
	}{
		{
			name: "Given an empty mode, Then it reads as any device",
			in:   syncwire.ExecConstraintPayload{},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny}, ok: true,
		},
		{
			name: "Given any with leftover lists, Then the lists are dropped",
			in:   syncwire.ExecConstraintPayload{Mode: "any", Labels: []string{"gpu"}, Devices: []string{"fp-1"}},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintAny}, ok: true,
		},
		{
			name: "Given labels with blanks and repeats, Then they are trimmed and deduplicated and devices dropped",
			in:   syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{" gpu ", "", "gpu", "linux"}, Devices: []string{"fp-1"}},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintLabels, Labels: []string{"gpu", "linux"}}, ok: true,
		},
		{
			name: "Given labels mode with only blank labels, Then it is invalid",
			in:   syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{" ", ""}},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintLabels}, ok: false,
		},
		{
			name: "Given devices with blanks and repeats, Then they are trimmed and deduplicated and labels dropped",
			in:   syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{"fp-2", " fp-2", "fp-1"}, Labels: []string{"gpu"}},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintDevices, Devices: []string{"fp-2", "fp-1"}}, ok: true,
		},
		{
			name: "Given devices mode with an empty list, Then it is invalid",
			in:   syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{}},
			want: syncwire.ExecConstraintPayload{Mode: syncwire.ExecConstraintDevices}, ok: false,
		},
		{
			name: "Given an unknown mode, Then it is invalid",
			in:   syncwire.ExecConstraintPayload{Mode: "nearest"},
			want: syncwire.ExecConstraintPayload{}, ok: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.in.Normalize()
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// 模式取值是线上载荷里的字面量,两端按它判;改一个字就让另一端读成「任意设备」。
func TestConstraintAndReachModes_AreTheWireLiterals(t *testing.T) {
	assert.Equal(t, "any", syncwire.ExecConstraintAny)
	assert.Equal(t, "labels", syncwire.ExecConstraintLabels)
	assert.Equal(t, "devices", syncwire.ExecConstraintDevices)
	assert.Equal(t, "any", syncwire.ReachAny)
	assert.Equal(t, "devices", syncwire.ReachDevices)
}
