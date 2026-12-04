package piagent

import (
	"context"
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/cliprocess"
)

// derivationRPCProcess 起一个假 pi RPC 进程,按 derive 选项返回 fork / clone 的应答。
// derive 为空表示这一轮不派生新会话。
func derivationRPCProcess(derive string) *runtimeRPCProcess {
	lines := []string{
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
	}
	switch derive {
	case "fork":
		lines = append(lines,
			`{"id":"session-fork","type":"response","command":"fork","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
			`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		)
	case "clone":
		lines = append(lines,
			`{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
			`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		)
	}
	lines = append(lines,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[],"leafId":null}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"id":"session-entries-after","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"turn-user","parentId":null,"message":{"role":"user"}}],"leafId":"turn-user"}}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
	)
	return &runtimeRPCProcess{
		stdin:  &cliprocess.LockedBuffer{},
		stdout: strings.NewReader(strings.Join(lines, "\n") + "\n"),
		done:   make(chan error, 1),
	}
}

func TestRun_ForkSessionDerivesThroughForkOrClone(t *testing.T) {
	backend := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:    string(engine_profile_entity.TypePiAgent),
			EnvJSON: "{}",
		},
	}
	// ForkSession 下锚点决定派生方式:有锚点 = 从该 entry 分叉,无锚点 = clone 整个
	// 活动分支;没有 ForkSession 时保持今天的「重新生成」/ 普通轮不变。
	tests := []struct {
		name        string
		forkSession bool
		anchor      string
		derive      string
		wantSession string
		wantTypes   []string
	}{
		{
			name:        "fork session with anchor forks at the entry",
			forkSession: true,
			anchor:      "fork-user",
			derive:      "fork",
			wantSession: "session-new",
			wantTypes:   []string{"get_state", "fork", "get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats"},
		},
		{
			name:        "fork session without anchor clones the active branch",
			forkSession: true,
			derive:      "clone",
			wantSession: "session-new",
			wantTypes:   []string{"get_state", "clone", "get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats"},
		},
		{
			name:        "regenerate keeps the in-place fork",
			anchor:      "fork-user",
			derive:      "fork",
			wantSession: "session-new",
			wantTypes:   []string{"get_state", "fork", "get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats"},
		},
		{
			name:        "ordinary turn neither forks nor clones",
			wantSession: "session-old",
			wantTypes:   []string{"get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats"},
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc := derivationRPCProcess(tt.derive)
			restore := SetSessionFactoryForTest(runtimeRPCSessionFactory(proc))
			defer restore()

			events, result, err := NewWithPool(nil).Run(context.Background(), agentruntime.RunRequest{
				Backend:           backend,
				SessionID:         int64(500 + i),
				ProviderSessionID: "session-old",
				ForkSession:       tt.forkSession,
				ForkAnchor:        tt.anchor,
				Cwd:               t.TempDir(),
				UserText:          "branch first",
			})
			require.NoError(t, err)
			for range events {
			}

			assert.Equal(t, tt.wantTypes, proc.commands())
			assert.Equal(t, tt.wantSession, result.ProviderSessionID)
		})
	}
}

func TestRun_ForwardsForkSessionToTheTurnSpec(t *testing.T) {
	Convey("Given a pooled Pi session that is not a prepared-turn adapter", t, func() {
		cases := []struct {
			name        string
			forkSession bool
			want        bool
		}{
			{name: "fork session", forkSession: true, want: true},
			{name: "regenerate or ordinary", forkSession: false, want: false},
		}
		for _, c := range cases {
			c := c
			Convey("When the runtime starts the turn for "+c.name+" Then the turn spec carries ForkSession", func() {
				sess := &fakeSession{stream: &scriptedStream{anchor: "new-user"}, sid: "session-new"}
				restore := SetSessionFactoryForTest(func(_ agentruntime.RunRequest, _ map[string]string, _ string) (sessionHandle, error) {
					return sess, nil
				})
				defer restore()

				events, _, err := NewWithPool(nil).Run(context.Background(), agentruntime.RunRequest{
					Backend: &engine_profile_entity.Backend{
						EngineProfile: engine_profile_entity.EngineProfile{
							Type:    string(engine_profile_entity.TypePiAgent),
							EnvJSON: "{}",
						},
					},
					SessionID:   600,
					ForkSession: c.forkSession,
					ForkAnchor:  "fork-user",
					Cwd:         t.TempDir(),
					UserText:    "hello",
				})
				So(err, ShouldBeNil)
				for range events {
				}
				So(sess.gotForkSession, ShouldEqual, c.want)
				So(sess.gotForkAnchor, ShouldEqual, "fork-user")
			})
		}
	})
}

// TestRun_SecondTurnOnADerivedSessionContinuesWithoutDerivingAgain 钉死规格「之后新对话
// 只在新会话上续聊」：clone/fork 出来的那一轮结束后，同一会话的下一轮必须直接在派生的
// 原生会话上跑，不再 fork / clone，也不回到原会话。
func TestRun_SecondTurnOnADerivedSessionContinuesWithoutDerivingAgain(t *testing.T) {
	lines := []string{
		// Turn 1: clone the whole branch.
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-old"}}`,
		`{"id":"session-clone","type":"response","command":"clone","success":true,"data":{"cancelled":false}}`, //nolint:misspell // Pi RPC field uses British spelling.
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[],"leafId":null}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"id":"session-entries-after","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"turn-one-user","parentId":null,"message":{"role":"user"}}],"leafId":"turn-one-user"}}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
		// Turn 2: continue in the cloned session.
		`{"id":"session-state","type":"response","command":"get_state","success":true,"data":{"sessionId":"session-new"}}`,
		`{"id":"session-entries-before","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"turn-one-user","parentId":null,"message":{"role":"user"}}],"leafId":"turn-one-user"}}`,
		`{"type":"response","command":"prompt","success":true}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
		`{"id":"session-entries-after","type":"response","command":"get_entries","success":true,"data":{"entries":[{"type":"message","id":"turn-two-user","parentId":"turn-one-user","message":{"role":"user"}}],"leafId":"turn-two-user"}}`,
		`{"type":"response","command":"get_session_stats","success":true,"data":{}}`,
	}
	proc := &runtimeRPCProcess{
		stdin:  &cliprocess.LockedBuffer{},
		stdout: strings.NewReader(strings.Join(lines, "\n") + "\n"),
		done:   make(chan error, 1),
	}
	adapter := runtimeRPCSessionFactory(proc)
	restore := SetSessionFactoryForTest(func(req agentruntime.RunRequest, env map[string]string, cwd string) (sessionHandle, error) {
		return adapter(req, env, cwd)
	})
	defer restore()
	rt := NewWithPool(nil)
	backend := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type:    string(engine_profile_entity.TypePiAgent),
			EnvJSON: "{}",
		},
	}
	cwd := t.TempDir()
	runTurn := func(providerSessionID string, forkSession bool) *agentruntime.RunResult {
		events, result, err := rt.Run(context.Background(), agentruntime.RunRequest{
			Backend:           backend,
			SessionID:         700,
			ProviderSessionID: providerSessionID,
			ForkSession:       forkSession,
			Cwd:               cwd,
			UserText:          "hello",
		})
		require.NoError(t, err)
		for range events {
		}
		return result
	}

	first := runTurn("session-old", true)
	require.Equal(t, "session-new", first.ProviderSessionID)
	second := runTurn(first.ProviderSessionID, false)

	assert.Equal(t, "session-new", second.ProviderSessionID)
	assert.Equal(t, "turn-two-user", second.UserAnchor)
	assert.Equal(t, []string{
		"get_state", "clone", "get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats",
		"get_state", "get_entries", "get_session_stats", "prompt", "get_entries", "get_session_stats",
	}, proc.commands())
}
