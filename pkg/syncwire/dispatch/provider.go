package dispatch

import (
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Provider 是判断供应商可用性要看的几项。零值就是「不存在」,宿主漏填一家供应商时因此
// 会被拒绝,而不是放行。
type Provider struct {
	// Found 为真表示这家供应商存在且没有删除。已删除的仍可以带上 Name,原因里就显示名称。
	Found bool
	Name  string
	// Enabled 是供应商自己的启用开关。
	Enabled bool
	// Reach 是「谁能连到」,原样放进来(见 Reachable),不要先换算。
	Reach syncwire.LLMProviderReach
}

// Reachable 报告「谁能连到」是否包含这台设备。只有明确的 any 是任何设备,devices 只认列表
// 里的设备(空列表即没有设备);空的或不认识的模式是坏数据,没有一台设备连得到。
func Reachable(reach syncwire.LLMProviderReach, fingerprint string) bool {
	switch reach.Mode {
	case syncwire.ReachAny:
		return true
	case syncwire.ReachDevices:
		return slices.Contains(reach.Devices, fingerprint)
	default:
		return false
	}
}

// CheckProvider 判断一台设备能不能用一家供应商,返回第一条不满足的原因,可用时是零值。
// 派发、server 的租约与桌面端直连附带的租约都用它。依次检查:
//
//  1. 存在:ReasonProviderNotFound;
//  2. 已启用:ReasonProviderDisabled;
//  3. 这台设备连得到(Reachable):ReasonProviderUnreachable。空的或不认识的「谁能连到」
//     模式也是这个原因。
//
// purpose 是 syncwire.LeasePurpose* 之一。测试连接与模型发现(test、discover)跳过第 2 条:
// 停用的供应商要先测通、取到模型才能启用。turn、空值与不认识的用途三条都查。
//
// 原因里的 Provider 是供应商名称,名称未知时是 key。账号、设备类型、设备是否已移除、key
// 是否为空都不在这里,由租约自己检查。
func CheckProvider(key string, p Provider, fingerprint, purpose string) Reason {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = key
	}
	switch {
	case !p.Found:
		return Reason{Code: ReasonProviderNotFound, Provider: name}
	case !p.Enabled && purpose != syncwire.LeasePurposeTest && purpose != syncwire.LeasePurposeDiscover:
		return Reason{Code: ReasonProviderDisabled, Provider: name}
	case !Reachable(p.Reach, fingerprint):
		return Reason{Code: ReasonProviderUnreachable, Provider: name}
	default:
		return Reason{}
	}
}

// CheckProviders 按 keys 的顺序逐家判断(见 CheckProvider),返回第一个原因。providers 以
// key 为键,不在里面的就是不存在。keys 通常是 EngineProfile.ProviderKeys。
func CheckProviders(keys []string, providers map[string]Provider, fingerprint, purpose string) Reason {
	for _, key := range keys {
		if r := CheckProvider(key, providers[key], fingerprint, purpose); r.Code != ReasonNone {
			return r
		}
	}
	return Reason{}
}
