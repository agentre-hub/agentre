package remote_device_svc

import (
	"strconv"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func itoa(i int64) string { return strconv.FormatInt(i, 10) }

// toView projects entity → DTO; computes Online via current wall clock and
// folds in the process-local probe results (R18 的 daemon 版本探测)。
//
// 投影只有这一处:Add / List / Get / Refresh 交给前端的都是同一张视图,漏掉哪一条
// 路径,配对设备面板就会在那条路径上把说明抖掉(比如手动 Refresh 一下,还没探到的
// 版本 / 系统说明就没了)。
func (s *service) toView(p *paired_agentred_entity.PairedAgentred) *DeviceView {
	if p == nil {
		return nil
	}
	version, commit := s.DeviceBuild(p.ID)
	return &DeviceView{
		ID:                p.ID,
		Name:              p.Name,
		URL:               p.URL,
		DaemonFingerprint: p.DaemonFingerprint,
		InstanceUUID:      p.InstanceUUID,
		TLSMode:           p.TLSMode,
		TLSCertPEM:        p.TLSCertPEM,
		PairedAt:          p.PairedAt,
		LastSeenAt:        p.LastSeenAt,
		LastError:         p.LastError,
		Online:            p.IsOnline(time.Now().UnixMilli()),
		DaemonVersion:     version,
		DaemonCommit:      commit,
		DaemonOS:          s.deviceOS(p.ID),
		RevokesOnRemove:   hasLANPairing(p),
		LeftAccount:       s.leftTheAccount(devicefp.Carrier(strings.TrimSpace(string(p.DaemonFingerprint))), p),
	}
}
