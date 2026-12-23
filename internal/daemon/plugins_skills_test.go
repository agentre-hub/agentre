package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/extidentity"
	"github.com/agentre-hub/agentre/internal/pkg/plugingate"
	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestDaemonPlugins_SkillsPromptAndLoggedOutBehavior(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := state.Load(dataDir)
	require.NoError(t, err)

	pluginDir := t.TempDir()
	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(pluginDir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	writeFile("ui/index.html", "<!doctype html><title>vis</title>")
	writeFile("skills/vis/SKILL.md", "---\ndescription: Needs UI\n---\n# Vis")
	writeFile("skills/txt/SKILL.md", "---\ndescription: Plain text\n---\n# Txt")
	writeFile("plugin.json", `{
  "name": "box-skills",
  "version": "1.0.0",
  "extensions": {
    "com.agentrehub": {
      "ui": {
        "api": 1,
        "entry": "ui/index.html",
        "claims": [{"placement": "tag", "name": "box-widget"}],
        "actions": [],
        "requiredBySkills": ["vis"]
      }
    }
  }
}`)
	parsed, _, err := pluginspec.ParsePlugin(pluginDir)
	require.NoError(t, err)
	manifest := pluginspec.Normalize(parsed)

	sp := syncwire.SnapshotPlugin{
		SyncID:       "plg-box",
		Key:          "box-skills",
		Name:         "Box Skills",
		Version:      "1.0.0",
		Enabled:      true,
		Source:       syncwire.PluginSourceRef{Type: pluginstore.SourceTypeIndex, Archive: "https://example.invalid/box.tar.gz", SHA256: "abc123"},
		Manifest:     manifest,
		AgentSyncIDs: []string{"ag-1"},
	}
	snap := &fakePluginSnapshot{}
	snap.Set([]syncwire.SnapshotPlugin{sp})

	dp := newDaemonPlugins(daemonPluginsOptions{
		DataDir:         dataDir,
		SelfFingerprint: "sha256:daemon-self",
		State:           st,
		Snapshot:        snap,
		GatewayURL:      func() string { return "http://127.0.0.1:28888" },
		SettleTimeout:   3 * time.Second,
	})
	t.Cleanup(func() { _ = dp.Close(context.Background()) })

	// 1. 未登录 agentred：SkillsPrompt 与 BuildTurnMCP 均返回空（桌面端负责注入，绝不重复）。
	sess := plugingate.Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-logged-out",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
	}
	assert.Empty(t, dp.SkillsPrompt(ctx, sess))
	specs, _ := dp.BuildTurnMCP(ctx, sess)
	assert.Empty(t, specs)

	// 2. 登录 agentred 后：系统提示词引擎通过 SkillsPrompt 拿到清单，MCP initialize.instructions 为空。
	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	require.NoError(t, st.Save())

	dp.mu.Lock()
	dp.fetched["plg-box"] = pluginstore.Fetched{ID: "box-skills", Dir: pluginDir, Plugin: parsed}
	dp.fetchedSourceKeys["plg-box"] = pluginSourceKey(sp)
	dp.mu.Unlock()
	dp.ReconcileSnapshot(ctx)
	require.NoError(t, dp.host.WaitSettled(ctx))

	ts := httptest.NewServer(dp.GateHandler())
	t.Cleanup(ts.Close)
	dp.SetGatewayBaseURL(ts.URL)

	sysSess := plugingate.Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-logged-in-sys",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
	}
	specs, _ = dp.BuildTurnMCP(ctx, sysSess)
	prompt := dp.SkillsPrompt(ctx, sysSess)
	require.Len(t, specs, 1)
	assert.Equal(t, plugingate.SkillsServerName, specs[0].Name)
	assert.Contains(t, prompt, "box-skills/vis")
	assert.Contains(t, prompt, "box-skills/txt")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, specs[0].URL,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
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

	// 3. ACP 引擎：SkillsPrompt 为空，MCP initialize.instructions 带技能清单。
	acpSess := plugingate.Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-logged-in-acp",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteMCP,
	}
	acpSpecs, _ := dp.BuildTurnMCP(ctx, acpSess)
	assert.Empty(t, dp.SkillsPrompt(ctx, acpSess))
	require.Len(t, acpSpecs, 1)

	reqACP, err := http.NewRequestWithContext(ctx, http.MethodPost, acpSpecs[0].URL,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))
	require.NoError(t, err)
	reqACP.Header.Set("Authorization", acpSpecs[0].Headers["Authorization"])
	respACP, err := http.DefaultClient.Do(reqACP)
	require.NoError(t, err)
	defer func() { _ = respACP.Body.Close() }()
	var acpInit struct {
		Result struct {
			Instructions string `json:"instructions"`
		} `json:"result"`
	}
	require.NoError(t, json.NewDecoder(respACP.Body).Decode(&acpInit))
	assert.Contains(t, acpInit.Result.Instructions, "box-skills/vis")

	// 4. 消息类插件/应用会话（SuppressUISkills=true）：省略 vis，仅保留 txt。
	extSess := plugingate.Session{
		AgentSyncID:        "ag-1",
		ConversationID:     "conv-logged-in-ext",
		BackendSupportsMCP: true,
		SkillsRoute:        capability.PluginSkillsRouteSystemPrompt,
		SuppressUISkills:   true,
	}
	extPrompt := dp.SkillsPrompt(ctx, extSess)
	assert.NotContains(t, extPrompt, "box-skills/vis")
	assert.Contains(t, extPrompt, "box-skills/txt")
}

func TestDaemon_SessionSuppressesUISkills_ExtOwnerAndLoggedOutShortCircuit(t *testing.T) {
	ctx := context.Background()
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)

	require.NoError(t, st.RecordExtSession("conv-plugin", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindPlugin),
		SubjectID:   "plg-msg",
		Person:      "u1",
	}))
	require.NoError(t, st.RecordExtSession("conv-app", state.ExtSessionOwner{
		SubjectKind: string(extidentity.KindApp),
		SubjectID:   "app-panel",
	}))

	d := &Daemon{state: st}
	// 未登录时不注入插件，直接返回 false。
	assert.False(t, d.sessionSuppressesUISkills(ctx, "conv-plugin"))

	st.Login("acc-1", state.AccountCredential{DeviceID: 1, AccessToken: "tok"})
	assert.True(t, d.sessionSuppressesUISkills(ctx, "conv-plugin"))
	assert.True(t, d.sessionSuppressesUISkills(ctx, "conv-app"))
	assert.False(t, d.sessionSuppressesUISkills(ctx, "conv-desktop"))
}
