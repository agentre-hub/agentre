package plugin_entity_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func validPlugin(t *testing.T) *plugin_entity.Plugin {
	t.Helper()
	p := &plugin_entity.Plugin{
		Key:         "github-mcp",
		Name:        "GitHub",
		Version:     "1.0.0",
		Description: "GitHub MCP plugin",
		Enabled:     true,
	}
	require.NoError(t, p.SetSource(plugin_entity.Source{
		Type: syncwire.PluginSourceIndex,
		URL:  "https://example.com/index.json",
	}))
	require.NoError(t, p.SetManifest(plugin_entity.Manifest{
		Servers: []syncwire.PluginManifestServer{{
			Name:    "github",
			Type:    "stdio",
			Command: "npx",
			Args:    []string{"-y", "@example/github"},
			EnvKeys: []string{"GITHUB_TOKEN", "GITHUB_HOST"},
		}},
		Config: []syncwire.PluginConfigItem{
			{Key: "GITHUB_TOKEN", Secret: true, Required: true},
			{Key: "GITHUB_HOST", Secret: false, Default: "github.com"},
		},
		Events:    []string{"turn.ended"},
		Callbacks: []string{"reply", "create"},
	}))
	require.NoError(t, p.SetConfig(map[string]string{"GITHUB_HOST": "github.enterprise.local"}))
	require.NoError(t, p.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementSession}))
	require.NoError(t, p.SetToolModes(plugin_entity.ToolModes{
		"list_issues":  plugin_entity.ToolModeAllow,
		"create_issue": plugin_entity.ToolModeAsk,
		"delete_repo":  plugin_entity.ToolModeOff,
	}))
	require.NoError(t, p.SetAgentSyncIDs([]string{"agent-1", "agent-2"}))
	p.AutoGrant = true
	require.NoError(t, p.SetExcludedAgentSyncIDs([]string{"agent-3"}))
	require.NoError(t, p.SetLink(&plugin_entity.Link{
		Events:             map[string]bool{"turn.ended": true},
		IncludeBody:        true,
		Can:                plugin_entity.LinkCapabilities{Reply: true, Create: true},
		CreateAgentSyncIDs: []string{"agent-1"},
		DefaultAgentSyncID: "agent-1",
		People: []plugin_entity.BoundPerson{{
			ExternalID: "tg-42", Name: "Alice", BoundAt: 1700000000000,
		}},
	}))
	return p
}

func TestPlugin_CheckAndTypedAccessors(t *testing.T) {
	t.Run("合法插件通过校验且结构化读写往返一致", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.Check())

		src, err := p.GetSource()
		require.NoError(t, err)
		assert.Equal(t, syncwire.PluginSourceIndex, src.Type)

		manifest, err := p.GetManifest()
		require.NoError(t, err)
		require.Len(t, manifest.Config, 2)

		cfg, err := p.GetConfig()
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"GITHUB_HOST": "github.enterprise.local"}, cfg)

		placement, err := p.GetPlacement()
		require.NoError(t, err)
		assert.Equal(t, syncwire.PluginPlacementSession, placement.Mode)

		modes, err := p.GetToolModes()
		require.NoError(t, err)
		assert.Equal(t, plugin_entity.ToolModeAllow, modes.ModeOf("list_issues"))
		assert.Equal(t, plugin_entity.ToolModeAsk, modes.ModeOf("unknown_tool"))

		agents, err := p.GetAgentSyncIDs()
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-1", "agent-2"}, agents)

		excluded, err := p.GetExcludedAgentSyncIDs()
		require.NoError(t, err)
		assert.Equal(t, []string{"agent-3"}, excluded)
		assert.True(t, p.AutoGrant)

		link, err := p.GetLink()
		require.NoError(t, err)
		require.NotNil(t, link)
		assert.Equal(t, []string{"agent-1"}, link.CreateAgentSyncIDs)
		assert.Equal(t, "tg-42", link.People[0].ExternalID)
	})

	t.Run("config 出现 manifest 标为 secret 的键时拒绝且错误不泄露值", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetConfig(map[string]string{
			"GITHUB_HOST":  "github.com",
			"GITHUB_TOKEN": "ghp_super_secret_token_value",
		}))

		err := p.Check()
		require.ErrorIs(t, err, plugin_entity.ErrSecretInConfig)
		assert.NotContains(t, err.Error(), "ghp_super_secret_token_value")
	})

	t.Run("非法插件 key 被拒绝", func(t *testing.T) {
		for _, badKey := range []string{"", "-abc", "UPPER", "has_underscore", "a" + strings.Repeat("b", 48)} {
			p := validPlugin(t)
			p.Key = badKey
			assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidKey, "key=%q", badKey)
		}
	})

	t.Run("固定设备放置缺少设备指纹时拒绝", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetPlacement(plugin_entity.Placement{Mode: syncwire.PluginPlacementDevice}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidPlacement)

		require.NoError(t, p.SetPlacement(plugin_entity.Placement{
			Mode:              syncwire.PluginPlacementDevice,
			DeviceFingerprint: "sha256:abc",
		}))
		assert.NoError(t, p.Check())
	})

	t.Run("非法工具档位被拒绝", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetToolModes(plugin_entity.ToolModes{"tool_a": "yolo"}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidToolMode)
	})

	t.Run("仅此设备插件允许本地目录来源，非本地插件禁止目录来源", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetSource(plugin_entity.Source{Type: plugin_entity.SourceDirectory}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidSource)

		p.LocalOnly = true
		p.LocalDir = "/tmp/my-plugin"
		assert.NoError(t, p.Check())
	})

	t.Run("config 出现未在 manifest 声明的键时拒绝", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetConfig(map[string]string{"UNDECLARED_KEY": "val"}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrUndeclaredConfigKey)
	})

	t.Run("开启开新会话能力时必须指定且在可用列表内的默认 agent", func(t *testing.T) {
		p := validPlugin(t)
		require.NoError(t, p.SetLink(&plugin_entity.Link{
			Can:                plugin_entity.LinkCapabilities{Create: true},
			CreateAgentSyncIDs: []string{"agent-1"},
			DefaultAgentSyncID: "",
		}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidLink)

		require.NoError(t, p.SetLink(&plugin_entity.Link{
			Can:                plugin_entity.LinkCapabilities{Create: true},
			CreateAgentSyncIDs: []string{"agent-1"},
			DefaultAgentSyncID: "agent-2",
		}))
		assert.ErrorIs(t, p.Check(), plugin_entity.ErrInvalidLink)

		require.NoError(t, p.SetLink(&plugin_entity.Link{
			Can:                plugin_entity.LinkCapabilities{Create: false},
			CreateAgentSyncIDs: nil,
			DefaultAgentSyncID: "",
		}))
		assert.NoError(t, p.Check())
	})
}

func TestPlugin_RemoveAgentSyncID(t *testing.T) {
	p := validPlugin(t)

	changed, err := p.RemoveAgentSyncID("agent-1")
	require.NoError(t, err)
	assert.True(t, changed)

	agents, err := p.GetAgentSyncIDs()
	require.NoError(t, err)
	assert.Equal(t, []string{"agent-2"}, agents)

	link, err := p.GetLink()
	require.NoError(t, err)
	assert.Empty(t, link.CreateAgentSyncIDs)
	assert.Empty(t, link.DefaultAgentSyncID)
	assert.False(t, link.Can.Create, "默认 agent 没了就不能再开新会话")
	assert.True(t, link.Can.Reply)
	assert.NoError(t, p.Check(), "清理后的定义必须仍能保存")

	changed, err = p.RemoveAgentSyncID("agent-3")
	require.NoError(t, err)
	assert.True(t, changed, "只出现在 excluded_agent_sync_ids 中时也必须摘除并报告已变更")
	excluded, err := p.GetExcludedAgentSyncIDs()
	require.NoError(t, err)
	assert.Empty(t, excluded)

	changed, err = p.RemoveAgentSyncID("agent-999")
	require.NoError(t, err)
	assert.False(t, changed)
}

func TestPluginSource_Check(t *testing.T) {
	valid := &plugin_entity.PluginSource{Name: "Official", URL: "https://example.com/index.json"}
	assert.NoError(t, valid.Check())

	assert.ErrorIs(t, (&plugin_entity.PluginSource{Name: "   ", URL: "https://a"}).Check(), plugin_entity.ErrInvalidName)
	assert.ErrorIs(t, (&plugin_entity.PluginSource{Name: "A", URL: "  "}).Check(), plugin_entity.ErrInvalidURL)
}
