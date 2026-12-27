package devicefacts_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

func TestCollect_PluginsAndAppsRespectContractSizeLimits(t *testing.T) {
	ctx := context.Background()

	// 多字节 UTF-8 字符（每个汉字 3 字节），故意挑不能被 3 整除的上限验证按 rune 边界截断。
	longReason := strings.Repeat("错", 400)    // 1200 bytes > 1024
	longAccount := strings.Repeat("名", 100)   // 300 bytes > 256
	longTitle := strings.Repeat("标", 100)     // 300 bytes > 256
	longDesc := strings.Repeat("说", 800)      // 2400 bytes > 2048
	longToolName := strings.Repeat("工", 50)   // 150 bytes > 128
	oversizeIcon := strings.Repeat("a", 8193) // > 8 KiB，应当整体丢弃
	okIcon := strings.Repeat("b", 8192)       // 恰好 8 KiB，应当保留
	longAppName := strings.Repeat("应", 100)   // 300 bytes > 256

	manyTools := make([]syncwire.DevicePluginTool, 1005)
	for i := range manyTools {
		manyTools[i] = syncwire.DevicePluginTool{
			Name:        fmt.Sprintf("tool-%04d", i),
			Title:       "ok",
			Description: "ok",
		}
	}
	manyTools[0] = syncwire.DevicePluginTool{
		Name:        longToolName,
		Title:       longTitle,
		Description: longDesc,
		ReadOnly:    true,
		Hidden:      true,
	}

	manyPlugins := make([]syncwire.DevicePlugin, 205)
	for i := range manyPlugins {
		manyPlugins[i] = syncwire.DevicePlugin{
			SyncID: fmt.Sprintf("plug-%03d", i),
			Key:    fmt.Sprintf("k-%03d", i),
			State:  syncwire.PluginStateReady,
		}
	}
	manyPlugins[0] = syncwire.DevicePlugin{
		SyncID:        "plug-000",
		Key:           "github",
		Version:       "1.2.3",
		State:         syncwire.PluginStateFailed,
		Reason:        longReason,
		MissingConfig: []string{"TOKEN"},
		SecretsSet:    []string{"API_KEY"},
		Account:       longAccount,
		Tools:         manyTools,
	}

	manyApps := make([]syncwire.DeviceApp, 105)
	for i := range manyApps {
		manyApps[i] = syncwire.DeviceApp{
			ID:     fmt.Sprintf("app-%03d", i),
			Name:   "ok",
			Kind:   syncwire.AppKindProgram,
			State:  syncwire.AppStateRunning,
			Icon:   okIcon,
			Reason: "",
		}
	}
	manyApps[0] = syncwire.DeviceApp{
		ID:          "app-000",
		Name:        longAppName,
		Description: longDesc,
		Icon:        oversizeIcon,
		Version:     "0.1.0",
		Kind:        syncwire.AppKindProgram,
		State:       syncwire.AppStateFailed,
		Reason:      longReason,
		Entry:       "/",
	}

	src := baseSources()
	src.Plugins = func(context.Context) []syncwire.DevicePlugin { return manyPlugins }
	src.Apps = func(context.Context) []syncwire.DeviceApp { return manyApps }

	report, err := devicefacts.Collect(ctx, src)
	require.NoError(t, err)

	require.Len(t, report.Plugins, 200)
	p0 := report.Plugins[0]
	assert.LessOrEqual(t, len(p0.Reason), 1024)
	assert.True(t, utf8.ValidString(p0.Reason))
	assert.LessOrEqual(t, len(p0.Account), 256)
	assert.True(t, utf8.ValidString(p0.Account))
	require.Len(t, p0.Tools, 1000)

	t0 := p0.Tools[0]
	assert.LessOrEqual(t, len(t0.Name), 128)
	assert.True(t, utf8.ValidString(t0.Name))
	assert.LessOrEqual(t, len(t0.Title), 256)
	assert.True(t, utf8.ValidString(t0.Title))
	assert.LessOrEqual(t, len(t0.Description), 2048)
	assert.True(t, utf8.ValidString(t0.Description))
	assert.True(t, t0.ReadOnly)
	assert.True(t, t0.Hidden)

	require.Len(t, report.Apps, 100)
	a0 := report.Apps[0]
	assert.LessOrEqual(t, len(a0.Name), 256)
	assert.True(t, utf8.ValidString(a0.Name))
	assert.LessOrEqual(t, len(a0.Reason), 1024)
	assert.True(t, utf8.ValidString(a0.Reason))
	assert.Empty(t, a0.Icon, "超过 8 KiB 的应用图标应整体省略而不是截断损坏")
	assert.Equal(t, okIcon, report.Apps[1].Icon, "恰好 8 KiB 的图标应保留")
}

func TestWire_PluginsAndAppsRoundTrip(t *testing.T) {
	report := syncwire.DeviceFactsReport{
		CollectedAt:    1700000000000,
		Runtimes:       []syncwire.RuntimeFact{},
		ACPEngines:     []syncwire.ACPEngineFact{},
		ServiceEngines: []syncwire.ServiceEngineFact{},
		SkillPacks:     []syncwire.RuntimeSkillPacks{},
		LocalPaths:     []syncwire.LocalPathItem{},
		Plugins: []syncwire.DevicePlugin{{
			SyncID:        "plug-1",
			Key:           "github",
			Version:       "1.0.0",
			State:         syncwire.PluginStateReady,
			Reason:        "",
			MissingConfig: []string{"ORG"},
			SecretsSet:    []string{"TOKEN"},
			Account:       "octocat",
			Tools: []syncwire.DevicePluginTool{{
				Name:        "create_issue",
				Title:       "Create Issue",
				Description: "Create an issue",
				ReadOnly:    false,
				Hidden:      false,
				HoldOpen:    true,
			}},
		}},
		Apps: []syncwire.DeviceApp{{
			ID:           "app-1",
			Name:         "Status",
			Description:  "Status board",
			Icon:         "activity",
			Version:      "0.2.0",
			Kind:         syncwire.AppKindProgram,
			State:        syncwire.AppStateRunning,
			Source:       "git",
			Autostart:    true,
			UsesAgents:   true,
			VisitorAware: true,
			Entry:        "/",
			Panel:        syncwire.AppPanel{DefaultSlot: "bottomRight", Follow: true, Permissions: []string{"clipboard-write"}},
			Shareable:    true,
			AgentAccess: &syncwire.DeviceAppAgentAccess{
				Enabled:      true,
				AgentSyncIDs: []string{"agent-1"},
				Pending:      true,
			},
		}},
	}

	raw, err := proto.Marshal(devicefacts.ToWire(report))
	require.NoError(t, err)
	var decoded agentrewire.DeviceFactsResponse
	require.NoError(t, proto.Unmarshal(raw, &decoded))

	got := devicefacts.FromWire(&decoded)
	assert.Equal(t, report, got)
}
