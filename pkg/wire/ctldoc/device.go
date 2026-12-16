package ctldoc

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// 设备引用的解析规则。它住在这里而不是某一个宿主里，是因为桌面端的 ctl 执行者、server 端的
// 执行者与 agrctl 自己都要用同一条：同一个名字 / 指纹 / 本机写法在两处选出同一台设备，说不认识
// 时也说同一句话。本包不依赖 internal（server 那个 module 只引 pkg/wire）。

// DeviceRef 是一台候选设备：身份，加上能选中它的名字。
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

// AmbiguousDeviceError 是设备引用对上多台设备（名字不能唯一选出一台）。调用方把它当用法错误：
// CLI 退出码 2，执行者回 422，消息原样给人看。
type AmbiguousDeviceError struct{ Msg string }

func (e *AmbiguousDeviceError) Error() string { return e.Msg }

// UnknownDeviceError 是设备引用一台都没对上。消息里列着可选的设备，调用方同样当用法错误。
type UnknownDeviceError struct{ Msg string }

func (e *UnknownDeviceError) Error() string { return e.Msg }

// ResolveDevice 把所有命令把 --device（或设备参数）对到一台设备的唯一规则，交回它在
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
	if i := slices.IndexFunc(candidates, func(d DeviceRef) bool { return hasDeviceName(d.Reserved, ref) }); i >= 0 {
		return i, nil
	}
	var matches []int
	seen := map[string]bool{}
	for i, d := range candidates {
		if !hasDeviceName(d.Names, ref) || seen[d.Fingerprint] {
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
	return -1, &AmbiguousDeviceError{Msg: ambiguousDevice(ref, choices)}
}

func hasDeviceName(names []string, ref string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.TrimSpace(name) == ref })
}

// ambiguousDevice 是名字对上多台设备时的用法错误，各命令共用这一份。
func ambiguousDevice(ref string, choices []DeviceRef) string {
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
	return fmt.Sprintf("device %q is ambiguous — %d devices match: %s; use %s", ref, len(choices), strings.Join(lines, ", "), by)
}

// AutomationDeviceKind 是自动化里两个设备字段各自的清单：执行设备是账号里的桌面端，会话设备是
// 参与派发的全部设备（含 agentred）。
type AutomationDeviceKind int

const (
	AutomationExecutionDevice AutomationDeviceKind = iota
	AutomationSessionDevice
)

// label 是消息里对这类设备的称呼。
func (k AutomationDeviceKind) label() string {
	if k == AutomationExecutionDevice {
		return "execution device"
	}
	return "session device"
}

// description 是这一类设备是什么。
func (k AutomationDeviceKind) description() string {
	if k == AutomationExecutionDevice {
		return "this account's desktops"
	}
	return "the devices a session can run on"
}

// emptyOptions 是这一类设备一台都没有时的下一步：执行设备要先登录账号，会话设备则要有能跑的
// 机器。
func (k AutomationDeviceKind) emptyOptions() string {
	if k == AutomationExecutionDevice {
		return "this account has no desktops to run automations — log in (agrctl login) or use local"
	}
	return "no device can run a session right now"
}

// ResolveAutomationDevice 把一条自动化里的设备引用解析成承载者指纹：
//   - 空引用是「没指定」：执行设备 = 本机，会话设备 = 按派发规则自动，都交回空串；
//   - 执行设备的 local / 本机 / auto 也是「本机」，交回空串（未登录时这是唯一可用的写法）；
//   - 其余（名字、完整指纹、会话设备的 local / 本机）按 ResolveDevice 的规则在 candidates 里找。
//
// 找不到是 *UnknownDeviceError（消息里列出可选的设备），对上多台是 *AmbiguousDeviceError：
// 两者都是调用方的用法错误，不能把一条不认识的名字当成指纹存下去。
func ResolveAutomationDevice(candidates []DeviceRef, ref string, kind AutomationDeviceKind) (string, error) {
	if AutomationDeviceIsUnset(ref, kind) {
		return "", nil
	}
	ref = strings.TrimSpace(ref)
	i, err := ResolveDevice(candidates, ref)
	if err != nil {
		return "", err
	}
	if i < 0 {
		return "", &UnknownDeviceError{Msg: unknownAutomationDevice(ref, kind, candidates)}
	}
	return candidates[i].Fingerprint, nil
}

// AutomationDeviceIsUnset 报告这条设备引用是不是「本机 / 没指定」：它不需要设备清单就能解析，
// 所以读不到清单时也不该挡住它。
func AutomationDeviceIsUnset(ref string, kind AutomationDeviceKind) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return true
	}
	if kind == AutomationExecutionDevice {
		switch ref {
		case "local", "本机", "auto":
			return true
		}
	}
	return false
}

// unknownAutomationDevice 是「这个名字对不上任何设备」的那句话。
func unknownAutomationDevice(ref string, kind AutomationDeviceKind, candidates []DeviceRef) string {
	if len(candidates) == 0 {
		return fmt.Sprintf("%s %q: %s", kind.label(), ref, kind.emptyOptions())
	}
	options := make([]string, 0, len(candidates))
	for _, d := range candidates {
		if d.Fingerprint == "" {
			options = append(options, d.Label)
			continue
		}
		options = append(options, fmt.Sprintf("%s (%s)", cmp.Or(strings.TrimSpace(d.Label), "(unnamed)"), d.Fingerprint))
	}
	return fmt.Sprintf("%s %q is not one of %s: %s; use a name or a full fingerprint",
		kind.label(), ref, kind.description(), strings.Join(options, ", "))
}
