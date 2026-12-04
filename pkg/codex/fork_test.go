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
	// Given a session opened on an existing thread that some other process is the
	// writer of: this process must not thread/resume it, because the source
	// conversation's own app-server may hold that thread's active writer.
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)

		// Then the first request after initialize forks the source thread by id,
		// without ever resuming it.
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

		// Then the source thread is read by id, never resumed.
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

		listReq := readRPCReq(t, sc)
		record(listReq.Method)
		assert.Equal(t, appMethodThreadTurnsList, listReq.Method)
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
	assert.NotContains(t, methods, appMethodThreadResume)
	mu.Unlock()
}

func TestSessionForkThread_GivenAClosedSession_WhenForking_ThenItFailsWithoutTalkingToTheAppServer(t *testing.T) {
	// Given a session whose app-server has already been terminated.
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)
		for sc.Scan() {
			var req rpcReq
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				return
			}
			t.Errorf("unexpected request on a closed session: %s", req.Method)
		}
	}

	client := New(WithCwd("/tmp/work"), WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx, Resume("thread-source"))
	require.NoError(t, err)
	require.NoError(t, sess.Close(context.Background()))

	// When forking it.
	threadID, err := sess.ForkThread(ctx, "0")

	// Then it reports the session is closed and stays on the source thread.
	require.ErrorContains(t, err, "session closed")
	assert.Empty(t, threadID)
	assert.Equal(t, "thread-source", sess.ID())
}

func TestSessionForkThread_GivenForkResponseReportsAModel_WhenForking_ThenSessionReportsThatModel(t *testing.T) {
	// Given a session opened on an existing thread.
	runner := &fakeAppServerRunner{t: t}
	runner.handler = func(t *testing.T, h *fakeAppServerHandle) {
		sc := bufio.NewScanner(h.stdinR)
		respondAppServerInit(t, h, sc)

		forkReq := readRPCReq(t, sc)
		assert.Equal(t, appMethodThreadFork, forkReq.Method)
		respondRPC(h, forkReq, map[string]any{
			"thread": map[string]any{"id": "thread-forked", "forkedFromId": "thread-source"},
			"model":  "gpt-5.1-codex",
		})
		// Drain anything the session still sends so a wrong script cannot block
		// the write side of the pipe.
		for sc.Scan() {
			var req rpcReq
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				return
			}
			respondRPC(h, req, map[string]any{})
		}
	}

	client := New(WithCwd("/tmp/work"), WithAppServerRunnerForTesting(runner))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sess, err := client.OpenSession(ctx, Resume("thread-source"))
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	// When forking the thread.
	_, err = sess.ForkThread(ctx, "0")
	require.NoError(t, err)

	// Then the session reports the model the fork response carried, exactly as
	// after a thread/resume.
	assert.Equal(t, "gpt-5.1-codex", sess.Model())
}
