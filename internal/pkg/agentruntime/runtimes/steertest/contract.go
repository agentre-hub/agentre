// Package steertest 是「运行中发消息」的公共契约测试：每个引擎用自己的假对端各跑一遍。
//
// 套件照 runtime 声明的 agentruntime.DeliveryProfile 决定跑哪些、期待什么：没声明的送达方式
// 必须被拒，声明了的必须真做得到。
package steertest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
)

// Message 是对端读到的一份输入。
type Message struct {
	Text   string
	Images int
}

// Peer 是引擎背后那个假的 CLI / 网关，由套件驱动。每个方法都要等到它说的那件事发生，等不到
// 就让测试失败。
type Peer interface {
	// Prompt 等下一轮的输入到达，交回它。引擎从自己的队列里开的一轮也算。
	Prompt(t *testing.T) Message
	// ReadInserted 走到当前轮的下一个步骤边界，交回此刻读到的插话；没有就交空。只在声明了
	// DeliverInsert 时调用。
	ReadInserted(t *testing.T) Message
	// TakeNow 照真实对端的反应处理一条「立即」（停下当前轮，或者让出当前步骤），交回随后
	// 读到的输入。只在声明了 DeliverNow 时调用。
	TakeNow(t *testing.T) Message
	// Finish 让用例读过的那一轮（Prompt 最近交回的）正常结束。引擎已经自己把它停掉时什么都不做：
	// 随后重发的一轮要等用例读到它。
	Finish(t *testing.T)
	// Fail 让当前轮以错误结束。
	Fail(t *testing.T)
	// Stopped 等到引擎下发的停止，并让当前轮随之结束。
	Stopped(t *testing.T)
}

// Fixture 是一个被测 runtime 与它的假对端。
type Fixture struct {
	Runtime agentruntime.Runtime
	Peer    Peer
	// Request 带好会话与后端；输入由套件填。
	Request agentruntime.RunRequest
}

const (
	insert = agentruntime.DeliverInsert
	after  = agentruntime.DeliverAfterTurn
	now    = agentruntime.DeliverNow
)

var allModes = []agentruntime.DeliveryMode{insert, after, now}

// endings 是没有正常结束的几种收场。
var endings = map[string]func(*testing.T, *host){
	"the turn failed": func(t *testing.T, h *host) { h.peer.Fail(t) },
	"the user stopped it": func(t *testing.T, h *host) {
		h.markStopped()
		_, err := h.rt.(agentruntime.Aborter).Abort(context.Background(), h.sid, 0)
		require.NoError(t, err)
		h.peer.Stopped(t)
	},
	// 桌面端的停止先取消这一轮的 context，再下发中断；到那时这一轮可能已经收尾了。
	"the user stopped it and the turn context was canceled": func(t *testing.T, h *host) {
		h.markStopped()
		h.cancelTurn()
		if _, err := h.rt.(agentruntime.Aborter).Abort(context.Background(), h.sid, 0); err != nil {
			require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
		}
	},
}

// Run 对一个引擎跑完整套约定。newFixture 每次交回一个互不相干的会话。
func Run(t *testing.T, newFixture func(t *testing.T) Fixture) {
	t.Helper()
	probe := newFixture(t)
	profile := agentruntime.DeliveryProfileOf(probe.Runtime, probe.Request.SessionID)
	require.NotEmpty(t, profile.Modes, "the engine declares no delivery mode")
	newHost := func(t *testing.T) *host { return newHost(t, newFixture(t), profile) }

	t.Run("capabilities match the implemented interfaces", func(t *testing.T) {
		caps := probe.Runtime.Capabilities()
		_, steers := probe.Runtime.(agentruntime.Steerer)
		_, cancels := probe.Runtime.(agentruntime.SteerCanceler)
		_, drains := probe.Runtime.(agentruntime.SteerDrainer)
		_, changes := probe.Runtime.(agentruntime.SteerModeChanger)
		assert.True(t, steers)
		assert.True(t, caps.Has(capability.CapSteer))
		assert.Equal(t, cancels, caps.Has(capability.CapCancelSteer))
		assert.Equal(t, drains, caps.Has(capability.CapDrainSteer))
		assert.Equal(t, len(profile.Modes) > 1, changes, "a message can change mode exactly when there is another one")
	})

	for _, mode := range allModes {
		if !profile.Supports(mode) {
			t.Run(fmt.Sprintf("%s is refused", mode), func(t *testing.T) {
				h := newHost(t)
				h.start(t, "first")
				_, err := h.steer("m", mode, "message", 0)
				assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
				h.peer.Finish(t)
				h.settle(t)
				h.requireCleanNextTurn(t)
			})
			continue
		}
		t.Run(fmt.Sprintf("%s is delivered and reported once", mode), func(t *testing.T) {
			h := newHost(t)
			h.start(t, "first")
			receipt := h.mustSteer(t, "m", mode, "message", 0)
			assert.Equal(t, mode, receipt.Mode)
			assert.Contains(t, h.readAs(t, "m", mode).Text, "message")
			if mode == insert && profile.Receipts {
				h.waitDelivered(t, "m")
			}
			h.peer.Finish(t)
			h.settle(t, "m")

			require.Equal(t, 1, h.deliveries("m"))
			wantNotes := []agentruntime.SteerNote{""}
			if !profile.Receipts && !h.openedTurnFor("m") {
				// 没有逐条回执的引擎，轮末未必说得清读没读到；说得清的不必注明。
				wantNotes = append(wantNotes, agentruntime.SteerNoteUnconfirmed)
			}
			assert.Contains(t, wantNotes, h.note("m"))
			h.requireGone(t, "m")
			for _, result := range h.finished() {
				assert.NoError(t, result.StopErr, "delivering a message is not a failure")
			}
			h.requireCleanNextTurn(t)
			assert.Equal(t, 1, h.deliveries("m"))
		})
		t.Run(fmt.Sprintf("%s racing the end of the turn is not lost", mode), func(t *testing.T) {
			for range 20 {
				h := newHost(t)
				h.start(t, "first")
				type answer struct{ err error }
				sent := make(chan answer, 1)
				go func() {
					_, err := h.steer("m", mode, "message", 0)
					sent <- answer{err}
				}()
				h.peer.Finish(t)
				if got := <-sent; got.err != nil {
					// 已经没有轮了：宿主会照常另发一轮，这条不能同时又留在引擎里。
					require.ErrorIs(t, got.err, agentruntime.ErrNoActiveTurn)
					h.settle(t)
					require.Zero(t, h.deliveries("m"))
				} else {
					h.settle(t, "m")
					require.Equal(t, 1, h.deliveries("m"))
				}
				h.requireCleanNextTurn(t)
			}
		})
		if probe.Runtime.Capabilities().Has(capability.CapImageInput) {
			t.Run(fmt.Sprintf("an image sent as %s reaches the peer", mode), func(t *testing.T) {
				h := newHost(t)
				h.start(t, "first")
				want := mode
				if mode == insert && !profile.ImagesMidTurn {
					want = after
				}
				if !profile.Supports(want) {
					_, err := h.steer("m", mode, "look", 1)
					assert.ErrorIs(t, err, agentruntime.ErrUnsupported, "never dropped to text alone")
					h.peer.Finish(t)
					h.settle(t)
					return
				}
				receipt := h.mustSteer(t, "m", mode, "look", 1)
				assert.Equal(t, want, receipt.Mode)
				got := h.readAs(t, "m", want)
				assert.Contains(t, got.Text, "look")
				assert.Equal(t, 1, got.Images)
				h.peer.Finish(t)
				h.settle(t, "m")
				assert.Equal(t, 1, h.deliveries("m"))
			})
		}
	}

	t.Run("no mode means the default one", func(t *testing.T) {
		h := newHost(t)
		h.start(t, "first")
		assert.Equal(t, profile.Default(), h.mustSteer(t, "m", "", "message", 0).Mode)
		h.peer.Finish(t)
		h.settle(t, "m")
	})

	t.Run("nothing to steer when no turn runs", func(t *testing.T) {
		h := newHost(t)
		_, err := h.steer("m", "", "message", 0)
		assert.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
	})

	for _, mode := range []agentruntime.DeliveryMode{insert, after} {
		if !profile.Supports(mode) {
			continue
		}
		t.Run(fmt.Sprintf("a withdrawn %s message is never delivered", mode), func(t *testing.T) {
			h := newHost(t)
			h.start(t, "first")
			receipts := make([]agentruntime.SteerReceipt, 0, 3)
			for _, id := range []string{"a", "b", "c"} {
				receipts = append(receipts, h.mustSteer(t, id, mode, "text-"+id, 0))
			}
			if mode == insert {
				require.Equal(t, profile.WithdrawInserted, receipts[1].Cancellable)
			} else {
				require.True(t, receipts[1].Cancellable, "a message held for the next turn can always be withdrawn")
			}
			kept := []string{"a", "b", "c"}
			if receipts[1].Cancellable {
				canceler := h.rt.(agentruntime.SteerCanceler)
				removed, err := canceler.CancelSteer(context.Background(), h.sid, "b")
				require.NoError(t, err)
				assert.Equal(t, []string{"b"}, removed)
				_, err = canceler.CancelSteer(context.Background(), h.sid, "b")
				assert.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
				kept = []string{"a", "c"}
			}
			h.peer.Finish(t)
			h.settle(t, kept...)
			assert.Equal(t, kept, h.deliveryOrder(), "the rest keep their order")
			h.requireCleanNextTurn(t)
		})
	}

	for name, end := range endings {
		t.Run("nothing queued runs after "+name, func(t *testing.T) {
			h := newHost(t)
			h.start(t, "first")
			for _, mode := range []agentruntime.DeliveryMode{insert, after} {
				if profile.Supports(mode) {
					h.mustSteer(t, string(mode), mode, "left "+string(mode), 0)
				}
			}
			end(t, h)
			h.settle(t)

			assert.Zero(t, h.turnsOpened(), "a turn nobody asked for")
			assert.Zero(t, h.deliveries(string(after)))
			if h.deliveries(string(insert)) > 0 {
				// 已经送出、撤不回来的那种：只能写明它是停下之前送出的。
				assert.False(t, profile.Receipts)
				assert.False(t, profile.WithdrawInserted)
				assert.Equal(t, agentruntime.SteerNoteSentBeforeStop, h.note(string(insert)))
			}
			if drainer, ok := h.rt.(agentruntime.SteerDrainer); ok {
				assert.Empty(t, drainer.DrainPending(context.Background(), h.sid))
			}
			h.requireCleanNextTurn(t)
			assert.Zero(t, h.deliveries(string(after)))
		})
	}

	if profile.Supports(now) {
		t.Run("stopping a turn that is making way for a message stops the message too", func(t *testing.T) {
			h := newHost(t)
			h.start(t, "first")
			h.mustSteer(t, "m", now, "message", 0)
			h.markStopped()
			// 「立即」可能已经让这一轮先结束了。
			if _, err := h.rt.(agentruntime.Aborter).Abort(context.Background(), h.sid, 0); err != nil {
				require.ErrorIs(t, err, agentruntime.ErrNoActiveTurn)
			}
			h.peer.Stopped(t)
			h.settle(t)
			assert.Zero(t, h.turnsOpened())
			h.requireCleanNextTurn(t)
		})
	}

	if !profile.Supports(now) || !profile.Supports(after) {
		return
	}
	t.Run("now does not take after_turn messages along", func(t *testing.T) {
		h := newHost(t)
		h.start(t, "first")
		h.mustSteer(t, "later", after, "later text", 0)
		h.mustSteer(t, "m", now, "urgent text", 0)
		got := h.readAs(t, "m", now)
		assert.Contains(t, got.Text, "urgent text")
		assert.NotContains(t, got.Text, "later text")
		h.peer.Finish(t)
		h.settle(t, "m", "later")
		assert.Equal(t, []string{"m", "later"}, h.deliveryOrder())
	})

	t.Run("a held message can be sent now", func(t *testing.T) {
		h := newHost(t)
		h.start(t, "first")
		require.True(t, h.mustSteer(t, "m", after, "message", 0).CanSendNow)
		changer := h.rt.(agentruntime.SteerModeChanger)
		receipt, err := changer.ChangeSteerMode(context.Background(), h.sid, "m", now)
		require.NoError(t, err)
		assert.Equal(t, now, receipt.Mode)
		assert.Contains(t, h.readAs(t, "m", now).Text, "message")
		h.peer.Finish(t)
		h.settle(t, "m")
		assert.Equal(t, 1, h.deliveries("m"))
		h.requireGone(t, "m")
	})

	t.Run("a mode change that cannot be honored leaves the message alone", func(t *testing.T) {
		h := newHost(t)
		h.start(t, "first")
		h.mustSteer(t, "m", after, "message", 0)
		changer := h.rt.(agentruntime.SteerModeChanger)
		_, err := changer.ChangeSteerMode(context.Background(), h.sid, "m", "soon")
		assert.ErrorIs(t, err, agentruntime.ErrUnsupported)
		_, err = changer.ChangeSteerMode(context.Background(), h.sid, "someone else", now)
		assert.ErrorIs(t, err, agentruntime.ErrSteerNotFound)
		h.peer.Finish(t)
		h.settle(t, "m")
		assert.Equal(t, 1, h.deliveries("m"))
	})
}

func (h *host) steer(id string, mode agentruntime.DeliveryMode, text string, images int) (agentruntime.SteerReceipt, error) {
	req := agentruntime.SteerRequest{QueuedID: id, Text: text, Mode: mode}
	if images > 0 {
		req.Blocks = append(req.Blocks, &blocks.TextBlock{Text: text})
		for range images {
			req.Blocks = append(req.Blocks, blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte{1}}})
		}
	}
	return h.rt.(agentruntime.Steerer).Steer(context.Background(), h.sid, req)
}

func (h *host) mustSteer(t *testing.T, id string, mode agentruntime.DeliveryMode, text string, images int) agentruntime.SteerReceipt {
	t.Helper()
	receipt, err := h.steer(id, mode, text, images)
	require.NoError(t, err)
	require.NotEmpty(t, receipt.State)
	if receipt.CanSendNow {
		require.True(t, h.profile.Supports(now))
	}
	return receipt
}

// readAs 让对端读到按 mode 送出的那一条。
func (h *host) readAs(t *testing.T, id string, mode agentruntime.DeliveryMode) Message {
	t.Helper()
	h.read[id] = true
	switch mode {
	case insert:
		return h.peer.ReadInserted(t)
	case now:
		return h.peer.TakeNow(t)
	default:
		h.peer.Finish(t)
		return h.peer.Prompt(t)
	}
}

// requireGone：送达过的消息不能再撤回，也不能再改送达方式。
func (h *host) requireGone(t *testing.T, id string) {
	t.Helper()
	gone := func(err error) bool {
		return errors.Is(err, agentruntime.ErrSteerNotFound) || errors.Is(err, agentruntime.ErrNoActiveTurn)
	}
	if canceler, ok := h.rt.(agentruntime.SteerCanceler); ok {
		_, err := canceler.CancelSteer(context.Background(), h.sid, id)
		assert.Truef(t, gone(err), "withdraw after delivery: %v", err)
	}
	if changer, ok := h.rt.(agentruntime.SteerModeChanger); ok {
		_, err := changer.ChangeSteerMode(context.Background(), h.sid, id, h.profile.Modes[0])
		assert.Truef(t, gone(err), "change mode after delivery: %v", err)
	}
}
