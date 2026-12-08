package transcript

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Given 记忆版投影过一条带两个调用的消息,When 只追加一块 / 给更早的调用补一条目录记录 /
// 原地改那条记录 / 只改消息级字段,Then 每次只有变了的那一块被重新投影(没变的块原样复用),
// 而依赖那条记录的更早的工具帧照样带上新目录、指纹随之改变;换一条消息则整条重新投影。
//
// 它守的是「快」这一半:等价那一半由 keyed_memo_test.go 对照参照实现守。一个每次都整条
// 重投影的实现能过等价测试,过不了这里;一个只按「哪些块变了」复用、漏掉目录依赖的实现
// 过得了块数断言,过不了目录断言。
func TestFramePublisherProject_ReprojectsOnlyChangedBlocks(t *testing.T) {
	t.Parallel()

	blocks := make([]string, 0, 7)
	blocks = append(blocks,
		`{"type":"tool_use","data":{"id":"t1","name":"Bash"}}`,
		`{"type":"tool_result","data":{"tool_use_id":"t1","content":[{"type":"text","data":{"text":"ok"}}]}}`,
		`{"type":"text","data":{"text":"between"}}`,
		`{"type":"tool_use","data":{"id":"t2","name":"Read"}}`,
		`{"type":"tool_result","data":{"tool_use_id":"t2","content":[]}}`,
	)
	msg := func(id int64) *transcript_entity.Message {
		return &transcript_entity.Message{ID: id, SessionID: 7, Role: "assistant", Seq: 1, Createtime: 5,
			BlocksJSON: "[" + strings.Join(blocks, ",") + "]"}
	}
	publisher := NewFramePublisher()
	project := func(m *transcript_entity.Message) ([]KeyedFrame, int) {
		t.Helper()
		before := publisher.memo.projectedBlocks
		frames, err := publisher.Project("conv", m)
		require.NoError(t, err)
		want, err := ProjectKeyedMessage("conv", m)
		require.NoError(t, err)
		require.Equal(t, want, frames)
		return frames, publisher.memo.projectedBlocks - before
	}

	first, projected := project(msg(1))
	assert.Equal(t, 5, projected, "first projection projects every block")

	blocks = append(blocks, `{"type":"text","data":{"text":"appended"}}`)
	_, projected = project(msg(1))
	assert.Equal(t, 1, projected, "only the appended block is projected")

	blocks = append(blocks, `{"type":"tool_cwd","data":{"tool_call_id":"t1","cwd":"/repo"}}`)
	withCwd, projected := project(msg(1))
	assert.Equal(t, 1, projected, "only the new record block is projected")
	assert.Equal(t, "/repo", withCwd[0].Frame.Event.(agentruntime.ToolCall).Cwd, "the earlier call picks up the record")
	assert.NotEqual(t, first[0].Fingerprint, withCwd[0].Fingerprint)

	blocks[6] = `{"type":"tool_cwd","data":{"tool_call_id":"t1","cwd":"/repo","result_cwd":"/repo/wt"}}`
	mutated, projected := project(msg(1))
	assert.Equal(t, 1, projected, "only the rewritten record block is projected")
	assert.Equal(t, "/repo/wt", mutated[1].Frame.Event.(agentruntime.ToolResult).Cwd, "the earlier result picks up the rewritten record")
	assert.NotEqual(t, withCwd[1].Fingerprint, mutated[1].Fingerprint)
	assert.Equal(t, withCwd[0].Fingerprint, mutated[0].Fingerprint, "the call's own cwd did not change")

	usage := msg(1)
	usage.PromptTokens, usage.ErrorText = 12, "boom"
	_, projected = project(usage)
	assert.Equal(t, 0, projected, "message-level fields never re-project blocks")

	_, projected = project(msg(2))
	assert.Equal(t, len(blocks), projected, "another message starts over")
}
