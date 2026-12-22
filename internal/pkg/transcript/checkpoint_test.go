package transcript_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// Given 一轮中途模型被换掉, When 判断要不要 checkpoint,
// Then 立刻落一次:切换之后往往还要跑很久,期间重开会话或对端打开都得看得见这条提示。
func TestShouldCheckpointAfter_ModelFallback(t *testing.T) {
	assert.True(t, transcript.ShouldCheckpointAfter(agentruntime.ModelFallback{To: "claude-opus-4-8"}))
	assert.False(t, transcript.ShouldCheckpointAfter(agentruntime.TextDelta{Text: "x"}))
}
