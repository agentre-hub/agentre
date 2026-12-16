package claudecode

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/pkg/claudecode"
)

type fakeHintSession struct {
	id         string
	events     chan claudecode.Event
	renamedTo  string
	renameErr  error
	genDesc    string
	genPersist bool
	genTitle   string
	genErr     error
}

func (f *fakeHintSession) Close(context.Context) error                             { return nil }
func (f *fakeHintSession) Terminate(context.Context) error                         { return nil }
func (f *fakeHintSession) ID() string                                              { return f.id }
func (f *fakeHintSession) Stream(context.Context, string, []claudecode.Image) (ccStream, error) {
	return nil, nil
}
func (f *fakeHintSession) RespondToControl(context.Context, string, claudecode.PermissionResult) error {
	return nil
}
func (f *fakeHintSession) Interrupt(context.Context) error             { return nil }
func (f *fakeHintSession) Kill(context.Context) error                  { return nil }
func (f *fakeHintSession) SetPermissionMode(context.Context, string) error { return nil }
func (f *fakeHintSession) ExitErr() error                              { return nil }
func (f *fakeHintSession) SessionEvents() <-chan claudecode.Event      { return f.events }
func (f *fakeHintSession) RenameSession(_ context.Context, title string) error {
	f.renamedTo = title
	return f.renameErr
}
func (f *fakeHintSession) GenerateSessionTitle(_ context.Context, description string, persist bool) (string, error) {
	f.genDesc = description
	f.genPersist = persist
	return f.genTitle, f.genErr
}

func TestRuntime_CapabilitiesIncludeHintsAndTitles(t *testing.T) {
	r := New()
	caps := r.Capabilities()
	assert.True(t, caps.Has(capability.CapPromptSuggestion))
	assert.True(t, caps.Has(capability.CapGenerateTitle))
	assert.True(t, caps.Has(capability.CapRenameSession))
}

func TestRuntime_SessionHintsAndTitleControls(t *testing.T) {
	r := New()
	fake := &fakeHintSession{
		id:       "cc-1",
		events:   make(chan claudecode.Event, 4),
		genTitle: "Auto Title",
	}
	r.cache.Put(sessionKey(42), fake)

	hints := r.SessionHints(42)
	fake.events <- claudecode.Event{Kind: claudecode.EventPromptSuggestion, Text: "Write tests"}
	fake.events <- claudecode.Event{Kind: claudecode.EventSessionTitleChanged, Text: "Renamed Title"}
	close(fake.events)

	var got []agentruntime.SessionHint
	for h := range hints {
		got = append(got, h)
	}
	require.Len(t, got, 2)
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintPromptSuggestion, Text: "Write tests"}, got[0])
	assert.Equal(t, agentruntime.SessionHint{Kind: agentruntime.SessionHintTitleChanged, Text: "Renamed Title"}, got[1])

	// RenameSession forwards to live handle; missing session is a clean no-op.
	require.NoError(t, r.RenameSession(context.Background(), agentruntime.RenameSessionRequest{SessionID: 42, Title: "User Title"}))
	assert.Equal(t, "User Title", fake.renamedTo)
	require.NoError(t, r.RenameSession(context.Background(), agentruntime.RenameSessionRequest{SessionID: 999, Title: "No Live Proc"}))

	// GenerateSessionTitle forwards to live handle and returns generated title.
	title, err := r.GenerateSessionTitle(context.Background(), agentruntime.GenerateTitleRequest{
		SessionID:   42,
		Description: "Investigate native protocols",
		Persist:     true,
	})
	require.NoError(t, err)
	assert.Equal(t, "Auto Title", title)
	assert.Equal(t, "Investigate native protocols", fake.genDesc)
	assert.True(t, fake.genPersist)

	// Missing live session returns error for GenerateSessionTitle.
	_, err = r.GenerateSessionTitle(context.Background(), agentruntime.GenerateTitleRequest{SessionID: 999})
	require.Error(t, err)

	// SessionHints for unknown session returns an already-closed channel.
	select {
	case _, ok := <-r.SessionHints(999):
		assert.False(t, ok)
	case <-time.After(time.Second):
		t.Fatal("expected closed channel for missing session")
	}
}
