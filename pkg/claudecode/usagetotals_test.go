package claudecode

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readTotals 让一个 Session 跑完给定的输出流,每条 result 收尾一轮,交回全部累计读数。
func readTotals(t *testing.T, s *Session, lines []string) []UsageTotals {
	t.Helper()
	var out []UsageTotals
	for _, line := range lines {
		f, err := decodeRawFrame([]byte(line))
		require.NoError(t, err)
		events, done := s.parseFrame([]byte(line), f)
		for _, ev := range events {
			if ev.Kind == EventUsageTotals {
				require.NotNil(t, ev.UsageTotals)
				out = append(out, *ev.UsageTotals)
			}
		}
		s.usage.delivered(events, done)
	}
	return out
}

func usageResultFrame(uuid, models string) string {
	return `{"type":"result","subtype":"success","uuid":"` + uuid + `","modelUsage":` + models + `}`
}

func haiku(in, out, read, write5m, write1h int) TokenCounts {
	return TokenCounts{InputTokens: in, OutputTokens: out, CacheReadTokens: read,
		CacheCreationTokens: write5m + write1h, CacheCreation5m: write5m, CacheCreation1h: write1h}
}

// 实录的两轮(CLI 2.1.355),第二轮派了一个子代理。
func TestSession_UsageTotalsFromARealTurnWithASubagent(t *testing.T) {
	s := &Session{usage: usageMeter{process: "p", fresh: true}}
	got := readTotals(t, s, readFixtureLines(t, "usage_subagent_real.jsonl"))
	require.Len(t, got, 3)

	assert.Equal(t, UsageTotals{Process: "p", Fresh: true}, got[0], "新会话一开始就报起点,第一轮没有收尾也不丢")

	first := haiku(2, 181, 12250, 0, 14436)
	assert.Equal(t, 1, got[1].Seq)
	assert.Equal(t, []ModelTotals{{Model: "claude-haiku-5-5", Total: first, Before: &TokenCounts{}}}, got[1].Models)
	assert.Len(t, got[1].Calls, 1)
	assert.False(t, got[1].Subagents)
	assert.NotEmpty(t, got[1].ID)

	assert.Equal(t, 2, got[2].Seq)
	assert.Equal(t, []ModelTotals{{Model: "claude-haiku-5-5", Total: haiku(10, 1164, 84232, 19637, 15286), Before: &first}}, got[2].Models)
	assert.Len(t, got[2].Calls, 2, "只带这一轮的主线调用")
	assert.True(t, got[2].Subagents)
	assert.Equal(t, "claude-haiku-5-5", got[2].RequestedModel)
	assert.NotEqual(t, got[1].ID, got[2].ID)
}

// 实录:子代理跨过两次收尾还在后台跑。它还没停,就一直算「有子代理」;全部停下之后的下一轮不算。
func TestSession_UsageTotalsWhileASubagentRunsInTheBackground(t *testing.T) {
	got := readTotals(t, &Session{}, readFixtureLines(t, "usage_background_real.jsonl"))
	require.Len(t, got, 4)
	var subagents []bool
	for _, r := range got {
		subagents = append(subagents, r.Subagents)
	}
	assert.Equal(t, []bool{true, true, true, false}, subagents)
}

func TestSession_UsageTotalsBeforeTheFirstReadingOfAResumedProcess(t *testing.T) {
	total := `{"m":{"inputTokens":100,"outputTokens":10,"cacheReadInputTokens":50,"cacheCreationInputTokens":7,"cacheCreationEphemeral5mInputTokens":3,"cacheCreationEphemeral1hInputTokens":4}}`
	since := `{"m":{"inputTokens":30,"outputTokens":4,"cacheReadInputTokens":20,"cacheCreationInputTokens":4,"cacheCreationEphemeral1hInputTokens":4}}`

	got := readTotals(t, &Session{}, []string{
		`{"type":"result","uuid":"r1","modelUsage":` + total + `,"model_usage_since_last_result":` + since + `}`,
		usageResultFrame("r2", `{"m":{"inputTokens":130},"n":{"inputTokens":9}}`),
	})
	require.Len(t, got, 2)
	assert.False(t, got[0].Fresh)
	assert.Equal(t, &TokenCounts{InputTokens: 70, OutputTokens: 6, CacheReadTokens: 30, CacheCreationTokens: 3, CacheCreation5m: 3}, got[0].Models[0].Before)
	assert.Equal(t, &got[0].Models[0].Total, got[1].Models[0].Before, "之后以本进程上一份读数为准,不依赖 since")
	assert.Equal(t, "n", got[1].Models[1].Model)
	assert.Equal(t, &TokenCounts{}, got[1].Models[1].Before, "这一轮才开始用的模型从 0 起")

	got = readTotals(t, &Session{}, []string{usageResultFrame("r1", total)})
	assert.Nil(t, got[0].Models[0].Before, "老 CLI 不报这一轮花了多少:不猜")

	// 这一轮没用到的模型不在 since 里。
	got = readTotals(t, &Session{}, []string{`{"type":"result","uuid":"r1","modelUsage":` + total + `,"model_usage_since_last_result":{}}`})
	assert.Equal(t, &got[0].Models[0].Total, got[0].Models[0].Before)
}

func TestSession_NoUsageTotalsWithoutModelUsage(t *testing.T) {
	assert.Empty(t, readTotals(t, &Session{}, []string{
		`{"type":"result","subtype":"success"}`, usageResultFrame("r", `{}`), usageResultFrame("r", `{"m":{"inputTokens":0}}`),
	}))
}

func TestSession_TheSameResultFrameTwiceIsOneReading(t *testing.T) {
	lines := readFixtureLines(t, "usage_subagent_real.jsonl")
	got := readTotals(t, &Session{}, append(lines, lines...))
	assert.Len(t, got, 2)
}

// 收尾帧没送到任何一轮(空闲时到达、恢复应答):它带的东西留给下一份读数。
func TestSession_AnUndeliveredReadingIsCarriedByTheNextOne(t *testing.T) {
	s := &Session{}
	parse := func(line string) []Event { events, _ := s.parseLine([]byte(line)); return events }
	parse(mainFrame(startWithTiers))
	parse(mainFrame(`{"type":"message_stop"}`))
	parse(usageResultFrame("r1", `{"claude-opus-5":{"inputTokens":2}}`)) // 没有 delivered

	got := readTotals(t, s, []string{usageResultFrame("r2", `{"claude-opus-5":{"inputTokens":5}}`)})
	require.Len(t, got, 1)
	require.Len(t, got[0].Calls, 1)
	assert.Equal(t, "m1", got[0].Calls[0].ID)
	assert.Nil(t, got[0].Models[0].Before)
}

func TestSession_UsageTotalsPrecedeDoneAndFollowTheUnfinishedCall(t *testing.T) {
	s := &Session{}
	_, _ = s.parseLine([]byte(mainFrame(startWithTiers)))
	events, done := s.parseLine([]byte(usageResultFrame("r1", `{"claude-opus-5":{"inputTokens":2}}`)))
	require.True(t, done)
	require.Len(t, events, 3)
	assert.Equal(t, []EventKind{EventModelCall, EventUsageTotals, EventDone}, []EventKind{events[0].Kind, events[1].Kind, events[2].Kind})
	assert.Equal(t, "m1", events[1].UsageTotals.Calls[0].ID)
}

// 用户点停止会取消这一轮的 ctx,消费方不再收这一轮的内容;而被打断的那次调用与收尾帧里的
// 累计值恰恰在那之后才到。它们改走活动流交出去,界面内容仍然丢弃。
func TestSession_GivenTheTurnIsAbandoned_ThenItsUsageStillComesOut(t *testing.T) {
	out, in := io.Pipe()
	s := newReadLoopSession(nil)
	s.proc = exitedProcess()
	s.proc.stdin = nopWriteCloser{}
	s.scanner = bufio.NewScanner(out)
	go s.readLoop()

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := s.Turn(ctx, "go")
	require.NoError(t, err)
	write := func(lines ...string) {
		_, err := io.WriteString(in, strings.Join(lines, "\n")+"\n")
		require.NoError(t, err)
	}
	write(`{"type":"assistant","message":{"id":"m0","content":[{"type":"text","text":"before"}]}}`)
	require.Equal(t, "before", (<-ch).Text)
	cancel()
	require.Eventually(t, func() bool {
		s.sinkMu.Lock()
		defer s.sinkMu.Unlock()
		return s.active.abandoned.Load()
	}, 5*time.Second, time.Millisecond)

	write(mainFrame(startWithTiers),
		`{"type":"assistant","message":{"id":"m9","content":[{"type":"text","text":"after"}]}}`,
		usageResultFrame("r1", `{"claude-opus-5":{"inputTokens":2,"outputTokens":40}}`))
	for ev := range ch {
		t.Fatalf("放弃之后不该再收到内容: %+v", ev)
	}
	require.NoError(t, in.Close())

	var kinds []EventKind
	for act := range s.SubagentActivity() {
		assert.Empty(t, act.ToolUseID, "不属于任何一张子代理卡")
		for ev := range act.Events {
			kinds = append(kinds, ev.Kind)
			if ev.UsageTotals != nil {
				assert.Equal(t, 40, ev.UsageTotals.Models[0].Total.OutputTokens)
				assert.Equal(t, "m1", ev.UsageTotals.Calls[0].ID)
			}
		}
	}
	assert.Equal(t, []EventKind{EventModelCall, EventUsageTotals}, kinds)
}

// 停止之后进程没等到收尾就退出:已经报过的调用照样交出去。
func TestSession_GivenAnAbandonedTurnAndTheProcessExits_ThenItsCallsStillComeOut(t *testing.T) {
	finished := mainFrame(startWithTiers) + "\n" + mainFrame(`{"type":"message_stop"}`) + "\n"
	s := newReadLoopSession([]byte(finished + mainFrame(strings.ReplaceAll(startWithTiers, `"m1"`, `"m2"`)) + "\n"))
	at := newActiveTurn(false)
	at.abandon()
	s.pendingTurns <- at
	s.readLoop()
	ids := map[string]bool{}
	for act := range s.SubagentActivity() {
		for ev := range act.Events {
			require.NotNil(t, ev.ModelCall)
			ids[ev.ModelCall.ID] = true
		}
	}
	assert.Equal(t, map[string]bool{"m1": true, "m2": true}, ids)
}

func TestOpenSession_KnowsWhereTheCounterStarts(t *testing.T) {
	assert.Equal(t, usageMeter{fresh: true}, meterOf(runSpec{sessionID: "x"}))
	assert.Equal(t, usageMeter{}, meterOf(runSpec{resumeID: "x"}))
	assert.Equal(t, usageMeter{forked: true}, meterOf(runSpec{resumeID: "x", forkSession: true}))
}

func meterOf(spec runSpec) usageMeter {
	m := newUsageMeter(spec)
	m.process = ""
	return m
}

// CLI 因安全拦截在一轮中途换了模型:两次调用各记在实际用的模型名下,读数报出换过去的模型与
// 换之前的那个。下一轮只剩换过去的。
func TestSession_UsageAcrossAModelFallback(t *testing.T) {
	s := &Session{}
	mainCall := func(id, model string) []string {
		return []string{
			mainFrame(`{"type":"message_start","message":{"id":"` + id + `","model":"` + model + `","usage":{"input_tokens":5,"output_tokens":1}}}`),
			mainFrame(`{"type":"message_stop"}`),
		}
	}
	lines := []string{`{"type":"system","subtype":"init","session_id":"s","model":"claude-opus-5-6"}`}
	lines = append(lines, mainCall("m1", "claude-opus-5-6")...)
	lines = append(lines, modelFallbackFrame)
	lines = append(lines, mainCall("m2", "")...) // 没报模型名的,算换过去的那个
	lines = append(lines, usageResultFrame("r1", `{"claude-opus-5-6":{"inputTokens":5,"outputTokens":1},"claude-opus-4-8":{"inputTokens":5,"outputTokens":1}}`))
	lines = append(lines, mainCall("m3", "claude-opus-4-8")...)
	lines = append(lines, usageResultFrame("r2", `{"claude-opus-5-6":{"inputTokens":5,"outputTokens":1},"claude-opus-4-8":{"inputTokens":10,"outputTokens":2}}`))

	got := readTotals(t, s, lines)
	require.Len(t, got, 2)
	require.Len(t, got[0].Calls, 2)
	assert.Equal(t, []string{"claude-opus-5-6", "claude-opus-4-8"}, []string{got[0].Calls[0].Model, got[0].Calls[1].Model})
	assert.Equal(t, "claude-opus-4-8", got[0].RequestedModel)
	assert.Equal(t, []string{"claude-opus-5-6"}, got[0].SwitchedFrom)
	assert.Equal(t, "claude-opus-4-8", got[1].RequestedModel)
	assert.Empty(t, got[1].SwitchedFrom)
}

// CLI 正常退出时把累计值写进会话日志(实测 2.1.356 的 cost-state 行)。最后一份收尾帧之后它自己
// 还会发「输入建议」,那一次只有这里看得到。
func TestSession_GivenTheCliExits_ThenWhatItSpentAfterTheLastResultComesOut(t *testing.T) {
	state := func(in, out string) string {
		return `{"type":"cost-state","sessionId":"sid-1","modelUsage":{"m":{"inputTokens":` + in + `,"outputTokens":` + out + `}}}`
	}
	// before 是进程启动时日志里已有的,transcript 是它启动之后追加的。
	runAfter := func(t *testing.T, before string, fresh bool, stream string, transcript ...string) []UsageTotals {
		t.Helper()
		root := t.TempDir()
		dir := filepath.Join(root, "-work")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "sid-1.jsonl"), []byte(before+strings.Join(transcript, "\n")+"\n"), 0o600))
		s := newReadLoopSession([]byte(stream))
		s.sessionID = "sid-1"
		s.usage = usageMeter{process: "p", fresh: fresh, exitState: func(sid string, wantEarlier bool) (map[string]TokenCounts, map[string]TokenCounts, error) {
			return readCostState(filepath.Join(dir, sid+".jsonl"), int64(len(before)), wantEarlier)
		}}
		s.pendingTurns <- newActiveTurn(false)
		s.readLoop()
		var got []UsageTotals
		for act := range s.SubagentActivity() {
			assert.Empty(t, act.ToolUseID)
			for ev := range act.Events {
				if ev.Kind == EventUsageTotals {
					got = append(got, *ev.UsageTotals)
				}
			}
		}
		return got
	}
	run := func(t *testing.T, fresh bool, stream string, transcript ...string) []UsageTotals {
		t.Helper()
		return runAfter(t, "", fresh, stream, transcript...)
	}
	turn := usageResultFrame("r1", `{"m":{"inputTokens":100,"outputTokens":10}}`) + "\n"

	t.Run("收尾之后又花了", func(t *testing.T) {
		got := run(t, true, turn, state("90", "9"), `{"type":"user"}`, state("130", "15"), `{"type":"last-prompt"}`)
		require.Len(t, got, 1)
		assert.Equal(t, []ModelTotals{{Model: "m", Total: TokenCounts{InputTokens: 130, OutputTokens: 15}, Before: &TokenCounts{InputTokens: 100, OutputTokens: 10}}}, got[0].Models)
		assert.Equal(t, 2, got[0].Seq)
		assert.False(t, got[0].Subagents)
		assert.NotEmpty(t, got[0].ID)
	})
	t.Run("没有再花", func(t *testing.T) { assert.Empty(t, run(t, true, turn, state("100", "10"))) })
	t.Run("被强杀:日志里还是上个进程留下的旧数", func(t *testing.T) {
		assert.Empty(t, runAfter(t, state("60", "6")+"\n", false, turn, `{"type":"user"}`))
	})
	// 会话早先的累计值不是这个进程花的:还没收尾就被强杀时,不能把它当成这一轮的读数交出去。
	cut := mainFrame(`{"type":"message_start","message":{"id":"m1","model":"m","usage":{"input_tokens":20,"output_tokens":1}}}`) + "\n" +
		mainFrame(`{"type":"message_delta","usage":{"output_tokens":5}}`) + "\n" + mainFrame(`{"type":"message_stop"}`) + "\n"
	t.Run("恢复之后没等到收尾就被强杀", func(t *testing.T) {
		assert.Empty(t, runAfter(t, state("500", "50")+"\n", false, cut, `{"type":"user"}`))
	})
	t.Run("恢复之后没等到收尾就退出", func(t *testing.T) {
		got := runAfter(t, state("500", "50")+"\n", false, cut, `{"type":"user"}`, state("525", "57"))
		require.Len(t, got, 1)
		assert.Equal(t, []ModelTotals{{Model: "m", Total: TokenCounts{InputTokens: 525, OutputTokens: 57}, Before: &TokenCounts{InputTokens: 500, OutputTokens: 50}}}, got[0].Models)
	})
	t.Run("收尾那一轮的主线调用再带一次:两份读数走不同的流,后到的不能让主线算成子代理", func(t *testing.T) {
		got := run(t, true, cut+turn, state("130", "15"))
		require.Len(t, got, 1)
		require.Len(t, got[0].Calls, 1)
		assert.Equal(t, "m1", got[0].Calls[0].ID)
	})
	t.Run("日志里没有这一行", func(t *testing.T) { assert.Empty(t, run(t, true, turn, `{"type":"user"}`)) })
	t.Run("恢复之后一轮都没跑", func(t *testing.T) {
		assert.Empty(t, runAfter(t, state("60", "6")+"\n", false, "", state("60", "6")))
		assert.Empty(t, run(t, false, "", state("60", "6")), "分不出是谁花的,也没有调用可依据")
	})
}
