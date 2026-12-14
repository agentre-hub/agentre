package syncwire_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestPluginAccountWriteContract(t *testing.T) {
	assert.Equal(t, "/v1/devices/self/plugins/:sync_id/tool-allow", syncwire.PathDeviceSelfPluginToolAllow)
	assert.Equal(t, "/v1/devices/self/plugins/:sync_id/people", syncwire.PathDeviceSelfPluginPeople)
	assert.Equal(t, "/v1/devices/self/plugins/plg-1/tool-allow", syncwire.DeviceSelfPluginToolAllowPath("plg-1"))
	assert.Equal(t, "/v1/devices/self/plugins/plg-1/people", syncwire.DeviceSelfPluginPeoplePath("plg-1"))

	rawAllow, err := json.Marshal(syncwire.PluginToolAllowRequest{Tool: "send_msg"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"tool":"send_msg"}`, string(rawAllow))

	rawPerson, err := json.Marshal(syncwire.PluginBindPersonRequest{
		ExternalID: "tg-42",
		Name:       "Alice",
		BoundAt:    1700000000000,
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"external_id":"tg-42","name":"Alice","bound_at":1700000000000}`, string(rawPerson))

	rawMember, err := json.Marshal(syncwire.SnapshotMember{
		SyncID:              "mem-1",
		Name:                "Coder",
		EngineProfileSyncID: "ep-1",
		UIEnabled:           true,
	})
	require.NoError(t, err)
	var decoded syncwire.SnapshotMember
	require.NoError(t, json.Unmarshal(rawMember, &decoded))
	assert.Equal(t, "Coder", decoded.Name)
	assert.Contains(t, string(rawMember), `"name":"Coder"`)
}
