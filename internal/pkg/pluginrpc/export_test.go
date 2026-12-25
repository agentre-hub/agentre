package pluginrpc

import (
	"context"
	"time"
)

// SetCallLinger 缩短最后一次调用结束后保留连接的时间。
func (d *DeviceClient) SetCallLinger(linger time.Duration) { d.calls.linger = linger }

// SetCallProbe 缩短等结果期间探活的间隔。
func (d *DeviceClient) SetCallProbe(every time.Duration) { d.calls.probe = every }

// BorrowCallConn 占用发往这台设备的调用连接，返回归还它的办法。
func (d *DeviceClient) BorrowCallConn(ctx context.Context, fingerprint string) (func(), error) {
	client, err := d.acquireCallClient(ctx, fingerprint)
	if err != nil {
		return nil, err
	}
	return func() { d.releaseCallClient(fingerprint, client) }, nil
}
