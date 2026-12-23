package claudecode

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func modelCallsOf(t *testing.T, lines []string) []ModelCall {
	t.Helper()
	s := &Session{}
	var calls []ModelCall
	for _, line := range lines {
		events, _ := s.parseLine([]byte(line))
		for _, ev := range events {
			if ev.Kind == EventModelCall {
				require.NotNil(t, ev.ModelCall)
				calls = append(calls, *ev.ModelCall)
			}
		}
	}
	return calls
}

func mainFrame(event string) string {
	return `{"type":"stream_event","session_id":"sx","parent_tool_use_id":null,"uuid":"u-1","event":` + event + `}`
}

func readFixtureLines(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	require.NoError(t, err)
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

// 实录(CLI 2.1.355)的一轮:13 次主线调用,其中一次被插话截断 —— 有 message_start 与
// message_stop,没有 message_delta。逐次相加必须等于 CLI 自己在收尾帧里给出的合计。
func TestSession_ModelCallsAddUpToTheCLIsOwnTotal(t *testing.T) {
	lines := readFixtureLines(t, "stream_usage_real.jsonl")
	calls := modelCallsOf(t, lines)
	require.Len(t, calls, 13)

	var got rawUsage
	var write5m, write1h int
	ids := map[string]bool{}
	for _, c := range calls {
		assert.False(t, ids[c.ID], "同一次调用只发一条: %s", c.ID)
		ids[c.ID] = true
		assert.Equal(t, "claude-opus-5-6", c.Model)
		got.InputTokens += c.InputTokens
		got.OutputTokens += c.OutputTokens
		got.CacheReadInputTokens += c.CacheReadTokens
		got.CacheCreationInputTokens += c.CacheCreationTokens
		write5m += c.CacheCreation5m
		write1h += c.CacheCreation1h
	}

	var result struct {
		Usage struct {
			rawUsage
			CacheCreation struct {
				FiveMinute int `json:"ephemeral_5m_input_tokens"`
				OneHour    int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &result))
	assert.Equal(t, result.Usage.InputTokens, got.InputTokens)
	assert.Equal(t, result.Usage.OutputTokens, got.OutputTokens)
	assert.Equal(t, result.Usage.CacheReadInputTokens, got.CacheReadInputTokens)
	assert.Equal(t, result.Usage.CacheCreationInputTokens, got.CacheCreationInputTokens)
	assert.Equal(t, result.Usage.CacheCreation.FiveMinute, write5m)
	assert.Equal(t, result.Usage.CacheCreation.OneHour, write1h, "message_delta 顶层不带档位,归错档会让 1 小时写入按 5 分钟计价")
}

const startWithTiers = `{"type":"message_start","message":{"id":"m1","model":"claude-opus-5","usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":50,"cache_creation":{"ephemeral_5m_input_tokens":20,"ephemeral_1h_input_tokens":30}}}}`

func TestSession_ModelCallShapes(t *testing.T) {
	stop := mainFrame(`{"type":"message_stop"}`)
	merged := `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m1","model":"claude-opus-5","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":2,"output_tokens":1,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}}`
	cases := []struct {
		name   string
		frames []string
		want   []ModelCall
	}{
		{
			name: "占位的 merged 帧不计;档位取自 message_start",
			frames: []string{mainFrame(startWithTiers), merged, merged,
				mainFrame(`{"type":"message_delta","usage":{"input_tokens":2,"output_tokens":61,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}}`), stop},
			want: []ModelCall{{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 61, CacheReadTokens: 100, CacheCreationTokens: 50, CacheCreation5m: 20, CacheCreation1h: 30}},
		},
		{
			name: "message_delta 的总量变了:档位取自 iterations 而不是过时的 message_start",
			frames: []string{mainFrame(startWithTiers),
				mainFrame(`{"type":"message_delta","usage":{"input_tokens":2,"output_tokens":9,"cache_read_input_tokens":100,"cache_creation_input_tokens":80,"iterations":[{"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":80}}]}}`), stop},
			want: []ModelCall{{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 9, CacheReadTokens: 100, CacheCreationTokens: 80, CacheCreation1h: 80}},
		},
		{
			name: "同一次调用来两条 message_delta:数字是累计的,以最后一条为准",
			frames: []string{mainFrame(startWithTiers),
				mainFrame(`{"type":"message_delta","usage":{"output_tokens":10}}`),
				mainFrame(`{"type":"message_delta","usage":{"output_tokens":25}}`), stop},
			want: []ModelCall{{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 25, CacheReadTokens: 100, CacheCreationTokens: 50, CacheCreation5m: 20, CacheCreation1h: 30}},
		},
		{
			name:   "没有 message_stop:下一次调用开始时补发上一次",
			frames: []string{mainFrame(startWithTiers), mainFrame(`{"type":"message_start","message":{"id":"m2","model":"x","usage":{"input_tokens":7}}}`), stop},
			want: []ModelCall{
				{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 1, CacheReadTokens: 100, CacheCreationTokens: 50, CacheCreation5m: 20, CacheCreation1h: 30},
				{ID: "m2", Model: "x", InputTokens: 7},
			},
		},
		{
			name:   "没有 message_stop 就收尾:赶在收尾之前补发",
			frames: []string{mainFrame(startWithTiers), `{"type":"result","subtype":"error_during_execution"}`},
			want:   []ModelCall{{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 1, CacheReadTokens: 100, CacheCreationTokens: 50, CacheCreation5m: 20, CacheCreation1h: 30}},
		},
		{
			name:   "CLI 退回非流式请求:没有 stream_event,merged 帧就是真实用量,多块只计一次",
			frames: []string{merged, merged},
			want:   []ModelCall{{ID: "m1", Model: "claude-opus-5", InputTokens: 2, OutputTokens: 1, CacheReadTokens: 100, CacheCreationTokens: 50}},
		},
		{
			name: "子代理内部的调用不算主线",
			frames: []string{
				strings.ReplaceAll(mainFrame(startWithTiers), `"parent_tool_use_id":null`, `"parent_tool_use_id":"tu1"`),
				strings.ReplaceAll(stop, `"parent_tool_use_id":null`, `"parent_tool_use_id":"tu1"`),
				strings.ReplaceAll(merged, `"parent_tool_use_id":null`, `"parent_tool_use_id":"tu1"`),
			},
		},
		{
			name:   "全零(合成帧、占位)不是一次调用",
			frames: []string{`{"type":"assistant","message":{"id":"m0","model":"<synthetic>","content":[],"usage":{"input_tokens":0,"output_tokens":0}}}`, mainFrame(`{"type":"message_start","message":{"id":"m3","usage":{}}}`), stop},
		},
		{
			name:   "起始帧没有 message id:退回帧的 uuid,不丢这一次",
			frames: []string{mainFrame(`{"type":"message_start","message":{"model":"relay","usage":{"input_tokens":5}}}`), stop},
			want:   []ModelCall{{ID: "u-1", Model: "relay", InputTokens: 5}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, modelCallsOf(t, tc.frames))
		})
	}
}

// 收尾帧到达时还没结束的那次调用,必须排在 EventDone 之前 —— 上层收到 Done 就收尾了。
func TestSession_UnfinishedModelCallPrecedesDone(t *testing.T) {
	s := &Session{}
	_, _ = s.parseLine([]byte(mainFrame(startWithTiers)))
	events, done := s.parseLine([]byte(`{"type":"result","subtype":"success"}`))
	require.True(t, done)
	require.Len(t, events, 2)
	assert.Equal(t, EventModelCall, events[0].Kind)
	assert.Equal(t, EventDone, events[1].Kind)
}

// 进程在一次调用中途退出(被杀、崩溃):已经报过的用量随这一轮最后送出,不随进程丢掉。
func TestSession_ProcessExitReportsTheCallInFlight(t *testing.T) {
	s := newReadLoopSession([]byte(mainFrame(startWithTiers) + "\n"))
	at := newActiveTurn(false)
	s.pendingTurns <- at
	s.readLoop()
	var calls []ModelCall
	for ev := range at.events.Out() {
		if ev.Kind == EventModelCall {
			calls = append(calls, *ev.ModelCall)
		}
	}
	require.Len(t, calls, 1)
	assert.Equal(t, "m1", calls[0].ID)
	assert.Equal(t, 100, calls[0].CacheReadTokens)
}

// 磁盘转录走 RecordDecoder:回放历史不产生用量。
func TestRecordDecoder_NeverReportsModelCalls(t *testing.T) {
	dec := NewRecordDecoder()
	for _, line := range readFixtureLines(t, "stream_usage_real.jsonl") {
		events, _ := dec.Decode([]byte(line))
		for _, ev := range events {
			assert.NotEqual(t, EventModelCall, ev.Kind)
		}
	}
}
