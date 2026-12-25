package flowstream

import (
	"context"
	"sync"
)

// Budget is a connection-level credit pool shared by multiple Senders.
// Waiters are served in strict FIFO order so a large request cannot be starved
// by smaller callers; senders only enter the budget queue after acquiring their
// own per-stream credit, so a stalled stream never holds up other streams.
type Budget struct {
	mu      sync.Mutex
	limits  Limits
	used    Progress
	waiters []*budgetWaiter
}

type budgetWaiter struct {
	need    Progress
	granted chan struct{}
	done    bool
}

// NewBudget constructs a shared connection budget bounded by limits.
func NewBudget(limits Limits) *Budget {
	return &Budget{limits: limits}
}

// Used returns the currently held bytes and messages across all senders sharing
// this budget.
func (b *Budget) Used() Progress {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

func (b *Budget) normalize(p Progress) Progress {
	out := p
	if b.limits.Bytes <= 0 {
		out.Bytes = 0
	}
	if b.limits.Messages <= 0 {
		out.Messages = 0
	}
	return out
}

func (b *Budget) fitsLocked(need Progress) bool {
	if b.limits.Bytes > 0 && b.used.Bytes+need.Bytes > b.limits.Bytes {
		return false
	}
	if b.limits.Messages > 0 && b.used.Messages+need.Messages > b.limits.Messages {
		return false
	}
	return true
}

// acquire reserves need from the shared budget in strict FIFO order, waiting
// until enough budget is available, closeCh closes, or ctx is canceled.
func (b *Budget) acquire(ctx context.Context, closeCh <-chan struct{}, need Progress) error {
	if need.Bytes == 0 && need.Messages == 0 {
		return nil
	}
	b.mu.Lock()
	if len(b.waiters) == 0 && b.fitsLocked(need) {
		b.used.Bytes += need.Bytes
		b.used.Messages += need.Messages
		b.mu.Unlock()
		return nil
	}
	w := &budgetWaiter{
		need:    need,
		granted: make(chan struct{}),
	}
	b.waiters = append(b.waiters, w)
	b.mu.Unlock()

	select {
	case <-w.granted:
		return nil
	case <-closeCh:
		return b.cancelWaiter(w, ErrClosed)
	case <-ctx.Done():
		return b.cancelWaiter(w, ctx.Err())
	}
}

// tryAcquireAdditional attempts a non-blocking reservation for coalescing extra
// messages onto an already-granted batch. It yields whenever another sender is
// waiting on the budget so one stream cannot starve queued peers.
func (b *Budget) tryAcquireAdditional(need Progress) bool {
	if need.Bytes == 0 && need.Messages == 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.waiters) > 0 || !b.fitsLocked(need) {
		return false
	}
	b.used.Bytes += need.Bytes
	b.used.Messages += need.Messages
	return true
}

func (b *Budget) cancelWaiter(w *budgetWaiter, err error) error {
	b.mu.Lock()
	if w.done {
		// Grant raced with cancellation: return the reservation so no budget leaks.
		b.releaseLocked(w.need)
		b.mu.Unlock()
		return err
	}
	w.done = true
	for i, cur := range b.waiters {
		if cur == w {
			copy(b.waiters[i:], b.waiters[i+1:])
			b.waiters[len(b.waiters)-1] = nil
			b.waiters = b.waiters[:len(b.waiters)-1]
			break
		}
	}
	// If w was the head blocking smaller waiters behind it, removing w must let
	// any following waiters that now fit proceed immediately.
	b.grantLocked()
	b.mu.Unlock()
	return err
}

func (b *Budget) release(p Progress) {
	if p.Bytes == 0 && p.Messages == 0 {
		return
	}
	b.mu.Lock()
	b.releaseLocked(p)
	b.mu.Unlock()
}

func (b *Budget) releaseLocked(p Progress) {
	b.used.Bytes -= p.Bytes
	if b.used.Bytes < 0 {
		b.used.Bytes = 0
	}
	b.used.Messages -= p.Messages
	if b.used.Messages < 0 {
		b.used.Messages = 0
	}
	b.grantLocked()
}

// grantLocked grants budget strictly from the head of the FIFO queue, stopping
// at the first waiter that does not fit so smaller waiters behind it cannot
// starve a larger request.
func (b *Budget) grantLocked() {
	granted := 0
	for granted < len(b.waiters) {
		w := b.waiters[granted]
		if w.done {
			granted++
			continue
		}
		if !b.fitsLocked(w.need) {
			break
		}
		b.used.Bytes += w.need.Bytes
		b.used.Messages += w.need.Messages
		w.done = true
		close(w.granted)
		granted++
	}
	if granted == 0 {
		return
	}
	remaining := copy(b.waiters, b.waiters[granted:])
	for i := remaining; i < len(b.waiters); i++ {
		b.waiters[i] = nil
	}
	b.waiters = b.waiters[:remaining]
}
