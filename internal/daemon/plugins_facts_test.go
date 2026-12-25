package daemon

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/pkg/pluginhost"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// Given 插件状态包含超长多字节 UTF-8 字段、超额插件/工具/配置键以及内部 _oauth 槽位，
// When  产出设备情况上报的 DevicePlugin 列表，
// Then  所有字段按字节上限在 UTF-8 字符边界截断、数量封顶、状态归一化且不带 _oauth 或空条目。
func TestSanitizeDevicePluginFacts_EnforcesContractLimitsOnRuneBoundaries(t *testing.T) {
	// 每个中文字符占 3 字节；故意构造落在多字节中间的上限边界。
	longReason := strings.Repeat("错", 400)   // 1200 字节 > 1024
	longAccount := strings.Repeat("户", 100)  // 300 字节 > 256
	longTitle := strings.Repeat("标", 100)    // 300 字节 > 256
	longDesc := strings.Repeat("说", 800)     // 2400 字节 > 2048
	longToolName := strings.Repeat("工", 50)  // 150 字节 > 128
	longVersion := strings.Repeat("v", 150)  // 150 字节 > 128
	longKey := strings.Repeat("k", 150)      // 150 字节 > 128
	longConfigKey := strings.Repeat("配", 50) // 150 字节 > 128

	tools := make([]pluginhost.Tool, 1005)
	for i := range tools {
		tools[i] = pluginhost.Tool{
			Name:        fmt.Sprintf("tool-%04d", i),
			Title:       longTitle,
			Description: longDesc,
			ReadOnly:    i%2 == 0,
			HoldOpen:    i == 0,
		}
	}
	tools[0].Name = longToolName
	tools[1].Name = "" // 空工具名应跳过

	missingCfg := make([]string, 205)
	for i := range missingCfg {
		missingCfg[i] = fmt.Sprintf("CFG_%03d", i)
	}
	missingCfg[0] = longConfigKey
	missingCfg[1] = ""

	statuses := make([]pluginhost.Status, 205)
	for i := range statuses {
		statuses[i] = pluginhost.Status{
			SyncID:        fmt.Sprintf("plg-%03d", i),
			Key:           longKey,
			Version:       longVersion,
			State:         pluginhost.StateReady,
			Reason:        longReason,
			Account:       longAccount,
			MissingConfig: missingCfg,
			SecretsSet:    []string{pluginhost.OAuthSecretKey, "API_TOKEN", "", longConfigKey},
			Tools:         tools,
		}
	}
	// 非法/空状态应归一化为 stopped；缺少 sync_id 或 key 的条目应跳过
	statuses[0].State = pluginhost.State("bogus")
	statuses[1].SyncID = ""

	got := sanitizeDevicePluginFacts(statuses)
	require.Len(t, got, 200, "插件条目数上限为 200")

	first := got[0]
	assert.Equal(t, syncwire.PluginStateStopped, first.State, "未知状态归一化为 stopped")
	assert.LessOrEqual(t, len(first.Key), 128)
	assert.LessOrEqual(t, len(first.Version), 128)
	assert.LessOrEqual(t, len(first.Reason), 1024)
	assert.True(t, utf8.ValidString(first.Reason), "Reason 必须在 UTF-8 字符边界截断")
	assert.LessOrEqual(t, len(first.Account), 256)
	assert.True(t, utf8.ValidString(first.Account), "Account 必须在 UTF-8 字符边界截断")

	// MissingConfig 上限 200，跳过空串，单键 <= 128 字节且合法 UTF-8
	assert.LessOrEqual(t, len(first.MissingConfig), 200)
	assert.True(t, utf8.ValidString(first.MissingConfig[0]))
	assert.LessOrEqual(t, len(first.MissingConfig[0]), 128)
	for _, k := range first.MissingConfig {
		assert.NotEmpty(t, k)
	}

	// SecretsSet 排除 _oauth 与空串，截断且合法 UTF-8
	assert.NotContains(t, first.SecretsSet, pluginhost.OAuthSecretKey)
	assert.Contains(t, first.SecretsSet, "API_TOKEN")
	for _, k := range first.SecretsSet {
		assert.NotEmpty(t, k)
		assert.LessOrEqual(t, len(k), 128)
		assert.True(t, utf8.ValidString(k))
	}

	// Tools 上限 1000，跳过空名称，字段按上限截断
	require.Len(t, first.Tools, 1000)
	assert.LessOrEqual(t, len(first.Tools[0].Name), 128)
	assert.True(t, utf8.ValidString(first.Tools[0].Name))
	assert.LessOrEqual(t, len(first.Tools[0].Title), 256)
	assert.True(t, utf8.ValidString(first.Tools[0].Title))
	assert.LessOrEqual(t, len(first.Tools[0].Description), 2048)
	assert.True(t, utf8.ValidString(first.Tools[0].Description))
	assert.True(t, first.Tools[0].HoldOpen)
	assert.False(t, first.Tools[1].HoldOpen)
	for _, tl := range first.Tools {
		assert.NotEmpty(t, tl.Name)
	}
}

type stubDeviceFactsSource struct {
	report syncwire.DeviceFactsReport
}

func (s stubDeviceFactsSource) Current(context.Context) (syncwire.DeviceFactsReport, error) {
	return s.report, nil
}

func (s stubDeviceFactsSource) Refresh(context.Context) (syncwire.DeviceFactsReport, error) {
	return s.report, nil
}

// Given DeviceFactsReport 包含插件运行状态，
// When  通过 DeviceFactsHandlers.Facts 转为线上 Protobuf 响应，
// Then  响应携带 Plugins 列表与工具元数据。
func TestDeviceFactsHandlers_IncludesPluginsOnWire(t *testing.T) {
	h := handlers.NewDeviceFactsHandlers(stubDeviceFactsSource{
		report: syncwire.DeviceFactsReport{
			CollectedAt: 1700000000000,
			Plugins: []syncwire.DevicePlugin{
				{
					SyncID:     "plg-1",
					Key:        "github",
					Version:    "1.0.0",
					State:      syncwire.PluginStateReady,
					SecretsSet: []string{"TOKEN"},
					Tools: []syncwire.DevicePluginTool{
						{Name: "list_prs", Title: "List PRs", ReadOnly: true},
					},
				},
			},
		},
	})
	resp, err := h.Facts(context.Background(), &agentrewire.DeviceFactsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetPlugins(), 1)
	assert.Equal(t, "plg-1", resp.GetPlugins()[0].GetSyncId())
	assert.Equal(t, "github", resp.GetPlugins()[0].GetKey())
	assert.Equal(t, syncwire.PluginStateReady, resp.GetPlugins()[0].GetState())
	require.Len(t, resp.GetPlugins()[0].GetTools(), 1)
	assert.Equal(t, "list_prs", resp.GetPlugins()[0].GetTools()[0].GetName())
}
