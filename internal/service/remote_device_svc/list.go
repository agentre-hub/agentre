package remote_device_svc

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func (s *service) List(ctx context.Context) ([]*DeviceView, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*DeviceView, 0, len(rows))
	for _, r := range rows {
		out = append(out, s.toView(r))
	}
	return out, nil
}

// ByDaemonFingerprint 按 daemon 指纹取当前账号下已配对的那台设备；没有配对、或者
// 服务还没被 bootstrap 注入时返回 nil。引擎配置页与对话落地都在问同一个问题
// （「这条记录上的机器是哪台？」），所以只留一份实现。
func ByDaemonFingerprint(ctx context.Context, fingerprint devicefp.Carrier) (*DeviceView, error) {
	if fingerprint == "" || Default() == nil {
		return nil, nil
	}
	rows, err := Default().List(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row != nil && row.DaemonFingerprint == fingerprint {
			return row, nil
		}
	}
	return nil, nil
}
