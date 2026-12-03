package agentruntime_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestIsCompactCommand(t *testing.T) {
	cases := []struct {
		backend engine_profile_entity.BackendType
		text    string
		want    bool
	}{
		{engine_profile_entity.TypeClaudeCode, " /compact\n", true},
		{engine_profile_entity.TypeClaudeCode, "/compact 重点保留接口约定", true},
		{engine_profile_entity.TypeClaudeCode, "/compaction", false},
		{engine_profile_entity.TypeClaudeCode, "请执行 /compact", false},
		{engine_profile_entity.TypeCodex, "/compact", true},
		{engine_profile_entity.TypePiAgent, "/compact", true},
		// codex / pi 的压缩调用不收参数:带参数的一句按普通消息处理。
		{engine_profile_entity.TypeCodex, "/compact 重点保留接口约定", false},
		{engine_profile_entity.TypeHermes, "/compact", false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, agentruntime.IsCompactCommand(string(tc.backend), tc.text), "%s %q", tc.backend, tc.text)
	}
}
