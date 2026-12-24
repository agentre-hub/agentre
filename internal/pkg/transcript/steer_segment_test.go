package transcript_test

import (
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
)

// Given 攒着一条引擎报告读走的插话，When 后面来了一帧，
// Then 内容才断开这一轮；记账、状态与终态不断，等着结果的调用先等到它的结果。
func TestSplitsBefore(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		ev       agentruntime.Event
		toolOpen bool
		want     bool
	}{
		{"正文", agentruntime.TextDelta{Text: "x"}, false, true},
		{"新的调用", agentruntime.ToolCall{ID: "t"}, false, true},
		{"正文先到，那个调用的结果不走这条流", agentruntime.TextDelta{Text: "x"}, true, true},
		{"正等着的结果", agentruntime.ToolResult{ToolCallID: "t"}, true, false},
		{"另一条报告", agentruntime.SteerConsumed{}, false, false},
		{"用量", agentruntime.UsageUpdate{}, false, false},
		{"状态", agentruntime.RuntimeStatus{}, false, false},
		{"出错收尾", agentruntime.ErrorEvent{}, false, false},
		{"收尾", agentruntime.Done{}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, transcript.SplitsBefore(tc.ev, tc.toolOpen))
		})
	}
}

// Given 攒着的插话一直等不到下一帧，When 判断要不要断开，
// Then 引擎确认读到的断开；带注记的（只在收尾时才有）与工具在途时都不断。
func TestSplitsWhenIdle(t *testing.T) {
	t.Parallel()

	confirmed := agentruntime.ConsumedSteer{Text: "a"}
	noted := agentruntime.ConsumedSteer{Text: "b", Note: agentruntime.SteerNoteUnconfirmed}
	assert.False(t, transcript.SplitsWhenIdle(nil, false))
	assert.True(t, transcript.SplitsWhenIdle([]agentruntime.ConsumedSteer{confirmed}, false))
	assert.False(t, transcript.SplitsWhenIdle([]agentruntime.ConsumedSteer{confirmed}, true))
	assert.False(t, transcript.SplitsWhenIdle([]agentruntime.ConsumedSteer{confirmed, noted}, false))
}

// Given 一条图文插话，When 编进预览帧，
// Then 只说有几张图、不带字节；交来的那一份不被改动。
func TestWithoutImageData(t *testing.T) {
	t.Parallel()

	image := blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("SHOT")}}
	in := []agentruntime.ConsumedSteer{
		{QueuedID: "q1", Text: "看图", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, image}},
		{QueuedID: "q2", Text: "没有图"},
	}
	out := transcript.WithoutImageData(in)
	assert.Equal(t, []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, blocks.ImageBlock{MediaType: "image/png"}}, out[0].Blocks)
	assert.Equal(t, in[1], out[1])
	assert.Equal(t, image, in[0].Blocks[1])
}
