package steertest

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/usage"
)

const settleTimeout = 10 * time.Second

// host 照 chat_svc / agentred 的规矩消费一条会话：抽干事件流；一轮正常结束就取走排着的消息、
// 合成下一轮；出错或用户停止之后不续。
type host struct {
	rt      agentruntime.Runtime
	peer    Peer
	profile agentruntime.DeliveryProfile
	sid     int64
	req     agentruntime.RunRequest

	// opened 每多出一轮（宿主续的，或引擎从自己的队列里开的）送来它带的那几条的编号。
	opened chan []string
	// read 是对端已经读过的编号，只在用例的 goroutine 上用。
	read map[string]bool

	mu         sync.Mutex
	order      []string
	notes      map[string]agentruntime.SteerNote
	openedFor  map[string]bool
	openedN    int
	results    []*agentruntime.RunResult
	usage      []usage.Entry
	running    int
	launched   int // Run 成功返回过几次
	stopped    bool
	cancel     context.CancelFunc
	watching   bool
	runErr     error
	providerID string
}

func newHost(t *testing.T, f Fixture, profile agentruntime.DeliveryProfile) *host {
	t.Helper()
	h := &host{
		rt: f.Runtime, peer: f.Peer, profile: profile, sid: f.Request.SessionID, req: f.Request,
		opened: make(chan []string, 64), read: map[string]bool{}, notes: map[string]agentruntime.SteerNote{}, openedFor: map[string]bool{},
	}
	// 对端等不到输入时只会报超时；真正的原因往往是 Run 的错误，它在 h.loop 里。
	t.Cleanup(func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if t.Failed() && h.runErr != nil {
			t.Logf("Run failed: %v", h.runErr)
		}
	})
	return h
}

// start 发起用户的一轮，等它到达对端。
func (h *host) start(t *testing.T, text string) {
	t.Helper()
	h.begin(text)
	require.Equal(t, text, h.peer.Prompt(t).Text)
}

// startRunning 同 start,再等 Run 返回:对端先收到输入,runtime 这时未必已经认得出这一轮。
func (h *host) startRunning(t *testing.T, text string) {
	t.Helper()
	h.mu.Lock()
	before := h.launched
	h.mu.Unlock()
	h.start(t, text)
	require.Eventually(t, func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.launched > before
	}, settleTimeout, time.Millisecond, "the turn never started")
}

func (h *host) begin(text string) {
	req := h.req
	req.UserText = text
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	h.stopped, h.cancel = false, cancel
	h.running++
	req.ProviderSessionID = h.providerID
	h.mu.Unlock()
	go func() {
		defer cancel()
		h.loop(ctx, req)
		h.mu.Lock()
		h.running--
		h.mu.Unlock()
	}()
}

func (h *host) loop(ctx context.Context, req agentruntime.RunRequest) {
	for {
		events, result, err := h.rt.Run(ctx, req)
		if err != nil {
			h.mu.Lock()
			h.runErr = err
			h.mu.Unlock()
			return
		}
		h.mu.Lock()
		h.launched++
		h.mu.Unlock()
		h.watchAutonomous()
		h.consume(events)

		h.mu.Lock()
		h.results = append(h.results, result)
		if result.ProviderSessionID != "" {
			h.providerID, req.ProviderSessionID = result.ProviderSessionID, result.ProviderSessionID
		}
		stopped := h.stopped
		h.mu.Unlock()
		drainer, ok := h.rt.(agentruntime.SteerDrainer)
		if !ok || stopped || result.StopErr != nil {
			return
		}
		batch := drainer.DrainPending(ctx, h.sid)
		if len(batch) == 0 {
			return
		}
		h.deliver(batch, true)
		req.UserText, req.UserBlocks = merge(batch)
	}
}

func merge(batch []agentruntime.ConsumedSteer) (string, []blocks.ContentBlock) {
	texts := make([]string, 0, len(batch))
	var images []blocks.ContentBlock
	for _, st := range batch {
		texts = append(texts, st.Text)
		for _, b := range st.Blocks {
			if _, isText := b.(*blocks.TextBlock); !isText {
				images = append(images, b)
			}
		}
	}
	text := strings.Join(texts, "\n\n")
	return text, append([]blocks.ContentBlock{&blocks.TextBlock{Text: text}}, images...)
}

func (h *host) consume(events <-chan agentruntime.Event) {
	for ev := range events {
		switch ev := ev.(type) {
		case agentruntime.SteerConsumed:
			h.deliver(ev.Steers, false)
		case agentruntime.UsageReported:
			h.mu.Lock()
			h.usage = append(h.usage, ev.Entries...)
			h.mu.Unlock()
		}
	}
}

// watchAutonomous 订阅引擎自己开的轮次：从引擎内部队列里取出的消息经 Queued 报上来。
func (h *host) watchAutonomous() {
	src, ok := h.rt.(agentruntime.AutonomousTurnSource)
	h.mu.Lock()
	first := ok && !h.watching
	h.watching = h.watching || ok
	h.mu.Unlock()
	if !first {
		return
	}
	turns := src.AutonomousTurns(h.sid)
	go func() {
		for at := range turns {
			h.mu.Lock()
			h.running++
			h.mu.Unlock()
			if len(at.Queued) > 0 {
				h.deliver(at.Queued, true)
			}
			h.consume(at.Events)
			h.mu.Lock()
			h.results = append(h.results, at.Result)
			h.running--
			h.mu.Unlock()
		}
	}()
}

func (h *host) deliver(steers []agentruntime.ConsumedSteer, opensTurn bool) {
	ids := make([]string, 0, len(steers))
	h.mu.Lock()
	for _, st := range steers {
		ids = append(ids, st.QueuedID)
		h.order = append(h.order, st.QueuedID)
		h.notes[st.QueuedID] = st.Note
		h.openedFor[st.QueuedID] = h.openedFor[st.QueuedID] || opensTurn
	}
	if opensTurn {
		h.openedN++
	}
	h.mu.Unlock()
	if opensTurn {
		h.opened <- ids
	}
}

// settle 等会话安静下来、并且 want 都送达过；其间多出来的每一轮，用例还没让对端读过的，都让
// 它读走并正常跑完。
func (h *host) settle(t *testing.T, want ...string) {
	t.Helper()
	deadline := time.After(settleTimeout)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case ids := <-h.opened:
			if !slices.ContainsFunc(ids, func(id string) bool { return h.read[id] }) {
				h.peer.Prompt(t)
				h.peer.Finish(t)
			}
		case <-tick.C:
			if h.quiet(t, want) {
				return
			}
		case <-deadline:
			t.Fatalf("session did not settle: delivered %v, want %v", h.deliveryOrder(), want)
		}
	}
}

func (h *host) quiet(t *testing.T, want []string) bool {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	require.NoError(t, h.runErr)
	return h.running == 0 && len(h.opened) == 0 &&
		!slices.ContainsFunc(want, func(id string) bool { return !slices.Contains(h.order, id) })
}

func (h *host) waitDelivered(t *testing.T, id string) {
	t.Helper()
	require.Eventually(t, func() bool { return h.deliveries(id) > 0 }, settleTimeout, time.Millisecond, "no receipt for %s", id)
}

// requireCleanNextTurn 用用户的下一轮证明引擎里什么都没剩：对端读到的只有这一句，跑完也不
// 再冒出别的轮次。
func (h *host) requireCleanNextTurn(t *testing.T) {
	t.Helper()
	before, opened := h.deliveryOrder(), h.turnsOpened()
	h.start(t, "next")
	if h.profile.Supports(agentruntime.DeliverInsert) {
		require.Empty(t, h.peer.ReadInserted(t).Text)
	}
	h.peer.Finish(t)
	h.settle(t)
	require.Equal(t, before, h.deliveryOrder())
	require.Equal(t, opened, h.turnsOpened())
}

func (h *host) markStopped() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopped = true
}

func (h *host) cancelTurn() {
	h.mu.Lock()
	cancel := h.cancel
	h.mu.Unlock()
	cancel()
}

func (h *host) deliveries(id string) int {
	n := 0
	for _, got := range h.deliveryOrder() {
		if got == id {
			n++
		}
	}
	return n
}

func (h *host) deliveryOrder() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.order)
}

func (h *host) note(id string) agentruntime.SteerNote {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.notes[id]
}

func (h *host) openedTurnFor(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.openedFor[id]
}

func (h *host) turnsOpened() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.openedN
}

func (h *host) finished() []*agentruntime.RunResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.results)
}
