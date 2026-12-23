package piagent

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	pkgpi "github.com/agentre-hub/agentre/pkg/piagent"
)

// replayUsage 让一个真的 pkgpi.Client 收到 times 轮同样的输出,交回 runtime 产出的事件。
func replayUsage(t *testing.T, times int) []agentruntime.Event {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("假 CLI 是 sh 脚本")
	}
	fixture, err := filepath.Abs("testdata/usage_subagents.jsonl")
	require.NoError(t, err)
	binary, err := filepath.Abs("testdata/replay_usage.sh")
	require.NoError(t, err)
	t.Setenv("USAGE_FIXTURE", fixture)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var events []agentruntime.Event
	for range times {
		s, err := pkgpi.New(pkgpi.WithBinary(binary), pkgpi.WithProgressTools(piProgressTool)).Stream(ctx, "go")
		require.NoError(t, err)
		out := make(chan agentruntime.Event)
		go func() {
			defer close(out)
			drainStream(ctx, agentruntime.RunRequest{}, nil, s, out, &agentruntime.RunResult{}, nil)
		}()
		for ev := range out {
			events = append(events, ev)
		}
		require.NoError(t, s.Close(ctx))
	}
	return events
}

func TestUsageContract(t *testing.T) {
	sub := func(model string, tokens usage.Tokens) usagetest.Call {
		return usagetest.Call{Model: model, Subagent: true, Tokens: tokens}
	}
	usagetest.Run(t, &Runtime{}, usagetest.Case{
		Name:   "主线两次调用、并行与嵌套子代理、无 responseId 的单个子代理(含重复的进度帧)",
		Report: replayUsage,
		Want: []usagetest.Call{
			{Model: "claude-opus-5-6", Tokens: usage.Tokens{Input: 12, Output: 300, CacheRead: 8000, CacheWrite5m: 1500, CacheWrite1h: 500}},
			{Model: "claude-opus-5-6", Tokens: usage.Tokens{Input: 3, Output: 80, CacheRead: 10000, CacheWrite5m: 40}},
			{Model: "claude-opus-5-6", Tokens: usage.Tokens{CacheRead: 9000}},
			sub("gemini-4-neon", usage.Tokens{Input: 22712, Output: 600}),
			sub("gemini-4-neon", usage.Tokens{Input: 5, Output: 70, CacheRead: 22712, CacheWrite1h: 900}),
			sub("deepseek-v4-flash", usage.Tokens{Input: 12930, Output: 94}),
			sub("glm-5.4", usage.Tokens{Input: 5719, Output: 21, CacheRead: 128}),
			sub("glm-5.4", usage.Tokens{Input: 5726, Output: 31, CacheRead: 128}),
		},
	})
}

// 进度帧反复带着同样的消息:一轮里每次调用只上报一次。记账用的事件也不改变原有的
// 上下文占用事件。
func TestDrainStream_ReportsEachCallOncePerTurn(t *testing.T) {
	var entries, updates int
	for _, ev := range replayUsage(t, 1) {
		switch e := ev.(type) {
		case agentruntime.UsageReported:
			entries += len(e.Entries)
		case agentruntime.UsageUpdate:
			updates++
		}
	}
	assert.Equal(t, 8, entries)
	assert.Equal(t, 2, updates)
}

// 导入与重放历史走 translate(),那里的用量帧没有调用标识:不记账。
func TestTranslate_ReplayedTranscriptUsageRecordsNothing(t *testing.T) {
	events, _, _ := translate(pkgpi.Event{Kind: pkgpi.EventUsage, Usage: (&diskUsage{Input: 1, Output: 2}).toProviderUsage()})
	require.Len(t, events, 1)
	assert.IsType(t, agentruntime.UsageUpdate{}, events[0])
}

// 子代理可以指定不是 Agentre 注册的供应商,那几次请求不经过本机代理,只有 Pi 报得出。
func TestSubagentUsage_GivenAProviderAgentreDidNotRegister_ThenItIsMarkedDirect(t *testing.T) {
	message := func(id, provider string) string {
		return `{"role":"assistant","provider":"` + provider + `","model":"m","responseId":"` + id + `","usage":{"input":1}}`
	}
	entries := subagentUsage(pkgpi.Event{Kind: pkgpi.EventPostToolUse, Tool: pkgpi.ToolEvent{
		ID: "t", Name: "subagent",
		Details: []byte(`{"messages":[` + message("a", "agentre-relay") + `,` + message("b", "deepseek") + `,` + message("c", "") + `]}`),
	}}, map[string]bool{})
	require.Len(t, entries, 3)
	assert.Equal(t, []usage.Source{usage.SourceBackend, usage.SourceDirect, usage.SourceBackend},
		[]usage.Source{entries[0].Source, entries[1].Source, entries[2].Source})
}
