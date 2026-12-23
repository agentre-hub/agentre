package chat_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/service/chat_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

func deliveredImage(data ...byte) blocks.ImageBlock {
	return blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: data}}
}

func consumedOf(steers ...agentruntime.ConsumedSteer) agentruntime.SteerConsumed {
	return agentruntime.SteerConsumed{Steers: steers}
}

// reloaded 按重新打开会话的读法投影出落库的第 i 行。
func (rig *leftoverRig) reloaded(t *testing.T, i int) chat_svc.ChatMessage {
	t.Helper()
	rig.mu.Lock()
	defer rig.mu.Unlock()
	require.Greater(t, len(rig.created), i)
	msg, err := chat_svc.ToChatMessageForTest(&rig.created[i])
	require.NoError(t, err)
	return msg
}

func (rig *leftoverRig) streamEvents(kind chat_svc.ChatStreamEventKind) []chat_svc.ChatStreamEvent {
	rig.eventsMu.Lock()
	defer rig.eventsMu.Unlock()
	var out []chat_svc.ChatStreamEvent
	for _, ev := range rig.events {
		if p, ok := ev.Payload.(chat_svc.ChatStreamEvent); ok && p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

func imageURLs(msg chat_svc.ChatMessage) []string {
	var out []string
	for _, b := range msg.Blocks {
		if b.Image != nil {
			out = append(out, b.Image.DataURL)
		}
	}
	return out
}

// Given 手机发来一条只有图片的消息，When 引擎在本机跑着的一轮里读走它，
// Then 它自成一行，重新打开会话后图片与来源都在。
func TestSend_DeliveredImageOnlyMessageKeepsItsImageAndSource(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	runner.finish <- turnEnd{events: []agentruntime.Event{
		agentruntime.TextDelta{Text: "before"},
		consumedOf(agentruntime.ConsumedSteer{
			QueuedID: "q", Blocks: []blocks.ContentBlock{deliveredImage(1), deliveredImage(2)}, SourcePeer: "sha256:phone", SourceName: "iPhone",
		}),
		agentruntime.TextDelta{Text: "after"},
	}}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"user", "assistant", "user", "assistant"}, rig.roles())
	row := rig.reloaded(t, 2)
	assert.Equal(t, []string{"data:image/png;base64,AQ==", "data:image/png;base64,Ag=="}, imageURLs(row))
	assert.Equal(t, devicefp.Initiator("sha256:phone"), row.SourceDevice)
	assert.Equal(t, "iPhone", row.SourceDeviceName)
	assert.Empty(t, row.Note, "引擎确认读到的没有注记")
}

// Given 引擎到一轮结束才报告插话，When 这一轮正常结束、被停止或出错，
// Then 插话连同图片与注记落在回复之后，不为它另开一条空回复，这一轮的终态仍落在原来的回复上。
func TestSend_MessageReportedAtTurnEndOpensNoEmptyReply(t *testing.T) {
	const unconfirmed, sent = agentruntime.SteerNoteUnconfirmed, agentruntime.SteerNoteSentBeforeStop
	for name, tc := range map[string]struct {
		note agentruntime.SteerNote
		tail agentruntime.Event
		err  error
		end  chat_svc.ChatStreamEventKind
	}{
		"正常结束":  {unconfirmed, agentruntime.Done{}, nil, chat_svc.StreamDone},
		"出错":    {sent, agentruntime.ErrorEvent{Err: errors.New("boom")}, errors.New("boom"), chat_svc.StreamError},
		"回执到得晚": {"", agentruntime.Done{}, nil, chat_svc.StreamDone},
	} {
		t.Run(name, func(t *testing.T) {
			runner := newQueueRunner()
			rig, resp := startQueueTurn(t, runner)
			runner.finish <- turnEnd{stopErr: tc.err, events: []agentruntime.Event{
				agentruntime.TextDelta{Text: "answer"},
				consumedOf(
					agentruntime.ConsumedSteer{QueuedID: "q1", Text: "看图", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, deliveredImage(1)}, Note: tc.note},
					agentruntime.ConsumedSteer{QueuedID: "q2", Blocks: []blocks.ContentBlock{deliveredImage(2)}, Note: tc.note},
				),
				agentruntime.UsageUpdate{}, tc.tail,
			}}
			chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

			assert.Equal(t, []string{"user", "assistant", "user", "user"}, rig.roles())
			for i, urls := range map[int][]string{2: {"data:image/png;base64,AQ=="}, 3: {"data:image/png;base64,Ag=="}} {
				row := rig.reloaded(t, i)
				assert.Equal(t, urls, imageURLs(row))
				assert.Equal(t, tc.note, row.Note)
			}
			taken := rig.streamEvents(chat_svc.StreamSteerConsumed)
			require.Len(t, taken, 1)
			assert.Equal(t, []string{"q1", "q2"}, taken[0].QueuedIDs)
			require.Len(t, taken[0].UserMessages, 2)
			assert.Equal(t, tc.note, taken[0].UserMessages[1].Note)
			assert.Nil(t, taken[0].AssistantMessage)
			ends := rig.streamEvents(tc.end)
			require.Len(t, ends, 1)
			assert.Equal(t, resp.AssistantMessageID, ends[0].Message.ID)
			assert.Equal(t, "answer", ends[0].Message.Blocks[0].Text)
		})
	}
}

// Given 轮末报告了一条插话、同时还排着一条完成后发送的，When 后者作为下一轮发出，
// Then 界面按先后收到两条：先是报告的那条，再是下一轮的提问。
func TestSend_ReportedMessagePrecedesTheNextTurn(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	_, err := rig.svc.Enqueue(rig.ctx, &chat_svc.EnqueueRequest{SessionID: 100, Text: "然后做这个", Mode: afterMode})
	require.NoError(t, err)
	runner.finish <- turnEnd{events: []agentruntime.Event{
		agentruntime.TextDelta{Text: "answer"},
		consumedOf(agentruntime.ConsumedSteer{QueuedID: "q", Text: "插一句", Note: agentruntime.SteerNoteUnconfirmed}),
	}}
	runner.waitTurn(t)
	runner.finish <- turnEnd{events: []agentruntime.Event{agentruntime.TextDelta{Text: "next"}}}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)

	assert.Equal(t, []string{"user", "assistant", "user", "user", "assistant"}, rig.roles())
	taken := rig.streamEvents(chat_svc.StreamSteerConsumed)
	require.Len(t, taken, 2)
	texts := make([]string, 0, 2)
	for _, m := range taken[1].UserMessages {
		texts = append(texts, m.Blocks[0].Text)
	}
	assert.Equal(t, []string{"插一句", "然后做这个"}, texts, "两条都接在刚收口的回复之后，先后不能反")
}

// drivenRunner 的一轮由测试逐条喂事件。
type drivenRunner struct {
	events chan agentruntime.Event
	// result 由测试在关事件流之前填；nil = 正常结束。
	result *agentruntime.RunResult
}

func (*drivenRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *drivenRunner) Run(context.Context, agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	if r.result != nil {
		return r.events, r.result, nil
	}
	return r.events, &agentruntime.RunResult{}, nil
}

// Given 引擎确认读到了插话、模型还没开口，When 这一轮安静地往下跑，
// Then 插话不等模型开口就写进对话。
func TestSend_DeliveredMessageDoesNotWaitForTheModelToSpeak(t *testing.T) {
	runner := &drivenRunner{events: make(chan agentruntime.Event, 4)}
	rig := newLeftoverRig(t, engine_profile_entity.TypeClaudeCode, runner)
	resp, err := rig.svc.Send(rig.ctx, &chat_svc.SendRequest{SessionID: 100, AgentID: 7, Text: "hi"})
	require.NoError(t, err)
	runner.events <- agentruntime.TextDelta{Text: "before"}
	runner.events <- consumedOf(agentruntime.ConsumedSteer{QueuedID: "q", Text: "插一句"})

	assert.Eventually(t, func() bool { return len(rig.roles()) == 4 }, 5*time.Second, 5*time.Millisecond)
	runner.events <- agentruntime.TextDelta{Text: "after"}
	close(runner.events)
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	assert.Equal(t, []string{"user", "assistant", "user", "assistant"}, rig.roles())
}

// Given 一条带注记、只有图片的插话，When 改写它重发，
// Then 图片还在，注记不跟过去：它这回是正常的一轮提问。
func TestEdit_DeliveredImageOnlyMessageKeepsTheImageButNotTheNote(t *testing.T) {
	runner := newQueueRunner()
	rig, resp := startQueueTurn(t, runner)
	runner.finish <- turnEnd{events: []agentruntime.Event{consumedOf(agentruntime.ConsumedSteer{
		QueuedID: "q", Blocks: []blocks.ContentBlock{deliveredImage(1)}, Note: agentruntime.SteerNoteUnconfirmed,
	})}}
	chat_svc.WaitForStreamForTest(rig.svc, resp.AssistantMessageID)
	delivered := rig.created[2]
	require.Equal(t, agentruntime.SteerNoteUnconfirmed, rig.reloaded(t, 2).Note)
	delivered.ForkAnchor = "cc-uuid"
	rig.message.EXPECT().Find(gomock.Any(), delivered.ID).Return(&delivered, nil).AnyTimes()
	rig.message.EXPECT().DeleteFromSeq(gomock.Any(), int64(100), delivered.Seq).Return(int64(1), nil)

	edited, err := rig.svc.Edit(rig.ctx, &chat_svc.EditRequest{SessionID: 100, MessageID: delivered.ID, Text: "看这张"})
	require.NoError(t, err)
	runner.waitTurn(t)
	runner.finish <- turnEnd{}
	chat_svc.WaitForStreamForTest(rig.svc, edited.AssistantMessageID)

	row := rig.reloaded(t, 3)
	assert.Equal(t, "看这张", row.Blocks[0].Text)
	assert.Equal(t, []string{"data:image/png;base64,AQ=="}, imageURLs(row))
	assert.Empty(t, row.Note)
}

// Given 最后一条回复之后跟着一条轮末才报告的插话，When 从这条回复分叉，
// Then 分叉得成，那条插话属于这一轮，连同图片与注记一起过去。
func TestFork_ReplyFollowedByAReportedMessage(t *testing.T) {
	m := setupChatTest(t)
	f := newForkFixture(t)
	f.at = f.msgs[5]
	stamped := `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"AQ=="},"note":"unconfirmed","sourceDevice":"sha256:phone"}}]`
	f.msgs = append(f.msgs, &chat_entity.Message{ID: 107, SessionID: 100, Role: "user", Seq: 7, BlocksJSON: stamped})
	expectForkReads(m, m.ctx, f)
	expectForkBackend(m, m.ctx, f.sess, engine_profile_entity.TypeClaudeCode)
	created, copied := expectForkWrites(t, m, 900)

	_, err := m.svc.Fork(m.ctx, &chat_svc.ForkRequest{SessionID: f.sess.ID, MessageID: f.at.ID})
	require.NoError(t, err)
	assert.Empty(t, created.PendingForkAnchor, "整段派生")
	require.Len(t, *copied, 7)
	assert.Equal(t, stamped, (*copied)[6].BlocksJSON)
}
