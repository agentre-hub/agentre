package ctlaccount

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// DeviceRef 是 --device 的一台候选设备：身份，加上能选中它的名字。
type DeviceRef struct {
	// ID 只有原本接受数字 id 的命令才给；0 = 不能用 id 选中。
	ID          int64
	Fingerprint string
	// Label 是歧义提示里写的名字。
	Label string
	// Names 是普通名字（派发名、自报名、备注名、本机的主机名），可能与别的设备相同。
	Names []string
	// Reserved 是只指本机的写法（例如 local），只有本机有；别的设备叫这个名字也不影响它。
	Reserved []string
}

// ResolveDevice 是所有命令把 --device（或设备参数）对到一台设备的唯一规则，交回它在
// candidates 里的下标，没有匹配是 -1。前后空格不算，大小写照原样比较，依次看：
//  1. 完整指纹；
//  2. 数字 id；
//  3. 本机的保留写法；
//  4. 名字。名字对上多台时是用法错误，列出每一台，不取第一台，也不优先取能跑的那台。
//
// 同一个非空指纹是同一台设备，交回它的第一项（按 id 时是那一项）；没有指纹的互不合并。
func ResolveDevice(candidates []DeviceRef, ref string) (int, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return -1, nil
	}
	if i := slices.IndexFunc(candidates, func(d DeviceRef) bool { return d.Fingerprint == ref }); i >= 0 {
		return i, nil
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		if i := slices.IndexFunc(candidates, func(d DeviceRef) bool { return d.ID == id }); i >= 0 {
			return i, nil
		}
	}
	if i := slices.IndexFunc(candidates, func(d DeviceRef) bool { return hasName(d.Reserved, ref) }); i >= 0 {
		return i, nil
	}
	var matches []int
	seen := map[string]bool{}
	for i, d := range candidates {
		if !hasName(d.Names, ref) || seen[d.Fingerprint] {
			continue
		}
		seen[d.Fingerprint] = d.Fingerprint != ""
		matches = append(matches, i)
	}
	switch len(matches) {
	case 0:
		return -1, nil
	case 1:
		return matches[0], nil
	}
	choices := make([]DeviceRef, len(matches))
	for n, i := range matches {
		choices[n] = candidates[i]
		choices[n].Label = cmp.Or(strings.TrimSpace(candidates[i].Label), "(unnamed)")
	}
	return -1, ambiguousDevice(ref, choices)
}

func hasName(names []string, ref string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.TrimSpace(name) == ref })
}

// ambiguousDevice 是名字对上多台设备时的用法错误，各命令共用这一份。
func ambiguousDevice(ref string, choices []DeviceRef) error {
	slices.SortStableFunc(choices, func(a, b DeviceRef) int {
		return cmp.Or(cmp.Compare(a.Label, b.Label), cmp.Compare(a.Fingerprint, b.Fingerprint), cmp.Compare(a.ID, b.ID))
	})
	lines, by := make([]string, len(choices)), "its full fingerprint"
	for i, d := range choices {
		switch {
		case d.Fingerprint != "":
			lines[i] = fmt.Sprintf("%s (%s)", d.Label, d.Fingerprint)
		case d.ID > 0:
			lines[i], by = fmt.Sprintf("%s (id %d)", d.Label, d.ID), "its full fingerprint or id"
		default:
			lines[i] = d.Label + " (no fingerprint)"
		}
	}
	return Usagef("device %q is ambiguous — %d devices match: %s; use %s", ref, len(choices), strings.Join(lines, ", "), by)
}

// accountDeviceRefs 把账号的设备清单变成候选；byID 为真时也能用数字 id 选中。
func accountDeviceRefs(devices []Device, byID bool) []DeviceRef {
	out := make([]DeviceRef, len(devices))
	for i, d := range devices {
		out[i] = DeviceRef{Fingerprint: d.Fingerprint, Label: d.Label(), Names: []string{d.DisplayName, d.Name}}
		if byID {
			out[i].ID = d.ID
		}
	}
	return out
}

// runners 留下能跑会话与供应商请求的设备（agentred 与桌面端）。agrctl login 登记的 cli 设备与
// 主机同名，算进来的话，跑着 agentred 的那台机器的名字总会有歧义。
func runners(devices []Device) []Device {
	return slices.DeleteFunc(slices.Clone(devices), func(d Device) bool { return !isRunner(d) })
}

func isRunner(d Device) bool { return d.Kind == "agentred" || d.Kind == "desktop" }
