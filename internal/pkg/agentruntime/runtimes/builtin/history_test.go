package builtin

import (
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/shellloc"
)

// 落库的 bash 调用入参带着 shellloc.WorktreeAddKey(认领用的标记,模型从没发过它)。
// 历史喂回模型时要去掉它,别的入参与块原样保留,落库的块也不被改。
func TestHistoryMessages_DropsTheWorktreeAddMarkerFromReplayedToolInput(t *testing.T) {
	stored := &blocks.ToolUseBlock{ID: "a", Name: "bash", Input: map[string]any{
		"command": "git worktree add ../wt", shellloc.WorktreeAddKey: "/w/wt",
	}}
	plain := blocks.ToolUseBlock{ID: "b", Name: "read", Input: map[string]any{"path": "x.go"}}
	text := blocks.TextBlock{Text: "hi"}

	got := historyMessages([]agentruntime.HistoryMessage{
		{Role: "assistant", Blocks: []blocks.ContentBlock{text, stored, plain}},
	})

	require.Len(t, got, 1)
	require.Len(t, got[0].Content, 3)
	assert.Equal(t, text, got[0].Content[0])
	replayed, ok := got[0].Content[1].(*blocks.ToolUseBlock)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"command": "git worktree add ../wt"}, replayed.Input)
	assert.Equal(t, plain, got[0].Content[2])
	assert.Contains(t, stored.Input, shellloc.WorktreeAddKey, "the persisted block is not mutated")
}

// 落库时一轮是一条助手消息,调用与结果交错排在里面。喂回模型时每个结果都要紧跟在发起它的
// 那条助手消息之后、各占一条 tool 消息:合在一条里,OpenAI 类上游会判前面的调用没有结果而拒绝。
func TestHistoryMessages_GivenATurnWithSeveralToolCalls_ThenEveryCallIsFollowedByItsResult(t *testing.T) {
	use := func(id string) blocks.ContentBlock {
		return blocks.ToolUseBlock{ID: id, Name: "bash", Input: map[string]any{"command": id}, State: blocks.ToolUseReady}
	}
	result := func(id string) blocks.ContentBlock {
		return blocks.ToolResultBlock{ToolUseID: id, Content: []blocks.ContentBlock{blocks.TextBlock{Text: "out-" + id}}}
	}
	text := func(s string) blocks.ContentBlock { return blocks.TextBlock{Text: s} }
	type msg struct {
		role    string
		content []blocks.ContentBlock
	}
	for name, tc := range map[string]struct {
		stored []blocks.ContentBlock
		want   []msg
	}{
		"先后两次": {
			[]blocks.ContentBlock{text("go"), use("a"), result("a"), use("b"), result("b"), text("done")},
			[]msg{
				{"assistant", []blocks.ContentBlock{text("go"), use("a")}},
				{"tool", []blocks.ContentBlock{result("a")}},
				{"assistant", []blocks.ContentBlock{use("b")}},
				{"tool", []blocks.ContentBlock{result("b")}},
				{"assistant", []blocks.ContentBlock{text("done")}},
			},
		},
		"并行两次": {
			[]blocks.ContentBlock{use("a"), use("b"), result("b"), result("a"), text("done")},
			[]msg{
				{"assistant", []blocks.ContentBlock{use("a"), use("b")}},
				{"tool", []blocks.ContentBlock{result("a")}},
				{"tool", []blocks.ContentBlock{result("b")}},
				{"assistant", []blocks.ContentBlock{text("done")}},
			},
		},
		"没有工具": {
			[]blocks.ContentBlock{text("hi")},
			[]msg{{"assistant", []blocks.ContentBlock{text("hi")}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			messages := historyMessages([]agentruntime.HistoryMessage{
				{Role: "user", Blocks: []blocks.ContentBlock{text("q")}}, {Role: "assistant", Blocks: tc.stored},
			})
			got := make([]msg, 0, len(messages))
			for _, m := range messages {
				got = append(got, msg{string(m.Role), m.Content})
			}
			assert.Equal(t, append([]msg{{"user", []blocks.ContentBlock{text("q")}}}, tc.want...), got)
		})
	}
}
