package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionForkThread_GivenWholeThread_WhenForking_ThenThreadForkOmitsLastTurnIDAndNextTurnRunsOnTheNewThread(t *testing.T) {
	// Given a persistent session resumed on an existing thread.
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		respondThreadResume(t, h, sc, `{"threadId":"thread-source","excludeTurns":true,"cwd":"/tmp/work","approvalPolicy":"never"}`, "thread-source")

		forkReq := readRPCReq(t, sc)
		assert.Equal(t, appMethodThreadFork, forkReq.Method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(forkReq.Params, &params))
		assert.Equal(t, "thread-source", params["threadId"])
		assert.Equal(t, "/tmp/work", params["cwd"])
		assert.Equal(t, "never", params["approvalPolicy"])
		assert.NotContains(t, params, "lastTurnId")
		respondRPC(h, forkReq, map[string]any{
			"thread": map[string]any{"id": "thread-forked", "forkedFromId": "thread-source"},
		})

		turnReq := readRPCReq(t, sc)
		assert.Equal(t, appMethodTurnStart, turnReq.Method)
		var turnParams map[string]any
		require.NoError(t, json.Unmarshal(turnReq.Params, &turnParams))
		assert.Equal(t, "thread-forked", turnParams["threadId"])
		respondRPC(h, turnReq, map[string]any{"turn": map[string]any{"id": "turn-forked", "status": "inProgress"}})
		h.send(map[string]any{"method": "turn/completed", "params": map[string]any{
			"threadId": "thread-forked",
			"turnId":   "turn-forked",
			"turn":     map[string]any{"id": "turn-forked", "status": "completed"},
		}})
	}

	client := New(WithCwd("/tmp/work"), WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx, Resume("thread-source"))
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	// When the whole thread is forked ("0" = no turns after the fork point).
	threadID, err := sess.ForkThread(ctx, "0")

	require.NoError(t, err)
	assert.Equal(t, "thread-forked", threadID)
	assert.Equal(t, "thread-forked", sess.ID())

	// Then the next turn starts on the forked thread, not on the source thread.
	stream, err := sess.Stream(ctx, "continue on the fork")
	require.NoError(t, err)
	for stream.Next() {
	}
	require.NoError(t, stream.Close(ctx))
	assert.Equal(t, "thread-forked", stream.SessionID())
}

func TestSessionForkThread_GivenTwoTurnsAfterTheForkPoint_WhenForking_ThenLastTurnIDIsTheThirdNewestTurn(t *testing.T) {
	// Given a thread whose newest three turns are known.
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		respondThreadResume(t, h, sc, `{"threadId":"thread-source","excludeTurns":true,"cwd":"/tmp/work","approvalPolicy":"never"}`, "thread-source")

		listReq := readRPCReq(t, sc)
		assert.Equal(t, appMethodThreadTurnsList, listReq.Method)
		assert.JSONEq(t,
			`{"threadId":"thread-source","limit":3,"sortDirection":"desc","itemsView":"summary"}`,
			string(listReq.Params))
		respondRPC(h, listReq, map[string]any{"data": []map[string]any{
			{"id": "turn-5"}, {"id": "turn-4"}, {"id": "turn-3"},
		}})

		forkReq := readRPCReq(t, sc)
		assert.Equal(t, appMethodThreadFork, forkReq.Method)
		var params map[string]any
		require.NoError(t, json.Unmarshal(forkReq.Params, &params))
		assert.Equal(t, "thread-source", params["threadId"])
		// Fork through the (N+1)-th newest turn: everything after it stays behind.
		assert.Equal(t, "turn-3", params["lastTurnId"])
		respondRPC(h, forkReq, map[string]any{
			"thread": map[string]any{"id": "thread-forked", "forkedFromId": "thread-source"},
		})
	}

	client := New(WithCwd("/tmp/work"), WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx, Resume("thread-source"))
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	// When the fork point sits two turns before the end of the thread.
	threadID, err := sess.ForkThread(ctx, "2")

	require.NoError(t, err)
	assert.Equal(t, "thread-forked", threadID)
	assert.Equal(t, "thread-forked", sess.ID())
}

func TestSessionForkThread_GivenFewerTurnsThanTheForkPointNeeds_WhenForking_ThenItFailsWithoutForking(t *testing.T) {
	// Given a thread that only holds two turns.
	var mu sync.Mutex
	var methods []string
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		record := func(method string) {
			mu.Lock()
			methods = append(methods, method)
			mu.Unlock()
		}
		initReq := readRPCReq(t, sc)
		record(initReq.Method)
		respondRPC(h, initReq, map[string]any{})
		_ = readRPCReq(t, sc) // initialized
		resumeReq := readRPCReq(t, sc)
		record(resumeReq.Method)
		respondRPC(h, resumeReq, map[string]any{"thread": map[string]any{"id": "thread-source"}})

		listReq := readRPCReq(t, sc)
		record(listReq.Method)
		respondRPC(h, listReq, map[string]any{"data": []map[string]any{
			{"id": "turn-2"}, {"id": "turn-1"},
		}})

		for sc.Scan() {
			var req rpcReq
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				return
			}
			record(req.Method)
			respondRPC(h, req, map[string]any{"thread": map[string]any{"id": "thread-forked"}})
		}
	}

	client := New(WithCwd("/tmp/work"), WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx, Resume("thread-source"))
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	// When the fork point claims three turns of tail that the thread does not have.
	threadID, err := sess.ForkThread(ctx, "3")

	// Then it fails without forking, and the session still points at the source thread.
	require.Error(t, err)
	assert.Empty(t, threadID)
	assert.Equal(t, "thread-source", sess.ID())
	mu.Lock()
	assert.NotContains(t, methods, appMethodThreadFork)
	mu.Unlock()
}
