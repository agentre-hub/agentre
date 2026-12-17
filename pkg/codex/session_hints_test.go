package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSession_PromptPredictionAndThreadName(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var (
		gotNameReq map[string]any
		gotPredReq map[string]any
	)

	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondRPC(h, readRPCReq(t, sc), map[string]any{}) // initialize
		_ = readRPCReq(t, sc)                              // initialized
		respondRPC(h, readRPCReq(t, sc), map[string]any{"thread": map[string]any{"id": "thr-1"}})
		respondRPC(h, readRPCReq(t, sc), map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}})

		h.send(map[string]any{
			"method": "item/agentMessage/delta",
			"params": map[string]any{"threadId": "thr-1", "turnId": "turn-1", "itemId": "item-1", "delta": "ok"},
		})
		h.send(map[string]any{
			"method": "turn/completed",
			"params": map[string]any{
				"threadId": "thr-1",
				"turnId":   "turn-1",
				"turn":     map[string]any{"id": "turn-1", "status": "completed"},
			},
		})

		// Handle subsequent RPC requests (thread/prediction/request & thread/name/set).
		for {
			if !sc.Scan() {
				return
			}
			var req rpcReq
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				return
			}
			switch req.Method {
			case "thread/prediction/request":
				_ = json.Unmarshal(req.Params, &gotPredReq)
				respondRPC(h, req, map[string]any{})
				// Emit failed + empty completed (both ignored) + valid completed prediction.
				h.send(map[string]any{
					"method": "thread/prediction/updated",
					"params": map[string]any{
						"threadId":     "thr-1",
						"sourceTurnId": "turn-1",
						"result":       map[string]any{"type": "failed"},
					},
				})
				h.send(map[string]any{
					"method": "thread/prediction/updated",
					"params": map[string]any{
						"threadId":     "thr-1",
						"sourceTurnId": "turn-1",
						"result":       map[string]any{"type": "completed", "text": "   "},
					},
				})
				h.send(map[string]any{
					"method": "thread/prediction/updated",
					"params": map[string]any{
						"threadId":     "thr-1",
						"sourceTurnId": "turn-1",
						"result":       map[string]any{"type": "completed", "text": "Add unit tests for prediction"},
					},
				})
			case "thread/name/set":
				_ = json.Unmarshal(req.Params, &gotNameReq)
				respondRPC(h, req, map[string]any{})
				// Emit empty name (ignored) and valid updated name.
				h.send(map[string]any{
					"method": "thread/name/updated",
					"params": map[string]any{"threadId": "thr-1", "threadName": nil},
				})
				h.send(map[string]any{
					"method": "thread/name/updated",
					"params": map[string]any{"threadId": "thr-1", "threadName": "Codex Synced Title"},
				})
			}
		}
	}

	client := New(WithAppServerRunnerForTesting(runner))
	sess, err := client.OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	stream, err := sess.Stream(ctx, "hello")
	require.NoError(t, err)
	for stream.Next() {
	}
	assert.Equal(t, "turn-1", sess.LastTurnID())

	// Request prediction for completed turn.
	require.NoError(t, sess.RequestThreadPrediction(ctx, sess.LastTurnID()))
	select {
	case ev := <-sess.SessionEvents():
		assert.Equal(t, EventPromptSuggestion, ev.Kind)
		assert.Equal(t, "thr-1", ev.SessionID)
		assert.Equal(t, "Add unit tests for prediction", ev.Text)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EventPromptSuggestion")
	}
	assert.Equal(t, map[string]any{"threadId": "thr-1", "sourceTurnId": "turn-1"}, gotPredReq)

	// SetThreadName rejects empty name, sends thread/name/set for valid name, and receives thread/name/updated.
	require.Error(t, sess.SetThreadName(ctx, "   "))
	require.NoError(t, sess.SetThreadName(ctx, "Codex Synced Title"))
	select {
	case ev := <-sess.SessionEvents():
		assert.Equal(t, EventSessionTitleChanged, ev.Kind)
		assert.Equal(t, "thr-1", ev.SessionID)
		assert.Equal(t, "Codex Synced Title", ev.Text)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for EventSessionTitleChanged")
	}
	assert.Equal(t, map[string]any{"threadId": "thr-1", "name": "Codex Synced Title"}, gotNameReq)
}
