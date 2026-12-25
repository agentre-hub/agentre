package syncwire_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestIsPluginGrantedToAgent(t *testing.T) {
	cases := []struct {
		name      string
		autoGrant bool
		allowed   []string
		excluded  []string
		agentID   string
		want      bool
	}{
		{
			name:      "auto_grant=false allows listed agent",
			autoGrant: false,
			allowed:   []string{"ag-1", "ag-2"},
			excluded:  []string{"ag-1"},
			agentID:   "ag-1",
			want:      true,
		},
		{
			name:      "auto_grant=false denies unlisted agent",
			autoGrant: false,
			allowed:   []string{"ag-1"},
			agentID:   "ag-new",
			want:      false,
		},
		{
			name:      "auto_grant=false denies empty agent id",
			autoGrant: false,
			allowed:   []string{""},
			agentID:   "",
			want:      false,
		},
		{
			name:      "auto_grant=true allows brand new agent",
			autoGrant: true,
			allowed:   nil,
			excluded:  []string{"ag-blocked"},
			agentID:   "ag-new",
			want:      true,
		},
		{
			name:      "auto_grant=true denies excluded agent even if listed in allowed",
			autoGrant: true,
			allowed:   []string{"ag-blocked"},
			excluded:  []string{"ag-blocked"},
			agentID:   "ag-blocked",
			want:      false,
		},
		{
			name:      "auto_grant=true denies empty agent id",
			autoGrant: true,
			excluded:  nil,
			agentID:   "",
			want:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := syncwire.IsPluginGrantedToAgent(tc.autoGrant, tc.allowed, tc.excluded, tc.agentID)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTogglePluginAutoGrant(t *testing.T) {
	t.Run("turning on preserves existing agent access and excludes ungranted agents", func(t *testing.T) {
		existing := []string{"ag-1", "ag-2", "ag-3", "", "ag-2"}
		nextAgents, nextExcluded := syncwire.TogglePluginAutoGrant(false, []string{"ag-1"}, nil, true, existing)

		assert.Empty(t, nextAgents)
		assert.Equal(t, []string{"ag-2", "ag-3"}, nextExcluded)

		// 现有 agent 状态不变。
		assert.True(t, syncwire.IsPluginGrantedToAgent(true, nextAgents, nextExcluded, "ag-1"))
		assert.False(t, syncwire.IsPluginGrantedToAgent(true, nextAgents, nextExcluded, "ag-2"))
		assert.False(t, syncwire.IsPluginGrantedToAgent(true, nextAgents, nextExcluded, "ag-3"))
		// 之后新建的 agent 自动可用。
		assert.True(t, syncwire.IsPluginGrantedToAgent(true, nextAgents, nextExcluded, "ag-future"))
	})

	t.Run("turning off preserves existing agent access and materializes allowed agents", func(t *testing.T) {
		existing := []string{"ag-1", "ag-2", "ag-3", "ag-1"}
		nextAgents, nextExcluded := syncwire.TogglePluginAutoGrant(true, nil, []string{"ag-2"}, false, existing)

		assert.Equal(t, []string{"ag-1", "ag-3"}, nextAgents)
		assert.Empty(t, nextExcluded)

		// 现有 agent 状态不变。
		assert.True(t, syncwire.IsPluginGrantedToAgent(false, nextAgents, nextExcluded, "ag-1"))
		assert.False(t, syncwire.IsPluginGrantedToAgent(false, nextAgents, nextExcluded, "ag-2"))
		assert.True(t, syncwire.IsPluginGrantedToAgent(false, nextAgents, nextExcluded, "ag-3"))
		// 之后新建的 agent 默认不可用。
		assert.False(t, syncwire.IsPluginGrantedToAgent(false, nextAgents, nextExcluded, "ag-future"))
	})

	t.Run("unchanged switch keeps copies of current lists", func(t *testing.T) {
		curAgents := []string{"ag-1"}
		curExcluded := []string{"ag-2"}
		gotAgents, gotExcluded := syncwire.TogglePluginAutoGrant(false, curAgents, curExcluded, false, []string{"ag-1", "ag-2", "ag-3"})
		assert.Equal(t, []string{"ag-1"}, gotAgents)
		assert.Equal(t, []string{"ag-2"}, gotExcluded)
		curAgents[0] = "mutated"
		assert.Equal(t, "ag-1", gotAgents[0])
	})

	t.Run("empty existing agents toggles cleanly in both directions", func(t *testing.T) {
		a, e := syncwire.TogglePluginAutoGrant(false, nil, nil, true, nil)
		assert.Empty(t, a)
		assert.Empty(t, e)
		assert.True(t, syncwire.IsPluginGrantedToAgent(true, a, e, "ag-future"))

		a, e = syncwire.TogglePluginAutoGrant(true, nil, nil, false, nil)
		assert.Empty(t, a)
		assert.Empty(t, e)
		assert.False(t, syncwire.IsPluginGrantedToAgent(false, a, e, "ag-future"))
	})
}
