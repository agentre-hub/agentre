package ctlaccount

import (
	"errors"
	"slices"

	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
)

// DeviceRef 是 --device 的一台候选设备：身份，加上能选中它的名字。规则本身住在
// pkg/wire/ctldoc——桌面端执行者、server 端执行者与 agrctl 用的是同一条，名字对上多台时说的话
// 也只有那一份；这里只是别名，交给下面这个薄封装换成 agrctl 的用法错误。
type DeviceRef = ctldoc.DeviceRef

// ResolveDevice 把 --device（或设备参数）对到一台设备，交回它在 candidates 里的下标（没有匹配
// 是 -1）。名字对上多台是用法错误（退出码 2），消息里列出每一台。
func ResolveDevice(candidates []DeviceRef, ref string) (int, error) {
	i, err := ctldoc.ResolveDevice(candidates, ref)
	var ambiguous *ctldoc.AmbiguousDeviceError
	if errors.As(err, &ambiguous) {
		return -1, Usagef("%s", ambiguous.Msg)
	}
	return i, err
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
