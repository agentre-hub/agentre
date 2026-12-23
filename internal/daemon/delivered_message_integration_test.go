package daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// deliveredMessageRunner 的第一轮停在 before 之后，收到插话时按 after 收场；之后的每一轮只说一句。
type deliveredMessageRunner struct {
	before []agentruntime.Event
	after  func(agentruntime.ConsumedSteer) []agentruntime.Event
	// hold 为真时插话不进当前轮，轮末经 DrainPending 交回。
	hold bool

	mu   sync.Mutex
	live chan agentruntime.Event
	held []agentruntime.ConsumedSteer
	runs []agentruntime.RunRequest
}

func (*deliveredMessageRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{capability.CapImageInput: true}}
}

func (r *deliveredMessageRunner) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runs = append(r.runs, req)
	ch := make(chan agentruntime.Event, 16)
	if len(r.runs) > 1 {
		ch <- agentruntime.TextDelta{Text: "next turn"}
		close(ch)
		return ch, &agentruntime.RunResult{}, nil
	}
	for _, ev := range r.before {
		ch <- ev
	}
	r.live = ch
	return ch, &agentruntime.RunResult{}, nil
}

func (r *deliveredMessageRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hold {
		r.held = append(r.held, req.Consumed())
	}
	for _, ev := range r.after(req.Consumed()) {
		r.live <- ev
	}
	close(r.live)
	return agentruntime.SteerReceipt{}, nil
}

func (r *deliveredMessageRunner) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	held := r.held
	r.held = nil
	return held
}

func (*deliveredMessageRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

const (
	storedShot  = `{"type":"image","data":{"media_type":"image/png","source":{"inline":"U0hPVA=="}}}`
	peerStamped = `"sourceDevice":"` + string(rigDeviceFingerprint) + `","sourceDeviceName":"test-mac"`
)

func shotBlock() blocks.ImageBlock {
	return blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("SHOT")}}
}

// runDelivered 跑一轮、发一条插话，交回桌面端收到的持久帧与 agentred 库里最终的 rows 行。
func runDelivered(t *testing.T, rt *deliveredMessageRunner, sid int64, req agentruntime.SteerRequest, rows int) ([]agentruntime.Event, []*transcript_entity.Message) {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	events, _ := rig.startRun(t, sid)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, sid, req)))
	got := drainRuntimeEvents(t, events, 5*time.Second)

	settled := func() []*transcript_entity.Message { return daemonMessages(t, rig.d, convID(sid)) }
	assert.Eventually(t, func() bool { return len(settled()) == rows }, 5*time.Second, 20*time.Millisecond)
	messages := settled()
	require.Len(t, messages, rows, daemonRoleSummary(messages))
	for i, m := range messages {
		assert.Eventually(t, func() bool { return daemonMessageFrameSeqs(t, rig.d, m.SessionID, m.ID) > 0 },
			5*time.Second, 20*time.Millisecond, "第 %d 行（%s）的持久帧要取号发布", i, m.Role)
	}
	return got, messages
}

// Given agentred 上跑着一轮，对端插了一条只有图片的消息，When 引擎在轮中读走它并接着往下说，
// Then agentred 的转录里有这张图与它的来源，发给桌面端的持久帧也认得出这是一条新消息。
func TestIntegration_DeliveredImageOnlyMessage_KeepsItsImageAndSource(t *testing.T) {
	rt := &deliveredMessageRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		after: func(st agentruntime.ConsumedSteer) []agentruntime.Event {
			return []agentruntime.Event{agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}, agentruntime.TextDelta{Text: "after"}}
		},
	}
	got, messages := runDelivered(t, rt, 801, agentruntime.SteerRequest{
		QueuedID: "q-1", Blocks: []blocks.ContentBlock{shotBlock(), shotBlock()},
	}, 4)

	assert.Equal(t, "user", messages[2].Role)
	assert.Equal(t, `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"U0hPVA=="},`+peerStamped+`}},`+storedShot+`]`,
		messages[2].BlocksJSON)
	assert.Equal(t, `[{"type":"text","data":{"text":"after"}}]`, messages[3].BlocksJSON)

	var images []agentruntime.ImageBlockEvent
	for _, ev := range got {
		if img, ok := ev.(agentruntime.ImageBlockEvent); ok {
			images = append(images, img)
		}
	}
	assert.Equal(t, []agentruntime.ImageBlockEvent{
		{MediaType: "image/png", Inline: []byte("SHOT"), StartsMessage: true, SourceDevice: rigDeviceFingerprint, SourceDeviceName: "test-mac"},
		{MediaType: "image/png", Inline: []byte("SHOT")},
	}, images)
}

// Given 引擎到这一轮结束才报告插话（没有读取回执），When 这一轮收口，
// Then 插话带着图片与注记落在回复之后，后面没有空的回复。
func TestIntegration_MessageReportedAtTurnEnd_KeepsItsNoteWithoutAnEmptyReply(t *testing.T) {
	for note, tail := range map[agentruntime.SteerNote]agentruntime.Event{
		agentruntime.SteerNoteUnconfirmed:    agentruntime.Done{},
		agentruntime.SteerNoteSentBeforeStop: agentruntime.ErrorEvent{Err: agentruntime.ErrAborted},
		"":                                   agentruntime.Done{},
	} {
		t.Run("note="+string(note), func(t *testing.T) {
			rt := &deliveredMessageRunner{
				before: []agentruntime.Event{agentruntime.TextDelta{Text: "answer"}},
				after: func(st agentruntime.ConsumedSteer) []agentruntime.Event {
					st.Note = note
					return []agentruntime.Event{agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}, tail}
				},
			}
			_, messages := runDelivered(t, rt, 802, agentruntime.SteerRequest{
				QueuedID: "q-1", Text: "看图", Blocks: []blocks.ContentBlock{blocks.TextBlock{Text: "看图"}, shotBlock()},
			}, 3)

			assert.Equal(t, `[{"type":"text","data":{"text":"answer"}}]`, messages[1].BlocksJSON)
			stamp := peerStamped
			if note != "" {
				stamp = `"note":"` + string(note) + `",` + stamp
			}
			assert.Equal(t, "user", messages[2].Role)
			assert.Equal(t, `[{"type":"text","data":{`+stamp+`,"text":"看图"}},`+storedShot+`]`, messages[2].BlocksJSON)
		})
	}
}

// Given 一条只有图片的插话没赶上这一轮，When agentred 把它续成下一轮，
// Then 那一轮的用户行就是这张图，来源照旧，引擎也收到它。
func TestIntegration_LeftoverImageOnlyMessage_OpensTheNextTurnWithItsImage(t *testing.T) {
	rt := &deliveredMessageRunner{
		hold:   true,
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "answer"}},
		after:  func(agentruntime.ConsumedSteer) []agentruntime.Event { return nil },
	}
	_, messages := runDelivered(t, rt, 803, agentruntime.SteerRequest{QueuedID: "q-1", Blocks: []blocks.ContentBlock{shotBlock()}}, 4)

	assert.Equal(t, `[{"type":"image","data":{"media_type":"image/png","source":{"inline":"U0hPVA=="},`+peerStamped+`}}]`, messages[2].BlocksJSON)
	assert.Equal(t, "assistant", messages[3].Role)
	require.Len(t, rt.runs, 2)
	assert.Equal(t, []blocks.ContentBlock{shotBlock()}, rt.runs[1].UserBlocks)
}
