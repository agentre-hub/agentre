package agentruntime

import "sync/atomic"

// ProcessID 标识一个本机 agent CLI 进程,在宿主这一次运行内唯一。后起的进程身份更大,
// 宿主据此判断「谁更新」:同一会话上新进程可能在旧进程收尾时就起来了,两边的帧会交错到达。
// 0 表示不知道是哪个进程(远端、内置、网关等不报身份的 runner)。
//
// 它只在宿主进程内流转(RunResult / AutonomousTurn / SubagentActivity),不进 wire 事件。
type ProcessID uint64

var lastProcessID atomic.Uint64

// NewProcessID 给一个新起的 agent 进程分配身份。
func NewProcessID() ProcessID { return ProcessID(lastProcessID.Add(1)) }
