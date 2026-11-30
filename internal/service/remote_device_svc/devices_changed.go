package remote_device_svc

import "sync"

// DevicesChangedEvent 是「设备清单可能变了，去重读一次」的 Wails 事件名，不带 payload。
const DevicesChangedEvent = "remote.devices.changed"

var (
	devicesChangedMu   sync.Mutex
	devicesChangedEmit func()
)

// SetDevicesChangedEmitter 由 App.Startup 绑定（生产是 Wails EventsEmit），停机时传 nil
// 摘掉。没有绑定时通知是空操作。
func SetDevicesChangedEmitter(emit func()) {
	devicesChangedMu.Lock()
	defer devicesChangedMu.Unlock()
	devicesChangedEmit = emit
}

// NotifyDevicesChanged 让已打开的设备页重读设备清单。它只刷新界面，不是设备上下线：
// 上下线事件还会触发会话补齐等动作。
func NotifyDevicesChanged() {
	devicesChangedMu.Lock()
	emit := devicesChangedEmit
	devicesChangedMu.Unlock()
	if emit != nil {
		emit()
	}
}
