package syncwire_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 面板的位置与浏览器权限两端按字面量通信：Go 的词表与共享包 agentre-ui 的必须逐字相同。
func TestAppPanel_VocabularyMatchesTheSharedUI(t *testing.T) {
	for _, tc := range []struct {
		file, name string
		want       []string
	}{
		{"tool-window/layout-model.ts", "SLOT_IDS", syncwire.AppPanelSlots()},
		{"apps/types.ts", "APP_PANEL_PERMISSIONS", syncwire.AppPanelPermissions()},
	} {
		assert.Equal(t, sharedUIList(t, tc.file, tc.name), tc.want, tc.name)
	}
}

// 没有声明面板的应用：右上、跟随设备、一项浏览器权限都没有。
func TestDefaultAppPanel_GrantsNothing(t *testing.T) {
	assert.Equal(t, syncwire.AppPanel{DefaultSlot: "rightTop", Follow: true}, syncwire.DefaultAppPanel())
}

func sharedUIList(t *testing.T, file, name string) []string {
	t.Helper()
	path := filepath.Join("..", "..", "frontend", "packages", "agentre-ui", "src", filepath.FromSlash(file))
	raw, err := os.ReadFile(path) //nolint:gosec // 守卫读取仓库内固定相对路径。
	require.NoError(t, err)
	list := regexp.MustCompile(`export const ` + name + ` = \[([^\]]*)\] as const;`).FindSubmatch(raw)
	require.NotNil(t, list, "%s: export const %s is missing", path, name)
	items := regexp.MustCompile(`"([^"]+)"`).FindAllSubmatch(list[1], -1)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, string(item[1]))
	}
	return out
}
