package codex

import "github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"

// defaultBinary 是 codex runtime 默认要求的 CLI 二进制名(发布渠道:OpenAI Codex
// CLI)。cli_path 为空时 session 用它。
const defaultBinary = engineruntime.CodexBinary
