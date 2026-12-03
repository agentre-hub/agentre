package ctlaccount

import (
	"context"
	"fmt"

	"github.com/agentre-hub/agentre/internal/pkg/cagoenvelope"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// GetDeviceFacts 读一台设备上报的情况（运行时、服务型引擎的端点、本机项目路径…），应答是
// 同步契约的 syncwire.DeviceFactsResponse：Reported=false 表示还没上报过；上报过时 Report
// 是它最后一份整份上报，ReportedAt 是 server 收到它的时刻。
func GetDeviceFacts(ctx context.Context, srv Server, deviceID int64) (syncwire.DeviceFactsResponse, error) {
	raw, err := srv.GetRaw(ctx, syncwire.PathDeviceFactsOf(deviceID))
	if err != nil {
		return syncwire.DeviceFactsResponse{}, ServerErr(err)
	}
	var out syncwire.DeviceFactsResponse
	if err := cagoenvelope.Decode(raw, &out); err != nil {
		return syncwire.DeviceFactsResponse{}, fmt.Errorf("decode the device facts: %w", err)
	}
	return out, nil
}
