package pluginspec

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestNormalize_SyncwireManifestAndPreservesConfigOrder(t *testing.T) {
	p := &Plugin{
		Name:        "github",
		Version:     "2.0.0",
		Description: "GitHub tools",
		Homepage:    "https://agentrehub.com/plugins/github",
		Agentre: AgentreExtension{
			DisplayName: "GitHub",
			Icon:        "./icon.svg",
			Publisher:   "Agentre",
			Categories:  []string{"dev", "code"},
			Placement:   PlacementSession,
			Permissions: []string{"subprocess", "network"},
			Domains:     []string{"api.github.com", "github.com"},
			Events:      []string{EventTurnEnded},
			EventBody:   true,
			Callbacks:   []string{CallbackReply},
			Config: []ConfigField{
				{
					Key:      "Z_TOKEN",
					Title:    "PAT",
					Type:     ConfigTypeString,
					Secret:   true,
					Required: true,
					Header:   &ConfigHeader{Name: "Authorization", Prefix: "Bearer "},
				},
				{
					Key:     "A_ORG",
					Title:   "Org",
					Type:    ConfigTypeString,
					Default: "agentre",
				},
				{
					Key:     "M_MODE",
					Title:   "Mode",
					Type:    ConfigTypeSelect,
					Options: []string{"fast", "full"},
				},
			},
		},
		Servers: map[string]MCPServer{
			"remote": {
				Type:    ServerTypeHTTP,
				URL:     "https://api.github.com/mcp",
				Headers: map[string]string{"X-Api-Key": "super-secret-literal", "Accept": "application/json"},
			},
			"local": {
				Type:    ServerTypeStdio,
				Command: "node",
				Args:    []string{"${PLUGIN_ROOT}/index.js", "--mode", "fast"},
				Cwd:     "${PLUGIN_ROOT}",
				Env:     map[string]string{"Z_KEY": "val-z", "A_KEY": "val-a"},
			},
		},
		Skills: []SkillRef{{Name: "gh-pr"}, {Name: "gh-issue"}},
	}

	m := Normalize(p)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal manifest: %v", err)
	}
	js := string(raw)

	// 必须符合 syncwire.PluginManifest 的 snake_case 字段与配置数组形状
	for _, want := range []string{`"display_name"`, `"event_body"`, `"env_keys"`, `"header_keys"`, `"placement":"session"`, `"skills":["gh-issue","gh-pr"]`, `"homepage":"https://agentrehub.com/plugins/github"`} {
		if !strings.Contains(js, want) {
			t.Fatalf("expected %s in %s", want, js)
		}
	}
	// 不得包含 env / header 的值
	for _, forbidden := range []string{"super-secret-literal", "val-z", "val-a", "application/json"} {
		if strings.Contains(js, forbidden) {
			t.Fatalf("manifest must not include env/header values (%s): %s", forbidden, js)
		}
	}
	// Servers 按名称排序
	if len(m.Servers) != 2 || m.Servers[0].Name != "local" || m.Servers[1].Name != "remote" {
		t.Fatalf("servers not sorted: %+v", m.Servers)
	}
	if got := CommandLine(m.Servers[0]); got != "node ${PLUGIN_ROOT}/index.js --mode fast" {
		t.Fatalf("unexpected CommandLine(local): %q", got)
	}
	if got := CommandLine(m.Servers[1]); got != "" {
		t.Fatalf("expected empty CommandLine for http server, got %q", got)
	}
	if len(m.Servers[0].EnvKeys) != 2 || m.Servers[0].EnvKeys[0] != "A_KEY" || m.Servers[0].EnvKeys[1] != "Z_KEY" {
		t.Fatalf("unexpected env_keys: %+v", m.Servers[0].EnvKeys)
	}
	if len(m.Servers[1].HeaderKeys) != 2 || m.Servers[1].HeaderKeys[0] != "Accept" || m.Servers[1].HeaderKeys[1] != "X-Api-Key" {
		t.Fatalf("unexpected header_keys: %+v", m.Servers[1].HeaderKeys)
	}
	// Config 保留作者顺序
	wantCfgOrder := []string{"Z_TOKEN", "A_ORG", "M_MODE"}
	if len(m.Config) != len(wantCfgOrder) {
		t.Fatalf("got %d config items, want %d", len(m.Config), len(wantCfgOrder))
	}
	for i, k := range wantCfgOrder {
		if m.Config[i].Key != k {
			t.Fatalf("m.Config[%d].Key = %q, want %q", i, m.Config[i].Key, k)
		}
	}
}

func TestCommandLine_QuotesSpaces(t *testing.T) {
	srv := syncwire.PluginManifestServer{
		Name:    "s",
		Type:    ServerTypeStdio,
		Command: "node",
		Args:    []string{"my script.js", "--label", `say "hi"`},
	}
	want := `node "my script.js" --label "say \"hi\""`
	if got := CommandLine(srv); got != want {
		t.Fatalf("CommandLine = %q, want %q", got, want)
	}
}

func TestDiff_CapabilityIncreasesOnlyAndStableOrder(t *testing.T) {
	oldM := syncwire.PluginManifest{
		Permissions: []string{"network"},
		Domains:     []string{"a.example.com"},
		Events:      []string{EventTurnEnded},
		EventBody:   false,
		Callbacks:   []string{CallbackReply},
		Servers: []syncwire.PluginManifestServer{
			{Name: "local", Type: ServerTypeStdio, Command: "node", Args: []string{"v1.js"}},
			{Name: "remote", Type: ServerTypeHTTP, URL: "https://old.example.com/mcp"},
			{Name: "removed", Type: ServerTypeHTTP, URL: "https://gone.example.com/mcp"},
		},
		Config: []syncwire.PluginConfigItem{
			{Key: "EXISTING_OPT", Type: ConfigTypeString, Required: false},
			{Key: "EXISTING_REQ", Type: ConfigTypeString, Required: true},
		},
	}

	newM := syncwire.PluginManifest{
		Permissions: []string{"network", "subprocess"},
		Domains:     []string{"a.example.com", "b.example.com"},
		Events:      []string{EventTurnEnded, EventSessionWaiting},
		EventBody:   true,
		Callbacks:   []string{CallbackReply, CallbackApprove},
		Servers: []syncwire.PluginManifestServer{
			{Name: "added", Type: ServerTypeStdio, Command: "python3", Args: []string{"run.py"}},
			{Name: "local", Type: ServerTypeStdio, Command: "node", Args: []string{"v2.js"}},
			{Name: "remote", Type: ServerTypeHTTP, URL: "https://new.example.com/mcp"},
		},
		Config: []syncwire.PluginConfigItem{
			{Key: "NEW_REQ", Type: ConfigTypeString, Required: true},       // 新增必填
			{Key: "NEW_OPT", Type: ConfigTypeString, Required: false},      // 新增非必填（不触发）
			{Key: "EXISTING_REQ", Type: ConfigTypeString, Required: false}, // 变为非必填（不触发）
			{Key: "EXISTING_OPT", Type: ConfigTypeString, Required: true},  // 变为必填
		},
	}

	changes := Diff(oldM, newM)
	want := []struct {
		kind   syncwire.PluginChangeKind
		target string
	}{
		{syncwire.PluginChangePermissionAdded, "subprocess"},
		{syncwire.PluginChangeServerChanged, "added"},
		{syncwire.PluginChangeServerChanged, "local"},
		{syncwire.PluginChangeServerChanged, "remote"},
		{syncwire.PluginChangeDomainAdded, "b.example.com"},
		{syncwire.PluginChangeEventAdded, EventSessionWaiting},
		{syncwire.PluginChangeEventBodyEnabled, "event_body"},
		{syncwire.PluginChangeCallbackAdded, CallbackApprove},
		{syncwire.PluginChangeRequiredConfigAdded, "EXISTING_OPT"},
		{syncwire.PluginChangeRequiredConfigAdded, "NEW_REQ"},
	}

	if len(changes) != len(want) {
		t.Fatalf("got %d changes %+v, want %d", len(changes), changes, len(want))
	}
	for i, w := range want {
		if changes[i].Kind != w.kind || changes[i].Target != w.target {
			t.Fatalf("change[%d] = %+v, want kind=%q target=%q", i, changes[i], w.kind, w.target)
		}
	}

	t.Run("pure config reorder produces empty diff", func(t *testing.T) {
		reordered := oldM
		reordered.Config = []syncwire.PluginConfigItem{
			{Key: "EXISTING_REQ", Type: ConfigTypeString, Required: true},
			{Key: "EXISTING_OPT", Type: ConfigTypeString, Required: false},
		}
		if got := Diff(oldM, reordered); len(got) != 0 {
			t.Fatalf("expected no changes on pure config reorder, got %+v", got)
		}
	})

	t.Run("downgrades and metadata changes produce empty diff", func(t *testing.T) {
		down := oldM
		down.DisplayName = "Updated"
		down.Permissions = nil
		down.Domains = nil
		down.Events = nil
		down.Callbacks = nil
		down.Servers = oldM.Servers[:1]
		if got := Diff(oldM, down); len(got) != 0 {
			t.Fatalf("expected no changes on capability reduction, got %+v", got)
		}
	})
}
