package claudecode

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

const realUsageFixture = "../../../../../pkg/claudecode/testdata/stream_usage_real.jsonl"

// replayRealTurn 让一个真的 claudecode.Session 收到 times 轮实录输出,交回 runtime 产出的事件。
func replayRealTurn(t *testing.T, times int) []agentruntime.Event {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("假 CLI 是 sh 脚本")
	}
	fixture, err := filepath.Abs(realUsageFixture)
	require.NoError(t, err)
	binary, err := filepath.Abs("testdata/replay_usage.sh")
	require.NoError(t, err)
	t.Setenv("USAGE_FIXTURE", fixture)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess, err := claudecode.New(claudecode.WithBinary(binary)).OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	var events []agentruntime.Event
	for range times {
		ch, err := sess.Turn(ctx, "go")
		require.NoError(t, err)
		out := make(chan agentruntime.Event)
		go func() {
			defer close(out)
			drainStream(&ccChanStream{ch: ch, sidFn: sess.SessionID}, out, &agentruntime.RunResult{}, nil)
		}()
		for ev := range out {
			events = append(events, ev)
		}
	}
	return events
}

// realTurnCalls 从实录里独立数出每次调用该记多少:每个 message id 以 message_delta 为准,
// 没有 message_delta 的(被插话截断)以 message_start 为准。实录里的缓存写入全是 1 小时档。
func realTurnCalls(t *testing.T) []usagetest.Call {
	t.Helper()
	raw, err := os.ReadFile(realUsageFixture)
	require.NoError(t, err)
	type counts struct {
		In    int64 `json:"input_tokens"`
		Out   int64 `json:"output_tokens"`
		Read  int64 `json:"cache_read_input_tokens"`
		Write int64 `json:"cache_creation_input_tokens"`
	}
	var calls []usagetest.Call
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var f struct {
			Event struct {
				Type    string `json:"type"`
				Message struct {
					Usage counts `json:"usage"`
				} `json:"message"`
				Usage counts `json:"usage"`
			} `json:"event"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &f))
		var c counts
		switch f.Event.Type {
		case "message_start":
			calls = append(calls, usagetest.Call{Model: "claude-opus-5-6"})
			c = f.Event.Message.Usage
		case "message_delta":
			c = f.Event.Usage
		default:
			continue
		}
		calls[len(calls)-1].Tokens = usage.Tokens{Input: c.In, Output: c.Out, CacheRead: c.Read, CacheWrite1h: c.Write}
	}
	return calls
}

func TestUsageContract(t *testing.T) {
	want := realTurnCalls(t)
	require.Len(t, want, 13)
	const haiku = "claude-haiku-5-5"
	main := func(in, out, read, write1h int64) usagetest.Call {
		return usagetest.Call{Model: haiku, Tokens: usage.Tokens{Input: in, Output: out, CacheRead: read, CacheWrite1h: write1h}}
	}
	sub := func(tk usage.Tokens) usagetest.Call { return usagetest.Call{Model: haiku, Subagent: true, Tokens: tk} }
	usagetest.Run(t, New(),
		usagetest.Case{Name: "实录的一轮(CLI 2.1.355,含一次被截断的调用)", Want: want,
			Report: func(t *testing.T, times int) []agentruntime.Event { return settled(t, replayRealTurn(t, times)) }},
		usagetest.Case{
			// 子代理的消息只推来一条、输出是占位的 16;真实的两次请求从累计值里结算出来。
			Name:   "实录:第二轮派一个子代理",
			Report: replayTurns("usage_subagent_real.jsonl", "1 1"),
			Want: []usagetest.Call{
				main(2, 181, 12250, 14436), main(2, 162, 26686, 279), main(2, 3, 26965, 571),
				sub(usage.Tokens{Input: 4, Output: 818, CacheRead: 18331, CacheWrite5m: 19637}),
			},
		},
		usagetest.Case{
			// 子代理跨过两次收尾,完成后 CLI 自主续了一轮:第一次收尾记下它已经花的,续轮收尾补上
			// 余下的;中间那一轮没有新增,不多记。
			Name:   "实录:子代理在后台跑过两次收尾",
			Report: replayTurns("usage_background_real.jsonl", "1 2 1"),
			Want: []usagetest.Call{
				main(2, 310, 15100, 11649), main(2, 4, 26749, 707), main(2, 4, 27456, 38), main(4, 195, 27494, 643), main(2, 4, 28137, 231),
				sub(usage.Tokens{Input: 2, Output: 91, CacheWrite5m: 16713}),
				sub(usage.Tokens{Input: 2, Output: 164, CacheRead: 16713, CacheWrite5m: 1320}),
			},
		},
		usagetest.Case{
			// 逐次调用只报到占位输出 3;累计值里有真实的 3246。没有子代理,差的那些是主线的。
			Name:   "实录:主线生成到一半被打断",
			Report: replayTurns("usage_interrupted_real.jsonl", "1 1"),
			Want:   []usagetest.Call{main(2, 3, 15100, 11592), main(0, 3243, 0, 0), main(2, 69, 26692, 3401)},
		},
	)
}

// replayTurns 让一个真的 claudecode.Session 放完 fixture 里的几轮,turns 见
// testdata/replay_usage_turns.sh;交回 runtime 产出的事件,累计读数已照记账入口的次序结算。
func replayTurns(fixture, turns string) func(t *testing.T, times int) []agentruntime.Event {
	return func(t *testing.T, times int) []agentruntime.Event {
		t.Helper()
		if runtime.GOOS == "windows" {
			t.Skip("假 CLI 是 sh 脚本")
		}
		path, err := filepath.Abs("../../../../../pkg/claudecode/testdata/" + fixture)
		require.NoError(t, err)
		binary, err := filepath.Abs("testdata/replay_usage_turns.sh")
		require.NoError(t, err)
		t.Setenv("USAGE_FIXTURE", path)
		t.Setenv("USAGE_TURNS", turns)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		sess, err := claudecode.New(claudecode.WithBinary(binary)).OpenSession(ctx)
		require.NoError(t, err)

		var mu sync.Mutex
		var events []agentruntime.Event
		drain := func(ch <-chan claudecode.Event) {
			out := make(chan agentruntime.Event)
			go func() {
				defer close(out)
				drainStream(&ccChanStream{ch: ch, sidFn: sess.SessionID}, out, &agentruntime.RunResult{}, nil)
			}()
			for ev := range out {
				mu.Lock()
				events = append(events, ev)
				mu.Unlock()
			}
		}
		var background sync.WaitGroup
		background.Go(func() {
			for at := range sess.AutonomousTurns() {
				drain(at.Events)
			}
		})
		background.Go(func() {
			for sa := range sess.SubagentActivity() {
				drain(sa.Events)
			}
		})
		for range times * len(strings.Fields(turns)) {
			ch, err := sess.Turn(ctx, "go")
			require.NoError(t, err)
			drain(ch)
		}
		require.NoError(t, sess.Close(context.Background()))
		background.Wait()
		return settled(t, events)
	}
}

// settled 照 usage_svc 的规则记账:同一个去重标识只记一次,累计读数先带入它的主线调用再结算。
func settled(t *testing.T, events []agentruntime.Event) []agentruntime.Event {
	t.Helper()
	var calls, readings, booked []usage.Entry
	for _, ev := range events {
		report, ok := ev.(agentruntime.UsageReported)
		if !ok {
			continue
		}
		for _, e := range report.Entries {
			if e.Reading != nil {
				readings = append(readings, e)
			} else {
				calls = append(calls, e)
			}
		}
	}
	seen := map[string]bool{}
	add := func(entries []usage.Entry) {
		for _, e := range entries {
			if !seen[e.DedupeID] {
				seen[e.DedupeID] = true
				booked = append(booked, e)
			}
		}
	}
	// 几路流各自消费,到达先后不定;按进程内的次序结算。
	slices.SortStableFunc(readings, func(a, b usage.Entry) int { return a.Reading.Seq - b.Reading.Seq })
	store := usage.NewMemoryBaselines()
	for _, r := range readings {
		add(r.Reading.Main)
		main := map[string]usage.Tokens{}
		for _, e := range booked {
			if !e.Subagent {
				main[e.Model] = main[e.Model].Plus(e.Tokens)
			}
		}
		require.NotEmpty(t, r.DedupeID)
		got, err := usage.Settle(context.Background(), store, "conv", r.DedupeID, *r.Reading, main)
		require.NoError(t, err)
		add(got)
	}
	add(calls)
	return []agentruntime.Event{agentruntime.UsageReported{Entries: booked}}
}

// 收尾帧的累计值翻成读数,口径与逐次调用相同;它不带任何界面事件。
func TestTranslate_UsageTotalsBecomeAReading(t *testing.T) {
	before := claudecode.TokenCounts{InputTokens: 1}
	events, _, _ := translate(claudecode.Event{Kind: claudecode.EventUsageTotals, UsageTotals: &claudecode.UsageTotals{
		ID: "r1", Process: "p", Seq: 3, Fresh: true, Forked: true, Subagents: true, RequestedModel: "opus", SwitchedFrom: []string{"fable"},
		Models: []claudecode.ModelTotals{
			{Model: "opus[1m]", Total: claudecode.TokenCounts{InputTokens: 9, OutputTokens: 8, CacheReadTokens: 7, CacheCreationTokens: 6, CacheCreation1h: 4}, Before: &before},
			{Model: "haiku"},
		},
		Calls: []claudecode.ModelCall{{ID: "m1", Model: "opus", InputTokens: 5}},
	}})
	assert.Equal(t, []agentruntime.Event{agentruntime.UsageReported{Entries: []usage.Entry{{DedupeID: "r1", Reading: &usage.Reading{
		Process: "p", Seq: 3, FromZero: true, Forked: true, Subagents: true, MainModel: "opus", SwitchedFrom: []string{"fable"},
		Models: []usage.ModelTotal{
			{Model: "opus[1m]", Total: usage.Tokens{Input: 9, Output: 8, CacheRead: 7, CacheWrite5m: 2, CacheWrite1h: 4}, Before: &usage.Tokens{Input: 1}},
			{Model: "haiku"},
		},
		Main: []usage.Entry{{DedupeID: "m1", Model: "opus", Tokens: usage.Tokens{Input: 5}}},
	}}}}}, events)

	events, _, _ = translate(claudecode.Event{Kind: claudecode.EventUsageTotals, UsageTotals: &claudecode.UsageTotals{Process: "p", Fresh: true}})
	require.Len(t, events, 1)
	assert.Equal(t, "p/0", events[0].(agentruntime.UsageReported).Entries[0].DedupeID, "没有收尾帧的 uuid 时也要有标识")
}

// 记账用的事件是新增的:原有的上下文占用事件一条不多、一条不少、数字不变。
func TestTranslate_UsageReportedLeavesUsageUpdateUntouched(t *testing.T) {
	var updates, reports int
	for _, ev := range replayRealTurn(t, 1) {
		switch ev := ev.(type) {
		case agentruntime.UsageUpdate:
			updates++
		case agentruntime.UsageReported:
			if ev.Entries[0].Reading == nil {
				reports++
			}
		}
	}
	assert.Equal(t, 12, updates, "每条 message_delta 一条;被截断的那次没有")
	assert.Equal(t, 13, reports)
}

func TestTranslate_ModelCallWithoutCacheTiersCountsAsFiveMinutes(t *testing.T) {
	events, _, _ := translate(claudecode.Event{Kind: claudecode.EventModelCall, ModelCall: &claudecode.ModelCall{
		ID: "m1", Model: "glm-5.4", InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheCreationTokens: 4,
	}})
	assert.Equal(t, []agentruntime.Event{agentruntime.UsageReported{Entries: []usage.Entry{{
		DedupeID: "m1", Model: "glm-5.4",
		Tokens: usage.Tokens{Input: 1, Output: 2, CacheRead: 3, CacheWrite5m: 4},
	}}}}, events)
}

// 退出时要去会话日志里补用量:CLI 换了配置目录,日志也跟着换。
func TestSessionLogRoot_GivenTheCliUsesItsOwnConfigDir_ThenItsLogsAreLookedUpThere(t *testing.T) {
	t.Setenv("AGENTRE_CLAUDE_PROJECTS_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", "/home/dev")
	assert.Equal(t, "/home/dev/.claude/projects", sessionLogRoot(nil))
	assert.Equal(t, "/work/cc/projects", sessionLogRoot(map[string]string{"CLAUDE_CONFIG_DIR": "/work/cc"}))
	t.Setenv("AGENTRE_CLAUDE_PROJECTS_DIR", "/logs")
	assert.Equal(t, "/logs", sessionLogRoot(map[string]string{"CLAUDE_CONFIG_DIR": "/work/cc"}))
}
