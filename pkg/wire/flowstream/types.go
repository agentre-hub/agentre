// Package flowstream implements transport-neutral flow control, cumulative ack
// metering, message coalescing, sequence validation, and single-outcome closing
// shared by port forwarding and long-lived plugin calls.
package flowstream

import "errors"

var (
	// ErrClosed indicates the stream has already reached a terminal outcome.
	ErrClosed = errors.New("flowstream: stream closed")
	// ErrMessageTooLarge indicates a single message exceeds the stream or shared
	// connection budget byte limit and can never fit in the window.
	ErrMessageTooLarge = errors.New("flowstream: message exceeds byte limit")
	// ErrInvalidAck indicates an ack carried negative cumulative progress.
	ErrInvalidAck = errors.New("flowstream: invalid ack progress")
	// ErrInvalidSeq indicates a delivered message carried sequence number 0.
	ErrInvalidSeq = errors.New("flowstream: sequence number must be positive")
	// ErrSeqGap indicates a delivered message skipped one or more sequence numbers.
	ErrSeqGap = errors.New("flowstream: sequence number gap")
	// ErrSeqDuplicate indicates a delivered message repeated an already-seen sequence number.
	ErrSeqDuplicate = errors.New("flowstream: duplicate sequence number")
	// ErrWindowExceeded indicates delivered data exceeded the receiver's unacknowledged window.
	ErrWindowExceeded = errors.New("flowstream: unacknowledged window exceeded")
)

// Limits bounds unacknowledged in-flight volume.
// A zero (or negative) value on either axis disables that axis; in particular,
// Messages == 0 means "bytes only", as used by port forwarding.
type Limits struct {
	Bytes    int64
	Messages int64
}

// Progress represents cumulative byte and message counts.
type Progress struct {
	Bytes    int64
	Messages int64
}

// Outcome is the single terminal state of a stream, observable by both sides.
// Code is optional (0 when unused; port forwarding carries domain error codes here).
type Outcome struct {
	Reason  string
	Message string
	Code    int32
}

// Message is one ordered unit on a stream with a 1-based contiguous sequence number.
type Message struct {
	Seq  uint64
	Data []byte
}

// Batch is one or more adjacent messages coalesced for a single transport send
// while preserving individual message boundaries and order.
type Batch struct {
	Messages []Message
	Bytes    int64
}
