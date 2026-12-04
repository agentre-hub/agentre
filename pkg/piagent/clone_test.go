package piagent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamClonesActiveBranchWithoutSendingFork(t *testing.T) {
	// Given a resumed Pi session that must be duplicated as a whole (no fork point),
	// When the prompt stream starts with a clone request,
	// Then the clone RPC runs in the retained process, the new session id takes effect,
	// and the original session is never forked or prompted.
	script := strings.Join([]string{
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
		`{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"before-leaf","parentId":null,"message":{"role":"assistant"}}],"leafId":"before-leaf"}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"id":"session-entries-after","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"before-leaf","parentId":null,"message":{"role":"assistant"}},{"type":"message","id":"new-user","parentId":"before-leaf","message":{"role":"user"}},{"type":"message","id":"new-assistant","parentId":"new-user","message":{"role":"assistant"}}],"leafId":"new-assistant"}}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
		"",
	}, "\n")
	client, proc, runner := newSingleProcessCaptureClient(script)
	client.session = "session-old"

	stream, err := client.Stream(context.Background(), "branch first", RunClone())
	require.NoError(t, err)
	for stream.Next() {
	}

	assert.Equal(t, 1, runner.starts)
	assert.Equal(t, "session-new", stream.SessionID())
	// The clone turn still records this turn's native user entry so the branch can
	// later fork or regenerate from it, exactly like today's fork turn does.
	assert.Equal(t, "new-user", stream.UserAnchor())
	frames := stdinFrames(t, proc.stdin.String())
	require.Len(t, frames, 8)
	assert.Equal(t, "get_state", frames[0]["type"])
	assert.Equal(t, "clone", frames[1]["type"])
	assert.NotContains(t, frames[1], "entryId")
	assert.Equal(t, "get_state", frames[2]["type"])
	assert.Equal(t, "get_entries", frames[3]["type"])
	assert.Equal(t, "get_session_stats", frames[4]["type"])
	assert.Equal(t, "prompt", frames[5]["type"])
	for _, frame := range frames {
		assert.NotEqual(t, "fork", frame["type"])
	}
}

func TestStreamCloneFailuresStopBeforePrompt(t *testing.T) {
	tests := []struct {
		name        string
		cloneResult string
		wantError   string
		wantTypes   []string
	}{
		{
			name:        "clone response fails",
			cloneResult: `{"id":"session-clone","type":"response","command":"clone","success":false,"error":"Unsupported session mode"}`,
			// Pi failure payloads are untrusted, so only the command classification survives.
			wantError: "piagent rpc clone failed",
			wantTypes: []string{"get_state", "clone"},
		},
		{
			name:        "clone is canceled",
			cloneResult: `{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":true}}`, //nolint:misspell // Pi RPC field uses British spelling.
			wantError:   "clone was canceled",
			wantTypes:   []string{"get_state", "clone"},
		},
		{
			name:        "clone response omits cancellation state",
			cloneResult: `{"id":"session-clone","type":"response","command":"clone","success":true,"data":{}}`,
			wantError:   "omitted cancellation state",
			wantTypes:   []string{"get_state", "clone"},
		},
		{
			name: "cloned session id is unchanged",
			cloneResult: strings.Join([]string{
				`{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
				`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
			}, "\n"),
			wantError: "did not change session id",
			wantTypes: []string{"get_state", "clone", "get_state"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Given Pi cannot establish a distinct cloned session,
			// When the stream starts with a clone request,
			// Then startup fails closed without prompting the original session.
			script := strings.Join([]string{
				`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
				tt.cloneResult,
				"",
			}, "\n")
			client, proc, _ := newSingleProcessCaptureClient(script)
			client.session = "session-old"

			stream, err := client.Stream(context.Background(), "must not be sent", RunClone())

			assert.Nil(t, stream)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantError)
			frames := stdinFrames(t, proc.stdin.String())
			require.Len(t, frames, len(tt.wantTypes))
			for i, wantType := range tt.wantTypes {
				assert.Equal(t, wantType, frames[i]["type"])
			}
			for _, frame := range frames {
				assert.NotEqual(t, "prompt", frame["type"])
			}
		})
	}
}

func TestStreamCloneFailsExplicitlyWhenExtensionRequestsBlockingUI(t *testing.T) {
	// Given a session_before_fork extension asks for confirmation over the generic UI bridge,
	// When Agentre starts a clone without implementing that bridge,
	// Then startup fails explicitly before prompt instead of waiting for the request forever.
	script := strings.Join([]string{
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
		`{"type":"extension_ui_request","id":"ui-before-fork","method":"confirm","title":"Clone session?","message":"session_before_fork requires confirmation"}`,
		"",
	}, "\n")
	client, proc, _ := newSingleProcessCaptureClient(script)
	client.session = "session-old"
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	stream, err := client.Stream(ctx, "must not be sent", RunClone())

	assert.Nil(t, stream)
	require.Error(t, err)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "clone")
	assert.Contains(t, err.Error(), "extension UI")
	assert.Contains(t, err.Error(), "confirm")
	frames := stdinFrames(t, proc.stdin.String())
	require.Len(t, frames, 2)
	assert.Equal(t, "get_state", frames[0]["type"])
	assert.Equal(t, "clone", frames[1]["type"])
}

func TestValidateRunOptionsRejectsCloneTogetherWithForkAnchor(t *testing.T) {
	// Given clone and an in-place fork point cannot both derive the next turn,
	// When both options are requested,
	// Then validation fails before any RPC process starts.
	err := validateRunOptions(RunClone(), RunForkAnchor("fork-user"))

	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
	// Each option on its own stays valid; an empty anchor is a documented no-op.
	assert.NoError(t, validateRunOptions(RunClone()))
	assert.NoError(t, validateRunOptions(RunClone(), RunForkAnchor("")))
	assert.NoError(t, validateRunOptions(RunForkAnchor("fork-user")))
}

func TestSessionContinuesOnTheClonedSessionAfterACloneTurn(t *testing.T) {
	// Given a pooled Pi session that cloned its branch on the first turn,
	// When the next turn starts on the same process,
	// Then it resumes the cloned session instead of insisting on the original one.
	script := strings.Join([]string{
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
		`{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[],"leafId":null}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"id":"session-entries-after","type":"response","command":"get_entries","success":true,"data":{"entries":[],"leafId":null}}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
		"",
	}, "\n")
	client, proc, _ := newSingleProcessCaptureClient(script)
	client.session = "session-old"
	session, err := client.OpenSession(context.Background())
	require.NoError(t, err)
	defer func() { _ = session.Close(context.Background()) }()

	first, err := session.Stream(context.Background(), "branch first", RunClone())
	require.NoError(t, err)
	for first.Next() {
	}
	require.NoError(t, first.Close(context.Background()))

	second, err := session.Stream(context.Background(), "keep going")
	require.NoError(t, err)
	for second.Next() {
	}
	require.NoError(t, second.Close(context.Background()))

	assert.Equal(t, "session-new", second.SessionID())
	types := make([]string, 0, 8)
	for _, frame := range stdinFrames(t, proc.stdin.String()) {
		types = append(types, frame["type"].(string))
	}
	assert.Equal(t, []string{
		"get_state", "clone", "get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats",
		"get_state", "get_session_stats", "prompt", "get_session_stats",
	}, types)
}
