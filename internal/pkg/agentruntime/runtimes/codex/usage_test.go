package codex

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/codex"
)

// useFakeAppServer 让 runtime 经真的 codex.Client 对着回放 fixture 的假 app-server 跑。
func useFakeAppServer(t *testing.T, fixture string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("假 CLI 是 sh 脚本")
	}
	abs, err := filepath.Abs(fixture)
	require.NoError(t, err)
	binary, err := filepath.Abs("testdata/replay_usage.sh")
	require.NoError(t, err)
	t.Setenv("USAGE_FIXTURE", abs)
	t.Cleanup(SetSessionFactoryForTest(func(agentruntime.RunRequest, map[string]string, string) (cxSessionHandle, error) {
		return &cxClientAdapter{client: codex.New(codex.WithBinary(binary))}, nil
	}))
}

// replayUsage 起 times 次全新的进程各跑一轮(等同重启后重发同一段上报)。
func replayUsage(t *testing.T, times int) []agentruntime.Event {
	t.Helper()
	useFakeAppServer(t, "testdata/usage_threads.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var events []agentruntime.Event
	for range times {
		rt := NewWithPool(agentruntime.NewCLISessionPool(4))
		out, _, err := rt.Run(ctx, agentruntime.RunRequest{
			Backend: &engine_profile_entity.Backend{EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeCodex), EnvJSON: "{}",
			}},
			SessionID: 1, Cwd: t.TempDir(), UserText: "go",
		})
		require.NoError(t, err)
		for ev := range out {
			events = append(events, ev)
		}
		rt.CloseAllSessions(ctx)
	}
	return events
}

func TestUsageContract(t *testing.T) {
	main := func(tokens usage.Tokens) usagetest.Call {
		return usagetest.Call{Model: "gpt-6.2-sol", Tokens: tokens}
	}
	child := func(model string, tokens usage.Tokens) usagetest.Call {
		return usagetest.Call{Model: model, Subagent: true, Tokens: tokens}
	}
	usagetest.Run(t, NewWithPool(nil), usagetest.Case{
		Name:   "主线两次调用与两个子线程(含重发帧与压缩估算帧)",
		Report: replayUsage,
		Want: []usagetest.Call{
			main(usage.Tokens{Input: 23426, Output: 73}),
			main(usage.Tokens{Input: 237, CacheRead: 23296, Output: 5}),
			child("gpt-5.6-sol", usage.Tokens{Input: 6427, CacheRead: 18816, Output: 159}),
			child("gpt-5.6-sol", usage.Tokens{Input: 9413, CacheRead: 25088, Output: 347}),
			child("gpt-6-mini", usage.Tokens{Input: 5000, CacheRead: 4000, CacheWrite5m: 3000, Output: 200}),
		},
	})
}

// 记账用的事件是新增的:原有的上下文占用事件一条不多、一条不少(子线程的不进来)。
func TestRun_UsageReportedLeavesUsageUpdateUntouched(t *testing.T) {
	var prompts []int
	for _, ev := range replayUsage(t, 1) {
		if u, ok := ev.(agentruntime.UsageUpdate); ok {
			prompts = append(prompts, u.TotalInputTokens)
		}
	}
	assert.Equal(t, []int{23426, 23426, 23533}, prompts)
}

type childCallSession struct {
	cxSessionHandle
	signal, exited chan struct{}
	calls          chan []codex.ModelCall
}

func (s *childCallSession) ChildCallSignal() <-chan struct{} { return s.signal }
func (s *childCallSession) Exited() <-chan struct{}          { return s.exited }
func (s *childCallSession) Close(context.Context) error      { return nil }
func (s *childCallSession) TakeChildCalls() []codex.ModelCall {
	select {
	case calls := <-s.calls:
		return calls
	default:
		return nil
	}
}

// 子线程比这一轮活得久:用量经会话级出口交给宿主,不挂到任何界面卡片上。
func TestSubagentActivity_DeliversChildUsageBetweenTurns(t *testing.T) {
	sess := &childCallSession{signal: make(chan struct{}, 1), exited: make(chan struct{}), calls: make(chan []codex.ModelCall, 1)}
	rt := NewWithPool(agentruntime.NewCLISessionPool(4))
	rt.pool.Put(sessionKey(7), sess)

	activity := rt.SubagentActivity(7)
	sess.calls <- []codex.ModelCall{{ID: "c1", Model: "gpt-child", Subagent: true, Tokens: usage.Tokens{Input: 3}}}
	sess.signal <- struct{}{}

	select {
	case act := <-activity:
		assert.Empty(t, act.ToolCallID)
		var events []agentruntime.Event
		for ev := range act.Events {
			events = append(events, ev)
		}
		assert.Equal(t, []agentruntime.Event{agentruntime.UsageReported{Entries: []usage.Entry{{
			DedupeID: "c1", Model: "gpt-child", Subagent: true, Tokens: usage.Tokens{Input: 3},
		}}}}, events)
	case <-time.After(5 * time.Second):
		t.Fatal("没有交出子线程用量")
	}

	close(sess.exited)
	select {
	case _, open := <-activity:
		assert.False(t, open)
	case <-time.After(5 * time.Second):
		t.Fatal("进程退出后出口没有关闭")
	}

	_, open := <-rt.SubagentActivity(99)
	assert.False(t, open, "没有驻留的会话直接关闭")
}

// 导入与重放历史的用量帧没有 Call:不记账。
func TestTranslate_ReplayedTranscriptUsageRecordsNothing(t *testing.T) {
	events, _, _ := translate(codex.Event{Kind: codex.EventUsage, Usage: provider.Usage{PromptTokens: 1, CompletionTokens: 2}})
	require.Len(t, events, 1)
	assert.IsType(t, agentruntime.UsageUpdate{}, events[0])
}
