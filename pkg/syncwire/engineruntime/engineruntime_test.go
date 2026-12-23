package engineruntime_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

const (
	runtimesTS       = "../../../frontend/packages/agentre-ui/src/engine/engine-runtimes.gen.ts"
	runtimesRegenCmd = "(cd pkg/syncwire && ENGINE_RUNTIMES_TS_WRITE=1 go test ./engineruntime -run TestWriteEngineRuntimesTS)"
)

func TestCatalog_GivenEveryRuntime_ThenItsFactsAreConsistent(t *testing.T) {
	ids, binaries := map[string]bool{}, map[string]bool{}
	for _, r := range engineruntime.All() {
		require.NotEmpty(t, r.ID)
		assert.NotEmpty(t, r.Name, r.ID)
		assert.False(t, ids[r.ID], "duplicate id %s", r.ID)
		ids[r.ID] = true
		if !r.HasCLI() {
			assert.Equal(t, engineruntime.CLI{}, r.CLI, "%s has no CLI, so CLI facts would be ignored", r.ID)
			continue
		}
		assert.False(t, r.DesktopOnly, "%s: a CLI runtime is dispatched by whether the device has the CLI", r.ID)
		assert.False(t, binaries[r.CLI.Binary], "duplicate binary %s", r.CLI.Binary)
		binaries[r.CLI.Binary] = true
	}
}

func TestLookup(t *testing.T) {
	got, ok := engineruntime.Lookup(engineruntime.ClaudeCode)
	require.True(t, ok)
	assert.Equal(t, "claude", got.CLI.Binary)

	_, ok = engineruntime.Lookup("nonsense")
	assert.False(t, ok)
}

func TestAll_GivenCallerMutatesTheResult_ThenTheCatalogIsUnchanged(t *testing.T) {
	engineruntime.All()[0].ID = "mutated"
	assert.Equal(t, engineruntime.ClaudeCode, engineruntime.All()[0].ID)
}

func TestEngineRuntimesTSIsFresh(t *testing.T) {
	committed, err := os.ReadFile(filepath.FromSlash(runtimesTS))
	require.NoError(t, err)
	assert.Equal(t, renderRuntimesTS(), string(committed), "regenerate with: %s", runtimesRegenCmd)
}

func TestWriteEngineRuntimesTS(t *testing.T) {
	if os.Getenv("ENGINE_RUNTIMES_TS_WRITE") != "1" {
		t.Skip("set ENGINE_RUNTIMES_TS_WRITE=1 to write " + runtimesTS)
	}
	require.NoError(t, os.WriteFile(filepath.FromSlash(runtimesTS), []byte(renderRuntimesTS()), 0o600))
}

func renderRuntimesTS() string {
	known := engineruntime.WithCLI()
	withCLI, nativeLogin := make([]string, 0, len(known)), make([]string, 0, len(known))
	var autoCreate strings.Builder
	for _, r := range known {
		withCLI = append(withCLI, r.ID)
		if r.CLI.NativeLogin {
			nativeLogin = append(nativeLogin, r.ID)
		}
		if r.CLI.AutoCreate {
			autoCreate.WriteString("  " + r.ID + ": " + strconv.Quote(r.CLI.Binary) + ",\n")
		}
	}
	var b strings.Builder
	b.WriteString(`/**
 * 引擎运行时清单里前端要用的部分。
 *
 * 本文件由 Go 测试生成,**不要手改**。真理源:pkg/syncwire/engineruntime/engineruntime.go
 *
 * 重新生成:
 *
 *   ` + runtimesRegenCmd + `
 */
`)
	writeList(&b, "要在执行设备上装 CLI 的运行时,顺序即显示顺序。", "CLI_RUNTIMES", withCLI)
	writeList(&b, "CLI 有自己登录、设备会报登录态的运行时。", "NATIVE_LOGIN_RUNTIMES", nativeLogin)
	b.WriteString("\n/** 找到 CLI 就能直接建出引擎配置的运行时 → 命令名,顺序即新建顺序。 */\n" +
		"export const AUTO_CREATE_CLIS = {\n" + autoCreate.String() + "} as const;\n")
	return b.String()
}

// writeList 的格式就是 Prettier(printWidth 80)的输出。
func writeList(b *strings.Builder, doc, name string, values []string) {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, strconv.Quote(v))
	}
	line := "export const " + name + " = [" + strings.Join(quoted, ", ") + "] as const;"
	if len(line) > 80 {
		line = "export const " + name + " = [\n  " + strings.Join(quoted, ",\n  ") + ",\n] as const;"
	}
	b.WriteString("\n/** " + doc + " */\n" + line + "\n")
}
