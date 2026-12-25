package handlers

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

type skillsCaptureRuntime struct {
	mu          sync.Mutex
	caps        capability.Capabilities
	reqs        []agentruntime.RunRequest
	pendingOnce []agentruntime.ConsumedSteer
}

func (r *skillsCaptureRuntime) Capabilities() capability.Capabilities { return r.caps }
func (r *skillsCaptureRuntime) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	ch := make(chan agentruntime.Event, 1)
	ch <- agentruntime.Done{}
	close(ch)
	return ch, &agentruntime.RunResult{ProviderSessionID: "ps-1"}, nil
}
func (r *skillsCaptureRuntime) DrainPending(_ context.Context, _ int64) []agentruntime.ConsumedSteer {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.pendingOnce
	r.pendingOnce = nil
	return out
}
func (r *skillsCaptureRuntime) CloseSession(context.Context, int64) error { return nil }
func (r *skillsCaptureRuntime) Close() error                              { return nil }

func (r *skillsCaptureRuntime) snapshotReq() agentruntime.RunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) == 0 {
		return agentruntime.RunRequest{}
	}
	return r.reqs[len(r.reqs)-1]
}

func (r *skillsCaptureRuntime) snapshotReqs() []agentruntime.RunRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentruntime.RunRequest(nil), r.reqs...)
}

func TestRuntimeHandlers_PluginSkillsPromptRoutesAndOrigin(t *testing.T) {
	t.Run("Given logged-in agentred with system prompt engine, Then SkillsPrompt is appended after request SystemPrompt (including empty console prompt)", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:                 true,
				capability.CapPluginSkillsSystemPrompt: true,
			}},
		}
		var capturedSess plugingate.Session
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:   stubSessionLifecycle{},
			Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
				capturedSess = sess
				return []agentruntime.MCPServerSpec{{Name: plugingate.SkillsServerName, URL: "http://127.0.0.1:28888" + plugingate.SkillsPath}}, nil
			},
			PluginSkillsPrompt: func(_ context.Context, sess plugingate.Session) string {
				assert.Equal(t, capability.PluginSkillsRouteSystemPrompt, sess.SkillsRoute)
				return "DAEMON PLUGIN SKILLS"
			},
		})

		// Desktop-originated request with agent prompt + memory: skills follow after them.
		_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
			ConversationId: "01950000-0000-7000-8000-000000000201",
			AgentSyncId:    "ag-1",
			SystemPrompt:   "Agent prompt\n\n## Memory\n- item",
			EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "cc"},
			UserText:       "hi",
		})
		require.NoError(t, err)
		assert.Equal(t, capability.PluginSkillsRouteSystemPrompt, capturedSess.SkillsRoute)
		assert.False(t, capturedSess.SuppressUISkills)
		assert.Equal(t, "Agent prompt\n\n## Memory\n- item\n\nDAEMON PLUGIN SKILLS", rt.snapshotReq().SystemPrompt)

		// Console-originated request with empty SystemPrompt: skills still delivered cleanly.
		_, err = callRuntimeRunAuthed(t, h, "fp-console", &agentrewire.RuntimeRunRequest{
			ConversationId: "01950000-0000-7000-8000-000000000202",
			AgentSyncId:    "ag-1",
			SystemPrompt:   "",
			EngineProfile:  &agentrewire.EngineProfile{Type: "claudecode", Name: "cc"},
			UserText:       "hi from console",
		})
		require.NoError(t, err)
		assert.Equal(t, "DAEMON PLUGIN SKILLS", rt.snapshotReq().SystemPrompt)
	})

	t.Run("Given Turn 1 from messaging plugin or app (before RecordSessionOwner), Then SuppressUISkills is true", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:                 true,
				capability.CapPluginSkillsSystemPrompt: true,
			}},
		}
		var captured plugingate.Session
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:   stubSessionLifecycle{},
			Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			ConversationExists: func(context.Context, string) (bool, error) {
				return false, nil
			},
			PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
				captured = sess
				return nil, nil
			},
			PluginSkillsPrompt: func(_ context.Context, sess plugingate.Session) string {
				assert.True(t, sess.SuppressUISkills)
				return ""
			},
		})

		_, err := callRuntimeRunAuthed(t, h, "fp-ext", &agentrewire.RuntimeRunRequest{
			ConversationId: "01950000-0000-7000-8000-000000000203",
			AgentSyncId:    "ag-1",
			EngineProfile:  &agentrewire.EngineProfile{Type: "codex", Name: "codex"},
			Origin:         &agentrewire.TurnOrigin{Kind: "plugin", Name: "MsgBot", Person: "Alice"},
			UserText:       "hello",
		})
		require.NoError(t, err)
		assert.True(t, captured.SuppressUISkills)
	})

	t.Run("Given ACP engine (PluginSkillsRouteMCP), Then SkillsRoute is MCP and SystemPrompt is untouched", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:        true,
				capability.CapPluginSkillsMCP: true,
			}},
		}
		var captured plugingate.Session
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:   stubSessionLifecycle{},
			Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
				captured = sess
				return nil, nil
			},
			PluginSkillsPrompt: func(_ context.Context, sess plugingate.Session) string {
				if sess.SkillsRoute != capability.PluginSkillsRouteSystemPrompt {
					return ""
				}
				return "SHOULD NOT APPEAR"
			},
		})

		_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
			ConversationId: "01950000-0000-7000-8000-000000000204",
			AgentSyncId:    "ag-1",
			SystemPrompt:   "Base prompt",
			EngineProfile:  &agentrewire.EngineProfile{Type: "acp", Name: "acp"},
			UserText:       "hi",
		})
		require.NoError(t, err)
		assert.Equal(t, capability.PluginSkillsRouteMCP, captured.SkillsRoute)
		assert.Equal(t, "Base prompt", rt.snapshotReq().SystemPrompt)
	})

	t.Run("Given persisted non-UI session origin on Turn 2, Then SuppressUISkills stays true even without Origin on request", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:                 true,
				capability.CapPluginSkillsSystemPrompt: true,
			}},
		}
		var captured plugingate.Session
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:   stubSessionLifecycle{},
			Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			SessionSuppressesUISkills: func(_ context.Context, cid string) bool {
				return cid == "01950000-0000-7000-8000-000000000205"
			},
			PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
				captured = sess
				return nil, nil
			},
		})

		_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
			ConversationId:    "01950000-0000-7000-8000-000000000205",
			AgentSyncId:       "ag-1",
			ProviderSessionId: "ps-prev",
			EngineProfile:     &agentrewire.EngineProfile{Type: "claudecode", Name: "cc"},
			UserText:          "follow-up",
		})
		require.NoError(t, err)
		assert.True(t, captured.SuppressUISkills)
	})

	t.Run("Given desktop-started existing session receiving a plugin reply on Turn 2, Then SuppressUISkills stays false", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:                 true,
				capability.CapPluginSkillsSystemPrompt: true,
			}},
		}
		var captured plugingate.Session
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:          func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:           stubSessionLifecycle{},
			Gateway:            &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor:         func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			ConversationExists: func(context.Context, string) (bool, error) { return true, nil },
			SessionSuppressesUISkills: func(context.Context, string) bool {
				return false
			},
			PluginMCP: func(_ context.Context, sess plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
				captured = sess
				return nil, nil
			},
		})

		_, err := callRuntimeRunAuthed(t, h, "fp-ext", &agentrewire.RuntimeRunRequest{
			ConversationId:    "01950000-0000-7000-8000-000000000206",
			AgentSyncId:       "ag-1",
			ProviderSessionId: "ps-desktop",
			EngineProfile:     &agentrewire.EngineProfile{Type: "claudecode", Name: "cc"},
			Origin:            &agentrewire.TurnOrigin{Kind: "plugin", Name: "MsgBot", Person: "Alice"},
			UserText:          "reply to notified desktop session",
		})
		require.NoError(t, err)
		assert.False(t, captured.SuppressUISkills)
	})

	t.Run("Given steering replay on agentred, Then replayed turn preserves SystemPrompt with plugin skills", func(t *testing.T) {
		rt := &skillsCaptureRuntime{
			caps: capability.Capabilities{Set: map[capability.Capability]bool{
				capability.CapMCPTools:                 true,
				capability.CapPluginSkillsSystemPrompt: true,
				capability.CapSteer:                    true,
				capability.CapDrainSteer:               true,
			}},
			pendingOnce: []agentruntime.ConsumedSteer{{QueuedID: "q-1", Text: "follow up steer"}},
		}
		h := NewRuntimeHandlers(RuntimeDeps{
			NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
			Sessions:   stubSessionLifecycle{},
			Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
			RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
			PluginSkillsPrompt: func(_ context.Context, _ plugingate.Session) string {
				return "REPLAYED SKILLS"
			},
		})

		_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
			ConversationId: "01950000-0000-7000-8000-000000000207",
			AgentSyncId:    "ag-1",
			SystemPrompt:   "Base prompt",
			EngineProfile:  &agentrewire.EngineProfile{Type: "codex", Name: "codex"},
			UserText:       "initial turn",
		})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return len(rt.snapshotReqs()) >= 2
		}, 2e9, 10e6)
		reqs := rt.snapshotReqs()
		assert.Equal(t, "Base prompt\n\nREPLAYED SKILLS", reqs[0].SystemPrompt)
		assert.Equal(t, "Base prompt\n\nREPLAYED SKILLS", reqs[1].SystemPrompt)
	})

	t.Run("Given skills route is none or gate already holds snapshot or plugin callbacks are nil, Then SessionSuppressesUISkills is not called", func(t *testing.T) {
		cases := []struct {
			name        string
			caps        capability.Capabilities
			hasMCP      bool
			hasPrompt   bool
			hasSnapshot bool
		}{
			{
				name:   "skills route none",
				caps:   capability.Capabilities{Set: map[capability.Capability]bool{}},
				hasMCP: true, hasPrompt: true,
			},
			{
				name: "plugin callbacks nil",
				caps: capability.Capabilities{Set: map[capability.Capability]bool{
					capability.CapMCPTools:                 true,
					capability.CapPluginSkillsSystemPrompt: true,
				}},
			},
			{
				name: "gate already snapshotted",
				caps: capability.Capabilities{Set: map[capability.Capability]bool{
					capability.CapMCPTools:                 true,
					capability.CapPluginSkillsSystemPrompt: true,
				}},
				hasMCP: true, hasPrompt: true, hasSnapshot: true,
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rt := &skillsCaptureRuntime{caps: tc.caps}
				called := false
				deps := RuntimeDeps{
					NotifyFor:  func(devicefp.Initiator) NotifierPort { return &eventSink{} },
					Sessions:   stubSessionLifecycle{},
					Gateway:    &stubPluginGateway{url: "http://127.0.0.1:28888"},
					RuntimeFor: func(engine_profile_entity.BackendType) agentruntime.Runtime { return rt },
					SessionSuppressesUISkills: func(context.Context, string) bool {
						called = true
						return true
					},
				}
				if tc.hasMCP {
					deps.PluginMCP = func(context.Context, plugingate.Session) ([]agentruntime.MCPServerSpec, []plugingate.Notice) {
						return nil, nil
					}
				}
				if tc.hasPrompt {
					deps.PluginSkillsPrompt = func(context.Context, plugingate.Session) string { return "" }
				}
				if tc.hasSnapshot {
					deps.HasPluginSessionSnapshot = func(string) bool { return true }
				}
				h := NewRuntimeHandlers(deps)
				_, err := callRuntimeRunAuthed(t, h, "fp-desktop", &agentrewire.RuntimeRunRequest{
					ConversationId: "01950000-0000-7000-8000-00000000021" + string(rune('0'+i)),
					AgentSyncId:    "ag-1",
					EngineProfile:  &agentrewire.EngineProfile{Type: "codex", Name: "codex"},
					UserText:       "hi",
				})
				require.NoError(t, err)
				assert.False(t, called, "SessionSuppressesUISkills must be skipped when it cannot matter")
			})
		}
	})
}
