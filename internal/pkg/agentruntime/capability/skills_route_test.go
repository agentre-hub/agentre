package capability

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPluginSkillsRoute_SelectionByCapabilities(t *testing.T) {
	cases := []struct {
		name string
		set  map[Capability]bool
		want PluginSkillsRoute
	}{
		{
			name: "system prompt engine with MCP tools",
			set:  map[Capability]bool{CapMCPTools: true, CapPluginSkillsSystemPrompt: true},
			want: PluginSkillsRouteSystemPrompt,
		},
		{
			name: "ACP engine with HTTP MCP tools",
			set:  map[Capability]bool{CapMCPTools: true, CapPluginSkillsMCP: true},
			want: PluginSkillsRouteMCP,
		},
		{
			name: "system prompt flag without MCP tools cannot call read_plugin_skill",
			set:  map[Capability]bool{CapPluginSkillsSystemPrompt: true},
			want: PluginSkillsRouteNone,
		},
		{
			name: "MCP skills flag without MCP tools gets none",
			set:  map[Capability]bool{CapPluginSkillsMCP: true},
			want: PluginSkillsRouteNone,
		},
		{
			name: "MCP tools without skills route gets none",
			set:  map[Capability]bool{CapMCPTools: true},
			want: PluginSkillsRouteNone,
		},
		{
			name: "engine declaring both still picks strictly one route",
			set: map[Capability]bool{
				CapMCPTools:                 true,
				CapPluginSkillsSystemPrompt: true,
				CapPluginSkillsMCP:          true,
			},
			want: PluginSkillsRouteSystemPrompt,
		},
		{
			name: "empty capabilities",
			set:  nil,
			want: PluginSkillsRouteNone,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caps := Capabilities{Set: tc.set}
			assert.Equal(t, tc.want, caps.PluginSkillsRoute())
		})
	}
}

func TestPluginSkillsCapabilityWireStrings(t *testing.T) {
	assert.Equal(t, "plugin_skills_system_prompt", string(CapPluginSkillsSystemPrompt))
	assert.Equal(t, "plugin_skills_mcp", string(CapPluginSkillsMCP))
}
