package agentruntime

import (
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
)

const compactCommand = "/compact"

// IsCompactCommand 报告一条插话是不是这个后端的「压缩上下文」命令。它只在自己占一轮时
// 才会被执行:混进别人的一轮,模型看到的就只是这几个字。
//
// claudecode 的 CLI 自己认这条命令,允许后面带压缩要求;codex / pi 走各自的压缩调用,
// 不收参数,带参数的一句按普通消息处理。
func IsCompactCommand(backendType, text string) bool {
	text = strings.TrimSpace(text)
	switch engine_profile_entity.BackendType(backendType) {
	case engine_profile_entity.TypeClaudeCode:
		fields := strings.Fields(text)
		return len(fields) > 0 && fields[0] == compactCommand
	case engine_profile_entity.TypeCodex, engine_profile_entity.TypePiAgent:
		return text == compactCommand
	default:
		return false
	}
}
