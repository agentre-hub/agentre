package pluginrpc

import "time"

// SetCallLinger 缩短最后一次调用结束后保留连接的时间。
func (d *DeviceClient) SetCallLinger(linger time.Duration) { d.calls.linger = linger }
