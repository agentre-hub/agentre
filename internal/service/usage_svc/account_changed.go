package usage_svc

import "sync"

// AccountUsageChangedEvent 是「账号用量有更新,去重读一次」的 Wails 事件名,不带 payload。
const AccountUsageChangedEvent = "usage.account.changed"

var (
	accountUsageMu   sync.Mutex
	accountUsageEmit func()
)

// SetAccountUsageChangedEmitter 由 App.Startup 绑定(生产是 Wails EventsEmit),停机时传 nil
// 摘掉。没有绑定时通知是空操作。
func SetAccountUsageChangedEmitter(emit func()) {
	accountUsageMu.Lock()
	defer accountUsageMu.Unlock()
	accountUsageEmit = emit
}

// NotifyAccountUsageChanged 让打开着的「整个账号」页面重读账号用量。
func NotifyAccountUsageChanged() {
	accountUsageMu.Lock()
	emit := accountUsageEmit
	accountUsageMu.Unlock()
	if emit != nil {
		emit()
	}
}
