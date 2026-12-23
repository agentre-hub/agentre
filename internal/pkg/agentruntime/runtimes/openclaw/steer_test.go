package openclaw

import (
	"context"
	"testing"
	"time"

	cagoblocks "github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/openclawgateway"
)

const (
	insert    = agentruntime.DeliverInsert
	afterTurn = agentruntime.DeliverAfterTurn
	now       = agentruntime.DeliverNow
)

func TestSteerContract(t *testing.T) {
	steertest.Run(t, func(t *testing.T) steertest.Fixture {
		g := newSteerGateway(t)
		return steertest.Fixture{Runtime: g.rt, Peer: g, Request: g.request(71)}
	})
}

// 每次模型调用恰好记一笔,不论这一轮正常结束、停给重发、被用户停下还是出错。
func TestUsage_WhileMessagesAreDelivered(t *testing.T) {
	steertest.RunUsage(t, func(t *testing.T) steertest.Fixture {
		g := newSteerGateway(t)
		g.addMethods = []string{chatHistoryMethod}
		return steertest.Fixture{Runtime: g.rt, Peer: g, Request: g.request(71)}
	}, nil)
}

// steeredTurn 是一个在跑的轮次，附带它的假网关。
type steeredTurn struct {
	*steerGateway
	sid    int64
	events <-chan agentruntime.Event
	result *agentruntime.RunResult
	cancel context.CancelFunc
}

func startSteeredTurn(t *testing.T, setup ...func(*steerGateway)) *steeredTurn {
	t.Helper()
	g := newSteerGateway(t)
	for _, fn := range setup {
		fn(g)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req := g.request(72)
	req.UserText = "work"
	events, result, err := g.rt.Run(ctx, req)
	require.NoError(t, err)
	require.Equal(t, "work", g.Prompt(t).Text)
	return &steeredTurn{steerGateway: g, sid: 72, events: events, result: result, cancel: cancel}
}

func (s *steeredTurn) steer(t *testing.T, id string, mode agentruntime.DeliveryMode) agentruntime.SteerReceipt {
	t.Helper()
	receipt, err := s.rt.Steer(context.Background(), s.sid, agentruntime.SteerRequest{QueuedID: id, Text: "text-" + id, Mode: mode})
	require.NoError(t, err)
	return receipt
}

func (s *steeredTurn) queued(t *testing.T) []string {
	t.Helper()
	batch := s.rt.DrainPending(context.Background(), s.sid)
	ids := make([]string, 0, len(batch))
	for _, st := range batch {
		ids = append(ids, st.QueuedID)
	}
	return ids
}

// consumed 抽干事件流，交回送达了的编号与各自的注明。
func (s *steeredTurn) consumed(t *testing.T) map[string]agentruntime.SteerNote {
	t.Helper()
	got := map[string]agentruntime.SteerNote{}
	for _, ev := range collectRuntimeEvents(t, s.events) {
		if c, ok := ev.(agentruntime.SteerConsumed); ok {
			for _, st := range c.Steers {
				assert.NotContains(t, got, st.QueuedID, "reported twice")
				got[st.QueuedID] = st.Note
			}
		}
	}
	return got
}

func pngBlock() cagoblocks.ContentBlock {
	return cagoblocks.ImageBlock{MediaType: "image/png", Source: cagoblocks.BlobSource{Inline: []byte{1, 2, 3}}}
}

var wantAttachments = []any{map[string]any{"type": "image", "mimeType": "image/png", "fileName": "image-1.png", "content": "AQID"}}

func TestDeliveryProfile(t *testing.T) {
	want := agentruntime.DeliveryProfile{
		Modes:            []agentruntime.DeliveryMode{insert, afterTurn, now},
		NowKeepsCommands: false, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
	}
	assert.Equal(t, want, New(nil).DeliveryProfile(1))
	assert.True(t, New(nil).Capabilities().Has(capability.CapImageInput))
}

func TestRunCarriesImagesAsAttachments(t *testing.T) {
	g := newSteerGateway(t)
	req := g.request(73)
	req.UserText, req.UserBlocks = "look", []cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "look"}, pngBlock()}
	events, _, err := g.rt.Run(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, steertest.Message{Text: "look", Images: 1}, g.Prompt(t))
	g.Finish(t)
	collectRuntimeEvents(t, events)

	sent := g.sent("chat.send")
	require.Len(t, sent, 1)
	assert.Equal(t, wantAttachments, sent[0]["attachments"])
	assert.NotContains(t, sent[0], "queueMode", "an idle turn keeps the gateway's own default")
}

// 被读到的插话有它自己的 runId 与 final：回执归它，当前轮照常往下走；网关为后台命令另开的
// run 也不属于当前轮。
func TestInsertedMessageDoesNotDisturbTheRunningTurn(t *testing.T) {
	s := startSteeredTurn(t)
	s.say("before ")
	_, err := s.rt.Steer(context.Background(), s.sid, agentruntime.SteerRequest{
		QueuedID: "m", Text: "look", Mode: insert, Blocks: []cagoblocks.ContentBlock{&cagoblocks.TextBlock{Text: "look"}, pngBlock()},
	})
	require.NoError(t, err)
	assert.Equal(t, steertest.Message{Text: "look", Images: 1}, s.ReadInserted(t))
	s.mu.Lock()
	background := steerGatewayRun{id: "background-command-finished", sessionKey: s.run.sessionKey}
	s.agent(&background, "assistant", map[string]any{"delta": "FOREIGN"})
	s.agent(&background, "lifecycle", map[string]any{"phase": "end"})
	s.chat(&background, "final")
	s.mu.Unlock()
	s.say("after")
	s.Finish(t)

	got := collectRuntimeEvents(t, s.events)
	kinds := make([]agentruntime.Event, 0, len(got))
	for _, ev := range got {
		if c, ok := ev.(agentruntime.SteerConsumed); ok {
			require.Len(t, c.Steers, 1)
			assert.Equal(t, "m", c.Steers[0].QueuedID)
			assert.Len(t, c.Steers[0].Blocks, 2)
			ev = agentruntime.SteerConsumed{}
		}
		kinds = append(kinds, ev)
	}
	assert.Equal(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "before "}, agentruntime.SteerConsumed{}, agentruntime.TextDelta{Text: "after"}, agentruntime.Done{},
	}, kinds)
	assert.NoError(t, s.result.StopErr)

	sent := s.sent("chat.send")
	require.Len(t, sent, 2)
	assert.Equal(t, "steer", sent[1]["queueMode"])
	assert.Equal(t, wantAttachments, sent[1]["attachments"])
	assert.Equal(t, sent[0]["sessionKey"], sent[1]["sessionKey"])
	assert.NotEmpty(t, sent[1]["idempotencyKey"])
	assert.NotEqual(t, sent[0]["idempotencyKey"], sent[1]["idempotencyKey"])
	assert.Empty(t, s.sent("chat.abort"), "nothing was left to withdraw")
}

func TestWithdrawInsertedMessage(t *testing.T) {
	s := startSteeredTurn(t)
	s.steer(t, "a", insert)
	s.steer(t, "b", insert)
	removed, err := s.rt.CancelSteer(context.Background(), s.sid, "a")
	require.NoError(t, err)
	assert.Equal(t, []string{"a"}, removed)
	sends, aborts := s.sent("chat.send"), s.sent("chat.abort")
	require.Len(t, aborts, 1)
	assert.Equal(t, sends[1]["idempotencyKey"], aborts[0]["runId"])
	assert.Equal(t, sends[1]["sessionKey"], aborts[0]["sessionKey"])

	// 网关已经读掉了它，只是回执还没到：如实说撤不到，回执照样算数。
	s.mu.Lock()
	read := s.steers[0]
	s.steers = nil
	s.mu.Unlock()
	_, err = s.rt.CancelSteer(context.Background(), s.sid, "b")
	require.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
	s.mu.Lock()
	s.chat(&read, "final")
	s.mu.Unlock()
	s.Finish(t)
	assert.Equal(t, map[string]agentruntime.SteerNote{"b": ""}, s.consumed(t))
	assert.Empty(t, s.queued(t))
}

func TestChangeModeMovesTheMessageBetweenGatewayAndQueue(t *testing.T) {
	s := startSteeredTurn(t)
	ctx := context.Background()
	s.steer(t, "m", insert)
	receipt, err := s.rt.ChangeSteerMode(ctx, s.sid, "m", afterTurn)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: afterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true, CanSendNow: true}, receipt)
	assert.Empty(t, s.ReadInserted(t).Text, "the gateway no longer holds it")

	receipt, err = s.rt.ChangeSteerMode(ctx, s.sid, "m", insert)
	require.NoError(t, err)
	assert.Equal(t, agentruntime.SteerReceipt{Mode: insert, State: agentruntime.SteerWaitingStep, Cancellable: true, CanSendNow: true}, receipt)
	assert.Equal(t, "text-m", s.ReadInserted(t).Text)
	s.Finish(t)
	assert.Equal(t, map[string]agentruntime.SteerNote{"m": ""}, s.consumed(t))
	assert.Empty(t, s.queued(t), "not sent a second time")

	sends := s.sent("chat.send")
	require.Len(t, sends, 3)
	assert.NotEqual(t, sends[1]["idempotencyKey"], sends[2]["idempotencyKey"], "the gateway ignores a repeated key")
}

// 改成插入却没赶上这一轮的，也只发一次、只排一次。
func TestMessagesThatMissedTheTurnAreResentOnceInOrder(t *testing.T) {
	s := startSteeredTurn(t)
	s.steer(t, "a", insert)
	s.steer(t, "later", afterTurn)
	s.steer(t, "b", afterTurn)
	_, err := s.rt.ChangeSteerMode(context.Background(), s.sid, "b", insert)
	require.NoError(t, err)
	s.steer(t, "c", insert)
	s.Finish(t)
	assert.Empty(t, s.consumed(t))
	assert.Equal(t, []string{"a", "b", "c", "later"}, s.queued(t))
	s.mu.Lock()
	defer s.mu.Unlock()
	assert.Equal(t, []string{"text-a"}, s.owned, "withdrawing must not hand the gateway the next one")
	assert.Nil(t, s.run)
}

// 「立即」用在已经插进去的一条上：停下当前轮时网关手里的一起清掉，随后只重发一次。
func TestInsertedMessageSentNow(t *testing.T) {
	s := startSteeredTurn(t)
	s.steer(t, "a", insert)
	s.steer(t, "m", insert)
	s.steer(t, "later", afterTurn)
	receipt, err := s.rt.ChangeSteerMode(context.Background(), s.sid, "m", now)
	require.NoError(t, err)
	assert.Equal(t, now, receipt.Mode)
	assert.NotContains(t, s.waitStop(t), "runId", "aborting only the run would let the gateway run the inserted ones itself")
	assert.Empty(t, s.consumed(t))
	assert.True(t, s.result.Preempted)
	assert.NoError(t, s.result.StopErr)
	assert.Equal(t, []string{"a", "m"}, s.queued(t))
}

// 当前轮已经为「立即」让路结束，宿主还没取走消息时用户点了停止：消息不再发。
func TestStopAfterTheTurnMadeWayDropsTheMessage(t *testing.T) {
	s := startSteeredTurn(t)
	s.steer(t, "m", now)
	s.waitStop(t)
	assert.Empty(t, s.consumed(t))
	_, err := s.rt.Abort(context.Background(), s.sid, 0)
	require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	assert.Empty(t, s.queued(t))
}

func TestUserStopClearsWhatTheGatewayHolds(t *testing.T) {
	for name, stop := range map[string]func(*steeredTurn){
		"abort": func(s *steeredTurn) {
			_, err := s.rt.Abort(context.Background(), s.sid, 0)
			require.NoError(t, err)
		},
		// 桌面端先取消 context，Abort 可能赶不上这一轮。
		"canceled context": func(s *steeredTurn) { s.cancel() },
	} {
		t.Run(name, func(t *testing.T) {
			s := startSteeredTurn(t)
			s.steer(t, "read", insert)
			s.ReadInserted(t)
			s.steer(t, "a", insert)
			s.steer(t, "b", insert)
			stop(s)
			assert.NotContains(t, s.waitStop(t), "runId")
			assert.Equal(t, map[string]agentruntime.SteerNote{"read": ""}, s.consumed(t))
			require.Error(t, s.result.StopErr)
			assert.Empty(t, s.queued(t))
			assert.Len(t, s.sent("chat.abort"), 1)
			s.mu.Lock()
			defer s.mu.Unlock()
			assert.Nil(t, s.run)
			assert.Empty(t, s.steers)
		})
	}
}

// 没赶上这一轮、又说不清网关读没读到的：不重发，写进对话并注明。
func TestUnreadInsertedAtTurnEnd_UncertainIsNotResent(t *testing.T) {
	t.Run("the gateway cannot be asked", func(t *testing.T) {
		s := startSteeredTurn(t, func(g *steerGateway) {
			g.refuse = func(method string, _ map[string]any) string {
				if method == "chat.abort" {
					return "UNAVAILABLE"
				}
				return ""
			}
		})
		s.steer(t, "a", insert)
		s.steer(t, "b", insert)
		s.Finish(t)
		assert.Equal(t, map[string]agentruntime.SteerNote{
			"a": agentruntime.SteerNoteUnconfirmed, "b": agentruntime.SteerNoteUnconfirmed,
		}, s.consumed(t))
		assert.Empty(t, s.queued(t))
	})
	t.Run("the gateway already answered it in a run of its own", func(t *testing.T) {
		s := startSteeredTurn(t, func(g *steerGateway) {
			g.beforeReply = func(g *steerGateway, method string, params map[string]any) {
				if method == "chat.abort" && params["runId"] == g.sentRunID("text-a") {
					late := steerGatewayRun{id: g.sentRunID("text-a"), sessionKey: params["sessionKey"].(string)}
					g.agent(&late, "assistant", map[string]any{"delta": "on it"})
				}
			}
		})
		s.steer(t, "a", insert)
		s.steer(t, "b", insert)
		s.Finish(t)
		assert.Equal(t, map[string]agentruntime.SteerNote{"a": agentruntime.SteerNoteUnconfirmed}, s.consumed(t))
		assert.Equal(t, []string{"b"}, s.queued(t))
	})
	t.Run("the turn ended while disconnected", func(t *testing.T) {
		s := startSteeredTurn(t)
		s.steer(t, "a", insert)
		s.steer(t, "b", insert)
		s.mu.Lock()
		s.waitStatus = "ok"
		s.drop()
		s.next()
		s.mu.Unlock()
		assert.Equal(t, map[string]agentruntime.SteerNote{"a": agentruntime.SteerNoteUnconfirmed}, s.consumed(t))
		assert.Equal(t, []string{"b"}, s.queued(t))
	})
	t.Run("the turn failed", func(t *testing.T) {
		s := startSteeredTurn(t, func(g *steerGateway) {
			g.refuse = func(method string, _ map[string]any) string {
				if method == "chat.abort" {
					return "UNAVAILABLE"
				}
				return ""
			}
		})
		s.steer(t, "a", insert)
		s.steer(t, "later", afterTurn)
		s.Fail(t)
		assert.Equal(t, map[string]agentruntime.SteerNote{"a": agentruntime.SteerNoteSentBeforeStop}, s.consumed(t))
		assert.Empty(t, s.queued(t))
	})
}

// 应答丢了不等于没收下：回执照认；最后也弄不清它到没到，就如实注明。
func TestInsertWithoutAnAnswerStillCounts(t *testing.T) {
	for name, arrived := range map[string]bool{"it had arrived": true, "it never arrived": false} {
		t.Run(name, func(t *testing.T) {
			s := startSteeredTurn(t, func(g *steerGateway) {
				g.beforeReply = func(g *steerGateway, method string, params map[string]any) {
					if method != "chat.send" || params["queueMode"] != "steer" {
						return
					}
					if !arrived {
						g.steers = nil
					}
					g.drop()
				}
			})
			assert.Equal(t, insert, s.steer(t, "m", insert).Mode)
			require.Eventually(t, func() bool { return len(s.sent("agent.wait")) == 1 }, steerWait, time.Millisecond, "reconnected")
			want := agentruntime.SteerNoteUnconfirmed
			if arrived {
				want = ""
				assert.Equal(t, "text-m", s.ReadInserted(t).Text)
			}
			s.Finish(t)
			assert.Equal(t, map[string]agentruntime.SteerNote{"m": want}, s.consumed(t))
			assert.Empty(t, s.queued(t))
		})
	}
}

// 网关不收（例如旧版不认 queueMode）：按完成后发送收下，并照实说。
func TestInsertRefusedByTheGatewayWaitsForTheTurn(t *testing.T) {
	s := startSteeredTurn(t, func(g *steerGateway) {
		g.refuse = func(method string, params map[string]any) string {
			if method == "chat.send" && params["queueMode"] != nil {
				return "INVALID_REQUEST"
			}
			return ""
		}
	})
	assert.Equal(t, afterTurn, s.steer(t, "m", insert).Mode)
	_, err := s.rt.ChangeSteerMode(context.Background(), s.sid, "m", insert)
	require.Error(t, err)
	s.Finish(t)
	assert.Empty(t, s.consumed(t))
	assert.Equal(t, []string{"m"}, s.queued(t))
}

// 让出之后网关上没有在跑的 run，插话会自己开成一轮：扣下来，等这一轮真正结束。
func TestInsertAroundAYieldWaitsForTheTurn(t *testing.T) {
	s := startSteeredTurn(t)
	s.steer(t, "before", insert)
	s.mu.Lock()
	sessionKey := s.run.sessionKey
	s.agent(s.run, "lifecycle", yieldedEnd())
	s.next()
	s.mu.Unlock()
	require.Eventually(t, func() bool { return len(s.sent("chat.abort")) == 1 }, steerWait, time.Millisecond)
	receipt := s.steer(t, "during", insert)
	assert.Equal(t, afterTurn, receipt.Mode)
	assert.True(t, receipt.CanSendNow)

	s.mu.Lock()
	assert.Nil(t, s.run, "the gateway must not run the inserted message itself")
	follow := steerGatewayRun{id: followUpRunID(sessionKey, "child-1"), sessionKey: sessionKey}
	s.agent(&follow, "assistant", map[string]any{"delta": "child done"})
	s.agent(&follow, "lifecycle", map[string]any{"phase": "end"})
	s.mu.Unlock()
	events := collectRuntimeEvents(t, s.events)
	assert.Equal(t, []agentruntime.Event{agentruntime.TextDelta{Text: "child done"}, agentruntime.Done{}}, events)
	assert.Equal(t, []string{"before", "during"}, s.queued(t))
}

func TestSendNowWhileYieldedEndsTheTurn(t *testing.T) {
	s := startSteeredTurn(t)
	s.mu.Lock()
	s.agent(s.run, "lifecycle", yieldedEnd())
	s.next()
	s.mu.Unlock()
	require.Eventually(t, func() bool {
		_, awaiting := s.rt.activeTurnOf(s.sid).currentRun()
		return awaiting
	}, steerWait, time.Millisecond)
	s.steer(t, "m", now)
	assert.Equal(t, []agentruntime.Event{agentruntime.Done{}}, collectRuntimeEvents(t, s.events))
	assert.True(t, s.result.Preempted)
	assert.NoError(t, s.result.StopErr)
	assert.Equal(t, []string{"m"}, s.queued(t))
}

// 停不下当前轮时一切照旧：消息没有收下，插进去的仍在原处。
func TestSendNowThatCannotStopTheTurnChangesNothing(t *testing.T) {
	s := startSteeredTurn(t, func(g *steerGateway) {
		g.refuse = func(method string, _ map[string]any) string {
			if method == "chat.abort" {
				return "UNAVAILABLE"
			}
			return ""
		}
	})
	s.steer(t, "m", insert)
	_, err := s.rt.ChangeSteerMode(context.Background(), s.sid, "m", now)
	require.Error(t, err)
	_, err = s.rt.Steer(context.Background(), s.sid, agentruntime.SteerRequest{QueuedID: "n", Text: "n", Mode: now})
	require.Error(t, err)
	assert.Equal(t, insert, s.steer(t, "later", insert).Mode, "the turn still takes messages")
	assert.Equal(t, "text-m\ntext-later", s.ReadInserted(t).Text)
	s.Finish(t)
	assert.Len(t, s.consumed(t), 2)
	assert.False(t, s.result.Preempted)
	assert.Empty(t, s.queued(t))
}

// agent 方法开的轮次（admin 指定模型，或网关订阅不了会话消息）没有 queueMode。
func TestAgentMethodTurns(t *testing.T) {
	for name, setup := range map[string]func(*steerGateway){
		"admin model override": func(g *steerGateway) {
			g.scopes = append(append([]string(nil), openclawgateway.RequiredOperatorScopes...), "operator.admin")
		},
		"no session subscription": func(g *steerGateway) { g.dropMethods = []string{"sessions.messages.subscribe"} },
	} {
		t.Run(name, func(t *testing.T) {
			s := startSteeredTurn(t, setup)
			ctx := context.Background()
			assert.Equal(t, agentruntime.DeliveryProfile{Modes: []agentruntime.DeliveryMode{afterTurn, now}}, s.rt.DeliveryProfile(s.sid))
			_, err := s.rt.Steer(ctx, s.sid, agentruntime.SteerRequest{QueuedID: "x", Text: "x", Mode: insert})
			require.ErrorIs(t, err, agentruntime.ErrUnsupported)
			_, err = s.rt.Steer(ctx, s.sid, agentruntime.SteerRequest{QueuedID: "x", Blocks: []cagoblocks.ContentBlock{pngBlock()}})
			require.ErrorIs(t, err, agentruntime.ErrUnsupported)
			assert.Equal(t, afterTurn, s.steer(t, "later", "").Mode)
			assert.Equal(t, now, s.steer(t, "m", now).Mode)
			assert.Equal(t, s.sent("agent")[0]["idempotencyKey"], s.waitStop(t)["runId"])
			assert.Empty(t, s.consumed(t))
			assert.True(t, s.result.Preempted)
			assert.Equal(t, []string{"m"}, s.queued(t))
			assert.Empty(t, s.sent("chat.send"))

			g := newSteerGateway(t)
			setup(g)
			req := g.request(74)
			req.UserText, req.UserBlocks = "look", []cagoblocks.ContentBlock{pngBlock()}
			_, _, err = g.rt.Run(ctx, req)
			require.EqualError(t, err, i18n.NewError(ctx, code.EngineProfileTypeUnsupported).Error())
			assert.Empty(t, g.sent("agent"), "never sent without its image")
		})
	}
}

// 还在连网关时排的消息接得住；这一轮没起来就不留给以后的某一轮。
func TestSteerWhileTheTurnIsStarting(t *testing.T) {
	for name, code := range map[string]string{"started": "", "failed to start": "UNAVAILABLE"} {
		t.Run(name, func(t *testing.T) {
			g := newSteerGateway(t)
			var receipt agentruntime.SteerReceipt
			var steerErr error
			g.refuse = func(method string, _ map[string]any) string {
				if method != "sessions.messages.subscribe" {
					return ""
				}
				receipt, steerErr = g.rt.Steer(context.Background(), 75, agentruntime.SteerRequest{QueuedID: "m", Text: "m", Mode: insert})
				return code
			}
			req := g.request(75)
			req.UserText = "work"
			events, _, err := g.rt.Run(context.Background(), req)
			require.NoError(t, steerErr)
			assert.Equal(t, agentruntime.SteerReceipt{Mode: afterTurn, State: agentruntime.SteerAfterTurn, Cancellable: true}, receipt)
			if code != "" {
				require.Error(t, err)
				assert.Empty(t, g.rt.DrainPending(context.Background(), 75))
				_, err = g.rt.Steer(context.Background(), 75, agentruntime.SteerRequest{QueuedID: "n", Text: "n"})
				assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
				return
			}
			require.NoError(t, err)
			g.Prompt(t)
			g.Finish(t)
			collectRuntimeEvents(t, events)
			assert.Len(t, g.rt.DrainPending(context.Background(), 75), 1)
		})
	}
}
