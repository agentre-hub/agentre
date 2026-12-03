package dispatch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

func places(fps ...string) []dispatch.DevicePlace {
	out := make([]dispatch.DevicePlace, 0, len(fps))
	for i, fp := range fps {
		out = append(out, dispatch.DevicePlace{Fingerprint: fp, SortOrder: i})
	}
	return out
}

// 设备顺序:账号位次,相同按指纹字节序;没有位次的排在最后,彼此也按指纹。给出的顺序
// (行 id、登录先后)不影响结果。
func TestOrderDevices(t *testing.T) {
	place := func(fp string, order int) dispatch.DevicePlace {
		return dispatch.DevicePlace{Fingerprint: fp, SortOrder: order}
	}
	cases := []struct {
		name    string
		devices []string
		places  []dispatch.DevicePlace
		first   string
		want    []string
	}{
		{"by position, whatever order they are given in", []string{"a", "b", "c"},
			[]dispatch.DevicePlace{place("a", 2), place("b", 0), place("c", 1)}, "", []string{"b", "c", "a"}},
		{"a tie goes by fingerprint", []string{"c", "b", "a"},
			[]dispatch.DevicePlace{place("c", 1), place("b", 1), place("a", 1)}, "", []string{"a", "b", "c"}},
		{"fingerprints compare byte by byte", []string{"é", "a", "B", "b", "10", "9"}, nil, "", []string{"10", "9", "B", "a", "b", "é"}},
		{"devices without a position go last, by fingerprint", []string{"z", "c", "y", "b"},
			[]dispatch.DevicePlace{place("z", 9)}, "", []string{"z", "b", "c", "y"}},
		{"a negative position is still a position", []string{"a", "b"},
			[]dispatch.DevicePlace{place("b", -1)}, "", []string{"b", "a"}},
		{"positions of unknown devices are ignored", []string{"a"}, places("ghost", "a"), "", []string{"a"}},
		{"a fingerprint listed twice uses its lowest position, listed last", []string{"a", "b"},
			[]dispatch.DevicePlace{place("a", 5), place("b", 3), place("a", 1)}, "", []string{"a", "b"}},
		{"a fingerprint listed twice uses its lowest position, listed first", []string{"a", "b"},
			[]dispatch.DevicePlace{place("a", 1), place("b", 3), place("a", 5)}, "", []string{"a", "b"}},
		{"empty and repeated devices are dropped", []string{"b", "", "a", "b"}, nil, "", []string{"a", "b"}},
		{"the pinned device leads", []string{"a", "b", "c"}, places("c", "a", "b"), "b", []string{"b", "c", "a"}},
		{"pinning an unknown device changes nothing", []string{"a", "b"}, places("b", "a"), "ghost", []string{"b", "a"}},
		{"no devices", nil, places("a"), "a", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := append([]string(nil), tc.devices...)
			assert.Equal(t, tc.want, dispatch.OrderDevices(tc.devices, tc.places, tc.first))
			assert.Equal(t, in, append([]string(nil), tc.devices...), "the input must not be reordered")
		})
	}
}
