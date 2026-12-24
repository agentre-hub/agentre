package openclaw

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

// 这里的帧照 OpenClaw 2026.12.18 实测的录：testdata/background_command.jsonl 是其中一次的原样
// （标识换成占位）。实测到的规律：命令转后台后，会话记录里 backgroundProcessCount 加一；它跑完时
// 广播 sessions.processes.changed，等会话空下来，网关为每条命令各开一个 run；停掉一个 run，它
// 转到后台的命令也被停掉，之后没有 run；网关那一轮在跑时发来的消息排在它后面，按自己的 runId 跑。

const backgroundSession = 73

// backgroundChat 是一条有后台命令的会话，附带宿主对自主续轮的订阅。
type backgroundChat struct {
	*steerGateway
	auto <-chan agentruntime.AutonomousTurn
}

func newBackgroundChat(t *testing.T) *backgroundChat {
	t.Helper()
	previous := sessionUsagePollInterval
	sessionUsagePollInterval = time.Millisecond
	t.Cleanup(func() { sessionUsagePollInterval = previous })
	g := newSteerGateway(t)
	g.addMethods = []string{sessionDescribeMethod, chatHistoryMethod}
	c := &backgroundChat{steerGateway: g}
	t.Cleanup(func() { c.closeSession(t) })
	return c
}

type runningTurn struct {
	events <-chan agentruntime.Event
	result *agentruntime.RunResult
	err    error
}

func (c *backgroundChat) begin(ctx context.Context, text string) <-chan runningTurn {
	done := make(chan runningTurn, 1)
	req := c.request(backgroundSession)
	req.UserText = text
	go func() {
		events, result, err := c.rt.Run(ctx, req)
		done <- runningTurn{events, result, err}
	}()
	return done
}

// turn 发起用户的一轮并等它在跑。
func (c *backgroundChat) turn(t *testing.T, text string) runningTurn {
	t.Helper()
	done := c.begin(context.Background(), text)
	require.Equal(t, text, c.Prompt(t).Text)
	turn := waitTurn(t, done)
	if c.auto == nil {
		src, ok := any(c.rt).(agentruntime.AutonomousTurnSource)
		require.True(t, ok, "the runtime must offer the gateway's own runs as autonomous turns")
		c.auto = src.AutonomousTurns(backgroundSession)
	}
	return turn
}

func waitTurn(t *testing.T, done <-chan runningTurn) runningTurn {
	t.Helper()
	select {
	case turn := <-done:
		require.NoError(t, turn.err)
		return turn
	case <-time.After(steerWait):
		t.Fatal("the turn never started")
		return runningTurn{}
	}
}

// toBackground 让当前 run 的 exec 转到后台。
func (c *backgroundChat) toBackground() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.background++
	c.agent(c.run, "command_output", map[string]any{
		"phase": "end", "toolCallId": "call", "name": "exec", "status": "failed",
		"output": "Command still running (session warm-basil:f9a1842580f5, pid 1047), times out in 29m58s.\nInterrupted by a new message.",
	})
}

// commandExits 让一条后台命令跑完；网关要等会话空下来才为它开 run。
func (c *backgroundChat) commandExits() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.background--
	c.processesChanged()
}

func (c *backgroundChat) processesChanged() {
	c.event("sessions.processes.changed", map[string]any{"sessionKey": runtimeAdoptedSessionKey(backgroundSession), "agentId": "main"})
}

// gatewayRun 让网关为一条跑完的命令开一个 run。
func (c *backgroundChat) gatewayRun(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.run = &steerGatewayRun{id: id, sessionKey: runtimeAdoptedSessionKey(backgroundSession), background: true}
	c.agent(c.run, "run_status", map[string]any{"phase": "preparing_workspace"})
	c.agent(c.run, "lifecycle", map[string]any{"phase": "start"})
}

// spend 让当前 run 写下一条带用量和 runId 的助手消息。
func (c *backgroundChat) spend(input int64, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(c.history) + 1
	c.history = append(c.history, map[string]any{
		"role": "assistant", "model": "m", "timestamp": 1000 + n, "usage": map[string]any{"input": input},
		"content":    []any{map[string]any{"type": "text", "text": text}},
		"__openclaw": map[string]any{"id": fmt.Sprintf("msg-%d", n), "seq": n, "runId": c.run.id},
	})
}

func (c *backgroundChat) nextAuto(t *testing.T) agentruntime.AutonomousTurn {
	t.Helper()
	select {
	case turn, ok := <-c.auto:
		require.True(t, ok, "the autonomous turn channel closed")
		assert.Equal(t, "background_task", turn.Trigger)
		assert.Empty(t, turn.Queued, "the gateway's run belongs to no user message")
		assert.NotZero(t, turn.TurnToken)
		return turn
	case <-time.After(steerWait):
		t.Fatal("no autonomous turn")
		return agentruntime.AutonomousTurn{}
	}
}

func (c *backgroundChat) noAuto(t *testing.T) {
	t.Helper()
	select {
	case turn, ok := <-c.auto:
		if ok {
			t.Fatalf("unexpected autonomous turn %+v", turn)
		}
	default:
	}
}

func (c *backgroundChat) closeSession(t *testing.T) {
	t.Helper()
	closer, ok := any(c.rt).(agentruntime.SessionCloser)
	require.True(t, ok, "the runtime must release a session it keeps a connection for")
	closer.CloseSession(context.Background(), backgroundSession)
}

func (c *backgroundChat) counts() (connections, open int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connections, c.open
}

func (c *backgroundChat) requireDisconnected(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { _, open := c.counts(); return open == 0 }, steerWait, time.Millisecond,
		"the connection must be released")
}

// requireConnected 看一小段时间：连接一直留着，也没有多出来的。
func (c *backgroundChat) requireConnected(t *testing.T) {
	t.Helper()
	require.Never(t, func() bool { _, open := c.counts(); return open != 1 }, 50*time.Millisecond, time.Millisecond,
		"the connection must stay while a command is pending")
}

func eventsText(events []agentruntime.Event) string {
	var text strings.Builder
	for _, ev := range events {
		if delta, ok := ev.(agentruntime.TextDelta); ok {
			text.WriteString(delta.Text)
		}
	}
	return text.String()
}

func spentIn(events []agentruntime.Event) map[string]int64 {
	out := map[string]int64{}
	for _, ev := range events {
		if report, ok := ev.(agentruntime.UsageReported); ok {
			for _, e := range report.Entries {
				out[e.DedupeID] += e.Tokens.Input
			}
		}
	}
	return out
}

func readRecording(t *testing.T) []openclawgateway.Event {
	t.Helper()
	raw, err := os.ReadFile("testdata/background_command.jsonl")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	out := make([]openclawgateway.Event, 0, len(lines))
	for _, line := range lines {
		var frame struct {
			Event   string          `json:"event"`
			Payload json.RawMessage `json:"payload"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &frame))
		out = append(out, openclawgateway.Event{Name: frame.Event, Payload: frame.Payload})
	}
	return out
}

func TestRunOpenedByTheGatewayIsAnAutonomousTurn_Recorded(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "RUNTOOLS go")
	c.mu.Lock()
	replacer := strings.NewReplacer("RUN-USER", c.run.id, "SESSION", c.run.sessionKey)
	for _, frame := range readRecording(t) {
		switch {
		case frame.Name == "sessions.processes.changed":
			c.background--
		case strings.Contains(string(frame.Payload), "Command still running"):
			c.background++
		}
		c.seq++
		c.write(map[string]any{
			"type": "event", "event": frame.Name, "seq": c.seq, "payload": json.RawMessage(replacer.Replace(string(frame.Payload))),
		})
	}
	c.mu.Unlock()

	mine := collectRuntimeEvents(t, turn.events)
	assert.Contains(t, eventsText(mine), "Also say BANANA.")
	assert.NotContains(t, eventsText(mine), "failures already recovered from")
	require.NoError(t, turn.result.StopErr)

	auto := c.nextAuto(t)
	theirs := collectRuntimeEvents(t, auto.Events)
	assert.Equal(t, "DONE. last input: seded results, and failures already recovered from; do not recap them or "+
		"announce that nothing changed. If no user-facing update is needed, reply NO_REPLY only.", eventsText(theirs))
	assert.Equal(t, agentruntime.Done{}, theirs[len(theirs)-1])
	require.NoError(t, auto.Result.StopErr)
	assert.Equal(t, turn.result.ProviderSessionID, auto.Result.ProviderSessionID)
	c.requireDisconnected(t)
	connections, _ := c.counts()
	assert.Equal(t, 1, connections)
	c.noAuto(t)
}

func TestRunOpenedByTheGatewayCarriesItsWholeOutput(t *testing.T) {
	c := newBackgroundChat(t)
	assert.True(t, c.rt.Capabilities().Has(capability.CapAutonomousTurn))
	turn := c.turn(t, "work")
	c.toBackground()
	c.spend(1, "bye")
	c.Finish(t)
	mine := collectRuntimeEvents(t, turn.events)
	c.requireConnected(t)
	c.noAuto(t)

	c.commandExits()
	c.gatewayRun("own-1")
	c.mu.Lock()
	c.agent(c.run, "thinking", map[string]any{"delta": "hmm"})
	c.agent(c.run, "tool", map[string]any{"phase": "start", "name": "read", "toolCallId": "t1", "args": map[string]any{"path": "/a"}})
	c.agent(c.run, "tool", map[string]any{"phase": "result", "name": "read", "toolCallId": "t1", "result": "ok"})
	c.mu.Unlock()
	c.say("finished")
	c.spend(10, "finished")
	auto := c.nextAuto(t)
	c.Fail(t)
	theirs := collectRuntimeEvents(t, auto.Events)

	assert.Equal(t, map[string]int64{"openclaw:msg:" + turn.result.ProviderSessionID + ":msg-1": 1}, spentIn(mine))
	assert.Equal(t, map[string]int64{"openclaw:msg:" + turn.result.ProviderSessionID + ":msg-2": 10}, spentIn(theirs))
	assert.Contains(t, theirs, agentruntime.Event(agentruntime.ThinkingDelta{Text: "hmm"}))
	assert.Contains(t, theirs, agentruntime.Event(agentruntime.ToolCall{ID: "t1", Name: "read", Input: json.RawMessage(`{"path":"/a"}`)}))
	assert.Contains(t, theirs, agentruntime.Event(agentruntime.ToolResult{ToolCallID: "t1", Content: "ok"}))
	assert.Equal(t, "finished", eventsText(theirs))
	require.ErrorContains(t, auto.Result.StopErr, "model unavailable")
	c.requireDisconnected(t)
}

// 两条命令都在轮次结束之前跑完了，各自还是有一轮。
func TestEveryBackgroundCommandGetsItsTurn(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.commandExits()
	c.toBackground()
	c.commandExits()
	c.say("still talking")
	c.Finish(t)
	assert.Equal(t, "still talking", eventsText(collectRuntimeEvents(t, turn.events)))
	for _, id := range []string{"own-1", "own-2"} {
		c.requireConnected(t)
		c.gatewayRun(id)
		c.say(id)
		auto := c.nextAuto(t)
		c.Finish(t)
		// 实测：网关收拾那条命令的记录时还会再说一次，不是又有命令跑完了。
		c.mu.Lock()
		c.processesChanged()
		c.mu.Unlock()
		assert.Equal(t, id, eventsText(collectRuntimeEvents(t, auto.Events)))
	}
	c.requireDisconnected(t)
}

func TestConnectionClosesWhenNothingIsInTheBackground(t *testing.T) {
	for name, act := range map[string]func(c *backgroundChat){
		"no command at all": func(*backgroundChat) {},
		// 命令刚起就被新消息打断，没有转到后台。
		"a command that was interrupted": func(c *backgroundChat) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.agent(c.run, "command_output", map[string]any{
				"phase": "end", "toolCallId": "call", "name": "exec", "status": "failed", "output": "Interrupted by a new message.",
			})
		},
		"a command that finished in the turn": func(c *backgroundChat) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.agent(c.run, "command_output", map[string]any{
				"phase": "end", "toolCallId": "call", "name": "exec", "status": "completed", "exitCode": 0, "output": "AAA\n",
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newBackgroundChat(t)
			turn := c.turn(t, "work")
			act(c)
			c.Finish(t)
			collectRuntimeEvents(t, turn.events)
			c.requireDisconnected(t)
			c.noAuto(t)
		})
	}
}

// 输出的措辞换了也认得出来：会话记录里还有命令在跑。
func TestBackgroundCommandIsKnownFromTheSessionRecord(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.mu.Lock()
	c.background++
	c.agent(c.run, "command_output", map[string]any{
		"phase": "end", "toolCallId": "call", "name": "exec", "status": "failed", "output": "Moved to the background.",
	})
	c.mu.Unlock()
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	c.requireConnected(t)
	c.commandExits()
	c.gatewayRun("own-1")
	c.say("finished")
	auto := c.nextAuto(t)
	c.Finish(t)
	assert.Equal(t, "finished", eventsText(collectRuntimeEvents(t, auto.Events)))
	c.requireDisconnected(t)
}

// 停掉一轮，它转到后台的命令也被网关停掉，不会再有 run：不留着连接等。
func TestStoppingTheTurnReleasesItsBackgroundCommands(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	stopped := make(chan error, 1)
	go func() {
		_, err := c.rt.Abort(context.Background(), backgroundSession, 0)
		stopped <- err
	}()
	c.Stopped(t)
	require.NoError(t, <-stopped)
	collectRuntimeEvents(t, turn.events)
	require.ErrorIs(t, turn.result.StopErr, agentruntime.ErrAborted)
	c.requireDisconnected(t)
	c.noAuto(t)
}

func TestUserTurnWhileTheConnectionWaits(t *testing.T) {
	c := newBackgroundChat(t)
	first := c.turn(t, "work")
	c.toBackground()
	c.spend(1, "bye")
	c.Finish(t)
	collectRuntimeEvents(t, first.events)
	c.requireConnected(t)

	second := c.turn(t, "meanwhile")
	c.commandExits()
	c.say("answer")
	c.spend(10, "answer")
	c.Finish(t)
	mine := collectRuntimeEvents(t, second.events)
	assert.Equal(t, "answer", eventsText(mine))
	require.NoError(t, second.result.StopErr)
	c.requireConnected(t)

	c.gatewayRun("own-1")
	c.say("finished")
	c.spend(100, "finished")
	auto := c.nextAuto(t)
	c.Finish(t)
	theirs := collectRuntimeEvents(t, auto.Events)
	assert.Equal(t, "finished", eventsText(theirs))
	assert.Equal(t, map[string]int64{"openclaw:msg:" + second.result.ProviderSessionID + ":msg-2": 10}, spentIn(mine))
	assert.Equal(t, map[string]int64{"openclaw:msg:" + second.result.ProviderSessionID + ":msg-3": 100}, spentIn(theirs))
	c.requireDisconnected(t)
	connections, _ := c.counts()
	assert.Equal(t, 1, connections)
	assert.Len(t, c.sent(sessionSubscribeMethod), 1)
}

// 实测：命令刚跑完、网关正要开 run 的当口，用户的消息会被并进那个 run，回答就算到了它头上。点名
// followup 才各跑各的。
func TestUserMessageIsNotAbsorbedByTheGatewayRun(t *testing.T) {
	c := newBackgroundChat(t)
	first := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, first.events)
	c.requireConnected(t)
	c.commandExits()
	c.mu.Lock()
	c.due = true
	c.mu.Unlock()

	done := c.begin(context.Background(), "meanwhile")
	select {
	case run := <-c.prompts:
		assert.Equal(t, "meanwhile", run.msg.Text)
	case <-time.After(steerWait):
		t.Fatal("the gateway got no prompt")
	}
	second := waitTurn(t, done)
	c.mu.Lock()
	assert.Empty(t, c.absorbed)
	c.due = false
	c.mu.Unlock()
	c.say("mine")
	c.Finish(t)
	assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, second.events)))
	c.gatewayRun("own-1")
	c.say("theirs")
	auto := c.nextAuto(t)
	c.Finish(t)
	assert.Equal(t, "theirs", eventsText(collectRuntimeEvents(t, auto.Events)))
	c.requireDisconnected(t)
	sent := c.sent(chatSendMethod)
	require.Len(t, sent, 2)
	assert.NotContains(t, sent[0], "queueMode", "nothing was pending")
}

// 网关的那一轮已经开始、它的帧却是在用户的一轮期间到的：不算到用户的消息上，也不丢。
func TestGatewayRunSeenDuringAUserTurnIsSetAside(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.commandExits()
	c.say("mine")
	c.mu.Lock()
	own := &steerGatewayRun{id: "own-1", sessionKey: c.run.sessionKey}
	c.agent(own, "lifecycle", map[string]any{"phase": "start"})
	c.agent(own, "assistant", map[string]any{"delta": "theirs"})
	c.agent(own, "lifecycle", map[string]any{"phase": "end"})
	c.chat(own, "final")
	c.mu.Unlock()
	c.Finish(t)
	assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, turn.events)))
	auto := c.nextAuto(t)
	assert.Equal(t, "theirs", eventsText(collectRuntimeEvents(t, auto.Events)))
	c.requireDisconnected(t)
}

func TestUserTurnWhileTheGatewayRuns(t *testing.T) {
	c := newBackgroundChat(t)
	first := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, first.events)
	c.commandExits()
	c.gatewayRun("own-1")
	auto := c.nextAuto(t)
	c.say("theirs ")

	done := c.begin(context.Background(), "meanwhile")
	require.Never(t, func() bool { return len(done) > 0 }, 50*time.Millisecond, time.Millisecond, "the gateway's run goes first")
	c.say("only")
	c.Finish(t)
	assert.Equal(t, "theirs only", eventsText(collectRuntimeEvents(t, auto.Events)))
	require.NoError(t, auto.Result.StopErr)

	require.Equal(t, "meanwhile", c.Prompt(t).Text)
	second := waitTurn(t, done)
	c.say("mine")
	c.Finish(t)
	assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, second.events)))
	require.NoError(t, second.result.StopErr)
	c.requireDisconnected(t)
	c.noAuto(t)
}

func TestCancelledWhileTheGatewayRuns(t *testing.T) {
	c := newBackgroundChat(t)
	first := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, first.events)
	c.commandExits()
	c.gatewayRun("own-1")
	auto := c.nextAuto(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := c.begin(ctx, "meanwhile")
	cancel()
	select {
	case turn := <-done:
		require.ErrorIs(t, turn.err, agentruntime.ErrAborted)
	case <-time.After(steerWait):
		t.Fatal("a stopped turn must not wait for the gateway's run")
	}
	c.say("theirs")
	c.Finish(t)
	assert.Equal(t, "theirs", eventsText(collectRuntimeEvents(t, auto.Events)))
	c.requireDisconnected(t)
	assert.Len(t, c.sent(chatSendMethod), 1, "the stopped message was never sent")
}

func TestStoppingTheGatewayRun(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	_, err := c.rt.Abort(context.Background(), backgroundSession, 0)
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn, "waiting for a command is not a turn")

	c.commandExits()
	c.gatewayRun("own-1")
	auto := c.nextAuto(t)
	outcome, err := c.rt.Abort(context.Background(), backgroundSession, turn.result.TurnToken)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindNone, outcome.TurnKind, "the token of the finished turn")
	outcome, err = c.rt.Abort(context.Background(), backgroundSession, auto.TurnToken)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.TurnKindAutonomous, outcome.TurnKind)
	assert.Equal(t, "own-1", (<-c.stops)["runId"])
	// 实测：停掉网关自己的 run，先到的是带 aborted 的 error，不是 end。
	c.mu.Lock()
	c.agent(c.run, "lifecycle", map[string]any{
		"phase": "error", "error": "The request that owns this command was stopped", "aborted": true, "stopReason": "aborted",
	})
	c.chat(c.run, "aborted")
	c.mu.Unlock()
	collectRuntimeEvents(t, auto.Events)
	require.ErrorIs(t, auto.Result.StopErr, agentruntime.ErrAborted)
	c.requireDisconnected(t)
}

// 网关那一轮在跑时收下的消息，恰好有一个去处：没赶上就随下一轮发出。宿主一拿到这一轮就能插话。
func TestMessageSentIntoTheGatewayRun(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	c.commandExits()
	c.gatewayRun("own-1")
	auto := c.nextAuto(t)
	receipt, err := c.rt.Steer(context.Background(), backgroundSession, agentruntime.SteerRequest{QueuedID: "m", Text: "hello", Mode: insert})
	require.NoError(t, err)
	assert.Equal(t, insertedReceipt, receipt)
	c.Finish(t)
	for _, ev := range collectRuntimeEvents(t, auto.Events) {
		_, consumed := ev.(agentruntime.SteerConsumed)
		assert.False(t, consumed, "nobody read it")
	}
	batch := c.rt.DrainPending(context.Background(), backgroundSession)
	require.Len(t, batch, 1)
	assert.Equal(t, "m", batch[0].QueuedID)
	assert.Empty(t, c.owned, "the gateway must not answer it on its own as well")
}

func TestReleasingTheWaitingConnection(t *testing.T) {
	for name, release := range map[string]func(t *testing.T, c *backgroundChat){
		"the session is closed": func(t *testing.T, c *backgroundChat) { c.closeSession(t) },
		"the app shuts down": func(t *testing.T, c *backgroundChat) {
			closer, ok := any(c.rt).(agentruntime.AllSessionsCloser)
			require.True(t, ok)
			closer.CloseAllSessions(context.Background())
		},
	} {
		for _, running := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, gateway run in flight: %v", name, running), func(t *testing.T) {
				c := newBackgroundChat(t)
				turn := c.turn(t, "work")
				c.toBackground()
				c.Finish(t)
				collectRuntimeEvents(t, turn.events)
				c.requireConnected(t)
				if running {
					c.commandExits()
					c.gatewayRun("own-1")
					auto := c.nextAuto(t)
					defer func() {
						collectRuntimeEvents(t, auto.Events)
						require.Error(t, auto.Result.StopErr)
					}()
				}
				release(t, c)
				c.requireDisconnected(t)
				require.Eventually(t, func() bool {
					select {
					case _, ok := <-c.auto:
						return !ok
					default:
						return false
					}
				}, steerWait, time.Millisecond, "the subscription ends with the session")
				assert.Empty(t, c.sent("chat.abort"), "the gateway keeps managing its own work")
			})
		}
	}
}

func TestClosingTheSessionDuringItsTurnKeepsNoConnection(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.closeSession(t)
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	c.requireDisconnected(t)
}

func TestChangedEngineProfileReleasesTheWaitingConnection(t *testing.T) {
	c, other := newBackgroundChat(t), newSteerGateway(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	c.requireConnected(t)

	otherConfig, err := other.rt.resolver.ResolveOpenClawConfig(context.Background(), nil)
	require.NoError(t, err)
	c.rt.SetConfigResolver(ConfigResolverFunc(func(context.Context, *engine_profile_entity.Backend) (openclawgateway.Config, error) {
		return otherConfig, nil
	}))
	done := c.begin(context.Background(), "elsewhere")
	select {
	case run := <-other.prompts:
		assert.Equal(t, "elsewhere", run.msg.Text)
	case <-time.After(steerWait):
		t.Fatal("the turn must run on the new gateway")
	}
	second := waitTurn(t, done)
	c.requireDisconnected(t)
	other.Finish(t)
	collectRuntimeEvents(t, second.events)
}

func TestLostConnectionWhileWaiting(t *testing.T) {
	start := func(t *testing.T) (*backgroundChat, runningTurn) {
		c := newBackgroundChat(t)
		turn := c.turn(t, "work")
		c.toBackground()
		c.spend(1, "bye")
		c.Finish(t)
		collectRuntimeEvents(t, turn.events)
		c.requireConnected(t)
		return c, turn
	}
	reconnected := func(t *testing.T, c *backgroundChat) {
		t.Helper()
		require.Eventually(t, func() bool { return len(c.sent(sessionSubscribeMethod)) == 2 }, steerWait, time.Millisecond,
			"the subscription belongs to the connection and must be renewed")
		connections, open := c.counts()
		assert.Equal(t, 2, connections, "one reconnect, not a busy loop")
		assert.Equal(t, 1, open)
	}
	t.Run("the run comes after the reconnect", func(t *testing.T) {
		c, _ := start(t)
		c.mu.Lock()
		c.drop()
		c.mu.Unlock()
		reconnected(t, c)
		c.commandExits()
		c.gatewayRun("own-1")
		c.say("finished")
		auto := c.nextAuto(t)
		c.Finish(t)
		assert.Equal(t, "finished", eventsText(collectRuntimeEvents(t, auto.Events)))
		c.requireDisconnected(t)
	})
	t.Run("the run came and went meanwhile", func(t *testing.T) {
		c, turn := start(t)
		c.mu.Lock()
		c.drop()
		c.mu.Unlock()
		c.commandExits()
		c.gatewayRun("own-1")
		c.spend(10, "finished")
		c.Finish(t)
		c.mu.Lock()
		c.waitStatus = "ok"
		c.mu.Unlock()
		auto := c.nextAuto(t)
		theirs := collectRuntimeEvents(t, auto.Events)
		reconnectedText := eventsText(theirs)
		assert.Equal(t, "finished", reconnectedText)
		assert.Equal(t, map[string]int64{"openclaw:msg:" + turn.result.ProviderSessionID + ":msg-2": 10}, spentIn(theirs))
		require.NoError(t, auto.Result.StopErr)
		c.requireDisconnected(t)
	})
	t.Run("a user turn is sent before the reconnect", func(t *testing.T) {
		c, _ := start(t)
		c.mu.Lock()
		c.drop()
		c.mu.Unlock()
		second := c.turn(t, "meanwhile")
		c.say("mine")
		c.Finish(t)
		assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, second.events)))
		c.commandExits()
		c.gatewayRun("own-1")
		c.say("theirs")
		auto := c.nextAuto(t)
		c.Finish(t)
		assert.Equal(t, "theirs", eventsText(collectRuntimeEvents(t, auto.Events)))
		c.requireDisconnected(t)
	})
}

// 连接在一轮开起来的途中断掉：消息确定没发出去时换一条连接再开一次；可能已经发出去的不重发。
func TestConnectionDropsAsATurnStarts(t *testing.T) {
	// dropAt 让网关收到 method 之后不应答就断开；times 是断几次。
	dropAt := func(c *backgroundChat, method string, times int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.beforeReply = func(g *steerGateway, got string, _ map[string]any) {
			if got == method && times > 0 {
				times--
				g.drop()
			}
		}
	}
	messages := func(c *backgroundChat) (texts []any) {
		for _, params := range c.sent(chatSendMethod) {
			texts = append(texts, params["message"])
		}
		return texts
	}
	waiting := func(t *testing.T) *backgroundChat {
		c := newBackgroundChat(t)
		turn := c.turn(t, "work")
		c.toBackground()
		c.Finish(t)
		collectRuntimeEvents(t, turn.events)
		c.requireConnected(t)
		return c
	}

	t.Run("the waiting connection, before the message left", func(t *testing.T) {
		c := waiting(t)
		dropAt(c, "exec.approval.list", 1)
		second := c.turn(t, "meanwhile")
		c.say("mine")
		c.Finish(t)
		assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, second.events)))
		require.NoError(t, second.result.StopErr)
		assert.Equal(t, []any{"work", "meanwhile"}, messages(c))
		connections, _ := c.counts()
		assert.Equal(t, 2, connections)

		c.commandExits()
		c.gatewayRun("own-1")
		c.say("theirs")
		auto := c.nextAuto(t)
		c.Finish(t)
		assert.Equal(t, "theirs", eventsText(collectRuntimeEvents(t, auto.Events)))
		c.requireDisconnected(t)
	})
	for _, method := range []string{"exec.approval.list", sessionSubscribeMethod, chatHistoryMethod} {
		t.Run("a new connection, during "+method, func(t *testing.T) {
			c := newBackgroundChat(t)
			dropAt(c, method, 1)
			turn := c.turn(t, "hello")
			c.say("hi")
			c.Finish(t)
			assert.Equal(t, "hi", eventsText(collectRuntimeEvents(t, turn.events)))
			assert.Equal(t, []any{"hello"}, messages(c))
			c.requireDisconnected(t)
			connections, _ := c.counts()
			assert.Equal(t, 2, connections)
		})
	}
	t.Run("after the message left", func(t *testing.T) {
		c := waiting(t)
		dropAt(c, chatSendMethod, 1)
		second := c.turn(t, "meanwhile")
		require.Eventually(t, func() bool { return len(c.sent(sessionSubscribeMethod)) == 2 }, steerWait, time.Millisecond)
		c.say("mine")
		c.Finish(t)
		assert.Equal(t, "mine", eventsText(collectRuntimeEvents(t, second.events)))
		assert.Equal(t, []any{"work", "meanwhile"}, messages(c), "the gateway may have it: never sent twice")
	})
	t.Run("the new connection drops too", func(t *testing.T) {
		c := newBackgroundChat(t)
		dropAt(c, "exec.approval.list", 100)
		select {
		case turn := <-c.begin(context.Background(), "hello"):
			require.ErrorIs(t, turn.err, openclawgateway.ErrDisconnected)
		case <-time.After(steerWait):
			t.Fatal("the turn neither started nor failed")
		}
		c.requireDisconnected(t)
		connections, _ := c.counts()
		assert.Equal(t, 2, connections, "one more try, not a loop")
		assert.Empty(t, messages(c))
	})
	t.Run("stopped while the connection drops", func(t *testing.T) {
		c := newBackgroundChat(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		c.beforeReply = func(g *steerGateway, _ string, _ map[string]any) {
			cancel()
			g.drop()
		}
		select {
		case turn := <-c.begin(ctx, "hello"):
			require.ErrorIs(t, turn.err, agentruntime.ErrAborted)
		case <-time.After(steerWait):
			t.Fatal("the turn neither started nor stopped")
		}
		c.requireDisconnected(t)
		assert.Empty(t, messages(c))
	})
}

// 只认网关自己开的 run：别的客户端在同一条会话上发起的不算。
func TestOtherClientsRunsAreNotShown(t *testing.T) {
	c := newBackgroundChat(t)
	turn := c.turn(t, "work")
	c.toBackground()
	c.Finish(t)
	collectRuntimeEvents(t, turn.events)
	c.mu.Lock()
	key := runtimeAdoptedSessionKey(backgroundSession)
	c.event("session.message", map[string]any{"sessionKey": key, "message": map[string]any{"role": "user", "idempotencyKey": "elsewhere:user"}})
	c.mu.Unlock()
	c.gatewayRun("elsewhere")
	c.say("not ours")
	c.Finish(t)
	c.commandExits()
	c.gatewayRun("own-1")
	c.say("ours")
	auto := c.nextAuto(t)
	c.Finish(t)
	assert.Equal(t, "ours", eventsText(collectRuntimeEvents(t, auto.Events)))
	c.requireDisconnected(t)
}
