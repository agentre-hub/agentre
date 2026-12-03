package dispatch_svc

import (
	"context"
	"strings"
	"sync"

	"github.com/cago-frame/cago/pkg/i18n"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 本文件是「会话在哪台设备、哪个目录、钉没钉住」唯一的规则：会话文件与命令作用域、Git 状态、
// 审批与提问的投递、会话头、agrctl 都从这里读，不各写一份。

// RecordedPlace 是会话行上已经记着的那一半。它不派发、不查库，给列表、轮询这类每行都要答的
// 地方用。零值是「还没定」，不是本机：设备只能经 Device 取，先看第二个返回值。
type RecordedPlace struct {
	pinned, decided bool
	device          devicefp.Carrier
}

// Pinned 报告会话是否已经钉住。没钉住的会话也可能已经定了设备（导入的会话）。
func (p RecordedPlace) Pinned() bool { return p.pinned }

// Device 会话在哪台设备上：decided=false 是还没定（第一轮派发时才定）；decided=true 时空指纹
// 是本机。
func (p RecordedPlace) Device() (device devicefp.Carrier, decided bool) { return p.device, p.decided }

// ReadRecordedPlace 读会话行上记着的位置：
//   - 记着设备指纹：那台设备（本机自己的指纹就是本机），包括从别的设备导入、还没钉住的会话；
//   - 没记设备，但已经钉住，或记着只存在于一台机器上的东西（provider 会话、自己的工作目录 ——
//     第一轮之前只有导入会写它们，而且没记设备时都是本机的）：本机；
//   - 都没有：还没定。
//
// self 取本机指纹，只在行上记着设备时才问；读它要进一次系统钥匙串，读一批行时共用一个
// SelfOnce()。
func ReadRecordedPlace(sess *chat_entity.Session, self func() devicefp.Carrier) RecordedPlace {
	if sess == nil {
		return RecordedPlace{}
	}
	p := RecordedPlace{pinned: sess.Pinned()}
	switch {
	case sess.ExecDeviceFingerprint != "":
		p.decided = true
		if sess.ExecDeviceFingerprint != self() {
			p.device = sess.ExecDeviceFingerprint
		}
	case p.pinned || sess.ProviderSessionID != "" || sess.Cwd != "":
		p.decided = true
	}
	return p
}

// SelfOnce 交回最多只读一次的本机指纹；读不出时为空 —— 那时记着的设备一律不是本机，不会回落
// 本机。
func SelfOnce() func() devicefp.Carrier {
	return sync.OnceValue(func() devicefp.Carrier {
		devices := remote_device_svc.Default()
		if devices == nil {
			return ""
		}
		fp, err := devices.DeviceFingerprint()
		if err != nil {
			return ""
		}
		return fp
	})
}

// SessionPlace 会话此刻在哪。它总是定下来的；定不下来时交回错误，不交回一个零值。
type SessionPlace struct {
	// Pinned 会话已经钉住。没钉住时 Device 是它的第一轮会去的那台。
	Pinned bool
	// Device 空 = 本机。
	Device devicefp.Carrier
	// Plan 现算的派发方案；设备是会话行上记着的时为 nil。
	Plan *Plan
}

// SessionPlaces 是规则本体，只取它需要的三样来源。
type SessionPlaces struct {
	// Self 本机指纹；读不出时为空。
	Self func() devicefp.Carrier
	// Plan 给还没定设备的会话派发；只算不写。
	Plan     func(ctx context.Context, req *PlanRequest) (*Plan, error)
	Projects Projects
}

// SessionPlace 先认会话行上记着的；还没定时按派发规则现算第一轮会去的那台，没有设备能跑报
// DispatchNoEligibleDevice，不回落本机。只读：不写库，也不为此联系别的设备。
func (p SessionPlaces) SessionPlace(ctx context.Context, sess *chat_entity.Session) (*SessionPlace, error) {
	if sess == nil {
		return nil, i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	recorded := ReadRecordedPlace(sess, p.Self)
	if device, decided := recorded.Device(); decided {
		return &SessionPlace{Pinned: recorded.Pinned(), Device: device}, nil
	}
	plan, err := p.Plan(ctx, &PlanRequest{AgentID: sess.AgentID, ProjectID: sess.ProjectID})
	if err != nil {
		return nil, err
	}
	if !plan.Found {
		return nil, i18n.NewError(ctx, code.DispatchNoEligibleDevice)
	}
	return &SessionPlace{Device: p.normalize(plan.Chosen), Plan: plan}, nil
}

// SessionCwd 会话在 device（空 = 本机）上的工作目录：
//   - 会话自己记着目录（导入的会话）时先认它；
//   - 本机走项目路径 / Agent 默认目录；
//   - 别的设备上，自由会话交空串由那台设备兜底，项目会话取项目在那台设备上的路径（有效且
//     非空的记录），没有报 ProjectLocationMissing。
func (p SessionPlaces) SessionCwd(ctx context.Context, sess *chat_entity.Session, device devicefp.Carrier) (string, error) {
	if sess == nil {
		return "", i18n.NewError(ctx, code.ChatSessionNotFound)
	}
	if sess.Cwd != "" {
		return sess.Cwd, nil
	}
	if p.normalize(device) == "" {
		return p.Projects.SelfCwd(ctx, sess)
	}
	if sess.ProjectID == 0 {
		return "", nil
	}
	locs, err := p.Projects.Locations(ctx, sess.ProjectID)
	if err != nil {
		return "", operationFailed(ctx, err, zap.Int64("projectId", sess.ProjectID))
	}
	for _, l := range locs {
		if l != nil && l.IsActive() && l.DeviceFingerprint == device && strings.TrimSpace(l.Path) != "" {
			return l.Path, nil
		}
	}
	return "", i18n.NewError(ctx, code.ProjectLocationMissing)
}

// normalize 把本机自己的指纹收成空（本机）。
func (p SessionPlaces) normalize(device devicefp.Carrier) devicefp.Carrier {
	if device == "" || device == p.Self() {
		return ""
	}
	return device
}

func (s *dispatchSvc) places() SessionPlaces {
	return SessionPlaces{Self: sync.OnceValue(s.self), Plan: s.Plan, Projects: s.Projects}
}

func (s *dispatchSvc) SessionPlace(ctx context.Context, sess *chat_entity.Session) (*SessionPlace, error) {
	return s.places().SessionPlace(ctx, sess)
}

func (s *dispatchSvc) SessionCwd(ctx context.Context, sess *chat_entity.Session, device devicefp.Carrier) (string, error) {
	return s.places().SessionCwd(ctx, sess, device)
}
