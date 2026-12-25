package flowstream

import (
	"context"
	"sync"
)

// Sender meters outbound messages for a single stream under per-stream Limits
// and an optional shared connection Budget.
type Sender struct {
	limits Limits
	budget *Budget

	mu         sync.Mutex
	sent       Progress
	acked      Progress
	reserved   Progress
	budgetHeld Progress
	nextSeq    uint64
	closed     bool
	outcome    Outcome

	done     chan struct{}
	notifyCh chan struct{}
}

// NewSender creates a stream sender bounded by per-stream limits and an optional
// shared connection budget (nil disables connection-level budgeting).
func NewSender(limits Limits, budget *Budget) *Sender {
	return &Sender{
		limits:   limits,
		budget:   budget,
		done:     make(chan struct{}),
		notifyCh: make(chan struct{}),
	}
}

func (s *Sender) broadcastLocked() {
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
}

func (s *Sender) streamFitsLocked(need Progress) bool {
	inFlightBytes := s.sent.Bytes - s.acked.Bytes + s.reserved.Bytes
	if s.limits.Bytes > 0 && inFlightBytes+need.Bytes > s.limits.Bytes {
		return false
	}
	inFlightMsgs := s.sent.Messages - s.acked.Messages + s.reserved.Messages
	if s.limits.Messages > 0 && inFlightMsgs+need.Messages > s.limits.Messages {
		return false
	}
	return true
}

// Acquire waits for credit for a single message and assigns its next contiguous
// 1-based sequence number.
func (s *Sender) Acquire(ctx context.Context, payload []byte) (Message, error) {
	batch, err := s.AcquireBatch(ctx, [][]byte{payload}, 0)
	if err != nil {
		return Message{}, err
	}
	return batch.Messages[0], nil
}

// AcquireBatch waits for credit for payloads[0] (honoring per-stream limits and
// shared budget turn-taking), then greedily coalesces adjacent payloads up to
// maxBatchBytes (0 = no extra batch cap beyond window) while preserving message
// boundaries and order.
func (s *Sender) AcquireBatch(ctx context.Context, payloads [][]byte, maxBatchBytes int64) (Batch, error) {
	if len(payloads) == 0 {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return Batch{}, ErrClosed
		}
		return Batch{}, nil
	}

	firstBytes := int64(len(payloads[0]))
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return Batch{}, ErrClosed
	}
	s.mu.Unlock()

	if s.limits.Bytes > 0 && firstBytes > s.limits.Bytes {
		return Batch{}, ErrMessageTooLarge
	}
	if s.budget != nil && s.budget.limits.Bytes > 0 && firstBytes > s.budget.limits.Bytes {
		return Batch{}, ErrMessageTooLarge
	}

	firstNeed := Progress{Bytes: firstBytes, Messages: 1}
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return Batch{}, ErrClosed
		}
		if ctx.Err() != nil {
			s.mu.Unlock()
			return Batch{}, ctx.Err()
		}
		if s.streamFitsLocked(firstNeed) {
			s.reserved.Bytes += firstNeed.Bytes
			s.reserved.Messages += firstNeed.Messages
			s.mu.Unlock()
			break
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ch:
		case <-s.done:
			return Batch{}, ErrClosed
		case <-ctx.Done():
			return Batch{}, ctx.Err()
		}
	}

	var budgetFirst Progress
	if s.budget != nil {
		budgetFirst = s.budget.normalize(firstNeed)
		if err := s.budget.acquire(ctx, s.done, budgetFirst); err != nil {
			s.mu.Lock()
			s.reserved.Bytes -= firstNeed.Bytes
			s.reserved.Messages -= firstNeed.Messages
			s.broadcastLocked()
			s.mu.Unlock()
			return Batch{}, err
		}
	}

	s.mu.Lock()
	if s.closed {
		s.reserved.Bytes -= firstNeed.Bytes
		s.reserved.Messages -= firstNeed.Messages
		s.mu.Unlock()
		if s.budget != nil {
			s.budget.release(budgetFirst)
		}
		return Batch{}, ErrClosed
	}

	s.reserved.Bytes -= firstNeed.Bytes
	s.reserved.Messages -= firstNeed.Messages
	s.sent.Bytes += firstNeed.Bytes
	s.sent.Messages += firstNeed.Messages
	s.budgetHeld.Bytes += budgetFirst.Bytes
	s.budgetHeld.Messages += budgetFirst.Messages

	batchBytes := firstBytes
	count := 1
	for i := 1; i < len(payloads); i++ {
		nextBytes := int64(len(payloads[i]))
		if maxBatchBytes > 0 && batchBytes+nextBytes > maxBatchBytes {
			break
		}
		nextNeed := Progress{Bytes: nextBytes, Messages: 1}
		if !s.streamFitsLocked(nextNeed) {
			break
		}
		var budgetNext Progress
		if s.budget != nil {
			budgetNext = s.budget.normalize(nextNeed)
			if !s.budget.tryAcquireAdditional(budgetNext) {
				break
			}
		}
		s.sent.Bytes += nextNeed.Bytes
		s.sent.Messages += nextNeed.Messages
		s.budgetHeld.Bytes += budgetNext.Bytes
		s.budgetHeld.Messages += budgetNext.Messages
		batchBytes += nextBytes
		count++
	}

	msgs := make([]Message, count)
	for i := 0; i < count; i++ {
		s.nextSeq++
		msgs[i] = Message{Seq: s.nextSeq, Data: payloads[i]}
	}
	s.mu.Unlock()
	return Batch{Messages: msgs, Bytes: batchBytes}, nil
}

// WaitAcked blocks until everything sent so far has been acknowledged, ctx is
// canceled, or the stream closes (ErrClosed). It is for the last message of a
// stream: the caller is about to tear the transport down.
func (s *Sender) WaitAcked(ctx context.Context) error {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return ErrClosed
		}
		if s.acked == s.sent {
			s.mu.Unlock()
			return nil
		}
		ch := s.notifyCh
		s.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Ack applies a cumulative consumer progress report.
//
// Validation follows port-forwarding semantics:
//   - Negative values are rejected with ErrInvalidAck.
//   - Backwards or duplicate values are explicitly ignored (acked is monotonic).
//   - Values exceeding what was sent are clamped to sent so a miscounting peer
//     cannot make in-flight counts negative or over-release shared budget.
func (s *Sender) Ack(consumed Progress) error {
	if consumed.Bytes < 0 || consumed.Messages < 0 {
		return ErrInvalidAck
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}

	nextBytes := clampAck(consumed.Bytes, s.acked.Bytes, s.sent.Bytes)
	nextMsgs := clampAck(consumed.Messages, s.acked.Messages, s.sent.Messages)

	delta := Progress{
		Bytes:    nextBytes - s.acked.Bytes,
		Messages: nextMsgs - s.acked.Messages,
	}
	if delta.Bytes == 0 && delta.Messages == 0 {
		s.mu.Unlock()
		return nil
	}

	s.acked.Bytes = nextBytes
	s.acked.Messages = nextMsgs

	var budgetRelease Progress
	if s.budget != nil {
		budgetRelease = s.budget.normalize(delta)
		if budgetRelease.Bytes > s.budgetHeld.Bytes {
			budgetRelease.Bytes = s.budgetHeld.Bytes
		}
		if budgetRelease.Messages > s.budgetHeld.Messages {
			budgetRelease.Messages = s.budgetHeld.Messages
		}
		s.budgetHeld.Bytes -= budgetRelease.Bytes
		s.budgetHeld.Messages -= budgetRelease.Messages
	}
	s.broadcastLocked()
	s.mu.Unlock()

	if s.budget != nil {
		s.budget.release(budgetRelease)
	}
	return nil
}

// Close records the stream's single terminal outcome, wakes blocked senders, and
// releases this stream's remaining share of the shared connection budget exactly
// once. Returns true only on the first call.
func (s *Sender) Close(outcome Outcome) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.closed = true
	s.outcome = outcome
	held := s.budgetHeld
	s.budgetHeld = Progress{}
	close(s.done)
	s.broadcastLocked()
	s.mu.Unlock()

	if s.budget != nil {
		s.budget.release(held)
	}
	return true
}

// Outcome returns the stream's terminal outcome and whether Close has been called.
func (s *Sender) Outcome() (Outcome, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outcome, s.closed
}

// Done is closed when the stream reaches its terminal outcome.
func (s *Sender) Done() <-chan struct{} { return s.done }

// Sent returns cumulative bytes and messages committed by this sender.
func (s *Sender) Sent() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent
}

// Acked returns cumulative bytes and messages acknowledged by the peer.
func (s *Sender) Acked() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acked
}

// InFlight returns currently unacknowledged bytes and messages (Sent - Acked).
func (s *Sender) InFlight() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Progress{
		Bytes:    s.sent.Bytes - s.acked.Bytes,
		Messages: s.sent.Messages - s.acked.Messages,
	}
}

func clampAck(consumed, acked, sent int64) int64 {
	next := acked
	if consumed > next {
		next = consumed
	}
	if next > sent {
		next = sent
	}
	return next
}
