package engine_profile_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Given 新建时没填名称 Then 默认名是运行时名；未知类型退回类型串本身。
func TestDefaultEngineProfileName(t *testing.T) {
	assert.Equal(t, "Claude Code", DefaultEngineProfileName(string(TypeClaudeCode)))
	assert.Equal(t, "Codex", DefaultEngineProfileName(string(TypeCodex)))
	assert.Equal(t, "Pi Agent", DefaultEngineProfileName(string(TypePiAgent)))
	assert.Equal(t, "mystery", DefaultEngineProfileName("mystery"))
}
