package daemon

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Given 账号给这台 agentred 的 codex 设了 CLI 路径覆盖(规格决策 13:「运行时类型 × 设备」),
// When 采集设备情况,Then 报上来的 codex 就是覆盖指向的那个可执行文件及其版本 —— 与这台
// 设备真正会跑的那个一致,而不是 PATH 上找到的。
func TestAgentredRuntimeProbe_GivenACLIPathOverride_ThenTheReportedRuntimeIsTheOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture")
	}
	script := filepath.Join(t.TempDir(), "my-codex")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho 'codex-cli 9.8.7'\n"), 0o755))

	probe := agentredRuntimeProbe(func(rt string) (string, bool) {
		if rt == "codex" {
			return script, true
		}
		return "", true
	})
	var codex *syncwire.RuntimeFact
	for _, f := range probe(context.Background()) {
		if f.Runtime == "codex" {
			codex = &f
		}
	}
	require.NotNil(t, codex)
	assert.True(t, codex.Found)
	assert.Equal(t, script, codex.Path)
	assert.Equal(t, "9.8.7", codex.Version)
}
