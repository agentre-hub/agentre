package automation_entity

// 运行状态（spec「一次运行」与跨端词表；上报 server 的原样字符串）。
const (
	RunStatusQueued         = "queued"          // 排队中
	RunStatusRunning        = "running"         // 运行中
	RunStatusWaiting        = "waiting"         // 等你处理
	RunStatusCompleted      = "completed"       // 完成
	RunStatusFailed         = "failed"          // 出错
	RunStatusStopped        = "stopped"         // 已停止
	RunStatusSkipped        = "skipped"         // 已跳过
	RunStatusNoItems        = "no_items"        // 无新条目
	RunStatusScriptFailed   = "script_failed"   // 脚本失败
	RunStatusDispatchFailed = "dispatch_failed" // 派发失败
	RunStatusExpired        = "expired"         // 已过期
)

// 触发来源（spec「一次运行」与跨端词表）。
const (
	TriggerSchedule = "schedule" // 定时
	TriggerManual   = "manual"   // 手动（执行设备本机）
	TriggerRemote   = "remote"   // 远程（网页端 / 非执行设备 / agrctl 账号模式）
	TriggerWebhook  = "webhook"  // Webhook 收件箱
)

// IsTerminalRunStatus 报告运行状态是否已经收尾。
func IsTerminalRunStatus(status string) bool {
	switch status {
	case RunStatusCompleted, RunStatusFailed, RunStatusStopped, RunStatusSkipped,
		RunStatusNoItems, RunStatusScriptFailed, RunStatusDispatchFailed, RunStatusExpired:
		return true
	default:
		return false
	}
}

// IsActiveRunStatus 报告运行状态是否还在进行（排队中 / 运行中 / 等你处理）；这三种
// 状态下上一次运行的会话没有收尾，新的定时触发要跳过、其他来源要排队合并。
func IsActiveRunStatus(status string) bool {
	switch status {
	case RunStatusQueued, RunStatusRunning, RunStatusWaiting:
		return true
	default:
		return false
	}
}

// IsKnownTriggerSource 报告触发来源是否属于词表（空串不算）。
func IsKnownTriggerSource(source string) bool {
	switch source {
	case TriggerSchedule, TriggerManual, TriggerRemote, TriggerWebhook:
		return true
	default:
		return false
	}
}
