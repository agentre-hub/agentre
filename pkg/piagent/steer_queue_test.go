package piagent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startStreamingTurn(t *testing.T, ctx context.Context, prompt string) (*Stream, *streamingRPCReader, *captureProc) {
	t.Helper()
	reader := newStreamingRPCReader()
	client, proc := newStreamingCaptureClient(reader)
	t.Cleanup(reader.Close)
	s, err := client.Stream(ctx, prompt)
	require.NoError(t, err)
	reader.Push(`{"type":"response","command":"prompt","success":true}`)
	return s, reader, proc
}

func frameTypes(t *testing.T, proc *captureProc) []string {
	t.Helper()
	frames := stdinFrames(t, proc.stdin.String())
	types := make([]string, 0, len(frames))
	for _, frame := range frames {
		types = append(types, frame["type"].(string))
	}
	return types
}

// 只发 abort 的话，Pi 会把排队的消息写进对话，下一轮模型照样去做。
func TestStreamClearsTheQueueBeforeEveryAbort(t *testing.T) {
	stops := map[string]func(*Stream, context.CancelFunc) error{
		"interrupt": func(s *Stream, _ context.CancelFunc) error { return s.Interrupt(context.Background()) },
		"the turn context is canceled": func(_ *Stream, cancel context.CancelFunc) error {
			cancel()
			return nil
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s, _, proc := startStreamingTurn(t, ctx, "work")
			require.NoError(t, stop(s, cancel))
			assert.Eventually(t, func() bool {
				types := frameTypes(t, proc)
				return len(types) == 5 && types[3] == "clear_queue" && types[4] == "abort"
			}, settlementTerminalTimeout, time.Millisecond, "frames: %v", frameTypes(t, proc))
		})
	}
}

const (
	steerQueued  = `{"type":"response","command":"steer","success":true,"data":{"disposition":"queued"}}`
	settledFrame = `{"type":"agent_settled"}`
	statsFrame   = `{"id":"final-session-stats","type":"response","command":"get_session_stats","success":true,"data":{}}`
	answering    = `{"type":"message_start","message":{"role":"assistant","content":[]}}`
	stepEnded    = `{"type":"turn_end","message":{},"toolResults":[]}`
)

func queueFrame(texts ...string) string {
	return marshalFrame(map[string]any{"type": "queue_update", "steering": append([]string{}, texts...), "followUp": []string{}})
}

func clearedFrame(steering []string, followUp ...string) string {
	return marshalFrame(map[string]any{"type": "response", "command": "clear_queue", "success": true,
		"data": map[string]any{"steering": steering, "followUp": append([]string{}, followUp...)}})
}

func echoFrame(text string) string {
	return marshalFrame(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": text}})
}

func marshalFrame(frame any) string {
	data, err := json.Marshal(frame)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// steerRig 按用例给的帧应答一条正在跑的流。
type steerRig struct {
	*Stream
	t      *testing.T
	reader *streamingRPCReader
	proc   *captureProc
	sent   int
}

func newSteerRig(t *testing.T, prompt string) *steerRig {
	s, reader, proc := startStreamingTurn(t, context.Background(), prompt)
	return &steerRig{Stream: s, t: t, reader: reader, proc: proc, sent: 3}
}

// awaitCommand 等流写出下一条命令。
func (r *steerRig) awaitCommand(command string) map[string]any {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return len(frameTypes(r.t, r.proc)) > r.sent }, settlementTerminalTimeout, time.Millisecond, "no %s", command)
	frame := stdinFrames(r.t, r.proc.stdin.String())[r.sent]
	r.sent++
	require.Equal(r.t, command, frame["type"])
	return frame
}

// answer 发起一条命令，等它写出去后喂回应答。
func (r *steerRig) answer(command string, run func(), frames ...string) map[string]any {
	r.t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); run() }()
	frame := r.awaitCommand(command)
	r.reader.Push(frames...)
	select {
	case <-done:
	case <-time.After(settlementTerminalTimeout):
		r.t.Fatalf("%s did not return", command)
	}
	return frame
}

func (r *steerRig) steer(msg SteerMessage, frames ...string) (frame map[string]any, err error) {
	r.t.Helper()
	frame = r.answer("steer", func() { err = r.Steer(context.Background(), msg) }, frames...)
	return frame, err
}

func (r *steerRig) clear(frames ...string) (removed []QueuedMessage, err error) {
	r.t.Helper()
	r.answer("clear_queue", func() { removed, err = r.ClearQueue(context.Background()) }, frames...)
	return removed, err
}

// readIDs 收尾并交回整轮里回显的编号；空串是没认出来的（开轮那句、扩展发的）。
func (r *steerRig) readIDs() []string {
	r.t.Helper()
	r.reader.Push(settledFrame, statsFrame)
	var ids []string
	for _, ev := range collectUntilTerminal(r.t, r.Stream) {
		if ev.Kind == EventUserMessage {
			ids = append(ids, ev.QueuedID)
		}
	}
	return ids
}

func TestSteer_CarriesImages(t *testing.T) {
	r := newSteerRig(t, "work")
	frame, err := r.steer(SteerMessage{ID: "a", Text: "look", Images: []Image{{Data: []byte{1, 2, 3}, MimeType: "image/png"}}}, queueFrame("look"), steerQueued)
	require.NoError(t, err)
	assert.Equal(t, "look", frame["message"])
	assert.Equal(t, []any{map[string]any{"type": "image", "data": "AQID", "mimeType": "image/png"}}, frame["images"])
}

func TestSteer_RecognizesTheEchoOfEachMessage(t *testing.T) {
	image := []Image{{Data: []byte{1}, MimeType: "image/png"}}
	t.Run("identical texts resolve in order", func(t *testing.T) {
		r := newSteerRig(t, "work")
		for i, id := range []string{"a", "b"} {
			_, err := r.steer(SteerMessage{ID: id, Text: "again"}, queueFrame([]string{"again", "again"}[:i+1]...), steerQueued)
			require.NoError(t, err)
		}
		r.reader.Push(echoFrame("work"), queueFrame("again"), echoFrame("again"), queueFrame(), echoFrame("again"))
		assert.Equal(t, []string{"", "a", "b"}, r.readIDs())
	})
	t.Run("pi expanded the text", func(t *testing.T) {
		r := newSteerRig(t, "work")
		_, err := r.steer(SteerMessage{ID: "a", Text: "/review"}, queueFrame("Review the diff."), steerQueued)
		require.NoError(t, err)
		r.reader.Push(echoFrame("work"), queueFrame(), echoFrame("Review the diff."))
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
	t.Run("pi appended notes about a resized image", func(t *testing.T) {
		r := newSteerRig(t, "work")
		_, err := r.steer(SteerMessage{ID: "a", Text: "look", Images: image}, queueFrame("look"), steerQueued)
		require.NoError(t, err)
		r.reader.Push(echoFrame("work"), queueFrame(), echoFrame("look\n\n[resized]"))
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
	t.Run("the prompt has the same text", func(t *testing.T) {
		r := newSteerRig(t, "go on")
		_, err := r.steer(SteerMessage{ID: "a", Text: "go on"}, queueFrame("go on"), steerQueued)
		require.NoError(t, err)
		r.reader.Push(queueFrame(), echoFrame("go on"))
		_, err = r.steer(SteerMessage{ID: "b", Text: "then stop"}, queueFrame("then stop"), steerQueued)
		require.NoError(t, err)
		r.reader.Push(echoFrame("go on"))
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
	t.Run("a pi extension queued its own message first", func(t *testing.T) {
		r := newSteerRig(t, "work")
		_, err := r.steer(SteerMessage{ID: "a", Text: "mine"}, queueFrame("from an extension"), queueFrame("from an extension", "mine"), steerQueued)
		require.NoError(t, err)
		r.reader.Push(echoFrame("work"), queueFrame("mine"), echoFrame("from an extension"), queueFrame(), echoFrame("mine"))
		assert.Equal(t, []string{"", "", "a"}, r.readIDs())
	})
	t.Run("a pi without queue_update", func(t *testing.T) {
		r := newSteerRig(t, "work")
		for _, id := range []string{"a", "b"} {
			_, err := r.steer(SteerMessage{ID: id, Text: "same"}, steerQueued)
			require.NoError(t, err)
		}
		r.reader.Push(echoFrame("work"), echoFrame("same"), echoFrame("unknown"), echoFrame("same"))
		assert.Equal(t, []string{"", "a", "", "b"}, r.readIDs())
	})
	t.Run("a pi extension handled it without queueing", func(t *testing.T) {
		r := newSteerRig(t, "work")
		_, err := r.steer(SteerMessage{ID: "a", Text: "!mute"}, echoFrame("work"), `{"type":"response","command":"steer","success":true,"data":{"disposition":"handled"}}`)
		require.NoError(t, err)
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
}

// Pi 拒收一条插话（例如扩展命令）不是这一轮出错。
func TestSteer_RejectionLeavesTheTurnRunning(t *testing.T) {
	r := newSteerRig(t, "work")
	_, err := r.steer(SteerMessage{ID: "a", Text: "/ext"}, `{"type":"response","command":"steer","success":false,"error":"Extension command cannot be queued"}`)
	require.ErrorIs(t, err, ErrSteerRejected)
	r.reader.Push(echoFrame("work"), echoFrame("/ext"))
	assert.Equal(t, []string{"", ""}, r.readIDs())
	assert.NoError(t, r.Err())
}

func TestClearQueue_ReturnsWhatPiWillNoLongerRead(t *testing.T) {
	queueTwo := func(t *testing.T, texts ...string) *steerRig {
		r := newSteerRig(t, "work")
		r.reader.Push(echoFrame("work"), answering)
		for i, id := range []string{"a", "b"} {
			_, err := r.steer(SteerMessage{ID: id, Text: texts[i]}, queueFrame(texts[:i+1]...), steerQueued)
			require.NoError(t, err)
		}
		return r
	}
	t.Run("a message read on the way is not in it", func(t *testing.T) {
		r := queueTwo(t, "same", "same")
		removed, err := r.clear(queueFrame("same"), queueFrame(), clearedFrame([]string{"same"}), echoFrame("same"))
		require.NoError(t, err)
		assert.Equal(t, []QueuedMessage{{ID: "b", Text: "same"}}, removed)
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
	t.Run("messages from pi extensions come back as text", func(t *testing.T) {
		r := queueTwo(t, "one", "two")
		r.reader.Push(queueFrame("one", "two", "theirs"))
		removed, err := r.clear(queueFrame(), clearedFrame([]string{"one", "two", "theirs"}, "later"))
		require.NoError(t, err)
		assert.Equal(t, []QueuedMessage{{ID: "a", Text: "one"}, {ID: "b", Text: "two"}, {Text: "theirs"}, {Text: "later", FollowUp: true}}, removed)
	})
	// 两步之间 Pi 可能已经取走队首，clear_queue 仍把它列为已移除，随后却照样读到它。
	t.Run("between steps it waits to see what is read", func(t *testing.T) {
		r := queueTwo(t, "one", "two")
		removed, err := r.clear(stepEnded, queueFrame(), clearedFrame([]string{"one", "two"}), echoFrame("one"), answering)
		require.NoError(t, err)
		assert.Equal(t, []QueuedMessage{{ID: "b", Text: "two"}}, removed)
		assert.Equal(t, []string{"", "a"}, r.readIDs())
	})
	t.Run("between steps with nothing taken", func(t *testing.T) {
		r := queueTwo(t, "one", "two")
		removed, err := r.clear(stepEnded, queueFrame(), clearedFrame([]string{"one", "two"}), answering)
		require.NoError(t, err)
		assert.Len(t, removed, 2)
	})
	t.Run("not while pi compacts between steps", func(t *testing.T) {
		r := queueTwo(t, "one", "two")
		r.reader.Push(stepEnded, `{"type":"compaction_start","reason":"threshold"}`, preSettlementBarrierFrame())
		collectUntilPreSettlementBarrier(t, r.Stream)
		_, err := r.ClearQueue(context.Background())
		require.ErrorIs(t, err, ErrQueueBusy)
		assert.Len(t, frameTypes(t, r.proc), r.sent, "nothing was sent")
	})
	t.Run("an older pi does not know the command", func(t *testing.T) {
		r := queueTwo(t, "one", "two")
		require.True(t, r.CanClearQueue())
		_, err := r.clear(`{"type":"response","command":"clear_queue","success":false,"error":"Unknown command: clear_queue"}`)
		require.ErrorIs(t, err, ErrClearQueueUnsupported)
		assert.False(t, r.CanClearQueue())
		_, err = r.ClearQueue(context.Background())
		require.ErrorIs(t, err, ErrClearQueueUnsupported)
		r.reader.Push(queueFrame("two"), echoFrame("one"), queueFrame(), echoFrame("two"))
		assert.Equal(t, []string{"", "a", "b"}, r.readIDs())
		assert.NoError(t, r.Err())
	})
}

func TestQueueCommands_WhenTheTurnIsOver(t *testing.T) {
	t.Run("an unanswered steer is reported as such", func(t *testing.T) {
		r := newSteerRig(t, "work")
		_, err := r.steer(SteerMessage{ID: "a", Text: "late"}, settledFrame, statsFrame)
		require.ErrorIs(t, err, ErrQueueUnanswered)
	})
	t.Run("nothing is written after a stop", func(t *testing.T) {
		r := newSteerRig(t, "work")
		require.NoError(t, r.Interrupt(context.Background()))
		require.ErrorIs(t, r.Steer(context.Background(), SteerMessage{ID: "a", Text: "late"}), ErrTurnOver)
		assert.Equal(t, []string{"clear_queue", "abort"}, frameTypes(t, r.proc)[3:])
	})
	// 紧跟在 steer 后面的 clear_queue 会先生效，所以先等 steer 的应答。
	t.Run("a stop waits for a steer on its way", func(t *testing.T) {
		r := newSteerRig(t, "work")
		steered, stopped := make(chan error, 1), make(chan error, 1)
		go func() { steered <- r.Steer(context.Background(), SteerMessage{ID: "a", Text: "x"}) }()
		r.awaitCommand("steer")
		go func() { stopped <- r.Interrupt(context.Background()) }()
		require.Eventually(t, func() bool {
			r.steers.mu.Lock()
			defer r.steers.mu.Unlock()
			return r.steers.over
		}, settlementTerminalTimeout, time.Millisecond)
		assert.Len(t, frameTypes(t, r.proc), r.sent)
		r.reader.Push(queueFrame("x"), steerQueued)
		require.NoError(t, <-steered)
		require.NoError(t, <-stopped)
		r.awaitCommand("clear_queue")
		r.awaitCommand("abort")
	})
	t.Run("a stop does not wait forever", func(t *testing.T) {
		r := newSteerRig(t, "work")
		go func() { _ = r.Steer(context.Background(), SteerMessage{ID: "a", Text: "x"}) }()
		r.awaitCommand("steer")
		require.NoError(t, r.Interrupt(context.Background()))
		r.awaitCommand("clear_queue")
		r.awaitCommand("abort")
	})
}
