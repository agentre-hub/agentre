package steertest_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/steertest"
)

// 套件自己也要跑得通：下面这台内存引擎按给定的 DeliveryProfile 如实行事，覆盖三类真实引擎
// 的形状 —— 插话撤得回来且「立即」不停轮的、送出就撤不回来的、连送达回执都没有的。
func TestSuiteAcceptsFaithfulEngines(t *testing.T) {
	const insert, after, now = agentruntime.DeliverInsert, agentruntime.DeliverAfterTurn, agentruntime.DeliverNow
	all := []agentruntime.DeliveryMode{insert, after, now}
	for name, profile := range map[string]agentruntime.DeliveryProfile{
		"withdrawable, now keeps the turn": {Modes: all, NowKeepsCommands: true, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true},
		"receipts only":                    {Modes: all, Receipts: true},
		"no receipts":                      {Modes: all},
		"insert only":                      {Modes: []agentruntime.DeliveryMode{insert}, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true},
	} {
		t.Run(name, func(t *testing.T) {
			steertest.Run(t, func(t *testing.T) steertest.Fixture {
				e := newEngine(profile)
				return steertest.Fixture{Runtime: e.runtime(), Peer: e, Request: agentruntime.RunRequest{SessionID: 1}}
			})
		})
	}
}

const sid = int64(1)

// engine 同时是 runtime 与它的对端。
type engine struct {
	profile agentruntime.DeliveryProfile
	prompts chan agentruntime.RunRequest

	mu     sync.Mutex
	held   *agentruntime.NextTurnSteers
	ledger *agentruntime.SteerLedger
	turn   *turn
}

type turn struct {
	preempt *agentruntime.TurnPreempt
	events  chan agentruntime.Event
	result  *agentruntime.RunResult
	stop    chan struct{} // 收到过停止
	once    sync.Once
	aborted bool
}

func newEngine(profile agentruntime.DeliveryProfile) *engine {
	return &engine{
		profile: profile, prompts: make(chan agentruntime.RunRequest, 8),
		held: agentruntime.NewNextTurnSteers(engine_profile_entity.TypeCodex), ledger: agentruntime.NewSteerLedger(),
	}
}

func (e *engine) runtime() agentruntime.Runtime {
	if len(e.profile.Modes) > 1 {
		return changeable{e}
	}
	return e
}

// changeable 在有不止一种送达方式时才给改。
type changeable struct{ *engine }

func (c changeable) ChangeSteerMode(_ context.Context, _ int64, id string, mode agentruntime.DeliveryMode) (agentruntime.SteerReceipt, error) {
	if !c.profile.Supports(mode) {
		return agentruntime.SteerReceipt{}, agentruntime.ErrUnsupported
	}
	c.mu.Lock()
	req, held := c.held.Find(sid, id)
	if held && mode == agentruntime.DeliverNow {
		c.held.Withdraw(sid, id)
	}
	c.mu.Unlock()
	if !held {
		return agentruntime.SteerReceipt{}, agentruntime.ErrSteerNotFound
	}
	req.Mode = mode
	return c.Steer(context.Background(), sid, req)
}

func (e *engine) Capabilities() capability.Capabilities {
	return capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapSteer: true, capability.CapCancelSteer: true, capability.CapDrainSteer: true, capability.CapImageInput: true,
	}}
}

func (e *engine) DeliveryProfile(int64) agentruntime.DeliveryProfile { return e.profile }

func (e *engine) Run(ctx context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	tn := &turn{
		preempt: agentruntime.NewTurnPreempt(), events: make(chan agentruntime.Event, 16),
		result: &agentruntime.RunResult{}, stop: make(chan struct{}),
	}
	e.mu.Lock()
	e.turn = tn
	e.held.EndHandoff(sid)
	e.mu.Unlock()
	context.AfterFunc(ctx, func() { e.end(tn, ctx.Err()) })
	e.prompts <- req
	return tn.events, tn.result, nil
}

func (e *engine) end(tn *turn, err error) {
	tn.once.Do(func() {
		e.mu.Lock()
		e.turn = nil
		userStopped := tn.aborted || errors.Is(err, context.Canceled)
		e.mu.Unlock()
		tn.result.StopErr = err
		tn.preempt.Settle(tn.result, userStopped)

		e.mu.Lock()
		unread := e.ledger.TakeUnread(sid)
		switch {
		case !e.profile.Receipts && len(unread) > 0:
			note := agentruntime.SteerNoteUnconfirmed
			if tn.result.StopErr != nil {
				note = agentruntime.SteerNoteSentBeforeStop
			}
			for _, req := range unread {
				st := req.Consumed()
				st.Note = note
				tn.events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}
			}
		case tn.result.StopErr == nil:
			e.held.HoldFront(sid, unread...)
		}
		if tn.result.StopErr != nil {
			e.held.Withdraw(sid, "")
		}
		e.mu.Unlock()
		close(tn.events)
	})
}

func (e *engine) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	mode, err := e.profile.Resolve(req)
	if err != nil {
		return agentruntime.SteerReceipt{}, err
	}
	req.Mode = mode
	receipt := agentruntime.SteerReceipt{Mode: mode, State: agentruntime.SteerWaitingStep, Cancellable: true}
	var tn *turn
	err = agentruntime.StopAndResend(&e.mu, func() (*agentruntime.TurnPreempt, func(), error) {
		tn = e.turn
		switch {
		case tn == nil && !e.held.HandedOff(sid):
			return nil, nil, agentruntime.ErrNoActiveTurn
		case tn == nil || mode == agentruntime.DeliverAfterTurn:
			e.held.Hold(sid, req)
			receipt.State, receipt.CanSendNow = agentruntime.SteerAfterTurn, e.profile.Supports(agentruntime.DeliverNow)
			return nil, nil, nil
		case mode == agentruntime.DeliverInsert || e.profile.NowKeepsCommands:
			e.ledger.Add(sid, req)
			e.ledger.Sent(sid, req.QueuedID)
			receipt.Cancellable = e.profile.WithdrawInserted
			return nil, nil, nil
		}
		e.held.HoldNow(sid, req)
		return tn.preempt, func() { e.held.Withdraw(sid, req.QueuedID) }, nil
	}, func() error { return tn.signalStop() })
	return receipt, err
}

func (tn *turn) signalStop() error {
	select {
	case <-tn.stop:
	default:
		close(tn.stop)
	}
	return nil
}

func (e *engine) CancelSteer(_ context.Context, _ int64, id string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.profile.WithdrawInserted && e.ledger.Withdraw(sid, id) {
		return []string{id}, nil
	}
	removed, ok := e.held.Withdraw(sid, id)
	if !ok {
		return nil, agentruntime.ErrSteerNotFound
	}
	return removed, nil
}

func (e *engine) DrainPending(context.Context, int64) []agentruntime.ConsumedSteer {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.held.Take(sid)
}

func (e *engine) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.turn == nil {
		return agentruntime.AbortOutcome{}, agentruntime.ErrNoActiveTurn
	}
	e.turn.aborted = true
	e.held.Withdraw(sid, "")
	return agentruntime.AbortOutcome{TurnKind: agentruntime.TurnKindUser}, e.turn.signalStop()
}

func (e *engine) current() *turn {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.turn
}

// ── 对端 ──

func (e *engine) Prompt(t *testing.T) steertest.Message {
	t.Helper()
	select {
	case req := <-e.prompts:
		return steertest.Message{Text: req.UserText, Images: countImages(req.UserBlocks)}
	case <-time.After(5 * time.Second):
		t.Fatal("no prompt")
		return steertest.Message{}
	}
}

func (e *engine) ReadInserted(*testing.T) steertest.Message {
	e.mu.Lock()
	defer e.mu.Unlock()
	var msg steertest.Message
	var texts []string
	for _, req := range e.ledger.Unread(sid) {
		texts = append(texts, req.Text)
		msg.Images += countImages(req.Blocks)
		if !e.profile.Receipts {
			continue // 读走了也没有回执
		}
		if st, ok := e.ledger.Consume(sid, req.QueuedID); ok {
			e.turn.events <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{st}}
		}
	}
	msg.Text = strings.Join(texts, "\n")
	return msg
}

func (e *engine) TakeNow(t *testing.T) steertest.Message {
	t.Helper()
	if e.profile.NowKeepsCommands {
		return e.ReadInserted(t)
	}
	e.Stopped(t)
	return e.Prompt(t)
}

func (e *engine) Finish(*testing.T) { e.end(e.current(), nil) }
func (e *engine) Fail(*testing.T)   { e.end(e.current(), errors.New("model unavailable")) }

func (e *engine) Stopped(t *testing.T) {
	t.Helper()
	tn := e.current()
	select {
	case <-tn.stop:
		e.end(tn, agentruntime.ErrAborted)
	case <-time.After(5 * time.Second):
		t.Fatal("no stop")
	}
}

func countImages(bs []blocks.ContentBlock) int {
	n := 0
	for _, b := range bs {
		if _, ok := b.(blocks.ImageBlock); ok {
			n++
		}
	}
	return n
}
