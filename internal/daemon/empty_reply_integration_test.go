package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// pacedRunner 的一轮由测试逐条喂事件；result 由测试在关事件流之前填。
type pacedRunner struct {
	events chan agentruntime.Event
	result *agentruntime.RunResult
}

func newPacedRunner() *pacedRunner {
	return &pacedRunner{events: make(chan agentruntime.Event, 8), result: &agentruntime.RunResult{}}
}

func (*pacedRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *pacedRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	return r.events, r.result, nil
}

func (*pacedRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, nil
}

// daemonTranscript 按 agentred 库里的先后列出每一行：用户那几行写正文，回复写成 "assistant:<正文>"。
func daemonTranscript(t *testing.T, d *Daemon, conversationID string) []string {
	t.Helper()
	messages := daemonMessages(t, d, conversationID)
	out := make([]string, 0, len(messages))
	for _, m := range messages {
		var stored []struct {
			Data struct {
				Text string `json:"text"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal([]byte(m.BlocksJSON), &stored))
		line := ""
		for _, b := range stored {
			line += b.Data.Text
		}
		if m.Role != "user" {
			line = m.Role + ":" + line
		}
		out = append(out, line)
	}
	return out
}

// Given agentred 上的引擎先后报告读走两条插话，中间模型一直没开口，
// When 第二条晚于断开的时限才到，这一轮随后开口、或还空着就收场，
// Then 两条都排在同一条回复前面，agentred 的转录与发给桌面端的持久帧里都没有空回复。
func TestIntegration_MessagesReadOneAtATimeShareTheirReply(t *testing.T) {
	for name, tail := range map[string]string{"接着开口": "after", "还空着就收场": ""} {
		t.Run(name, func(t *testing.T) {
			rig := bootRemoteRig(t, nil)
			rt := newPacedRunner()
			t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
			events, _ := rig.startRun(t, 811)
			want := func(rows ...string) {
				t.Helper()
				require.Eventually(t, func() bool {
					return assert.ObjectsAreEqual(rows, daemonTranscript(t, rig.d, convID(811))[1:])
				}, 5*time.Second, 10*time.Millisecond, "want %v", rows)
			}
			read := func(text string) {
				rt.events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: text, Text: text, SourcePeer: "sha256:phone"}}}
			}
			rt.events <- agentruntime.TextDelta{Text: "before"}
			read("A")
			want("assistant:before", "A", "assistant:")
			rt.events <- agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 11, CompletionTokens: 7}}
			read("B")
			if tail != "" {
				want("assistant:before", "A", "B", "assistant:")
				rt.events <- agentruntime.TextDelta{Text: tail}
			}
			close(rt.events)
			got := drainRuntimeEvents(t, events, 5*time.Second)
			want("assistant:before", "A", "B", "assistant:"+tail)

			var order []string
			for _, ev := range got {
				switch v := ev.(type) {
				case agentruntime.UserMessageEvent:
					order = append(order, v.Text)
				case agentruntime.TextDelta:
					order = append(order, v.Text)
				case agentruntime.Done:
					order = append(order, "done")
				}
			}
			assert.Subset(t, order, []string{"A", "B"})
			assert.NotContains(t, betweenOf(order, "A", "B"), "done", "两条之间没有哪条回复收过口")
		})
	}
}

func betweenOf(items []string, from, to string) []string {
	start := -1
	for i, it := range items {
		if it == from {
			start = i + 1
		} else if it == to && start >= 0 {
			return items[start:i]
		}
	}
	return nil
}
