package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// permissionModeRT 记下每一轮拿到的权限模式，并立刻收场。
type permissionModeRT struct{ ran chan string }

func (*permissionModeRT) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *permissionModeRT) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.ran <- req.Backend.DefaultPermissionMode
	ch := make(chan agentruntime.Event)
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

// 真的 agentred 接线（快照、SQLite 会话行、handler），只有 backend 是假的：会话钉住的配置在
// 续聊时生效；配置被删后，只有钉住它的会话还能用最后一份；别的对端名下的会话不当成新会话。
func TestDaemon_SessionsKeepTheEngineProfileTheyStartedWith(t *testing.T) {
	var deleted atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snapshot := syncwire.EngineSnapshot{}
		if !deleted.Load() {
			snapshot.EngineProfiles = []syncwire.SnapshotEngineProfile{{
				SyncID: "eng-plan",
				EngineProfilePayload: syncwire.EngineProfilePayload{
					Type: "claudecode", Name: "Plan only",
					Config: syncwire.EngineProfileConfig{DefaultPermissionMode: "plan"},
				},
			}}
		}
		data, _ := json.Marshal(snapshot)
		_, _ = w.Write(envelope(string(data)))
	}))
	t.Cleanup(server.Close)

	rt := &permissionModeRT{ran: make(chan string, 4)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	d, err := New(Options{DataDir: t.TempDir(), AccountServerURL: server.URL})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	d.state.Login("account-1", state.AccountCredential{AccessToken: "access"})
	ctx := context.Background()
	require.NoError(t, d.engineSnapshot.Pull(ctx))

	h := d.newRuntimeHandlers()
	run := func(conversationID string, profile *agentrewire.EngineProfile) error {
		_, err := h.Run(ctx, &agentrewire.RuntimeRunRequest{ConversationId: conversationID, EngineProfile: profile})
		return err
	}
	nextMode := func() string {
		t.Helper()
		select {
		case mode := <-rt.ran:
			return mode
		case <-time.After(5 * time.Second):
			t.Fatal("the turn never reached the backend")
			return ""
		}
	}
	waitIdle := func(conversationID string) {
		t.Helper()
		require.Eventually(t, func() bool {
			row, err := d.sessionStore.Find(ctx, "", conversationID)
			return err == nil && row != nil && row.LifecycleState == remotewire.SessionLifecycleIdle
		}, 5*time.Second, 5*time.Millisecond)
	}
	newConversation := func() string {
		id, err := conversationid.New()
		require.NoError(t, err)
		return id
	}
	typeOnly := &agentrewire.EngineProfile{Type: "claudecode"}
	named := &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-plan"}

	pinned := newConversation()
	require.NoError(t, run(pinned, named))
	assert.Equal(t, "plan", nextMode())
	waitIdle(pinned)
	require.NoError(t, run(pinned, typeOnly))
	assert.Equal(t, "plan", nextMode(), "a continuation names nothing and still runs with the pinned profile")
	waitIdle(pinned)

	theirs := newConversation()
	require.NoError(t, d.sessionStore.Start(ctx, handlers.SessionRecord{
		PeerFingerprint: "sha256:someone-else", PeerSessionID: theirs,
		BackendType: "claudecode", LifecycleState: remotewire.SessionLifecycleIdle,
	}))
	require.ErrorIs(t, run(theirs, named), remotewire.ErrEngineProfileUnavailable)

	deleted.Store(true)
	require.NoError(t, d.engineSnapshot.Pull(ctx))
	require.NoError(t, run(pinned, typeOnly))
	assert.Equal(t, "plan", nextMode(), "a session pinned to a deleted profile keeps its last settings")
	waitIdle(pinned)
	require.ErrorIs(t, run(newConversation(), named), remotewire.ErrEngineProfileUnavailable)
	assert.Empty(t, rt.ran, "refused turns never reach the backend")
}
