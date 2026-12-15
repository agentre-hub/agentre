package review_svc

import "time"

// SetToolResultNotifyThrottleForTest 仅用于单测注入 StreamToolResult 节流窗口与时钟。
func SetToolResultNotifyThrottleForTest(interval time.Duration, now func() time.Time) func() {
	toolResultThrottleMu.Lock()
	prevInterval := toolResultNotifyInterval
	prevNow := toolResultNotifyNow
	toolResultNotifyInterval = interval
	toolResultNotifyNow = now
	toolResultThrottleMu.Unlock()
	return func() {
		toolResultThrottleMu.Lock()
		toolResultNotifyInterval = prevInterval
		toolResultNotifyNow = prevNow
		toolResultThrottleMu.Unlock()
	}
}
