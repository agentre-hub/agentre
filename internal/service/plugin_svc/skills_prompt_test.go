package plugin_svc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/agent_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/chat_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/service/device_facts_svc"
	"github.com/agentre-hub/agentre/internal/service/plugin_svc"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
)

func TestBuildTurnPlugins_RoutesOriginsAndRemoteAgentred(t *testing.T) {
	ctx := context.Background()

	pluginDir := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(pluginDir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	writeFile("ui/index.html", "<!doctype html><title>vis</title>")
	writeFile("skills/visual-draw/SKILL.md", "---\ndescription: Draw visual widget\n---\n# Visual Draw Full")
	writeFile("skills/plain-guide/SKILL.md", "---\ndescription: Text guide\n---\n# Plain Guide Full")
	writeFile("plugin.json", `{
  "name": "demo-skills",
  "version": "1.0.0",
  "extensions": {
    "com.agentrehub": {
      "ui": {
        "api": 1,
        "entry": "ui/index.html",
        "claims": [{"placement": "tag", "name": "demo-box"}],
        "actions": [],
        "requiredBySkills": ["visual-draw"]
      }
    }
  }
}`)

	parsed, _, err := pluginspec.ParsePlugin(pluginDir)
	require.NoError(t, err)

	row := &plugin_entity.Plugin{
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "plg-sk"},
		Key:      "demo-skills",
		Name:     "Demo Skills",
		Version:  "1.0.0",
		Enabled:  true,
		LocalDir: pluginDir,
	}
	require.NoError(t, row.SetSource(plugin_entity.Source{Type: plugin_entity.SourceDirectory, Path: pluginDir}))
	require.NoError(t, row.SetManifest(pluginspec.Normalize(parsed)))
	require.NoError(t, row.SetAgentSyncIDs([]string{"ag-1"}))

	repo := newMemPluginRepo()
	require.NoError(t, repo.Create(ctx, row))

	svc := plugin_svc.New(plugin_svc.Deps{
		Plugins:  repo,
		Keychain: keychain.NewMemory(),
		DataDir:  t.TempDir(),
		DeviceFacts: stubDeviceFactsPort{views: []*device_facts_svc.DeviceFactsView{
			{Fingerprint: "sha256:logged-in-box", Name: "Logged In Box", Kind: "agentred", InAccount: true},
			{Fingerprint: "sha256:logged-out-box", Name: "LAN Box", Kind: "agentred", InAccount: false},
		}},
		RemoteDevices: stubRemoteDevices{self: "sha256:self"},
	})
	t.Cleanup(func() { _ = svc.Close(context.Background()) })

	ts := httptest.NewServer(svc.MCPHandler())
	t.Cleanup(ts.Close)
	svc.SetGatewayBaseURL(ts.URL)
	require.NoError(t, svc.ApplyFromRepo(ctx))

	ag := &agent_entity.Agent{ID: 1, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "ag-1"}}
	sysCaps := capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapMCPTools:                 true,
		capability.CapPluginSkillsSystemPrompt: true,
	}}
	acpCaps := capability.Capabilities{Set: map[capability.Capability]bool{
		capability.CapMCPTools:        true,
		capability.CapPluginSkillsMCP: true,
	}}
	noneCaps := capability.Capabilities{Set: map[capability.Capability]bool{}}

	t.Run("local desktop system prompt engine gets skills prompt once and empty MCP initialize instructions", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:        ag,
			Session:      &chat_entity.Session{ID: 1, ConversationID: "conv-local-sys", ExecDeviceFingerprint: "sha256:self"},
			Capabilities: sysCaps,
		})
		require.Len(t, specs, 1)
		assert.Equal(t, plugingate.SkillsServerName, specs[0].Name)
		assert.Contains(t, prompt, "demo-skills/visual-draw")
		assert.Contains(t, prompt, "demo-skills/plain-guide")

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, specs[0].URL, jsonBodyReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", specs[0].Headers["Authorization"])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var initResp struct {
			Result map[string]any `json:"result"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&initResp))
		assert.Empty(t, initResp.Result["instructions"])
	})

	t.Run("desktop driving logged-out agentred injects desktop skills prompt and MCP", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:        ag,
			Session:      &chat_entity.Session{ID: 2, ConversationID: "conv-logged-out", ExecDeviceFingerprint: "sha256:logged-out-box"},
			Capabilities: sysCaps,
		})
		require.Len(t, specs, 1)
		assert.Contains(t, prompt, "demo-skills/plain-guide")
	})

	t.Run("desktop driving logged-in agentred skips both MCP and skills prompt so agentred owns them without duplication", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:        ag,
			Session:      &chat_entity.Session{ID: 3, ConversationID: "conv-logged-in", ExecDeviceFingerprint: "sha256:logged-in-box"},
			Capabilities: sysCaps,
		})
		assert.Empty(t, specs)
		assert.Empty(t, prompt)
	})

	t.Run("ACP engine gets MCP initialize instructions and empty SkillsPrompt", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:        ag,
			Session:      &chat_entity.Session{ID: 4, ConversationID: "conv-acp", ExecDeviceFingerprint: "sha256:self"},
			Capabilities: acpCaps,
		})
		assert.Empty(t, prompt)
		require.Len(t, specs, 1)

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, specs[0].URL, jsonBodyReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", specs[0].Headers["Authorization"])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var initResp struct {
			Result struct {
				Instructions string `json:"instructions"`
			} `json:"result"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&initResp))
		assert.Contains(t, initResp.Result.Instructions, "demo-skills/visual-draw")
	})

	t.Run("non-MCP engine gets neither MCP nor SkillsPrompt", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:        ag,
			Session:      &chat_entity.Session{ID: 5, ConversationID: "conv-none", ExecDeviceFingerprint: "sha256:self"},
			Capabilities: noneCaps,
		})
		assert.Empty(t, specs)
		assert.Empty(t, prompt)
	})

	t.Run("SuppressUISkills omits UI-requiring skill and refuses reading it", func(t *testing.T) {
		specs, prompt := svc.BuildTurnPlugins(ctx, plugin_svc.TurnPluginInput{
			Agent:            ag,
			Session:          &chat_entity.Session{ID: 6, ConversationID: "conv-plugin-origin", ExecDeviceFingerprint: "sha256:self"},
			Capabilities:     sysCaps,
			SuppressUISkills: true,
		})
		require.Len(t, specs, 1)
		assert.NotContains(t, prompt, "visual-draw")
		assert.Contains(t, prompt, "plain-guide")

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, specs[0].URL, jsonBodyReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_plugin_skill","arguments":{"plugin":"demo-skills","skill":"visual-draw"}}}`))
		require.NoError(t, err)
		req.Header.Set("Authorization", specs[0].Headers["Authorization"])
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var callResp struct {
			Result struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&callResp))
		assert.True(t, callResp.Result.IsError)
		assert.True(t, strings.HasPrefix(specs[0].Headers["Authorization"], "Bearer "))
	})
}
