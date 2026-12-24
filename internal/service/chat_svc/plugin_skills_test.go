package chat_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo/mock_transcript_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type restartGateHost struct {
	statuses  map[string]pluginhost.Status
	skills    map[string][]pluginhost.Skill
	skillText map[string]string
}

func (h *restartGateHost) Status(syncID string) pluginhost.Status { return h.statuses[syncID] }
func (h *restartGateHost) Tools(syncID string) []pluginhost.Tool  { return h.statuses[syncID].Tools }
func (h *restartGateHost) Call(context.Context, string, string, json.RawMessage) (*pluginhost.Result, error) {
	return nil, nil
}
func (h *restartGateHost) ReadResource(context.Context, string, string) (*pluginhost.PageResource, error) {
	return nil, nil
}
func (h *restartGateHost) Skills(syncID string) []pluginhost.Skill { return h.skills[syncID] }
func (h *restartGateHost) ReadSkill(syncID, skill, _ string) (string, error) {
	if txt, ok := h.skillText[syncID+"/"+skill]; ok {
		return txt, nil
	}
	return "", pluginhost.ErrSkillNotFound
}

type restartGateGrants struct {
	list []plugingate.PluginGrant
}

func (g *restartGateGrants) ListGranted(context.Context, string) ([]plugingate.PluginGrant, error) {
	return append([]plugingate.PluginGrant(nil), g.list...), nil
}
func (g *restartGateGrants) Get(_ context.Context, syncID string) (plugingate.PluginGrant, bool, error) {
	for _, it := range g.list {
		if it.SyncID == syncID {
			return it, true, nil
		}
	}
	return plugingate.PluginGrant{}, false, nil
}

func TestBuildRunRequest_PluginSkillsPromptPlacementAndOrigin(t *testing.T) {
	ctx := context.Background()
	svc := &chatSvc{}

	// 没有落库消息的会话；需要首条消息的用例各自登记。
	emptyRepo := mock_transcript_repo.NewMockMessageRepo(gomock.NewController(t))
	emptyRepo.EXPECT().FirstByRole(gomock.Any(), gomock.Any(), "user").Return(nil, nil).AnyTimes()
	prevRepo := transcript_repo.Message()
	transcript_repo.RegisterMessage(emptyRepo)
	t.Cleanup(func() { transcript_repo.RegisterMessage(prevRepo) })

	newAgent := func(prompt string) *agent_entity.Agent {
		a := &agent_entity.Agent{
			ID:       11,
			SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-sync-11"},
		}
		if prompt != "" {
			a.SetPrompt([]string{prompt})
		}
		return a
	}

	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeCodex),
		},
	}

	t.Run("Given system prompt engine with agent prompt and memory, When buildRunRequest runs, Then plugin skills follow memory", func(t *testing.T) {
		var gotIn TurnPluginInput
		RegisterTurnPluginProvider(func(_ context.Context, in TurnPluginInput) TurnPluginResult {
			gotIn = in
			return TurnPluginResult{
				MCPServers:   []agentruntime.MCPServerSpec{{Name: "plugin-skills", URL: "http://127.0.0.1:9/mcp/plugin/_skills"}},
				SkillsPrompt: "PLUGIN SKILLS SECTION",
			}
		})
		t.Cleanup(ResetTurnPluginProvider)

		sess := &chat_entity.Session{
			ID:                  77,
			ConversationID:      "conv-sys-77",
			AgentID:             11,
			MemorySnapshotTaken: true,
			MemorySnapshot:      "## Memory\n- fact 1",
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}}}

		req, err := svc.buildRunRequest(ctx, sess, newAgent("Agent base prompt"), be, nil, nil, nil, "", false, rt)
		require.NoError(t, err)

		assert.Equal(t, capability.PluginSkillsRouteSystemPrompt, gotIn.Capabilities.PluginSkillsRoute())
		assert.False(t, gotIn.SuppressUISkills)
		assert.Equal(t, "Agent base prompt\n\n## Memory\n- fact 1\n\nPLUGIN SKILLS SECTION", req.SystemPrompt)
		require.Len(t, req.MCPServers, 1)
		assert.Equal(t, "plugin-skills", req.MCPServers[0].Name)
	})

	t.Run("Given empty agent prompt and no memory, When buildRunRequest runs, Then plugin skills become SystemPrompt without leading newlines", func(t *testing.T) {
		RegisterTurnPluginProvider(func(_ context.Context, _ TurnPluginInput) TurnPluginResult {
			return TurnPluginResult{SkillsPrompt: "PLUGIN SKILLS ONLY"}
		})
		t.Cleanup(ResetTurnPluginProvider)

		sess := &chat_entity.Session{
			ID:                  78,
			ConversationID:      "conv-empty-78",
			AgentID:             11,
			MemorySnapshotTaken: true,
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}}}

		req, err := svc.buildRunRequest(ctx, sess, newAgent(""), be, nil, nil, nil, "", false, rt)
		require.NoError(t, err)
		assert.Equal(t, "PLUGIN SKILLS ONLY", req.SystemPrompt)
		assert.False(t, strings.HasPrefix(req.SystemPrompt, "\n"))
	})

	t.Run("Given session started by messaging plugin or app, When buildRunRequest runs, Then SuppressUISkills is true", func(t *testing.T) {
		for _, kind := range []string{"plugin", "app"} {
			t.Run(kind, func(t *testing.T) {
				prevOrigin := RegisterSessionOriginLookup(func(_ context.Context, cids []string) map[string]*agentruntime.TurnOrigin {
					return map[string]*agentruntime.TurnOrigin{
						cids[0]: {Kind: kind, Name: "External"},
					}
				})
				t.Cleanup(func() { RegisterSessionOriginLookup(prevOrigin) })

				var gotSuppress bool
				RegisterTurnPluginProvider(func(_ context.Context, in TurnPluginInput) TurnPluginResult {
					gotSuppress = in.SuppressUISkills
					return TurnPluginResult{}
				})
				t.Cleanup(ResetTurnPluginProvider)

				sess := &chat_entity.Session{
					ID:                  79,
					ConversationID:      "conv-ext-" + kind,
					AgentID:             11,
					MemorySnapshotTaken: true,
				}
				rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
					capability.CapMCPTools:                 true,
					capability.CapPluginSkillsSystemPrompt: true,
				}}}

				_, err := svc.buildRunRequest(ctx, sess, newAgent("base"), be, nil, nil, nil, "", false, rt)
				require.NoError(t, err)
				assert.True(t, gotSuppress)
			})
		}

		// 首轮由对端插件/应用派发（app_sessions 无记录但首条用户消息带 TurnOrigin）同样判定 SuppressUISkills=true。
		var gotPeerSuppress bool
		RegisterTurnPluginProvider(func(_ context.Context, in TurnPluginInput) TurnPluginResult {
			gotPeerSuppress = in.SuppressUISkills
			return TurnPluginResult{}
		})
		t.Cleanup(ResetTurnPluginProvider)
		peerSess := &chat_entity.Session{
			ID:                  82,
			ConversationID:      "conv-peer-ext",
			AgentID:             11,
			MemorySnapshotTaken: true,
		}
		peerUserMsg := &chat_entity.Message{
			SessionID:  82,
			Role:       "user",
			BlocksJSON: `[{"type":"text","data":{"text":"hi","origin":{"kind":"plugin","name":"MsgBot"}}}]`,
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}}}
		_, err := svc.buildRunRequest(ctx, peerSess, newAgent("base"), be, nil, peerUserMsg, nil, "", false, rt)
		require.NoError(t, err)
		assert.True(t, gotPeerSuppress)
	})

	t.Run("Given a plugin session whose engine session was lost, When the user continues it with a plain message, Then its first user message still decides", func(t *testing.T) {
		prevMsgRepo := transcript_repo.Message()
		mockMsgRepo := mock_transcript_repo.NewMockMessageRepo(gomock.NewController(t))
		transcript_repo.RegisterMessage(mockMsgRepo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })
		prevOrigin := RegisterSessionOriginLookup(nil)
		t.Cleanup(func() { RegisterSessionOriginLookup(prevOrigin) })

		first := &transcript_entity.Message{Role: "user", Seq: 1,
			BlocksJSON: `[{"type":"text","data":{"text":"first","origin":{"kind":"plugin","name":"MsgBot"}}}]`}
		plain := &transcript_entity.Message{Role: "user", Seq: 5,
			BlocksJSON: `[{"type":"text","data":{"text":"continue"}}]`}
		sess := &chat_entity.Session{ID: 84, ConversationID: "conv-lost"}

		mockMsgRepo.EXPECT().FirstByRole(gomock.Any(), int64(84), "user").Return(first, nil)
		assert.True(t, sessionSuppressesUISkills(ctx, sess, plain))

		// 首条消息是用户自己发的，之后插件往里回话不改变它。
		mockMsgRepo.EXPECT().FirstByRole(gomock.Any(), int64(84), "user").Return(plain, nil)
		assert.False(t, sessionSuppressesUISkills(ctx, sess, first))
	})

	t.Run("Given cross-device plugin session resumed after desktop restart (no app_sessions row, ProviderSessionID set), When Turn 2 runs, Then FirstByRole detects plugin origin and suppresses UI skills", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		prevMsgRepo := transcript_repo.Message()
		mockMsgRepo := mock_transcript_repo.NewMockMessageRepo(ctrl)
		transcript_repo.RegisterMessage(mockMsgRepo)
		t.Cleanup(func() { transcript_repo.RegisterMessage(prevMsgRepo) })

		prevOrigin := RegisterSessionOriginLookup(nil)
		t.Cleanup(func() { RegisterSessionOriginLookup(prevOrigin) })

		mockMsgRepo.EXPECT().FirstByRole(gomock.Any(), int64(83), "user").Return(&transcript_entity.Message{
			ID:         1,
			SessionID:  83,
			Role:       "user",
			Seq:        1,
			BlocksJSON: `[{"type":"text","data":{"text":"first turn","origin":{"kind":"plugin","name":"MsgBot","person":"Alice"}}}]`,
		}, nil)

		// 模拟桌面重启后的全新进程：全新 plugingate.Gate（无内存快照）。
		freshGate := plugingate.New(plugingate.Options{
			Host: &restartGateHost{
				statuses: map[string]pluginhost.Status{
					"plg-vis": {SyncID: "plg-vis", Key: "visual", State: pluginhost.StateReady},
				},
				skills: map[string][]pluginhost.Skill{
					"plg-vis": {
						{Name: "ui-only", Description: "Needs UI", RequiresClaims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}}},
						{Name: "plain", Description: "Text only"},
					},
				},
				skillText: map[string]string{
					"plg-vis/ui-only": "# UI Syntax",
					"plg-vis/plain":   "# Plain Help",
				},
			},
			Grants: &restartGateGrants{list: []plugingate.PluginGrant{{
				SyncID: "plg-vis", Key: "visual", Enabled: true, AgentSyncIDs: []string{"ag-sync-11"},
			}}},
		})
		freshGate.SetGatewayBaseURL("http://127.0.0.1:9000")

		RegisterTurnPluginProvider(func(ctx context.Context, in TurnPluginInput) TurnPluginResult {
			pgSess := plugingate.Session{
				AgentSyncID:        in.Agent.SyncID,
				AgentID:            in.Agent.ID,
				SessionID:          in.Session.ID,
				ConversationID:     in.Session.ConversationID,
				BackendSupportsMCP: in.Capabilities.Has(capability.CapMCPTools),
				SkillsRoute:        in.Capabilities.PluginSkillsRoute(),
				SuppressUISkills:   in.SuppressUISkills,
			}
			specs, _ := freshGate.BuildTurnMCP(ctx, pgSess)
			return TurnPluginResult{
				MCPServers:   specs,
				SkillsPrompt: freshGate.SkillsPrompt(ctx, pgSess),
			}
		})
		t.Cleanup(ResetTurnPluginProvider)

		resumedSess := &chat_entity.Session{
			ID:                  83,
			ConversationID:      "conv-peer-restarted",
			AgentID:             11,
			ProviderSessionID:   "ps-existing-after-restart",
			MemorySnapshotTaken: true,
		}
		turn2UserMsg := &chat_entity.Message{
			SessionID:  83,
			Role:       "user",
			BlocksJSON: `[{"type":"text","data":{"text":"second turn from desktop"}}]`,
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:                 true,
			capability.CapPluginSkillsSystemPrompt: true,
		}}}

		req, err := svc.buildRunRequest(ctx, resumedSess, newAgent("base"), be, nil, turn2UserMsg, nil, "", false, rt)
		require.NoError(t, err)
		assert.NotContains(t, req.SystemPrompt, "visual/ui-only", "UI-only skill must remain omitted after restart")
		assert.Contains(t, req.SystemPrompt, "visual/plain")
		require.Len(t, req.MCPServers, 1)

		// 读取被省略的依赖界面技能同样被拒。
		rpcReq := httptest.NewRequest(http.MethodPost, plugingate.SkillsPath, strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_plugin_skill","arguments":{"plugin":"visual","skill":"ui-only"}}}`,
		))
		rpcReq.Header.Set("Authorization", req.MCPServers[0].Headers["Authorization"])
		rec := httptest.NewRecorder()
		freshGate.Handler().ServeHTTP(rec, rpcReq)
		require.Equal(t, http.StatusOK, rec.Code)
		var callResp struct {
			Result struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &callResp))
		assert.True(t, callResp.Result.IsError, "reading UI-only skill must be refused after restart")
	})

	t.Run("Given ACP engine (PluginSkillsRouteMCP), When buildRunRequest runs, Then SystemPrompt does not include skills prompt while MCP server is still attached", func(t *testing.T) {
		RegisterTurnPluginProvider(func(_ context.Context, in TurnPluginInput) TurnPluginResult {
			assert.Equal(t, capability.PluginSkillsRouteMCP, in.Capabilities.PluginSkillsRoute())
			return TurnPluginResult{
				MCPServers:   []agentruntime.MCPServerSpec{{Name: "plugin-skills", URL: "http://127.0.0.1:9/mcp/plugin/_skills"}},
				SkillsPrompt: "MUST NOT BE APPENDED",
			}
		})
		t.Cleanup(ResetTurnPluginProvider)

		sess := &chat_entity.Session{
			ID:                  80,
			ConversationID:      "conv-acp-80",
			AgentID:             11,
			MemorySnapshotTaken: true,
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{
			capability.CapMCPTools:        true,
			capability.CapPluginSkillsMCP: true,
		}}}

		req, err := svc.buildRunRequest(ctx, sess, newAgent("Agent base"), be, nil, nil, nil, "", false, rt)
		require.NoError(t, err)
		assert.Equal(t, "Agent base", req.SystemPrompt)
		require.Len(t, req.MCPServers, 1)
		assert.Equal(t, "plugin-skills", req.MCPServers[0].Name)
	})

	t.Run("Given non-MCP engine (PluginSkillsRouteNone), When buildRunRequest runs, Then neither skills prompt nor plugin MCP is attached", func(t *testing.T) {
		RegisterTurnPluginProvider(func(_ context.Context, in TurnPluginInput) TurnPluginResult {
			assert.Equal(t, capability.PluginSkillsRouteNone, in.Capabilities.PluginSkillsRoute())
			return TurnPluginResult{
				MCPServers:   []agentruntime.MCPServerSpec{{Name: "plugin-skills"}},
				SkillsPrompt: "MUST NOT BE APPENDED",
			}
		})
		t.Cleanup(ResetTurnPluginProvider)

		sess := &chat_entity.Session{
			ID:                  81,
			ConversationID:      "conv-none-81",
			AgentID:             11,
			MemorySnapshotTaken: true,
		}
		rt := stubCapRuntime{caps: capability.Capabilities{Set: map[capability.Capability]bool{}}}

		req, err := svc.buildRunRequest(ctx, sess, newAgent("Agent base"), be, nil, nil, nil, "", false, rt)
		require.NoError(t, err)
		assert.Equal(t, "Agent base", req.SystemPrompt)
		assert.Empty(t, req.MCPServers)
	})
}
