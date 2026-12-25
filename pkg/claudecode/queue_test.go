package claudecode

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const queueTestWait = 3 * time.Second

// queueCLI 是由测试逐帧驱动的假 CLI:expect 取下一条 stdin 帧,emit 写 stdout 帧。帧的形状
// 与顺序按真 CLI 2.1.356 的实测结论构造(见 docs/specs/2026-12-23-running-message-delivery.md);
// 后台任务与子代理的帧沿用 session_test.go 的抓帧。
type queueCLI struct {
	t    *testing.T
	sess *Session
	in   chan string
	out  chan string
	quit chan struct{}
}

func newQueueCLI(t *testing.T) *queueCLI {
	t.Helper()
	c := &queueCLI{t: t, in: make(chan string, 16), out: make(chan string), quit: make(chan struct{})}
	c.sess = newSession(newPipeProcess(t, context.Background(), c.run), nil, "")
	go c.sess.readLoop()
	t.Cleanup(func() { _ = c.sess.Close(context.Background()) })
	return c
}

func (c *queueCLI) run(stdin io.Reader, stdout io.Writer) {
	eof := make(chan struct{})
	go func() {
		defer close(eof)
		sc := bufio.NewScanner(stdin)
		for sc.Scan() {
			c.in <- sc.Text()
		}
	}()
	for {
		select {
		case line := <-c.out:
			writeFrame(stdout, "%s", line)
		case <-c.quit:
			return
		case <-eof:
			return
		}
	}
}

func (c *queueCLI) emit(lines ...string) {
	c.t.Helper()
	for _, line := range lines {
		select {
		case c.out <- line:
		case <-time.After(queueTestWait):
			c.t.Fatalf("session stopped reading before %s", line)
		}
	}
}

func (c *queueCLI) expect() map[string]any {
	c.t.Helper()
	select {
	case line := <-c.in:
		var f map[string]any
		require.NoError(c.t, json.Unmarshal([]byte(line), &f))
		return f
	case <-time.After(queueTestWait):
		c.t.Fatal("nothing was written to stdin")
		return nil
	}
}

func (c *queueCLI) turn(prompt string) <-chan Event {
	c.t.Helper()
	ch, err := c.sess.Turn(context.Background(), prompt)
	require.NoError(c.t, err)
	return ch
}

func (c *queueCLI) enqueue(uuid, text string, p QueuePriority) {
	c.t.Helper()
	require.NoError(c.t, c.sess.Enqueue(context.Background(), uuid, text, nil, p))
	c.expect()
}

func (c *queueCLI) nextAutoTurn() *AutoTurn {
	c.t.Helper()
	select {
	case at := <-c.sess.AutonomousTurns():
		require.NotNil(c.t, at, "session ended without another turn")
		return at
	case <-time.After(queueTestWait):
		c.t.Fatal("the turn the CLI opened never surfaced")
		return nil
	}
}

// receive 限时取一个值;关闭的 channel 交回 ok=false。
func receive[T any](t *testing.T, ch <-chan T) (T, bool) {
	t.Helper()
	select {
	case v, ok := <-ch:
		return v, ok
	case <-time.After(queueTestWait):
		t.Fatal("nothing arrived in time")
		panic("unreachable")
	}
}

// startedTurn 起一轮并走到「正在跑」:init 已到、首段正文已出。
func (c *queueCLI) startedTurn(prompt string) <-chan Event {
	c.t.Helper()
	ch := c.turn(prompt)
	c.expect()
	c.emit(initFrame, textFrame("working"))
	return ch
}

const (
	initFrame       = `{"type":"system","subtype":"init","session_id":"s","cwd":"/tmp","model":"m","tools":[]}`
	resultFrame     = `{"type":"result","subtype":"success","is_error":false,"num_turns":1,"duration_api_ms":5,"result":"","session_id":"s"}`
	compactingFrame = `{"type":"system","subtype":"status","status":"compacting","session_id":"s"}`
	boundaryFrame   = `{"type":"system","subtype":"compact_boundary","session_id":"s","compact_metadata":{"trigger":"manual","pre_tokens":10}}`
	bgDoneFrame     = `{"type":"system","subtype":"task_notification","task_id":"bg1","tool_use_id":"tu-bg","status":"completed","output_file":"/tmp/tasks/bg1.output","summary":"done"}`
)

func textFrame(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":"m-%s","content":[{"type":"text","text":%q}]},"parent_tool_use_id":null}`, text, text)
}

func replayFrame(uuid, text string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":%q}]},"session_id":"s","parent_tool_use_id":null,"uuid":%q,"isReplay":true}`, text, uuid)
}

func resultFor(uuids ...string) string {
	list, _ := json.Marshal(uuids)
	return strings.TrimSuffix(resultFrame, "}") + `,"user_message_uuids":` + string(list) + `}`
}

func toolUseFrame(id, name string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":"m-%s","content":[{"type":"tool_use","id":%q,"name":%q,"input":{}}]},"parent_tool_use_id":null}`, id, id, name)
}

func toolResultFrame(id string, failed bool) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"out","is_error":%t}]},"parent_tool_use_id":null}`, id, failed)
}

// trace 把一轮事件压成便于整体比对的一行行:正文原样,其余写种类与编号。
func trace(t *testing.T, ch <-chan Event) []string {
	t.Helper()
	out := []string{}
	deadline := time.After(queueTestWait)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			switch ev.Kind {
			case EventTextDelta:
				out = append(out, ev.Text)
			case EventQueuedMessageConsumed:
				out = append(out, "consumed:"+ev.MessageUUID)
			case EventPreToolUse, EventPostToolUse, EventTaskNotification:
				out = append(out, string(ev.Kind)+":"+ev.Tool.ID)
			default:
				out = append(out, string(ev.Kind))
			}
		case <-deadline:
			t.Fatalf("turn never ended; got %v", out)
		}
	}
}

func TestQueue_Enqueue_WritesUUIDPriorityAndImages(t *testing.T) {
	for _, tc := range []struct {
		priority QueuePriority
		origin   any
	}{
		{PriorityNext, nil},
		{PriorityLater, nil},
		// 只有标明是用户本人的 now 才会把命令转到后台,否则 CLI 直接中止它。
		{PriorityNow, map[string]any{"kind": "human"}},
	} {
		t.Run(string(tc.priority), func(t *testing.T) {
			c := newQueueCLI(t)
			require.NoError(t, c.sess.Enqueue(context.Background(), "u1", "look",
				[]Image{{Data: []byte("png"), MediaType: "image/png"}}, tc.priority))
			f := c.expect()
			assert.Equal(t, "user", f["type"])
			assert.Equal(t, "u1", f["uuid"])
			assert.Equal(t, string(tc.priority), f["priority"])
			assert.Equal(t, tc.origin, f["origin"])
			content := f["message"].(map[string]any)["content"].([]any)
			require.Len(t, content, 2)
			assert.Equal(t, "image", content[0].(map[string]any)["type"])
			assert.Equal(t, "look", content[1].(map[string]any)["text"])
		})
	}
}

func TestQueue_Enqueue_RejectsWhatItCannotTrack(t *testing.T) {
	c := newQueueCLI(t)
	ctx := context.Background()
	c.enqueue("u1", "a", PriorityLater)
	assert.Error(t, c.sess.Enqueue(ctx, "", "a", nil, PriorityNext), "没有编号就认不出回执")
	assert.Error(t, c.sess.Enqueue(ctx, "u1", "b", nil, PriorityNext), "编号重复会把两条消息认成一条")
	assert.Error(t, c.sess.Enqueue(ctx, "u2", "b", nil, "soon"))
	require.NoError(t, c.sess.Close(ctx))
	assert.Error(t, c.sess.Enqueue(ctx, "u3", "b", nil, PriorityNext))
	assert.Equal(t, []string{"u1"}, c.sess.UnconsumedQueued(), "没写出去的消息不留在账上")
}

func TestQueue_Next_ConsumedInsideTheRunningTurn(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("tool failed=%t", failed), func(t *testing.T) {
			c := newQueueCLI(t)
			ch := c.startedTurn("go")
			c.emit(toolUseFrame("tu1", "Bash"))
			c.enqueue("u1", "stop that", PriorityNext)
			c.emit(
				toolResultFrame("tu1", failed),
				replayFrame("u1", "stop that"),
				replayFrame("u1", "stop that"),
				textFrame("ok"),
				resultFor("turn-uuid", "u1"),
			)
			assert.Equal(t, []string{"init", "working", "pre_tool_use:tu1", "post_tool_use:tu1", "consumed:u1", "ok", "done"}, trace(t, ch))
			assert.Empty(t, c.sess.UnconsumedQueued())
		})
	}
}

func TestQueue_Next_WaitsForAForegroundSubagent(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	nested := `{"type":"assistant","message":{"id":"n1","content":[{"type":"text","text":"nested"}]},"parent_tool_use_id":"agent1"}`
	c.emit(toolUseFrame("agent1", "Agent"), nested)
	c.enqueue("u1", "also this", PriorityNext)
	c.emit(nested, toolResultFrame("agent1", false), replayFrame("u1", "also this"), textFrame("ok"), resultFrame)
	assert.Equal(t, []string{
		"init", "working", "pre_tool_use:agent1", "nested", "nested", "post_tool_use:agent1", "consumed:u1", "ok", "done",
	}, trace(t, ch))
}

func TestQueue_ResultNamesAMessageThatWasNeverReplayed(t *testing.T) {
	t.Run("in the running turn", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityNext)
		c.emit(resultFor("turn-uuid", "u1"))
		assert.Equal(t, []string{"init", "working", "consumed:u1", "done"}, trace(t, ch))
	})
	t.Run("as a turn of its own", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame, initFrame, resultFor("u1"))
		trace(t, ch)
		at := c.nextAutoTurn()
		assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
		assert.Equal(t, []string{"init", "done"}, trace(t, at.Events))
	})
}

func TestQueue_LeftoverMessage_OpensATurnThatNamesIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		priority QueuePriority
		boundary []string
	}{
		{"later, replay before init", PriorityLater, []string{replayFrame("u1", "x"), initFrame}},
		{"later, init before replay", PriorityLater, []string{initFrame, replayFrame("u1", "x")}},
		{"next that missed the turn, replay before init", PriorityNext, []string{replayFrame("u1", "x"), initFrame}},
		{"next that missed the turn, init before replay", PriorityNext, []string{initFrame, replayFrame("u1", "x")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newQueueCLI(t)
			ch := c.startedTurn("go")
			c.enqueue("u1", "x", tc.priority)
			c.emit(resultFrame)
			assert.Equal(t, []string{"init", "working", "done"}, trace(t, ch))

			c.emit(tc.boundary...)
			c.emit(textFrame("answer"), resultFor("u1"))
			at := c.nextAutoTurn()
			assert.Equal(t, triggerQueuedMessage, at.Trigger)
			assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
			assert.Nil(t, at.CompletedTask)
			assert.Equal(t, []string{"init", "answer", "done"}, trace(t, at.Events))

			after := c.turn("next")
			c.expect()
			c.emit(initFrame, textFrame("fine"), resultFrame)
			assert.Equal(t, []string{"init", "fine", "done"}, trace(t, after))
		})
	}
}

func TestQueue_LaterMessages_MergedIntoOneTurn(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	for _, u := range []string{"u1", "u2", "u3"} {
		c.enqueue(u, u, PriorityLater)
	}
	c.emit(resultFrame, replayFrame("u1", "u1"), replayFrame("u2", "u2"), initFrame, replayFrame("u3", "u3"))
	trace(t, ch)
	c.emit(textFrame("all three"), resultFor("u1", "u2", "u3"))
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u1", "u2", "u3"}, at.QueuedUUIDs)
	assert.Equal(t, []string{"init", "all three", "done"}, trace(t, at.Events))
}

func TestQueue_NextMessage_ConsumedInsideAQueuedTurn(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	c.enqueue("u1", "x", PriorityLater)
	c.emit(resultFrame, initFrame, replayFrame("u1", "x"), textFrame("answer"))
	trace(t, ch)
	at := c.nextAutoTurn()
	c.enqueue("u2", "y", PriorityNext)
	c.emit(replayFrame("u2", "y"), textFrame("both"), resultFor("u1", "u2"))
	assert.Equal(t, []string{"init", "answer", "consumed:u2", "both", "done"}, trace(t, at.Events))
}

// CLI 发出模型请求时轮就该露面,不必等到首个字;但这时还说不准是不是后台任务的续轮。
func TestQueue_RequestingStatus_SurfacesOnlyAnAttributedTurn(t *testing.T) {
	const requesting = `{"type":"system","subtype":"status","status":"requesting","session_id":"s"}`
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	c.enqueue("u1", "x", PriorityLater)
	c.emit(resultFrame, bgDoneFrame, initFrame, requesting, replayFrame("u1", "x"), requesting)
	trace(t, ch)
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
	c.emit(textFrame("answer"), resultFor("u1"))
	assert.Equal(t, []string{"task_notification:tu-bg", "init", "status", "status", "answer", "done"}, trace(t, at.Events))
}

// /compact 的回执要等压缩完才来,那一轮却得在压缩开始时就露面,否则会话看起来是空闲的。
func TestQueue_Compact_RunsAloneAndSurfacesBeforeItsReplay(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	c.enqueue("u1", "/compact keep names", PriorityLater)
	c.enqueue("u2", "then this", PriorityLater)
	c.emit(resultFrame, compactingFrame)
	trace(t, ch)

	compact := c.nextAutoTurn()
	assert.Equal(t, []string{"u1"}, compact.QueuedUUIDs)
	c.emit(initFrame, boundaryFrame, replayFrame("u1", "/compact keep names"), resultFor("u1"))
	assert.Equal(t, []string{"status", "init", "compact_boundary", "done"}, trace(t, compact.Events))

	c.emit(initFrame, replayFrame("u2", "then this"), textFrame("answer"), resultFor("u2"))
	after := c.nextAutoTurn()
	assert.Equal(t, []string{"u2"}, after.QueuedUUIDs)
	assert.Equal(t, []string{"init", "answer", "done"}, trace(t, after.Events))
}

func TestQueue_Compact_StartsWhileABackgroundSubagentTalks(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	c.enqueue("u1", "/compact", PriorityLater)
	c.emit(resultFrame,
		`{"type":"assistant","message":{"id":"n","content":[{"type":"text","text":"nested"}]},"parent_tool_use_id":"agent1"}`,
		compactingFrame, initFrame, boundaryFrame, replayFrame("u1", "/compact"), resultFor("u1"))
	trace(t, ch)
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
	assert.Equal(t, []string{"status", "init", "compact_boundary", "done"}, trace(t, at.Events))
	a, _ := receive(t, c.sess.SubagentActivity())
	assert.Equal(t, []string{"nested"}, trace(t, a.Events))
}

func TestQueue_Compact_TypedAsATurnKeepsItsOwnFrames(t *testing.T) {
	c := newQueueCLI(t)
	c.enqueue("u1", "x", PriorityLater)
	c.emit(initFrame, replayFrame("u1", "x"), textFrame("answer"), resultFrame)
	trace(t, c.nextAutoTurn().Events)

	ch := c.turn("/compact")
	uuid, _ := c.expect()["uuid"].(string)
	c.enqueue("u2", "/compact", PriorityNext)
	c.emit(compactingFrame, initFrame, boundaryFrame, replayFrame(uuid, "/compact"), resultFrame)
	assert.Equal(t, []string{"status", "init", "compact_boundary", "done"}, trace(t, ch))
	assert.Equal(t, []string{"u2"}, c.sess.UnconsumedQueued())
}

func TestQueue_Now_EndsTheTurnAndOpensItsOwn(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	c.emit(toolUseFrame("tu1", "Bash"))
	c.enqueue("u1", "whenever", PriorityLater)
	c.enqueue("u2", "right now", PriorityNow)
	c.emit(toolResultFrame("tu1", false), resultFrame)
	assert.Equal(t, []string{"init", "working", "pre_tool_use:tu1", "post_tool_use:tu1", "done"}, trace(t, ch))

	c.emit(replayFrame("u2", "right now"), initFrame, textFrame("answer"), resultFor("u2"))
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u2"}, at.QueuedUUIDs)
	assert.Equal(t, []string{"init", "answer", "done"}, trace(t, at.Events))
	assert.Equal(t, []string{"u1"}, c.sess.UnconsumedQueued())
}

// 后台任务完成与排队消息同时到达:完成通知先写出来,但 CLI 先回答哪一个都可能。
func TestQueue_BackgroundTaskDone_DoesNotTradePlacesWithAQueuedTurn(t *testing.T) {
	queued := []string{initFrame, replayFrame("u1", "x"), textFrame("queued"), resultFor("u1")}
	background := []string{initFrame, replayFrame("cli-made", "<task-notification>"), textFrame("background"), resultFrame}

	t.Run("the queued message is answered first", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame, bgDoneFrame)
		c.emit(queued...)
		c.emit(background...)
		trace(t, ch)
		first := c.nextAutoTurn()
		assert.Equal(t, []string{"u1"}, first.QueuedUUIDs)
		assert.Nil(t, first.CompletedTask)
		assert.Equal(t, []string{"task_notification:tu-bg", "init", "queued", "done"}, trace(t, first.Events),
			"完成通知不能丢,派遣卡靠它翻终态")
		second := c.nextAutoTurn()
		assert.Empty(t, second.QueuedUUIDs)
		assert.Equal(t, []string{"background", "done"}, trace(t, second.Events))

		c.enqueue("u2", "y", PriorityLater)
		c.emit(replayFrame("u2", "y"), initFrame, textFrame("again"), resultFor("u2"))
		assert.Equal(t, []string{"init", "again", "done"}, trace(t, c.nextAutoTurn().Events))
	})
	t.Run("the background task is reported first", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame, bgDoneFrame)
		c.emit(background...)
		c.emit(queued...)
		trace(t, ch)
		first := c.nextAutoTurn()
		assert.Equal(t, triggerBackgroundTask, first.Trigger)
		require.NotNil(t, first.CompletedTask)
		assert.Equal(t, "tu-bg", first.CompletedTask.ToolUseID)
		assert.Empty(t, first.QueuedUUIDs)
		assert.Equal(t, []string{"init", "background", "done"}, trace(t, first.Events))
		second := c.nextAutoTurn()
		assert.Equal(t, []string{"u1"}, second.QueuedUUIDs)
		assert.Equal(t, []string{"init", "queued", "done"}, trace(t, second.Events))
	})
	t.Run("the message is queued after the notification", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.emit(resultFrame, bgDoneFrame)
		trace(t, ch)
		empty := c.nextAutoTurn()
		c.enqueue("u1", "x", PriorityNext)
		c.emit(queued...)
		c.emit(background...)
		assert.Equal(t, []string{"init"}, trace(t, empty.Events), "排队消息的正文不能算到后台任务头上")
		first := c.nextAutoTurn()
		assert.Equal(t, []string{"u1"}, first.QueuedUUIDs)
		assert.Equal(t, []string{"init", "queued", "done"}, trace(t, first.Events))
		assert.Equal(t, []string{"background", "done"}, trace(t, c.nextAutoTurn().Events))
	})
	t.Run("the task finishes inside the queued turn", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame, initFrame, replayFrame("u1", "x"), textFrame("queued"), bgDoneFrame, resultFor("u1"))
		c.emit(background...)
		trace(t, ch)
		assert.Equal(t, []string{"init", "queued", "task_notification:tu-bg", "done"}, trace(t, c.nextAutoTurn().Events))
		assert.Equal(t, []string{"background", "done"}, trace(t, c.nextAutoTurn().Events))
	})
}

func TestQueue_QueuedTurn_StartsWhileABackgroundSubagentTalks(t *testing.T) {
	nested := func(text string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"id":"n-%s","content":[{"type":"text","text":%q}]},"parent_tool_use_id":"agent1"}`, text, text)
	}
	c := newQueueCLI(t)
	activities := make(chan *SubagentActivity, 4)
	go func() {
		defer close(activities)
		for a := range c.sess.SubagentActivity() {
			activities <- a
		}
	}()
	ch := c.startedTurn("go")
	c.enqueue("u1", "x", PriorityLater)
	c.emit(toolUseFrame("agent1", "Agent"), resultFrame, nested("A"), initFrame, nested("B"), replayFrame("u1", "x"), nested("C"), textFrame("queued"), resultFor("u1"))
	trace(t, ch)
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
	assert.Equal(t, []string{"init", "queued", "done"}, trace(t, at.Events))
	var talk []string
	for range 2 {
		a, _ := receive(t, activities)
		talk = append(talk, trace(t, a.Events)...)
	}
	assert.Equal(t, "A B C", strings.Join(filterOut(talk, "init"), " "))
}

func filterOut(lines []string, drop string) []string {
	out := []string{}
	for _, l := range lines {
		if l != drop {
			out = append(out, l)
		}
	}
	return out
}

func TestQueue_UserTurn_StartedWhileMessagesArePending(t *testing.T) {
	setup := func(t *testing.T) (*queueCLI, <-chan Event, string) {
		c := newQueueCLI(t)
		first := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame)
		trace(t, first)
		ch := c.turn("mine")
		uuid, _ := c.expect()["uuid"].(string)
		return c, ch, uuid
	}
	for _, order := range []string{"init first", "replay first"} {
		start := func(uuid, text string) []string {
			if order == "init first" {
				return []string{initFrame, replayFrame(uuid, text)}
			}
			return []string{replayFrame(uuid, text), initFrame}
		}
		t.Run("queued turn runs first, "+order, func(t *testing.T) {
			c, ch, uuid := setup(t)
			require.NotEmpty(t, uuid)
			c.emit(start("u1", "x")...)
			c.emit(textFrame("queued"), resultFor("u1"))
			at := c.nextAutoTurn()
			assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
			assert.Equal(t, []string{"init", "queued", "done"}, trace(t, at.Events))
			c.emit(start(uuid, "mine")...)
			c.emit(textFrame("answer"), resultFor(uuid))
			assert.Equal(t, []string{"init", "answer", "done"}, trace(t, ch))
		})
		t.Run("user turn runs first, "+order, func(t *testing.T) {
			c, ch, uuid := setup(t)
			c.emit(start(uuid, "mine")...)
			c.emit(textFrame("answer"), resultFor(uuid))
			assert.Equal(t, []string{"init", "answer", "done"}, trace(t, ch))
			c.emit(start("u1", "x")...)
			c.emit(textFrame("queued"), resultFor("u1"))
			at := c.nextAutoTurn()
			assert.Equal(t, []string{"u1"}, at.QueuedUUIDs)
			assert.Equal(t, []string{"init", "queued", "done"}, trace(t, at.Events))
		})
	}
	t.Run("the CLI answers both in one turn", func(t *testing.T) {
		c, ch, uuid := setup(t)
		c.emit(replayFrame("u1", "x"), initFrame, replayFrame(uuid, "mine"), textFrame("both"), resultFor("u1", uuid))
		assert.Equal(t, []string{"init", "consumed:u1", "both", "done"}, trace(t, ch))
	})
	t.Run("the CLI reads the user turn inside the queued one", func(t *testing.T) {
		c, ch, uuid := setup(t)
		c.emit(initFrame, replayFrame("u1", "x"), textFrame("queued"), replayFrame(uuid, "mine"), textFrame("answer"), resultFor("u1", uuid))
		at := c.nextAutoTurn()
		assert.Equal(t, []string{"init", "queued"}, trace(t, at.Events))
		assert.Equal(t, []string{"answer", "done"}, trace(t, ch))
	})
	t.Run("a background task completes before the user turn is read", func(t *testing.T) {
		c, ch, uuid := setup(t)
		c.emit(bgDoneFrame, initFrame, replayFrame(uuid, "mine"), textFrame("answer"), resultFor(uuid))
		assert.Equal(t, []string{"task_notification:tu-bg", "init", "answer", "done"}, trace(t, ch))
	})
	t.Run("the user turn compacts before it is read", func(t *testing.T) {
		c, ch, uuid := setup(t)
		c.emit(initFrame, compactingFrame, boundaryFrame, replayFrame(uuid, "mine"), textFrame("answer"), resultFor(uuid))
		assert.Equal(t, []string{"init", "status", "compact_boundary", "answer", "done"}, trace(t, ch))
	})
	t.Run("no replay arrives before the first text", func(t *testing.T) {
		c, ch, _ := setup(t)
		c.emit(initFrame, textFrame("answer"), resultFrame)
		assert.Equal(t, []string{"init", "answer", "done"}, trace(t, ch))
	})
}

func controlReply(req map[string]any, payload string) string {
	return fmt.Sprintf(`{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":%s}}`, req["request_id"], payload)
}

type callResult[T any] struct {
	value T
	err   error
}

func async[T any](fn func() (T, error)) <-chan callResult[T] {
	ch := make(chan callResult[T], 1)
	go func() {
		v, err := fn()
		ch <- callResult[T]{v, err}
	}()
	return ch
}

func TestQueue_CancelQueued(t *testing.T) {
	cancel := func(c *queueCLI, payload string) (bool, error) {
		done := async(func() (bool, error) { return c.sess.CancelQueued(context.Background(), "u1") })
		req := c.expect()
		assert.Equal(c.t, map[string]any{"subtype": "cancel_async_message", "message_uuid": "u1"}, req["request"])
		c.emit(controlReply(req, payload))
		r, _ := receive(c.t, done)
		return r.value, r.err
	}
	t.Run("withdrawn", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		ok, err := cancel(c, `{"cancelled":true}`)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Empty(t, c.sess.UnconsumedQueued())
		c.emit(resultFrame)
		assert.Equal(t, []string{"init", "working", "done"}, trace(t, ch))
	})
	t.Run("already withdrawn by an interrupt whose reply came late", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		done := async(func() ([]string, error) { return c.sess.InterruptAll(context.Background()) })
		req := c.expect()
		r, _ := receive(t, done)
		require.ErrorIs(t, r.err, ErrInterruptPending)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":["u1"]}`), resultFrame)
		trace(t, ch)
		ok, err := cancel(c, `{"cancelled":false}`)
		require.NoError(t, err)
		assert.True(t, ok, "CLI 早已确认它不会再运行,只是调用方当时没等到")
		assert.Empty(t, c.sess.UnconsumedQueued())
	})
	t.Run("already taken by the CLI", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityNext)
		ok, err := cancel(c, `{"cancelled":false}`)
		require.NoError(t, err)
		assert.False(t, ok)
		c.emit(replayFrame("u1", "x"), textFrame("ok"), resultFrame)
		assert.Equal(t, []string{"init", "working", "consumed:u1", "ok", "done"}, trace(t, ch))
	})
}

// expire 让停止之后的等待到点;没有人在等就失败。
func expire(t *testing.T, expired chan<- time.Time) {
	t.Helper()
	select {
	case expired <- time.Time{}:
	case <-time.After(queueTestWait):
		t.Fatal("nothing was waiting for the unanswered turn")
	}
}

func TestQueue_InterruptAll(t *testing.T) {
	interrupt := func(c *queueCLI) (map[string]any, <-chan callResult[[]string]) {
		done := async(func() ([]string, error) { return c.sess.InterruptAll(context.Background()) })
		req := c.expect()
		assert.Equal(c.t, map[string]any{"subtype": "interrupt", "cancel_queued": true}, req["request"])
		return req, done
	}
	t.Run("reports what it cancelled and leaves nothing to run", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityNext)
		c.enqueue("u2", "/compact", PriorityLater)
		req, done := interrupt(c)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":["u1","u2"]}`), resultFrame)
		r, _ := receive(c.t, done)
		require.NoError(t, r.err)
		assert.Equal(t, []string{"u1", "u2"}, r.value)
		assert.Empty(t, c.sess.UnconsumedQueued())
		assert.Equal(t, []string{"init", "working", "done"}, trace(t, ch))

		next := c.turn("/compact")
		c.expect()
		c.emit(compactingFrame, initFrame, boundaryFrame, resultFrame)
		assert.Equal(t, []string{"status", "init", "compact_boundary", "done"}, trace(t, next), "已取消的 /compact 不能抢走这一轮")
		assert.Empty(t, c.sess.AutonomousTurns())
	})
	t.Run("ends a user turn the CLI had not started", func(t *testing.T) {
		c := newQueueCLI(t)
		first := c.startedTurn("go")
		c.enqueue("u1", "x", PriorityLater)
		c.emit(resultFrame, initFrame, replayFrame("u1", "x"), textFrame("queued"))
		trace(t, first)
		c.nextAutoTurn()
		ch := c.turn("mine")
		uuid, _ := c.expect()["uuid"].(string)
		req, done := interrupt(c)
		c.emit(controlReply(req, fmt.Sprintf(`{"still_queued":[],"cancelled":[%q]}`, uuid)), resultFrame)
		r, _ := receive(c.t, done)
		require.NoError(t, r.err)
		assert.Empty(t, r.value, "这个编号不是调用方给的")
		assert.Empty(t, trace(t, ch))
	})
	t.Run("ends a turn the CLI neither cancelled nor ever answers", func(t *testing.T) {
		c := newQueueCLI(t)
		expired := make(chan time.Time)
		c.sess.unansweredTurnExpired = func() <-chan time.Time { return expired }
		ch := c.turn("go")
		c.expect()
		req, done := interrupt(c)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":[]}`))
		expire(t, expired)
		r, _ := receive(c.t, done)
		require.NoError(t, r.err)
		assert.Empty(t, trace(t, ch), "CLI 是空闲的,不会再有 result 来收尾这一轮")

		next := c.turn("again")
		c.expect()
		c.emit(initFrame, textFrame("ok"), resultFrame)
		assert.Equal(t, []string{"init", "ok", "done"}, trace(t, next), "停掉的那一轮不能占着下一轮")
	})
	t.Run("leaves a turn the CLI has just started to its own result", func(t *testing.T) {
		c := newQueueCLI(t)
		expired := make(chan time.Time)
		c.sess.unansweredTurnExpired = func() <-chan time.Time { return expired }
		ch := c.turn("go")
		c.expect()
		req, done := interrupt(c)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":[]}`), initFrame)
		_, _ = receive(c.t, done)
		first, _ := receive(t, ch)
		require.Equal(t, EventInit, first.Kind)
		expire(t, expired)
		c.emit(textFrame("partial"), resultFrame)
		assert.Equal(t, []string{"partial", "done"}, trace(t, ch))
	})
	t.Run("ends a waiting turn that was sent before the queue was ever used", func(t *testing.T) {
		c := newQueueCLI(t)
		first := c.startedTurn("go")
		c.emit(resultFrame, bgDoneFrame, initFrame, textFrame("background"))
		trace(t, first)
		c.nextAutoTurn()
		ch := c.turn("mine")
		c.expect()
		req, done := interrupt(c)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":["cli-made"]}`), resultFrame)
		r, _ := receive(c.t, done)
		require.NoError(t, r.err)
		assert.Empty(t, trace(t, ch))
	})
	t.Run("a late reply still takes the messages off the queue", func(t *testing.T) {
		c := newQueueCLI(t)
		ch := c.startedTurn("go")
		c.enqueue("u1", "/compact", PriorityNext)
		req, done := interrupt(c)
		r, _ := receive(c.t, done)
		require.ErrorIs(t, r.err, ErrInterruptPending)
		c.emit(controlReply(req, `{"still_queued":[],"cancelled":["u1"]}`), resultFrame)
		trace(t, ch)
		assert.Equal(t, []string{"u1"}, c.sess.UnconsumedQueued(), "调用方没拿到这份名单,只能从这里知道它没被读")

		next := c.turn("/compact")
		c.expect()
		c.emit(compactingFrame, initFrame, resultFrame)
		assert.Equal(t, []string{"status", "init", "done"}, trace(t, next))
	})
	t.Run("rejected", func(t *testing.T) {
		c := newQueueCLI(t)
		c.enqueue("u1", "x", PriorityLater)
		req, done := interrupt(c)
		c.emit(fmt.Sprintf(`{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"nope"}}`, req["request_id"]))
		r, _ := receive(c.t, done)
		assert.ErrorContains(t, r.err, "nope")
		assert.Equal(t, []string{"u1"}, c.sess.UnconsumedQueued())
	})
}

func TestQueue_Supports_FollowsTheInitFrame(t *testing.T) {
	const feature = "interrupt_cancel_queued_v1"
	withCaps := strings.TrimSuffix(initFrame, "}") + `,"capabilities":["interrupt_receipt_v1","interrupt_cancel_queued_v1"]}`
	c := newQueueCLI(t)
	assert.False(t, c.sess.Supports(feature), "init 之前不知道")
	for _, tc := range []struct {
		init string
		want bool
	}{{withCaps, true}, {initFrame, false}} {
		ch := c.turn("go")
		c.expect()
		c.emit(tc.init, resultFrame)
		trace(t, ch)
		assert.Equal(t, tc.want, c.sess.Supports(feature))
		assert.False(t, c.sess.Supports("something_else_v1"))
	}
}

func TestQueue_CLIVersion_FollowsTheInitFrame(t *testing.T) {
	c := newQueueCLI(t)
	assert.Empty(t, c.sess.CLIVersion(), "init 之前不知道")
	ch := c.turn("go")
	c.expect()
	c.emit(strings.TrimSuffix(initFrame, "}")+`,"claude_code_version":"2.1.357"}`, resultFrame)
	trace(t, ch)
	assert.Equal(t, "2.1.357", c.sess.CLIVersion())
}

func TestQueue_ProcessExit_LeavesTheUnreadUUIDs(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.startedTurn("go")
	for _, u := range []string{"u1", "u2", "u3"} {
		c.enqueue(u, u, PriorityLater)
	}
	c.emit(resultFrame, replayFrame("u1", "u1"))
	trace(t, ch)
	close(c.quit)
	at := c.nextAutoTurn()
	assert.Equal(t, []string{"u1"}, at.QueuedUUIDs, "CLI 已经取走它,不能再当成没读过")
	assert.Empty(t, trace(t, at.Events))
	_, open := receive(t, c.sess.AutonomousTurns())
	assert.False(t, open)
	assert.Equal(t, []string{"u2", "u3"}, c.sess.UnconsumedQueued())
}

// 没人用队列的会话:写出去的帧不变,--replay-user-messages 带来的回显也不改变归属。
func TestQueue_Unused_LeavesTheSessionAsItWas(t *testing.T) {
	c := newQueueCLI(t)
	ch := c.turn("go")
	assert.Equal(t, map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "go"}}},
	}, c.expect())
	c.emit(replayFrame("cli-made", "<task-notification>"), bgDoneFrame, initFrame, textFrame("background"), resultFrame)
	at := c.nextAutoTurn()
	assert.Equal(t, triggerBackgroundTask, at.Trigger)
	assert.Equal(t, []string{"init", "background", "done"}, trace(t, at.Events))
	c.emit(initFrame, replayFrame("cli-made-2", "go"), textFrame("ok"), resultFrame)
	assert.Equal(t, []string{"init", "ok", "done"}, trace(t, ch))
}

func TestOpenSession_AsksForReplays(t *testing.T) {
	var spawned processSpec
	c := New(WithBinary("fake"), func(c *Client) {
		c.spawner = func(ctx context.Context, spec processSpec) (*process, error) {
			spawned = spec
			return newPipeProcess(t, ctx, fakeAlive), nil
		}
	})
	sess, err := c.OpenSession(context.Background())
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()
	assert.Contains(t, spawned.args, "--replay-user-messages")
	assert.NotContains(t, buildArgs(runSpec{}), "--replay-user-messages", "一次性 Stream 用不到回执")
}
