package dispatch

import (
	"cmp"
	"slices"
	"strings"
)

// DevicePlace 是一台设备在账号设备顺序里的位次(设备偏好的 sort_order)。
type DevicePlace struct {
	Fingerprint string
	SortOrder   int
}

// OrderDevices 按账号设备顺序排好 devices(设备指纹),返回新的切片:位次小的在前,相同时按
// 指纹的字节序;没有位次的排在最后,彼此也按指纹。两个参数各自的先后都不影响结果,宿主
// 因此不必先按行 id 或登录先后排。first 非空且在 devices 里时提到最前(「本机始终排第一」)。
//
// places 里同一台设备有多条时取最小的位次;空指纹与重复的设备会去掉。
func OrderDevices(devices []string, places []DevicePlace, first string) []string {
	position := make(map[string]int, len(places))
	for _, p := range places {
		if at, ok := position[p.Fingerprint]; !ok || p.SortOrder < at {
			position[p.Fingerprint] = p.SortOrder
		}
	}
	out := make([]string, 0, len(devices))
	for _, fp := range devices {
		if fp != "" {
			out = append(out, fp)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		if (a == first) != (b == first) {
			if a == first {
				return -1
			}
			return 1
		}
		pa, placedA := position[a]
		pb, placedB := position[b]
		switch {
		case placedA != placedB && placedA:
			return -1
		case placedA != placedB:
			return 1
		default:
			return cmp.Or(cmp.Compare(pa, pb), strings.Compare(a, b))
		}
	})
	return slices.Compact(out)
}
