package chat_svc

import (
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// BeginShutdown 开始退出应用的收尾,由退出流程在结束 agent 之前调用。可重复调用。
//
// 此后聊天服务不再开任何新的一轮:用户消息、其他设备发来的消息、压缩、重新生成、编辑、
// 目标、排队消息的补发、Pi 扣着的 prompt 与本机 CLI 自己开的自主续轮都被拒成
// agentruntime.ErrShuttingDown(进程层同时不再起 agent 进程)。还没送出的排队消息留在原处,
// 不算已送达;因收尾被打断的一轮见 interruptedByShutdown。
func BeginShutdown() { agentruntime.BeginShutdown() }

// interruptedByShutdown 认出「因退出应用而被打断」的一轮:收尾已经开始,这一轮却以错误收场
// (agent 收到 SIGTERM / 被强杀 / 起进程被拒,错误文案是 signal: terminated、exit status 143
// 这类)。这样的一轮不落错误文案、不改会话行、不发终态:行停在 running / waiting,下次启动
// 由既有规则标成出错 —— 与 agentred 停止时的处理同一条规则。
func interruptedByShutdown(stopErr error) bool {
	return stopErr != nil && agentruntime.AdmitTurn() != nil
}
