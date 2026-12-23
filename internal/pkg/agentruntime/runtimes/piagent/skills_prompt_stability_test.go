package piagent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
)

type staticSkillsHost struct {
	statuses map[string]pluginhost.Status
	skills   map[string][]pluginhost.Skill
}

func (h *staticSkillsHost) Status(syncID string) pluginhost.Status { return h.statuses[syncID] }
func (h *staticSkillsHost) Tools(syncID string) []pluginhost.Tool  { return h.statuses[syncID].Tools }
func (h *staticSkillsHost) Call(context.Context, string, string, json.RawMessage) (*pluginhost.Result, error) {
	return nil, nil
}
func (h *staticSkillsHost) ReadResource(context.Context, string, string) (*pluginhost.PageResource, error) {
	return nil, nil
}
func (h *staticSkillsHost) Skills(syncID string) []pluginhost.Skill { return h.skills[syncID] }
func (h *staticSkillsHost) ReadSkill(string, string, string) (string, error) {
	return "", pluginhost.ErrSkillNotFound
}

type staticGrants struct {
	list []plugingate.PluginGrant
}

func (g *staticGrants) ListGranted(context.Context, string) ([]plugingate.PluginGrant, error) {
	return append([]plugingate.PluginGrant(nil), g.list...), nil
}
func (g *staticGrants) Get(_ context.Context, syncID string) (plugingate.PluginGrant, bool, error) {
	for _, it := range g.list {
		if it.SyncID == syncID {
			return it, true, nil
		}
	}
	return plugingate.PluginGrant{}, false, nil
}

func TestPiAgent_CapabilitiesAndLaunchIdentityStableWithSkillsPrompt(t *testing.T) {
	r := NewWithPool(nil)
	assert.Equal(t, capability.PluginSkillsRouteSystemPrompt, r.Capabilities().PluginSkillsRoute())

	makePrompt := func(reversed bool) string {
		h := &staticSkillsHost{
			statuses: map[string]pluginhost.Status{
				"p1": {SyncID: "p1", Key: "alpha", State: pluginhost.StateReady},
				"p2": {SyncID: "p2", Key: "beta", State: pluginhost.StateReady},
			},
			skills: map[string][]pluginhost.Skill{
				"p1": {{Name: "a", Description: "A"}, {Name: "b", Description: "B"}},
				"p2": {{Name: "x", Description: "X"}, {Name: "y", Description: "Y"}},
			},
		}
		grants := []plugingate.PluginGrant{
			{SyncID: "p1", Key: "alpha", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
			{SyncID: "p2", Key: "beta", Enabled: true, AgentSyncIDs: []string{"ag-1"}},
		}
		if reversed {
			h.skills["p1"] = []pluginhost.Skill{{Name: "b", Description: "B"}, {Name: "a", Description: "A"}}
			h.skills["p2"] = []pluginhost.Skill{{Name: "y", Description: "Y"}, {Name: "x", Description: "X"}}
			grants = []plugingate.PluginGrant{grants[1], grants[0]}
		}
		gate := plugingate.New(plugingate.Options{Host: h, Grants: &staticGrants{list: grants}})
		return gate.SkillsPrompt(context.Background(), plugingate.Session{
			AgentSyncID:        "ag-1",
			ConversationID:     "conv-pi-stable",
			BackendSupportsMCP: true,
			SkillsRoute:        r.Capabilities().PluginSkillsRoute(),
		})
	}

	p1 := makePrompt(false)
	p2 := makePrompt(true)
	require.NotEmpty(t, p1)
	assert.Equal(t, p1, p2)

	be := &engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{Type: string(engine_profile_entity.TypePiAgent)},
	}
	id1 := launchIdentity(agentruntime.RunRequest{
		Backend:      be,
		SystemPrompt: "base\n\n" + p1,
		MCPServers:   []agentruntime.MCPServerSpec{{Name: plugingate.SkillsServerName}},
	}, "/tmp/work")
	id2 := launchIdentity(agentruntime.RunRequest{
		Backend:      be,
		SystemPrompt: "base\n\n" + p2,
		MCPServers:   []agentruntime.MCPServerSpec{{Name: plugingate.SkillsServerName}},
	}, "/tmp/work")
	assert.Equal(t, id1, id2, "Pi launchIdentity must stay identical across restarts when skills did not change")
}
