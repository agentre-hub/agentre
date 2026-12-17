package claudecode

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildArgs_PromptSuggestionsFlag(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		args := buildArgs(runSpec{})
		assert.NotContains(t, args, "--prompt-suggestions")
	})

	t.Run("enabled emits --prompt-suggestions", func(t *testing.T) {
		args := buildArgs(runSpec{promptSuggestions: true})
		assert.Contains(t, args, "--prompt-suggestions")
	})
}

func TestSession_SessionEvents_PromptSuggestionAndTitleChanged(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var capturedArgs []string
	c := New(WithPromptSuggestions(true), pipeSpawner(t, func(stdin io.Reader, stdout io.Writer) {
		dec := json.NewDecoder(stdin)
		var first map[string]any
		if err := dec.Decode(&first); err != nil {
			return
		}
		writeFrame(stdout, `{"type":"system","subtype":"init","session_id":"sid-1","model":"claude-sonnet-4-6"}`)
		writeFrame(stdout, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"done"}]}}`)
		writeFrame(stdout, `{"type":"result","subtype":"success","session_id":"sid-1","num_turns":1,"duration_api_ms":100}`)
		// Inter-turn frames (after result, no active turn):
		writeFrame(stdout, `{"type":"prompt_suggestion","suggestion":"   ","session_id":"sid-1"}`)
		writeFrame(stdout, `{"type":"prompt_suggestion","suggestion":"Run the unit tests","session_id":"sid-1"}`)
		writeFrame(stdout, `{"type":"system","subtype":"session_title_changed","title":"Investigate Protocols","session_id":"sid-1"}`)

		for {
			var next map[string]any
			if err := dec.Decode(&next); err != nil {
				return
			}
		}
	}))
	origSpawner := c.spawner
	c.spawner = func(ctx context.Context, spec processSpec) (*process, error) {
		capturedArgs = append([]string(nil), spec.args...)
		return origSpawner(ctx, spec)
	}

	sess, err := c.OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	assert.Contains(t, capturedArgs, "--prompt-suggestions")

	events, err := sess.Turn(ctx, "hello")
	require.NoError(t, err)
	for range events {
	}

	var got []Event
	deadline := time.After(2 * time.Second)
	for len(got) < 2 {
		select {
		case ev, ok := <-sess.SessionEvents():
			require.True(t, ok, "session events channel closed early")
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("timed out waiting for session events, got %+v", got)
		}
	}

	assert.Equal(t, EventPromptSuggestion, got[0].Kind)
	assert.Equal(t, "Run the unit tests", got[0].Text)
	assert.Equal(t, "sid-1", got[0].SessionID)

	assert.Equal(t, EventSessionTitleChanged, got[1].Kind)
	assert.Equal(t, "Investigate Protocols", got[1].Text)
	assert.Equal(t, "sid-1", got[1].SessionID)

	select {
	case at := <-sess.AutonomousTurns():
		t.Fatalf("unexpected autonomous turn: %+v", at)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestSession_RenameSessionAndGenerateSessionTitle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := New(pipeSpawner(t, func(stdin io.Reader, stdout io.Writer) {
		dec := json.NewDecoder(stdin)
		for {
			var frame map[string]any
			if err := dec.Decode(&frame); err != nil {
				return
			}
			if frame["type"] != "control_request" {
				continue
			}
			reqID, _ := frame["request_id"].(string)
			req, _ := frame["request"].(map[string]any)
			subtype, _ := req["subtype"].(string)
			switch subtype {
			case "rename_session":
				title, _ := req["title"].(string)
				source, _ := req["source"].(string)
				if title == "fail-me" {
					writeFrame(stdout, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"rejected by cli"}}`, reqID)
					continue
				}
				if source != "host" {
					writeFrame(stdout, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"bad source"}}`, reqID)
					continue
				}
				writeFrame(stdout, `{"type":"system","subtype":"session_title_changed","title":%q,"session_id":"sid-1"}`, title)
				writeFrame(stdout, `{"type":"control_response","response":{"subtype":"success","request_id":%q}}`, reqID)
			case "generate_session_title":
				desc, _ := req["description"].(string)
				if desc == "fail-gen" {
					writeFrame(stdout, `{"type":"control_response","response":{"subtype":"error","request_id":%q,"error":"rate limited"}}`, reqID)
					continue
				}
				writeFrame(stdout, `{"type":"control_response","response":{"subtype":"success","request_id":%q,"response":{"title":"Generated Short Title"}}}`, reqID)
			}
		}
	}))

	sess, err := c.OpenSession(ctx)
	require.NoError(t, err)
	defer func() { _ = sess.Close(context.Background()) }()

	require.Error(t, sess.RenameSession(ctx, "   "))
	require.NoError(t, sess.RenameSession(ctx, "My Custom Title"))

	err = sess.RenameSession(ctx, "fail-me")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rejected by cli")

	title, err := sess.GenerateSessionTitle(ctx, "Investigate native protocols", true)
	require.NoError(t, err)
	assert.Equal(t, "Generated Short Title", title)

	_, err = sess.GenerateSessionTitle(ctx, "fail-gen", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rate limited")
}
