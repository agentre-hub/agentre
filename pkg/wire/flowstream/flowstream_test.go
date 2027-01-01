package flowstream_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
)

// Shared scenario fixture format (testdata/scenarios.json), consumed by Go here
// and by the TypeScript client later:
//
//   {
//     "version": 1,
//     "scenarios": [{
//       "name": string,
//       "budget":    { "bytes": int64, "messages": int64 }?,        // optional shared Budget
//       "senders":   { "<id>": { "bytes": int64, "messages": int64 } }?,
//       "receivers": { "<id>": { "bytes": int64, "messages": int64 } }?,
//       "steps":     [{ "op": string, ... }]
//     }]
//   }
//
// Supported step ops:
//   - send:           AcquireBatch(payloads, max_batch_bytes); set async:true + id to run in background.
//   - assert_pending: assert an async send with id has not completed yet.
//   - wait_send:      wait for an async send with id and verify seqs/payloads/error.
//   - ack:            Sender.Ack({bytes, messages}); verify error, acked, in_flight.
//   - close_sender:   Sender.Close({reason, message, code}); verify first-close flag and outcome.
//   - assert_budget:  verify Budget.Used().
//   - deliver:        Receiver.Deliver(seq, payload); verify typed error.
//   - take:           Receiver.Take; verify seq/payload/error.
//   - receiver_ack:   Receiver.Ack / AckIf(threshold); verify ok and cumulative progress.
//   - close_receiver: Receiver.Close({reason, message, code}); verify first-close flag and outcome.
//
// Error tokens: "closed", "message_too_large", "invalid_ack", "invalid_seq",
// "seq_gap", "seq_duplicate", "window_exceeded", "canceled".

type scenarioFile struct {
	Version   int        `json:"version"`
	Scenarios []scenario `json:"scenarios"`
}

type jsonLimits struct {
	Bytes    int64 `json:"bytes"`
	Messages int64 `json:"messages"`
}

type jsonOutcome struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Code    int32  `json:"code"`
}

type scenario struct {
	Name      string                `json:"name"`
	Budget    *jsonLimits           `json:"budget"`
	Senders   map[string]jsonLimits `json:"senders"`
	Receivers map[string]jsonLimits `json:"receivers"`
	Steps     []step                `json:"steps"`
}

type step struct {
	Op             string       `json:"op"`
	ID             string       `json:"id"`
	Target         string       `json:"target"`
	Payloads       []string     `json:"payloads"`
	Payload        string       `json:"payload"`
	MaxBatchBytes  int64        `json:"max_batch_bytes"`
	Async          bool         `json:"async"`
	Seq            uint64       `json:"seq"`
	Bytes          int64        `json:"bytes"`
	Messages       int64        `json:"messages"`
	Reason         string       `json:"reason"`
	Message        string       `json:"message"`
	Code           int32        `json:"code"`
	Threshold      *jsonLimits  `json:"threshold"`
	ExpectError    string       `json:"expect_error"`
	ExpectSeq      *uint64      `json:"expect_seq"`
	ExpectSeqs     []uint64     `json:"expect_seqs"`
	ExpectPayload  *string      `json:"expect_payload"`
	ExpectPayloads []string     `json:"expect_payloads"`
	ExpectAcked    *jsonLimits  `json:"expect_acked"`
	ExpectInFlight *jsonLimits  `json:"expect_in_flight"`
	ExpectUsed     *jsonLimits  `json:"expect_used"`
	ExpectFirst    *bool        `json:"expect_first"`
	ExpectOutcome  *jsonOutcome `json:"expect_outcome"`
	ExpectOk       *bool        `json:"expect_ok"`
	ExpectProgress *jsonLimits  `json:"expect_progress"`
}

type asyncSendResult struct {
	batch flowstream.Batch
	err   error
}

func assertErrorToken(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		require.NoError(t, err)
		return
	}
	require.Error(t, err, "expected error %q", want)
	var target error
	switch want {
	case "closed":
		target = flowstream.ErrClosed
	case "message_too_large":
		target = flowstream.ErrMessageTooLarge
	case "invalid_ack":
		target = flowstream.ErrInvalidAck
	case "invalid_seq":
		target = flowstream.ErrInvalidSeq
	case "seq_gap":
		target = flowstream.ErrSeqGap
	case "seq_duplicate":
		target = flowstream.ErrSeqDuplicate
	case "window_exceeded":
		target = flowstream.ErrWindowExceeded
	case "canceled":
		target = context.Canceled
	default:
		t.Fatalf("unknown error token %q", want)
	}
	assert.True(t, errors.Is(err, target), "got error %v, want %v (%q)", err, target, want)
}

func assertBatchMatches(t *testing.T, batch flowstream.Batch, wantSeqs []uint64, wantPayloads []string) {
	t.Helper()
	if wantSeqs != nil {
		gotSeqs := make([]uint64, len(batch.Messages))
		for i, m := range batch.Messages {
			gotSeqs[i] = m.Seq
		}
		assert.Equal(t, wantSeqs, gotSeqs)
	}
	if wantPayloads != nil {
		gotPayloads := make([]string, len(batch.Messages))
		for i, m := range batch.Messages {
			gotPayloads[i] = string(m.Data)
		}
		assert.Equal(t, wantPayloads, gotPayloads)
	}
}

func TestSharedScenarios(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "scenarios.json"))
	require.NoError(t, err)
	var file scenarioFile
	require.NoError(t, json.Unmarshal(raw, &file))
	require.Equal(t, 1, file.Version)
	require.NotEmpty(t, file.Scenarios)

	for _, sc := range file.Scenarios {
		t.Run(sc.Name, func(t *testing.T) {
			var budget *flowstream.Budget
			if sc.Budget != nil {
				budget = flowstream.NewBudget(flowstream.Limits{Bytes: sc.Budget.Bytes, Messages: sc.Budget.Messages})
			}
			senders := make(map[string]*flowstream.Sender, len(sc.Senders))
			for name, lim := range sc.Senders {
				senders[name] = flowstream.NewSender(flowstream.Limits{Bytes: lim.Bytes, Messages: lim.Messages}, budget)
			}
			receivers := make(map[string]*flowstream.Receiver, len(sc.Receivers))
			for name, lim := range sc.Receivers {
				receivers[name] = flowstream.NewReceiver(flowstream.Limits{Bytes: lim.Bytes, Messages: lim.Messages})
			}
			pending := make(map[string]chan asyncSendResult)
			t.Cleanup(func() {
				for _, s := range senders {
					s.Close(flowstream.Outcome{Reason: "cleanup"})
				}
				for _, r := range receivers {
					r.Close(flowstream.Outcome{Reason: "cleanup"})
				}
				for _, ch := range pending {
					<-ch
				}
			})

			for idx, st := range sc.Steps {
				switch st.Op {
				case "send":
					s := senders[st.Target]
					require.NotNil(t, s, "step %d: unknown sender %q", idx, st.Target)
					payloads := make([][]byte, len(st.Payloads))
					for i, p := range st.Payloads {
						payloads[i] = []byte(p)
					}
					if st.Async {
						require.NotEmpty(t, st.ID, "step %d: async send requires id", idx)
						ch := make(chan asyncSendResult, 1)
						pending[st.ID] = ch
						go func(maxBatch int64) {
							batch, sendErr := s.AcquireBatch(context.Background(), payloads, maxBatch)
							ch <- asyncSendResult{batch: batch, err: sendErr}
						}(st.MaxBatchBytes)
						continue
					}
					batch, sendErr := s.AcquireBatch(context.Background(), payloads, st.MaxBatchBytes)
					assertErrorToken(t, sendErr, st.ExpectError)
					if st.ExpectError == "" {
						assertBatchMatches(t, batch, st.ExpectSeqs, st.ExpectPayloads)
					}
					if st.ExpectInFlight != nil {
						assert.Equal(t, flowstream.Progress{Bytes: st.ExpectInFlight.Bytes, Messages: st.ExpectInFlight.Messages}, s.InFlight())
					}

				case "assert_pending":
					ch, ok := pending[st.ID]
					require.True(t, ok, "step %d: unknown async op %q", idx, st.ID)
					select {
					case res := <-ch:
						delete(pending, st.ID)
						t.Fatalf("step %d: expected %q to stay pending, but finished with batch=%+v err=%v", idx, st.ID, res.batch, res.err)
					case <-time.After(25 * time.Millisecond):
					}

				case "wait_send":
					ch, ok := pending[st.ID]
					require.True(t, ok, "step %d: unknown async op %q", idx, st.ID)
					select {
					case res := <-ch:
						delete(pending, st.ID)
						assertErrorToken(t, res.err, st.ExpectError)
						if st.ExpectError == "" {
							assertBatchMatches(t, res.batch, st.ExpectSeqs, st.ExpectPayloads)
						}
					case <-time.After(3 * time.Second):
						t.Fatalf("step %d: timed out waiting for %q", idx, st.ID)
					}

				case "ack":
					s := senders[st.Target]
					require.NotNil(t, s, "step %d: unknown sender %q", idx, st.Target)
					ackErr := s.Ack(flowstream.Progress{Bytes: st.Bytes, Messages: st.Messages})
					assertErrorToken(t, ackErr, st.ExpectError)
					if st.ExpectAcked != nil {
						assert.Equal(t, flowstream.Progress{Bytes: st.ExpectAcked.Bytes, Messages: st.ExpectAcked.Messages}, s.Acked())
					}
					if st.ExpectInFlight != nil {
						assert.Equal(t, flowstream.Progress{Bytes: st.ExpectInFlight.Bytes, Messages: st.ExpectInFlight.Messages}, s.InFlight())
					}

				case "close_sender":
					s := senders[st.Target]
					require.NotNil(t, s, "step %d: unknown sender %q", idx, st.Target)
					first := s.Close(flowstream.Outcome{Reason: st.Reason, Message: st.Message, Code: st.Code})
					if st.ExpectFirst != nil {
						assert.Equal(t, *st.ExpectFirst, first, "step %d", idx)
					}
					if st.ExpectOutcome != nil {
						got, closed := s.Outcome()
						require.True(t, closed)
						assert.Equal(t, flowstream.Outcome{
							Reason:  st.ExpectOutcome.Reason,
							Message: st.ExpectOutcome.Message,
							Code:    st.ExpectOutcome.Code,
						}, got)
					}

				case "assert_budget":
					require.NotNil(t, budget, "step %d: no budget configured", idx)
					assert.Equal(t, flowstream.Progress{Bytes: st.ExpectUsed.Bytes, Messages: st.ExpectUsed.Messages}, budget.Used())

				case "deliver":
					r := receivers[st.Target]
					require.NotNil(t, r, "step %d: unknown receiver %q", idx, st.Target)
					deliverErr := r.Deliver(st.Seq, []byte(st.Payload))
					assertErrorToken(t, deliverErr, st.ExpectError)

				case "take":
					r := receivers[st.Target]
					require.NotNil(t, r, "step %d: unknown receiver %q", idx, st.Target)
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					msg, takeErr := r.Take(ctx)
					cancel()
					assertErrorToken(t, takeErr, st.ExpectError)
					if st.ExpectError == "" {
						if st.ExpectSeq != nil {
							assert.Equal(t, *st.ExpectSeq, msg.Seq)
						}
						if st.ExpectPayload != nil {
							assert.Equal(t, *st.ExpectPayload, string(msg.Data))
						}
					}

				case "receiver_ack":
					r := receivers[st.Target]
					require.NotNil(t, r, "step %d: unknown receiver %q", idx, st.Target)
					var (
						prog flowstream.Progress
						ok   bool
					)
					if st.Threshold != nil {
						prog, ok = r.AckIf(flowstream.Progress{Bytes: st.Threshold.Bytes, Messages: st.Threshold.Messages})
					} else {
						prog, ok = r.Ack()
					}
					if st.ExpectOk != nil {
						assert.Equal(t, *st.ExpectOk, ok, "step %d", idx)
					}
					if st.ExpectProgress != nil {
						assert.Equal(t, flowstream.Progress{Bytes: st.ExpectProgress.Bytes, Messages: st.ExpectProgress.Messages}, prog, "step %d", idx)
					}

				case "close_receiver":
					r := receivers[st.Target]
					require.NotNil(t, r, "step %d: unknown receiver %q", idx, st.Target)
					first := r.Close(flowstream.Outcome{Reason: st.Reason, Message: st.Message, Code: st.Code})
					if st.ExpectFirst != nil {
						assert.Equal(t, *st.ExpectFirst, first, "step %d", idx)
					}
					if st.ExpectOutcome != nil {
						got, closed := r.Outcome()
						require.True(t, closed)
						assert.Equal(t, flowstream.Outcome{
							Reason:  st.ExpectOutcome.Reason,
							Message: st.ExpectOutcome.Message,
							Code:    st.ExpectOutcome.Code,
						}, got)
					}

				default:
					t.Fatalf("step %d: unknown op %q", idx, st.Op)
				}
			}
		})
	}
}

// Given a sender blocked waiting for credit, When the caller cancels its context,
// Then Acquire unblocks with context.Canceled without leaking budget or stream credit.
func TestSender_GivenBlockedOnCredit_WhenContextCanceled_ThenUnblocksCleanlyWithoutLeakingBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := flowstream.NewBudget(flowstream.Limits{Bytes: 10, Messages: 2})
		s1 := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 2}, budget)
		s2 := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 2}, budget)

		_, err := s1.Acquire(context.Background(), []byte("1234567890"))
		require.NoError(t, err)
		require.Equal(t, flowstream.Progress{Bytes: 10, Messages: 1}, budget.Used())

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			_, acquireErr := s2.Acquire(ctx, []byte("abcd"))
			done <- acquireErr
		}()

		synctest.Wait()
		cancel()
		select {
		case gotErr := <-done:
			assert.ErrorIs(t, gotErr, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("Acquire did not unblock on context cancel")
		}

		assert.Equal(t, flowstream.Progress{}, s2.InFlight())
		assert.Equal(t, flowstream.Progress{Bytes: 10, Messages: 1}, budget.Used())

		s1.Close(flowstream.Outcome{Reason: "eof"})
		assert.Equal(t, flowstream.Progress{}, budget.Used())
	})
}

// Given a bytes-only ByteSender (port forwarding shape), When WaitCredit blocks on a
// full window, Then duplicate/backward acks refresh idleTimeout without advancing credit,
// advancing ack unblocks it, absence of acks expires with context.DeadlineExceeded, and
// Close records exactly one terminal outcome.
func TestByteSender_GivenBytesOnlyWindow_WhenWaitingWithIdleTimeout_ThenEveryAckRefreshesDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := flowstream.NewByteSender(16)

		credit, err := s.WaitCredit(context.Background(), 50*time.Millisecond)
		require.NoError(t, err)
		assert.Equal(t, int64(16), credit)
		require.NoError(t, s.Commit(16))

		// No ack at all -> idle timeout expires.
		_, err = s.WaitCredit(context.Background(), 30*time.Millisecond)
		assert.ErrorIs(t, err, context.DeadlineExceeded)

		// Repeated identical/backward acks keep WaitCredit alive past idleTimeout.
		waitDone := make(chan struct {
			credit int64
			err    error
		}, 1)
		go func() {
			c, werr := s.WaitCredit(context.Background(), 80*time.Millisecond)
			waitDone <- struct {
				credit int64
				err    error
			}{c, werr}
		}()
		synctest.Wait()

		for i := 0; i < 6; i++ {
			time.Sleep(25 * time.Millisecond)
			require.NoError(t, s.Ack(0))
			synctest.Wait()
		}
		select {
		case res := <-waitDone:
			t.Fatalf("duplicate acks should have kept WaitCredit alive, got credit=%d err=%v", res.credit, res.err)
		default:
		}

		// Negative ack rejected.
		assert.ErrorIs(t, s.Ack(-1), flowstream.ErrInvalidAck)

		// Advancing ack unblocks WaitCredit with exact freed bytes; beyond-sent clamps.
		require.NoError(t, s.Ack(10))
		select {
		case res := <-waitDone:
			require.NoError(t, res.err)
			assert.Equal(t, int64(10), res.credit)
		case <-time.After(2 * time.Second):
			t.Fatal("WaitCredit did not unblock after advancing Ack")
		}
		require.NoError(t, s.Ack(999))
		assert.Equal(t, int64(0), s.InFlight())

		assert.True(t, s.Close(flowstream.Outcome{Reason: "eof"}))
		assert.False(t, s.Close(flowstream.Outcome{Reason: "late"}))
		out, closed := s.Outcome()
		require.True(t, closed)
		assert.Equal(t, "eof", out.Reason)
		assert.ErrorIs(t, s.Commit(1), flowstream.ErrClosed)
	})
}

// Given a receiver with DeliverBatch, When any message in the batch violates sequence or
// window rules, Then the whole batch is rejected atomically without partial delivery.
func TestReceiver_GivenDeliverBatchWithInvalidItem_ThenRejectedAtomically(t *testing.T) {
	r := flowstream.NewReceiver(flowstream.Limits{Bytes: 10, Messages: 3})

	// Seq gap on second message rejects entire batch.
	err := r.DeliverBatch([]flowstream.Message{
		{Seq: 1, Data: []byte("ab")},
		{Seq: 3, Data: []byte("cd")},
	})
	assert.ErrorIs(t, err, flowstream.ErrSeqGap)
	assert.Equal(t, flowstream.Progress{}, r.Received())

	// Window overflow on second message rejects entire batch.
	err = r.DeliverBatch([]flowstream.Message{
		{Seq: 1, Data: []byte("123456")},
		{Seq: 2, Data: []byte("78901")},
	})
	assert.ErrorIs(t, err, flowstream.ErrWindowExceeded)
	assert.Equal(t, flowstream.Progress{}, r.Received())

	// Valid batch succeeds and Drain returns all messages in order.
	require.NoError(t, r.DeliverBatch([]flowstream.Message{
		{Seq: 1, Data: []byte("12345")},
		{Seq: 2, Data: []byte("67890")},
	}))
	msgs, closed := r.Drain()
	assert.False(t, closed)
	require.Len(t, msgs, 2)
	assert.Equal(t, uint64(1), msgs[0].Seq)
	assert.Equal(t, "12345", string(msgs[0].Data))
	assert.Equal(t, uint64(2), msgs[1].Seq)
	assert.Equal(t, "67890", string(msgs[1].Data))
}

// Given multiple concurrent streams sharing a tight connection budget while one stream is
// permanently stalled, When active streams send and ack concurrently under -race, Then all
// active streams make fair progress, closing releases budget exactly once, and no goroutines leak.
func TestBudget_GivenConcurrentStreamsAndStalledPeer_ThenFairProgressAndNoGoroutineLeaks(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()

	budget := flowstream.NewBudget(flowstream.Limits{Bytes: 1024, Messages: 8})
	stalled := flowstream.NewSender(flowstream.Limits{Bytes: 256, Messages: 2}, budget)
	_, err := stalled.Acquire(context.Background(), make([]byte, 128))
	require.NoError(t, err)
	_, err = stalled.Acquire(context.Background(), make([]byte, 128))
	require.NoError(t, err)

	const activeStreams = 4
	const msgsPerStream = 20
	var totalDelivered atomic.Int64
	var wg sync.WaitGroup

	for i := 0; i < activeStreams; i++ {
		s := flowstream.NewSender(flowstream.Limits{Bytes: 256, Messages: 2}, budget)
		r := flowstream.NewReceiver(flowstream.Limits{Bytes: 256, Messages: 2})
		wg.Add(2)

		go func() {
			defer wg.Done()
			for m := 0; m < msgsPerStream; m++ {
				msg, aerr := s.Acquire(context.Background(), []byte("payload-12345678"))
				require.NoError(t, aerr)
				require.NoError(t, r.Deliver(msg.Seq, msg.Data))
			}
			s.Close(flowstream.Outcome{Reason: "eof"})
			r.Close(flowstream.Outcome{Reason: "eof"})
		}()

		go func() {
			defer wg.Done()
			for {
				_, terr := r.Take(context.Background())
				if errors.Is(terr, flowstream.ErrClosed) {
					return
				}
				require.NoError(t, terr)
				totalDelivered.Add(1)
				if ack, ok := r.Ack(); ok {
					require.NoError(t, s.Ack(ack))
				}
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, int64(activeStreams*msgsPerStream), totalDelivered.Load())

	// Only stalled stream's 256 bytes / 2 msgs remain in the shared budget.
	assert.Equal(t, flowstream.Progress{Bytes: 256, Messages: 2}, budget.Used())

	// Concurrent Close calls release stalled's budget share exactly once.
	var closeWG sync.WaitGroup
	var firstCount atomic.Int32
	for i := 0; i < 8; i++ {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			if stalled.Close(flowstream.Outcome{Reason: "host_gone"}) {
				firstCount.Add(1)
			}
		}()
	}
	closeWG.Wait()
	assert.Equal(t, int32(1), firstCount.Load())
	assert.Equal(t, flowstream.Progress{}, budget.Used())

	require.Eventually(t, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= before+2
	}, 2*time.Second, 20*time.Millisecond, "expected no leaked goroutines (before=%d now=%d)", before, runtime.NumGoroutine())
}

// Given zero-byte messages on a message-count-limited stream, When messages are acquired,
// delivered, taken, and acked, Then message count alone enforces backpressure and produces
// cumulative message acks.
func TestStream_GivenZeroByteMessagesWithMessageLimit_ThenCountEnforcesWindowAndAcks(t *testing.T) {
	s := flowstream.NewSender(flowstream.Limits{Bytes: 1024, Messages: 2}, nil)
	r := flowstream.NewReceiver(flowstream.Limits{Bytes: 1024, Messages: 2})

	m1, err := s.Acquire(context.Background(), nil)
	require.NoError(t, err)
	m2, err := s.Acquire(context.Background(), []byte{})
	require.NoError(t, err)
	require.NoError(t, r.Deliver(m1.Seq, m1.Data))
	require.NoError(t, r.Deliver(m2.Seq, m2.Data))

	// Third message blocks sender because message window (2) is full.
	blockedCtx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	_, err = s.Acquire(blockedCtx, nil)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	// Receiver rejects unacked 3rd empty message.
	assert.ErrorIs(t, r.Deliver(3, nil), flowstream.ErrWindowExceeded)

	// Consumer takes one empty message and produces cumulative ack {Bytes:0, Messages:1}.
	got, err := r.Take(context.Background())
	require.NoError(t, err)
	assert.Equal(t, uint64(1), got.Seq)
	ack, ok := r.Ack()
	require.True(t, ok)
	assert.Equal(t, flowstream.Progress{Bytes: 0, Messages: 1}, ack)

	require.NoError(t, s.Ack(ack))
	m3, err := s.Acquire(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, uint64(3), m3.Seq)
	require.NoError(t, r.Deliver(m3.Seq, m3.Data))
}

// Given a shared budget smaller than a stream's own byte limit, When a message exceeds the
// budget byte limit, Then Acquire rejects it immediately with ErrMessageTooLarge.
func TestSender_GivenMessageExceedsBudgetLimit_ThenErrMessageTooLarge(t *testing.T) {
	budget := flowstream.NewBudget(flowstream.Limits{Bytes: 8, Messages: 4})
	s := flowstream.NewSender(flowstream.Limits{Bytes: 32, Messages: 4}, budget)

	_, err := s.Acquire(context.Background(), make([]byte, 9))
	assert.ErrorIs(t, err, flowstream.ErrMessageTooLarge)
	assert.Equal(t, flowstream.Progress{}, budget.Used())
}

// Given two senders contending on a tight shared budget where another peer is already
// waiting, When the granted sender has multiple small payloads queued, Then it yields
// extra coalescing slots so the waiting peer gets a fair turn.
func TestBudget_GivenWaitingPeer_WhenGrantedSenderCoalesces_ThenYieldsRemainingSlots(t *testing.T) {
	budget := flowstream.NewBudget(flowstream.Limits{Bytes: 20, Messages: 4})
	holder := flowstream.NewSender(flowstream.Limits{Bytes: 20, Messages: 4}, budget)
	s1 := flowstream.NewSender(flowstream.Limits{Bytes: 20, Messages: 4}, budget)
	s2 := flowstream.NewSender(flowstream.Limits{Bytes: 20, Messages: 4}, budget)

	// Fill entire budget with holder (4 messages).
	_, err := holder.AcquireBatch(context.Background(), [][]byte{[]byte("a"), []byte("b"), []byte("c"), []byte("d")}, 0)
	require.NoError(t, err)
	require.Equal(t, flowstream.Progress{Bytes: 4, Messages: 4}, budget.Used())

	// Queue s1 first (with 3 small payloads), then s2 (with 1 payload).
	s1Done := make(chan flowstream.Batch, 1)
	go func() {
		b, aerr := s1.AcquireBatch(context.Background(), [][]byte{[]byte("1"), []byte("2"), []byte("3")}, 20)
		require.NoError(t, aerr)
		s1Done <- b
	}()
	time.Sleep(20 * time.Millisecond)

	s2Done := make(chan flowstream.Batch, 1)
	go func() {
		b, aerr := s2.AcquireBatch(context.Background(), [][]byte{[]byte("x")}, 20)
		require.NoError(t, aerr)
		s2Done <- b
	}()
	time.Sleep(20 * time.Millisecond)

	// Release 2 message slots: s1 gets its 1 granted slot, s2 gets the 2nd slot immediately.
	require.NoError(t, holder.Ack(flowstream.Progress{Bytes: 2, Messages: 2}))

	select {
	case b := <-s1Done:
		assert.Len(t, b.Messages, 1, "s1 must not starve queued s2 via greedy coalescing")
	case <-time.After(2 * time.Second):
		t.Fatal("s1 did not wake")
	}
	select {
	case b := <-s2Done:
		assert.Len(t, b.Messages, 1)
	case <-time.After(2 * time.Second):
		t.Fatal("s2 was starved")
	}

	holder.Close(flowstream.Outcome{Reason: "eof"})
	s1.Close(flowstream.Outcome{Reason: "eof"})
	s2.Close(flowstream.Outcome{Reason: "eof"})
	assert.Equal(t, flowstream.Progress{}, budget.Used())
}

// Given concurrent Acquire, context cancellation, Ack, and Close racing on a shared
// budget, When all senders finish and close, Then budget.Used returns to zero with no
// data races or leaked goroutines.
func TestBudget_GivenConcurrentCancelAckAndCloseRaces_ThenZeroLeakAndExactBudget(t *testing.T) {
	runtime.GC()
	before := runtime.NumGoroutine()

	budget := flowstream.NewBudget(flowstream.Limits{Bytes: 64, Messages: 4})
	const numSenders = 8
	var wg sync.WaitGroup
	for i := 0; i < numSenders; i++ {
		s := flowstream.NewSender(flowstream.Limits{Bytes: 32, Messages: 2}, budget)
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer s.Close(flowstream.Outcome{Reason: "done"})
			for step := 0; step < 15; step++ {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(1+((id+step)%4))*time.Millisecond)
				msg, err := s.Acquire(ctx, []byte("12345678"))
				cancel()
				if err == nil {
					_ = s.Ack(flowstream.Progress{Bytes: int64(msg.Seq) * 8, Messages: int64(msg.Seq)})
				}
			}
		}(i)
	}
	wg.Wait()

	assert.Equal(t, flowstream.Progress{}, budget.Used())
	require.Eventually(t, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= before+2
	}, 2*time.Second, 20*time.Millisecond, "expected no leaked goroutines (before=%d now=%d)", before, runtime.NumGoroutine())
}

// Given a large waiter already queued at the head of a shared budget, When a smaller
// caller arrives that would fit in the remaining bytes, Then strict FIFO queues the
// smaller caller behind the large waiter so the large request cannot starve; once enough
// budget is released, the large waiter is granted before the small waiter.
func TestBudget_GivenQueuedLargeWaiter_WhenSmallCallerArrives_ThenLargeIsNotStarved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := flowstream.NewBudget(flowstream.Limits{Bytes: 10, Messages: 4})
		holder := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		large := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		small := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		t.Cleanup(func() {
			holder.Close(flowstream.Outcome{Reason: "cleanup"})
			large.Close(flowstream.Outcome{Reason: "cleanup"})
			small.Close(flowstream.Outcome{Reason: "cleanup"})
		})

		// Hold 6 of 10 bytes (4 bytes remain free).
		_, err := holder.Acquire(context.Background(), []byte("123456"))
		require.NoError(t, err)

		order := make(chan string, 2)
		largeDone := make(chan error, 1)
		go func() {
			_, aerr := large.Acquire(context.Background(), []byte("12345678"))
			if aerr == nil {
				order <- "large"
			}
			largeDone <- aerr
		}()
		synctest.Wait()

		// Small caller only needs 2 bytes (which fits in the 4 free bytes), but strict FIFO
		// must queue it behind large so large cannot be starved.
		smallDone := make(chan error, 1)
		go func() {
			_, aerr := small.Acquire(context.Background(), []byte("ab"))
			if aerr == nil {
				order <- "small"
			}
			smallDone <- aerr
		}()
		synctest.Wait()

		select {
		case gotErr := <-smallDone:
			t.Fatalf("small caller barged ahead of queued large waiter (err=%v)", gotErr)
		default:
		}

		// Releasing 2 more bytes (total 6 free) still does not fit large (8 bytes), so
		// grantLocked must stop at large and not let small pass it.
		require.NoError(t, holder.Ack(flowstream.Progress{Bytes: 2, Messages: 0}))
		synctest.Wait()
		select {
		case gotErr := <-smallDone:
			t.Fatalf("small waiter passed queued large waiter during partial release (err=%v)", gotErr)
		default:
		}

		// Releasing the remaining 4 bytes frees all 10 bytes: large (8) + small (2) both fit in FIFO order.
		require.NoError(t, holder.Ack(flowstream.Progress{Bytes: 6, Messages: 1}))
		require.NoError(t, <-largeDone)
		require.NoError(t, <-smallDone)
		assert.Equal(t, flowstream.Progress{Bytes: 10, Messages: 2}, budget.Used())
	})
}

// Given a large waiter queued at the head of a shared budget and a smaller waiter queued
// behind it that fits in the currently available budget, When the head waiter's context
// is canceled, Then the smaller waiter behind it proceeds at once.
func TestBudget_GivenQueuedLargeWaiterAtHead_WhenCanceled_ThenWaitingSmallProceedsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := flowstream.NewBudget(flowstream.Limits{Bytes: 10, Messages: 4})
		holder := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		large := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		small := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 4}, budget)
		t.Cleanup(func() {
			holder.Close(flowstream.Outcome{Reason: "cleanup"})
			large.Close(flowstream.Outcome{Reason: "cleanup"})
			small.Close(flowstream.Outcome{Reason: "cleanup"})
		})

		_, err := holder.Acquire(context.Background(), []byte("123456"))
		require.NoError(t, err)

		largeCtx, cancelLarge := context.WithCancel(context.Background())
		largeDone := make(chan error, 1)
		go func() {
			_, aerr := large.Acquire(largeCtx, []byte("12345678"))
			largeDone <- aerr
		}()
		synctest.Wait()

		smallDone := make(chan error, 1)
		go func() {
			_, aerr := small.Acquire(context.Background(), []byte("ab"))
			smallDone <- aerr
		}()
		synctest.Wait()

		select {
		case gotErr := <-smallDone:
			t.Fatalf("small waiter should be queued behind large until large cancels (err=%v)", gotErr)
		default:
		}

		// Canceling the head waiter must immediately unblock small without any further ack.
		cancelLarge()
		assert.ErrorIs(t, <-largeDone, context.Canceled)
		select {
		case gotErr := <-smallDone:
			require.NoError(t, gotErr)
		case <-time.After(2 * time.Second):
			t.Fatal("small waiter stayed blocked after head waiter canceled")
		}
		assert.Equal(t, flowstream.Progress{Bytes: 8, Messages: 2}, budget.Used())
	})
}

// Given a stream that has exhausted its own per-stream credit and calls Acquire for a
// large payload, When another stream with free per-stream credit calls Acquire on the
// same shared budget, Then the stalled stream never enters the budget queue and never
// holds up the active stream.
func TestBudget_GivenStreamLacksOwnCredit_ThenNeverBlocksOtherStreamsOnSharedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := flowstream.NewBudget(flowstream.Limits{Bytes: 20, Messages: 4})
		stalled := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 2}, budget)
		active := flowstream.NewSender(flowstream.Limits{Bytes: 10, Messages: 2}, budget)
		stalledDone := make(chan error, 1)
		t.Cleanup(func() {
			stalled.Close(flowstream.Outcome{Reason: "cleanup"})
			active.Close(flowstream.Outcome{Reason: "cleanup"})
			<-stalledDone
		})

		// Stalled fills its own 10-byte window.
		_, err := stalled.Acquire(context.Background(), []byte("1234567890"))
		require.NoError(t, err)

		// Stalled requests another 10 bytes (lacks its own stream credit).
		go func() {
			_, aerr := stalled.Acquire(context.Background(), []byte("abcdefghij"))
			stalledDone <- aerr
		}()
		synctest.Wait()

		// Active stream must still acquire and ack repeatedly on the remaining 10 bytes.
		for i := 0; i < 3; i++ {
			msg, aerr := active.Acquire(context.Background(), []byte("1234"))
			require.NoError(t, aerr)
			require.NoError(t, active.Ack(flowstream.Progress{Bytes: int64(msg.Seq) * 4, Messages: int64(msg.Seq)}))
		}
		select {
		case gotErr := <-stalledDone:
			t.Fatalf("stalled stream unexpectedly returned %v", gotErr)
		default:
		}
	})
}

// Given messages still in flight, When a caller waits for them to be acknowledged, Then
// a partial ack does not release it, a full one does, and Close or cancellation ends it.
func TestSender_GivenMessagesInFlight_WhenWaitingUntilAcked_ThenOnlyAFullAckOrAnEndReleasesIt(t *testing.T) {
	t.Parallel()
	inFlight := func(t *testing.T) *flowstream.Sender {
		t.Helper()
		sender := flowstream.NewSender(flowstream.Limits{Bytes: 100, Messages: 10}, nil)
		require.NoError(t, sender.WaitAcked(context.Background()), "nothing sent, nothing to wait for")
		for _, payload := range [][]byte{[]byte("ab"), nil} {
			_, err := sender.Acquire(context.Background(), payload)
			require.NoError(t, err)
		}
		return sender
	}

	t.Run("full ack", func(t *testing.T) {
		sender := inFlight(t)
		done := make(chan error, 1)
		go func() { done <- sender.WaitAcked(context.Background()) }()
		// Every byte but not the empty message: still outstanding.
		require.NoError(t, sender.Ack(flowstream.Progress{Bytes: 2, Messages: 1}))
		select {
		case err := <-done:
			t.Fatalf("released by a partial ack: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		require.NoError(t, sender.Ack(flowstream.Progress{Bytes: 2, Messages: 2}))
		require.NoError(t, <-done)
	})
	t.Run("closed", func(t *testing.T) {
		sender := inFlight(t)
		done := make(chan error, 1)
		go func() { done <- sender.WaitAcked(context.Background()) }()
		sender.Close(flowstream.Outcome{Reason: "gone"})
		require.ErrorIs(t, <-done, flowstream.ErrClosed)
	})
	t.Run("canceled", func(t *testing.T) {
		sender := inFlight(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		require.ErrorIs(t, sender.WaitAcked(ctx), context.Canceled)
	})
}
