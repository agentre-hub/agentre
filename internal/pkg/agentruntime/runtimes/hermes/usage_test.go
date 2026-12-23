package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/usagetest"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

// snapshot 复刻网关 _get_usage(b17a92a)的累计值:input 不含缓存,prompt 含缓存。
func snapshot(model string, input, prompt, completion int) usagePayload {
	return usagePayload{
		Model: model, Input: input, Output: completion, Prompt: prompt,
		Completion: completion, Total: prompt + completion, Calls: 1,
	}
}

func usageTick(t *testing.T, u usagePayload) Event {
	t.Helper()
	raw, err := json.Marshal(usageEnvelope{Usage: u})
	require.NoError(t, err)
	return Event{Kind: EventSessionUsage, Payload: raw}
}

func turnComplete(t *testing.T, u usagePayload) Event {
	t.Helper()
	raw, err := json.Marshal(messageCompletePayload{Text: "ok", Status: "complete", Usage: u})
	require.NoError(t, err)
	return Event{Kind: EventMessageComplete, Payload: raw}
}

// subagentDone 复刻 subagent.complete:input_tokens 含缓存;嵌套子代理经父代理原样上转,带 parent_id。
func subagentDone(id, delegation, model string, input, output int) Event {
	return Event{Kind: "subagent.complete", Payload: []byte(fmt.Sprintf(
		`{"task_index":0,"task_count":1,"goal":"g","subagent_id":%q,"delegation_id":%q,"model":%q,"status":"completed","input_tokens":%d,"output_tokens":%d}`,
		id, delegation, model, input, output))}
}

type usageTurn struct {
	resumed  bool
	baseline *usagePayload
	usageErr error
	frames   []Event
}

func runUsageTurn(t *testing.T, turn usageTurn) ([]agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	fake := newFakeSession()
	fake.baseline, fake.usageErr = turn.baseline, turn.usageErr
	for _, frame := range turn.frames {
		fake.push(frame)
	}
	rt := NewWithCredentials(func(context.Context, sessionSpec) (Session, error) { return fake, nil }, nil)
	req := runRequest(1)
	if turn.resumed {
		req.ProviderSessionID = fake.storedKey
	}
	events, result, err := rt.Run(context.Background(), req)
	require.NoError(t, err)
	return collect(t, events), result
}

// times 让每一帧连着来 n 遍,终态帧只在最后来一次。累计值不会倒回旧读数,倒回去就是
// 重新计数,所以重复是逐帧的。
func times(n int, last Event, frames ...Event) []Event {
	var out []Event
	for _, frame := range frames {
		for range n {
			out = append(out, frame)
		}
	}
	return append(out, last)
}

func reported(events []agentruntime.Event) []usage.Entry {
	var out []usage.Entry
	for _, ev := range events {
		if r, ok := ev.(agentruntime.UsageReported); ok {
			out = append(out, r.Entries...)
		}
	}
	return out
}

func TestUsageContract(t *testing.T) {
	history := snapshot("hermes-3", 1000, 5000, 300)
	usagetest.Run(t, New(),
		usagetest.Case{
			Name: "续上的会话只记本轮增量,缓存读取取含缓存与不含缓存之差",
			Report: func(t *testing.T, n int) []agentruntime.Event {
				last := snapshot("hermes-3", 1150, 5550, 360)
				events, _ := runUsageTurn(t, usageTurn{resumed: true, baseline: &history, frames: times(n, turnComplete(t, last),
					usageTick(t, snapshot("hermes-3", 1100, 5400, 340)), usageTick(t, last))})
				return events
			},
			Want: []usagetest.Call{
				{Model: "hermes-3", Tokens: usage.Tokens{Input: 100, CacheRead: 300, Output: 40}},
				{Model: "hermes-3", Tokens: usage.Tokens{Input: 50, CacheRead: 100, Output: 20}},
			},
		},
		usagetest.Case{
			Name: "多个与嵌套子代理各记一次,输入全部记为输入",
			Report: func(t *testing.T, n int) []agentruntime.Event {
				events, _ := runUsageTurn(t, usageTurn{frames: times(n, turnComplete(t, usagePayload{}),
					subagentDone("sa-1", "d1", "child-model", 700, 30),
					subagentDone("sa-2", "d1", "", 500, 20),
					subagentDone("sa-1-1", "d2", "grandchild", 90, 9),
					// 失败的子代理没有 token 字段。
					Event{Kind: "subagent.complete", Payload: []byte(`{"task_index":3,"goal":"g","subagent_id":"sa-3","status":"failed"}`)},
				)})
				return events
			},
			Want: []usagetest.Call{
				{Model: "child-model", Subagent: true, Tokens: usage.Tokens{Input: 700, Output: 30}},
				{Model: "", Subagent: true, Tokens: usage.Tokens{Input: 500, Output: 20}},
				{Model: "grandchild", Subagent: true, Tokens: usage.Tokens{Input: 90, Output: 9}},
			},
		},
	)
}

// 账本把变小的累计值当作重新计数;消息与上下文条上的数字不跟着变,仍是「比上一次多了多少,变小按 0」。
func TestUsage_GivenTheCountersRestart_ThenTheLedgerTakesTheNewTotalsAndTheMessageShowsOnlyGrowth(t *testing.T) {
	before := snapshot("hermes-3", 1000, 1000, 300)
	events, result := runUsageTurn(t, usageTurn{resumed: true, baseline: &before, frames: []Event{
		usageTick(t, snapshot("hermes-3", 40, 90, 8)),
		turnComplete(t, snapshot("hermes-3", 60, 120, 9)),
	}})
	got := reported(events)
	require.Len(t, got, 2)
	assert.Equal(t, usage.Tokens{Input: 40, CacheRead: 50, Output: 8}, got[0].Tokens)
	assert.Equal(t, usage.Tokens{Input: 20, CacheRead: 10, Output: 1}, got[1].Tokens)
	assert.Equal(t, []int{30}, shownInput(events))
	require.NotNil(t, result.Usage)
	assert.Equal(t, provider.Usage{PromptTokens: 30, CompletionTokens: 1, TotalTokens: 31}, *result.Usage)
}

// shownInput 是每条 UsageUpdate 推给上下文条的「已用」。
func shownInput(events []agentruntime.Event) []int {
	var out []int
	for _, ev := range events {
		if u, ok := ev.(agentruntime.UsageUpdate); ok {
			out = append(out, u.TotalInputTokens)
		}
	}
	return out
}

func TestUsage_GivenTheModelChangesMidTurn_ThenEachPartCarriesItsOwnModel(t *testing.T) {
	events, _ := runUsageTurn(t, usageTurn{frames: []Event{
		usageTick(t, snapshot("a", 10, 10, 1)),
		turnComplete(t, snapshot("b", 30, 30, 4)),
	}})
	got := reported(events)
	require.Len(t, got, 2)
	assert.Equal(t, "a", got[0].Model)
	assert.Equal(t, usage.Tokens{Input: 10, Output: 1}, got[0].Tokens)
	assert.Equal(t, "b", got[1].Model)
	assert.Equal(t, usage.Tokens{Input: 20, Output: 3}, got[1].Tokens)
}

// 续上的会话读不到开轮前的累计值:历史总量不能算到今天,消息上的数字照旧。
func TestUsage_GivenTheBaselineReadFailsOnAResumedSession_ThenHistoryIsNotBooked(t *testing.T) {
	events, result := runUsageTurn(t, usageTurn{resumed: true, usageErr: errors.New("rpc failed"), frames: []Event{
		usageTick(t, snapshot("a", 9000, 9000, 900)),
		turnComplete(t, snapshot("a", 9050, 9050, 905)),
	}})
	got := reported(events)
	require.Len(t, got, 1)
	assert.Equal(t, usage.Tokens{Input: 50, Output: 5}, got[0].Tokens)
	require.NotNil(t, result.Usage)
	assert.Equal(t, 9050, result.Usage.PromptTokens)
}

// 全零的读数(网关那头还没有 agent)不是一次重新计数,账本不能让下一份读数把历史整个算进来;消息上的
// 数字维持原有算法,从这份全零的读数接着算。
func TestUsage_GivenAnEmptySnapshotMidTurn_ThenItDoesNotResetTheBaseline(t *testing.T) {
	history := snapshot("a", 1000, 1000, 100)
	events, result := runUsageTurn(t, usageTurn{resumed: true, baseline: &history, frames: []Event{
		usageTick(t, usagePayload{Model: "a"}),
		turnComplete(t, snapshot("a", 1010, 1010, 101)),
	}})
	got := reported(events)
	require.Len(t, got, 1)
	assert.Equal(t, usage.Tokens{Input: 10, Output: 1}, got[0].Tokens)
	require.NotNil(t, result.Usage)
	assert.Equal(t, 1010, result.Usage.PromptTokens)
}

// 去重标识在会话内唯一:两轮累计值恰好一样(中间重新计数过)也是两笔。
func TestUsage_GivenTwoTurnsWithTheSameTotals_ThenTheirDedupeIDsDiffer(t *testing.T) {
	turn := usageTurn{frames: []Event{turnComplete(t, snapshot("a", 10, 10, 1))}}
	first, _ := runUsageTurn(t, turn)
	second, _ := runUsageTurn(t, turn)
	require.Len(t, reported(first), 1)
	require.Len(t, reported(second), 1)
	assert.NotEqual(t, reported(first)[0].DedupeID, reported(second)[0].DedupeID)
}

// 同一个子代理事件在后来的轮次里再来一遍(没带 delegation_id 时靠合计区分续跑)。
func TestUsage_GivenASubagentCompletionSeenAgain_ThenItKeepsItsDedupeID(t *testing.T) {
	frames := func() []Event {
		return []Event{subagentDone("sa-1", "d1", "m", 7, 3), turnComplete(t, usagePayload{})}
	}
	first, _ := runUsageTurn(t, usageTurn{frames: frames()})
	second, _ := runUsageTurn(t, usageTurn{resumed: true, frames: frames()})
	require.Len(t, reported(first), 1)
	assert.Equal(t, reported(first), reported(second))

	continued, _ := runUsageTurn(t, usageTurn{frames: []Event{
		subagentDone("sa-1", "", "m", 7, 3), subagentDone("sa-1", "", "m", 9, 4), turnComplete(t, usagePayload{}),
	}})
	require.Len(t, reported(continued), 2)
	assert.NotEqual(t, reported(continued)[0].DedupeID, reported(continued)[1].DedupeID)
}
