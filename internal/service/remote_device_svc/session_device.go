package remote_device_svc

import (
	"context"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// SessionDeviceState 是一条会话所在设备此刻的状态（spec 2026-11-30「会话所在设备已移除」）。
type SessionDeviceState struct {
	// ID 是本机存活配对行的行号；0 = 本机没有它的存活行（已移除，或从没配对过）。
	ID int64
	// Name 是这台机器最后的名称：存活行的名字，其次移除记录里的名字。两种记录都没有时留空，
	// 界面改显示指纹前 12 位。
	Name string
	// Online 只对存活行有意义；已移除恒为假。
	Online bool
	// Removed 为真表示这台机器已被移除，判据见 SessionDevice。
	Removed bool
}

// SessionDevice 答「这条会话所在的设备现在是什么状态」。
//
// 「已移除」只认两种事实：
//   - 本机留着的移除记录（用户在这台桌面解除过配对，名字也留在那行上）；
//   - 最近一次**成功**读到的账号设备清单里已经没有它，而它在本机只有账号来源的行，或
//     什么记录都没有。后一种没有名称：移除过的中转行离开账号之后，移除记录会被收编回收
//     （见 tombstonedFingerprints）。
//
// 读失败、还没读过清单（未登录 / 拉取失败 / 还没拉过）、没有任何记录但账号里有它，一律答
// 「不知道」，由调用方保持今天的降级（名字留空、按离线处理）。
//
// 手动 LAN 配对的行不受账号清单影响：它本来就可能不属于任何账号，账号里没有它不说明
// 它被移除了。空指纹是本机，本机永远不是远端设备。
func (s *service) SessionDevice(
	ctx context.Context, fingerprint devicefp.Carrier,
) (*SessionDeviceState, error) {
	fp := devicefp.Carrier(strings.TrimSpace(string(fingerprint)))
	if fp == "" {
		return nil, nil
	}
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UnixMilli()
	for _, row := range rows {
		if row == nil || devicefp.Carrier(strings.TrimSpace(string(row.DaemonFingerprint))) != fp {
			continue
		}
		if s.leftTheAccount(fp, row) {
			return &SessionDeviceState{ID: row.ID, Name: row.Name, Removed: true}, nil
		}
		return &SessionDeviceState{ID: row.ID, Name: row.Name, Online: row.IsOnline(now)}, nil
	}
	// 没有存活行：用户从这台桌面移除过它吗？名字取最近那条移除记录里的（ListRemoved 已按
	// 指纹去重、取 id 最大的那条）。
	removed, err := s.ListRemoved(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range removed {
		if r.Fingerprint == fp {
			return &SessionDeviceState{Name: r.Name, Removed: true}, nil
		}
	}
	if !s.absentFromAccount(fp) {
		return nil, nil
	}
	// 本机不是远端设备；读不出自己的指纹时不下结论。
	self, err := s.DeviceFingerprint()
	if err != nil {
		return nil, err
	}
	if fp == self {
		return nil, nil
	}
	return &SessionDeviceState{Removed: true}, nil
}

// leftTheAccount 报告这一行只靠账号存在、而最近一次成功的账号设备清单里已经没有它。
// 会话视图据此答「已移除」，设备清单据此标 DeviceView.LeftAccount（view.go）：同一条判据。
// 没有指纹的行无从在清单里查，不下结论。
func (s *service) leftTheAccount(
	fp devicefp.Carrier, row *paired_agentred_entity.PairedAgentred,
) bool {
	return fp != "" && (row.IsRelayOnly() || row.IsAccountDirect()) && s.absentFromAccount(fp)
}

// absentFromAccount 报告最近一次成功读到的账号设备清单里没有它；还没成功读过时为假。
func (s *service) absentFromAccount(fp devicefp.Carrier) bool {
	s.accountMu.RLock()
	defer s.accountMu.RUnlock()
	if s.accountDevices == nil {
		return false
	}
	_, present := s.accountDevices[fp]
	return !present
}

// recordAccountDevices 记下最近一次成功读到的账号设备清单（nil 表示还没成功读过）。
// 只在拿到清单之后调用（设备面板经 AdoptListedDevices，派发方案经 RecordAccountDevices）
// —— 拉取失败时走不到这里，上一份清单因此原样留着。空清单也不记：登录着时至少该有
// 本机这一台，收编同样不拿它下结论。
func (s *service) recordAccountDevices(devices []AccountDevice) {
	if len(devices) == 0 {
		return
	}
	set := make(map[devicefp.Carrier]struct{}, len(devices))
	for _, d := range devices {
		if fp := devicefp.Carrier(strings.TrimSpace(string(d.Fingerprint))); fp != "" {
			set[fp] = struct{}{}
		}
	}
	s.accountMu.Lock()
	s.accountDevices = set
	s.accountMu.Unlock()
}

// forgetAccountDevices 忘掉账号设备清单（登出）：账号断了，「账号里没有它」就不再是
// 任何结论的依据。
func (s *service) forgetAccountDevices() {
	s.accountMu.Lock()
	s.accountDevices = nil
	s.accountMu.Unlock()
}
