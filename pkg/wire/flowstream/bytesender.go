package flowstream

import (
	"context"
	"math"
	"sync"
	"time"
)

// ByteSender meters a single bytes-only stream whose producer reads variable-size
// chunks after checking available credit and commits the actual byte count
// afterwards (such as port forwarding). It intentionally has no message limit
// and no shared Budget so variable-size commits can never bypass budget
// reservation or turn-taking.
type ByteSender struct {
	window int64

	mu       sync.Mutex
	sent     int64
	acked    int64
	closed   bool
	outcome  Outcome
	done     chan struct{}
	notifyCh chan struct{}
}

// NewByteSender creates a bytes-only stream sender with the given window size.
func NewByteSender(windowBytes int64) *ByteSender {
	return &ByteSender{
		window:   windowBytes,
		done:     make(chan struct{}),
		notifyCh: make(chan struct{}),
	}
}

func (b *ByteSender) broadcastLocked() {
	close(b.notifyCh)
	b.notifyCh = make(chan struct{})
}

func (b *ByteSender) availableLocked() int64 {
	if b.window <= 0 {
		return math.MaxInt64
	}
	avail := b.window - (b.sent - b.acked)
	if avail < 0 {
		return 0
	}
	return avail
}

// WaitCredit blocks until at least one byte of credit is available, ctx is
// canceled, or the stream closes. When idleTimeout > 0 and the window is full,
// every non-negative Ack (including duplicate or backward acks) refreshes the
// idle deadline; expiring while the window stays full returns
// context.DeadlineExceeded.
func (b *ByteSender) WaitCredit(ctx context.Context, idleTimeout time.Duration) (int64, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return 0, ErrClosed
	}
	if ctx.Err() != nil {
		b.mu.Unlock()
		return 0, ctx.Err()
	}
	if credit := b.availableLocked(); credit > 0 {
		b.mu.Unlock()
		return credit, nil
	}
	ch := b.notifyCh
	b.mu.Unlock()

	var timer *time.Timer
	var timerC <-chan time.Time
	if idleTimeout > 0 {
		timer = time.NewTimer(idleTimeout)
		defer timer.Stop()
		timerC = timer.C
	}

	for {
		select {
		case <-ch:
			if timer != nil {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleTimeout)
			}
		case <-b.done:
			return 0, ErrClosed
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-timerC:
			b.mu.Lock()
			if b.closed {
				b.mu.Unlock()
				return 0, ErrClosed
			}
			if credit := b.availableLocked(); credit > 0 {
				b.mu.Unlock()
				return credit, nil
			}
			b.mu.Unlock()
			return 0, context.DeadlineExceeded
		}

		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return 0, ErrClosed
		}
		if ctx.Err() != nil {
			b.mu.Unlock()
			return 0, ctx.Err()
		}
		if credit := b.availableLocked(); credit > 0 {
			b.mu.Unlock()
			return credit, nil
		}
		ch = b.notifyCh
		b.mu.Unlock()
	}
}

// Commit records n bytes actually read and sent after WaitCredit.
func (b *ByteSender) Commit(n int64) error {
	if n < 0 {
		return ErrInvalidAck
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ErrClosed
	}
	b.sent += n
	return nil
}

// Ack applies a cumulative consumed-byte report. Negative values return
// ErrInvalidAck; backwards/duplicate values leave acked unchanged and values
// beyond sent are clamped to sent. Every valid ack on an open stream wakes
// WaitCredit so idle deadlines refresh even when acked did not advance.
func (b *ByteSender) Ack(consumed int64) error {
	if consumed < 0 {
		return ErrInvalidAck
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.acked = clampAck(consumed, b.acked, b.sent)
	b.broadcastLocked()
	b.mu.Unlock()
	return nil
}

// Close records the stream's single terminal outcome and wakes WaitCredit.
// Returns true only on the first call.
func (b *ByteSender) Close(outcome Outcome) bool {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	b.closed = true
	b.outcome = outcome
	close(b.done)
	b.broadcastLocked()
	b.mu.Unlock()
	return true
}

// Outcome returns the stream's terminal outcome and whether Close has been called.
func (b *ByteSender) Outcome() (Outcome, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.outcome, b.closed
}

// Done is closed when the stream reaches its terminal outcome.
func (b *ByteSender) Done() <-chan struct{} { return b.done }

// InFlight returns currently unacknowledged bytes (sent - acked).
func (b *ByteSender) InFlight() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sent - b.acked
}
