package flowstream

import (
	"context"
	"sync"
)

// Receiver validates contiguous 1-based inbound sequence numbers, enforces
// unacknowledged window limits, queues messages for the consumer, and emits
// cumulative acks only after the consumer has taken the data.
type Receiver struct {
	limits Limits

	mu       sync.Mutex
	lastSeq  uint64
	received Progress
	consumed Progress
	acked    Progress
	queue    []Message
	closed   bool
	outcome  Outcome

	readyCh  chan struct{}
	notifyCh chan struct{}
	done     chan struct{}
}

// NewReceiver creates a stream receiver enforcing limits on unacknowledged
// inbound data (received - acked). A zero limit on an axis disables enforcement
// on that axis.
func NewReceiver(limits Limits) *Receiver {
	return &Receiver{
		limits:   limits,
		readyCh:  make(chan struct{}, 1),
		notifyCh: make(chan struct{}),
		done:     make(chan struct{}),
	}
}

func (r *Receiver) signalLocked() {
	select {
	case r.readyCh <- struct{}{}:
	default:
	}
	close(r.notifyCh)
	r.notifyCh = make(chan struct{})
}

func (r *Receiver) validateNextLocked(seq uint64, size int64, curLastSeq uint64, curReceived Progress) error {
	if seq == 0 {
		return ErrInvalidSeq
	}
	expected := curLastSeq + 1
	if seq < expected {
		return ErrSeqDuplicate
	}
	if seq > expected {
		return ErrSeqGap
	}
	if r.limits.Bytes > 0 && (curReceived.Bytes-r.acked.Bytes)+size > r.limits.Bytes {
		return ErrWindowExceeded
	}
	if r.limits.Messages > 0 && (curReceived.Messages-r.acked.Messages)+1 > r.limits.Messages {
		return ErrWindowExceeded
	}
	return nil
}

// Deliver validates and enqueues a single inbound message. Safe to call from a
// non-blocking transport read loop.
func (r *Receiver) Deliver(seq uint64, data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	size := int64(len(data))
	if err := r.validateNextLocked(seq, size, r.lastSeq, r.received); err != nil {
		return err
	}
	r.lastSeq = seq
	r.received.Bytes += size
	r.received.Messages++
	r.queue = append(r.queue, Message{Seq: seq, Data: data})
	r.signalLocked()
	return nil
}

// DeliverBatch validates all messages in msgs atomically before enqueueing any.
func (r *Receiver) DeliverBatch(msgs []Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	if len(msgs) == 0 {
		return nil
	}
	curLastSeq := r.lastSeq
	curReceived := r.received
	for _, msg := range msgs {
		size := int64(len(msg.Data))
		if err := r.validateNextLocked(msg.Seq, size, curLastSeq, curReceived); err != nil {
			return err
		}
		curLastSeq = msg.Seq
		curReceived.Bytes += size
		curReceived.Messages++
	}
	r.lastSeq = curLastSeq
	r.received = curReceived
	r.queue = append(r.queue, msgs...)
	r.signalLocked()
	return nil
}

// Take blocks until the next ordered message is available, removes it from the
// queue, and marks it consumed. Buffered messages delivered before Close are
// still returned in order before ErrClosed is reported.
func (r *Receiver) Take(ctx context.Context) (Message, error) {
	for {
		r.mu.Lock()
		if len(r.queue) > 0 {
			msg := r.queue[0]
			r.queue[0] = Message{}
			r.queue = r.queue[1:]
			if len(r.queue) == 0 {
				r.queue = nil
			}
			r.consumed.Bytes += int64(len(msg.Data))
			r.consumed.Messages++
			r.mu.Unlock()
			return msg, nil
		}
		if r.closed {
			r.mu.Unlock()
			return Message{}, ErrClosed
		}
		if ctx.Err() != nil {
			r.mu.Unlock()
			return Message{}, ctx.Err()
		}
		ch := r.notifyCh
		r.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return Message{}, ctx.Err()
		}
	}
}

// Drain atomically takes all currently queued messages, marks them consumed, and
// reports whether the stream has closed.
func (r *Receiver) Drain() (msgs []Message, closed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	msgs, r.queue = r.queue, nil
	for _, msg := range msgs {
		r.consumed.Bytes += int64(len(msg.Data))
		r.consumed.Messages++
	}
	return msgs, r.closed
}

// Ready returns a buffered-1 signal channel that fires when data arrives or the
// receiver closes, for consumers driving a Drain loop.
func (r *Receiver) Ready() <-chan struct{} { return r.readyCh }

// Ack emits the cumulative consumed progress if any new bytes or messages were
// taken by the consumer since the previous ack.
func (r *Receiver) Ack() (Progress, bool) {
	return r.AckIf(Progress{})
}

// AckIf emits the cumulative consumed progress once unacked consumption reaches
// either non-zero threshold (bytes or messages). A zero threshold emits on any
// new consumption.
func (r *Receiver) AckIf(threshold Progress) (Progress, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	deltaBytes := r.consumed.Bytes - r.acked.Bytes
	deltaMsgs := r.consumed.Messages - r.acked.Messages
	if deltaBytes == 0 && deltaMsgs == 0 {
		return r.acked, false
	}
	if threshold.Bytes > 0 || threshold.Messages > 0 {
		byteHit := threshold.Bytes > 0 && deltaBytes >= threshold.Bytes
		msgHit := threshold.Messages > 0 && deltaMsgs >= threshold.Messages
		if !byteHit && !msgHit {
			return r.acked, false
		}
	}
	r.acked = r.consumed
	return r.acked, true
}

// Close records the stream's single terminal outcome and wakes waiting consumers.
// Already-delivered messages remain drainable until consumed. Returns true only
// on the first call.
func (r *Receiver) Close(outcome Outcome) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return false
	}
	r.closed = true
	r.outcome = outcome
	close(r.done)
	r.signalLocked()
	return true
}

// Outcome returns the stream's terminal outcome and whether Close has been called.
func (r *Receiver) Outcome() (Outcome, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.outcome, r.closed
}

// Done is closed when the receiver reaches its terminal outcome.
func (r *Receiver) Done() <-chan struct{} { return r.done }

// Received returns cumulative bytes and messages accepted by Deliver.
func (r *Receiver) Received() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.received
}

// Consumed returns cumulative bytes and messages taken by the consumer.
func (r *Receiver) Consumed() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.consumed
}

// Acked returns cumulative bytes and messages emitted by Ack / AckIf.
func (r *Receiver) Acked() Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.acked
}
