package chat_svc_test

import (
	"cmp"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

// transcript 按落库的先后（seq）列出每一行是谁的：用户那几行写出正文，回复只写 "assistant"。
func (rig *leftoverRig) transcript(t *testing.T) []string {
	t.Helper()
	rig.mu.Lock()
	defer rig.mu.Unlock()
	rows := slices.Clone(rig.created)
	slices.SortStableFunc(rows, func(a, b chat_entity.Message) int { return cmp.Compare(a.Seq, b.Seq) })
	out := make([]string, 0, len(rows))
	for i := range rows {
		if rows[i].Role != "user" {
			out = append(out, rows[i].Role)
			continue
		}
		msg, err := chat_svc.ToChatMessageForTest(&rows[i])
		require.NoError(t, err)
		out = append(out, msg.Blocks[0].Text)
	}
	return out
}

func (rig *leftoverRig) requireTranscript(t *testing.T, want ...string) {
	t.Helper()
	require.Eventually(t, func() bool { return slices.Equal(want, rig.transcript(t)) }, 5*time.Second, 5*time.Millisecond,
		"want %v", want)
}

func readOf(text string) agentruntime.SteerConsumed {
	return consumedOf(agentruntime.ConsumedSteer{QueuedID: "q-" + text, Text: text})
}

// drivenTurn 开一轮由测试逐条喂事件的对话；end 按 stopErr 收场并等它收完。
func drivenTurn(t *testing.T) (rig *leftoverRig, events chan<- agentruntime.Event, end func(stopErr error)) {
	t.Helper()
	runner := &drivenRunner{events: make(chan agentruntime.Event, 4), result: &agentruntime.RunResult{}}
	rig = newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	rig.message.EXPECT().UpdateUsage(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	closeOnce := sync.OnceFunc(func() { close(runner.events) })
	t.Cleanup(closeOnce)
	return rig, runner.events, func(stopErr error) {
		runner.result.StopErr = stopErr
		closeOnce()
		chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	}
}

// Given 引擎先后报告读走两条插话，中间模型一直没开口，When 第二条晚于断开的时限才到，
// Then 两条都排在同一条回复前面，没有空回复；第一条之后计进来的用量留在那条回复上。
func TestSend_MessagesReadOneAtATimeShareTheirReply(t *testing.T) {
	rig, events, end := drivenTurn(t)
	events <- agentruntime.TextDelta{Text: "before"}
	events <- readOf("A")
	rig.requireTranscript(t, "hi", "assistant", "A", "assistant")
	events <- agentruntime.UsageUpdate{Usage: &provider.Usage{PromptTokens: 11, CompletionTokens: 7}}
	events <- readOf("B")
	rig.requireTranscript(t, "hi", "assistant", "A", "B", "assistant")
	events <- agentruntime.TextDelta{Text: "after"}
	end(nil)

	assert.Equal(t, []string{"hi", "assistant", "A", "B", "assistant"}, rig.transcript(t))
	taken := rig.streamEvents(chat_svc.StreamSteerConsumed)
	require.Len(t, taken, 2)
	assert.Equal(t, []string{"q-B"}, taken[1].QueuedIDs)
	assert.Nil(t, taken[1].PreviousAssistantMessage, "没有收口任何一条回复")
	require.NotNil(t, taken[1].AssistantMessage)
	assert.Equal(t, taken[0].AssistantMessage.ID, taken[1].AssistantMessage.ID)
	done := rig.streamEvents(chat_svc.StreamDone)
	require.Len(t, done, 1)
	assert.Equal(t, taken[0].AssistantMessage.ID, done[0].Message.ID)
	assert.Equal(t, "after", done[0].Message.Blocks[0].Text)
	assert.Equal(t, 7, done[0].Message.CompletionTokens)
}

// Given 这一轮的第一条回复还没开口，When 引擎读走插话，Then 插话排在它前面，不留下空回复。
func TestSend_MessageReadBeforeTheFirstReplyPrecedesIt(t *testing.T) {
	rig, events, end := drivenTurn(t)
	events <- readOf("A")
	rig.requireTranscript(t, "hi", "A", "assistant")
	events <- agentruntime.TextDelta{Text: "both"}
	end(nil)
	assert.Equal(t, []string{"hi", "A", "assistant"}, rig.transcript(t))
}

// Given 插话之后的回复还空着，When 又读走一条、这一轮随即收场，
// Then 两条插话都留着，收场落在最后那条回复上，与还没开口就收场的一轮一样。
func TestSend_TurnEndsWhileTheReplyIsStillEmpty(t *testing.T) {
	for name, tc := range map[string]struct {
		stop bool
		err  error
		end  chat_svc.ChatStreamEventKind
	}{
		"正常结束": {end: chat_svc.StreamDone},
		"停止":   {stop: true, end: chat_svc.StreamAborted},
		"出错":   {err: errors.New("boom"), end: chat_svc.StreamError},
	} {
		t.Run(name, func(t *testing.T) {
			rig, events, end := drivenTurn(t)
			events <- agentruntime.TextDelta{Text: "before"}
			events <- readOf("A")
			rig.requireTranscript(t, "hi", "assistant", "A", "assistant")
			events <- readOf("B")
			if tc.stop {
				_, err := rig.svc.Stop(rig.ctx, &chat_svc.StopRequest{SessionID: 100})
				require.NoError(t, err)
			}
			end(tc.err)

			assert.Equal(t, []string{"hi", "assistant", "A", "B", "assistant"}, rig.transcript(t))
			var ids []string
			for _, ev := range rig.streamEvents(chat_svc.StreamSteerConsumed) {
				ids = append(ids, ev.QueuedIDs...)
			}
			assert.Equal(t, []string{"q-A", "q-B"}, ids)
			ends := rig.streamEvents(tc.end)
			require.Len(t, ends, 1)
			assert.Empty(t, ends[0].Message.Blocks)
			assert.Equal(t, rig.created[3].ID, ends[0].Message.ID)
		})
	}
}

// 引擎自己开的一轮同一条规则。
func TestAutonomousTurn_MessagesReadOneAtATimeShareTheirReply(t *testing.T) {
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, newQueueRunner())
	events := make(chan agentruntime.Event, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		chat_svc.DriveAutonomousTurnForTest(rig.ctx, rig.svc, 100, rig.be, agentruntime.AutonomousTurn{
			Events: events, Result: &agentruntime.RunResult{}, Trigger: "background_task",
		})
	}()
	events <- agentruntime.TextDelta{Text: "before"}
	events <- readOf("A")
	rig.requireTranscript(t, "assistant", "A", "assistant")
	events <- readOf("B")
	rig.requireTranscript(t, "assistant", "A", "B", "assistant")
	events <- readOf("C")
	close(events)
	<-done
	assert.Equal(t, []string{"assistant", "A", "B", "C", "assistant"}, rig.transcript(t))
}
