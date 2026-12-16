package codex

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/codex"
)

type fakeCodexHintSession struct {
	id         string
	lastTurnID string
	events     chan codex.Event
	renamedTo  string
	renameErr  error
	predTurnID chan string
}

func (f *fakeCodexHintSession) Close(context.Context) error { return nil }
func (f *fakeCodexHintSession) ID() string                  { return f.id }
func (f *fakeCodexHintSession) Model() string               { return "" }
func (f *fakeCodexHintSession) Stream(context.Context, string, string, string) (cxStream, error) {
	return nil, nil
}
func (f *fakeCodexHintSession) StreamInput(context.Context, []codex.UserInput, string, string) (cxStream, error) {
	return nil, nil
}
func (f *fakeCodexHintSession) Compact(context.Context) (cxStream, error) { return nil, nil }
func (f *fakeCodexHintSession) ForkThread(context.Context, string) (string, error) {
	return "", nil
}
func (f *fakeCodexHintSession) RewindTo(context.Context, string) (string, error) { return "", nil }
func (f *fakeCodexHintSession) GetGoal(context.Context) (*codex.Goal, error)     { return nil, nil }
func (f *fakeCodexHintSession) SetGoal(context.Context, codex.GoalUpdate) (*codex.Goal, error) {
	return nil, nil
}
func (f *fakeCodexHintSession) ClearGoal(context.Context) (bool, error) { return false, nil }
func (f *fakeCodexHintSession) ActiveStream() cxSteerStream             { return nil }
func (f *fakeCodexHintSession) ActiveInterruptor() cxInterruptable      { return nil }
func (f *fakeCodexHintSession) SessionEvents() <-chan codex.Event       { return f.events }
func (f *fakeCodexHintSession) LastTurnID() string                      { return f.lastTurnID }
func (f *fakeCodexHintSession) SetThreadName(_ context.Context, name string) error {
	f.renamedTo = name
	return f.renameErr
}
func (f *fakeCodexHintSession) RequestThreadPrediction(_ context.Context, sourceTurnID string) error {
	if f.predTurnID != nil {
		f.predTurnID <- sourceTurnID
	}
	return nil
}

func TestRuntime_CapabilitiesIncludeHintsAndRename(t *testing.T) {
	r := NewWithPool(nil)
	caps := r.Capabilities()
	assert.True(t, caps.Has(capability.CapPromptSuggestion))
	assert.True(t, caps.Has(capability.CapRenameSession))
	assert.False(t, caps.Has(capability.CapGenerateTitle))
}

func TestRuntime_SessionHintsAndRename(t *testing.T) {
	r := NewWithPool(nil)
	fake := &fakeCodexHintSession{
		id:         "thr-1",
		lastTurnID: "turn-9",
		events:     make(chan codex.Event, 4),
		predTurnID: make(chan string, 1),
	}
	r.pool.Put(sessionKey(7), fake)

	hints := r.SessionHints(7)
	fake.events <- codex.Event{Kind: codex.EventPromptSuggestion, Text: "Check race detector"}
	fake.events <- codex.Event{Kind: codex.EventSessionTitleChanged, Text: "Codex Remote Rename"}
	close(fake.events)

	var got []agentruntime.SessionHint
	for h := range hints {
		got = append(got, h)
	}
	require.Len(t, got, 2)
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "Check race detector"}, got[0])
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: "Codex Remote Rename"}, got[1])

	// RenameSession forwards to live handle; unknown session is no-op.
	require.NoError(t, r.RenameSession(context.Background(), agentruntime.RenameSessionRequest{SessionID: 7, Title: "New Codex Title"}))
	assert.Equal(t, "New Codex Title", fake.renamedTo)
	require.NoError(t, r.RenameSession(context.Background(), agentruntime.RenameSessionRequest{SessionID: 888, Title: "Offline"}))

	// requestCodexPredictionAsync fires RequestThreadPrediction with LastTurnID.
	requestCodexPredictionAsync(fake)
	select {
	case turnID := <-fake.predTurnID:
		assert.Equal(t, "turn-9", turnID)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for RequestThreadPrediction")
	}
}
