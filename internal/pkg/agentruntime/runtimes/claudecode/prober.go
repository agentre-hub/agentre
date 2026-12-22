package claudecode

import "github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"

// defaultBinary 是 claudecode runtime 默认要求的 CLI 二进制名(发布渠道:
// npm @anthropic-ai/claude-code 或 brew tap)。cli_path 为空时 session 用它。
const defaultBinary = engineruntime.ClaudeCodeBinary
