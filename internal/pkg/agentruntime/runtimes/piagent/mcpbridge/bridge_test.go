package mcpbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

func TestRenderConfig_WritesServerListWithHeadersAndTools(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	specs := []agentruntime.MCPServerSpec{{
		Name:    "group",
		URL:     "http://127.0.0.1:52401/mcp/group/",
		Headers: map[string]string{"Authorization": "Bearer tok"},
		Tools:   []string{"group_send"},
	}}
	path, err := RenderConfig(specs, 42)
	if err != nil {
		t.Fatalf("RenderConfig: %v", err)
	}
	assertConfigPathUnderDataDir(t, dataDir, path)
	raw, err := os.ReadFile(path) //nolint:gosec // path is returned by RenderConfig and constrained to the test temp data dir.
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var cfg struct {
		Servers []struct {
			Name    string            `json:"name"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
			Tools   []string          `json:"tools"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(cfg.Servers) != 1 || cfg.Servers[0].Name != "group" || cfg.Servers[0].Headers["Authorization"] != "Bearer tok" || cfg.Servers[0].Tools[0] != "group_send" {
		t.Fatalf("unexpected config: %s", raw)
	}
}

func TestMaterialize_IdempotentHashedPath(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	p1, err := Materialize()
	if err != nil {
		t.Fatalf("Materialize: %v", err)
	}
	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("bridge file missing: %v", err)
	}
	p2, err := Materialize()
	if err != nil || p2 != p1 {
		t.Fatalf("Materialize not idempotent: p1=%s p2=%s err=%v", p1, p2, err)
	}
	if !strings.HasSuffix(p1, ".mjs") || !strings.Contains(filepath.Base(p1), "agentre-mcp-bridge-") {
		t.Fatalf("unexpected bridge path: %s", p1)
	}
}

func TestRenderConfig_EmptySpecs(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	path, err := RenderConfig(nil, 7)
	if err != nil {
		t.Fatalf("RenderConfig(nil): %v", err)
	}
	assertConfigPathUnderDataDir(t, dataDir, path)
	raw, err := os.ReadFile(path) //nolint:gosec // path is returned by RenderConfig and constrained to the test temp data dir.
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != `{"servers":[]}` {
		t.Fatalf("expected empty servers array, got: %s", got)
	}
}

// Given 一条会话渲染过一份配置, When 它的进程收尾按自己那份路径删掉, Then 文件没了;
// 再删一次也不报错（幂等）。
func TestRemoveConfig_DeletesAndIdempotent(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	path, err := RenderConfig([]agentruntime.MCPServerSpec{{Name: "group", URL: "http://127.0.0.1:1/"}}, 7)
	if err != nil {
		t.Fatalf("RenderConfig: %v", err)
	}
	if err := RemoveConfig(path); err != nil {
		t.Fatalf("RemoveConfig: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("config not removed, stat err=%v", err)
	}
	// 文件不存在时再删一次：幂等，不报错。
	if err := RemoveConfig(path); err != nil {
		t.Fatalf("RemoveConfig not idempotent: %v", err)
	}
}

// Given 同一条会话换过一次进程, When 被顶掉的那个按自己那份路径收尾, Then 顶上来的那份
// 还在:删的是路径,不是会话。
func TestRemoveConfig_GivenTheSupersededPath_ThenTheCurrentFileSurvives(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	specs := []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/mcp/org/"}}
	superseded, err := RenderConfig(specs, 42)
	require.NoError(t, err)
	current, err := RenderConfig(specs, 42)
	require.NoError(t, err)

	require.NoError(t, RemoveConfig(superseded))

	_, err = os.Stat(current)
	require.NoError(t, err, "收尾删掉了别的进程正在用的配置")
}

// Given 同一会话的旧文件删不掉或列不出来, When 再渲染一次, Then 报错,不悄悄留下含 token 的
// 旧文件。两种情形下新文件本身都写得出来。
func TestRenderConfig_GivenOldFilesCannotBeCleared_ThenTheErrorIsReturned(t *testing.T) {
	specs := []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/mcp/org/"}}
	for name, block := range map[string]func(t *testing.T, dir string){
		"cannot be deleted": func(t *testing.T, dir string) {
			// 同名的非空目录删不掉,但不妨碍新建文件。
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "42-stuck.json", "child"), 0o700))
		},
		"cannot be listed": func(t *testing.T, dir string) {
			if os.Geteuid() == 0 {
				t.Skip("root 不受目录权限限制")
			}
			// 只能写、不能列。
			require.NoError(t, os.Chmod(dir, 0o300))
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
			first, err := RenderConfig(specs, 42)
			require.NoError(t, err)
			block(t, filepath.Dir(first))

			_, err = RenderConfig(specs, 42)

			require.Error(t, err)
		})
	}
}

// Given 数据目录的名字里有通配符字符, When 同一会话再渲染一次, Then 旧文件照样清掉。
func TestRenderConfig_GivenWildcardCharactersInTheDataDir_ThenOldFilesAreStillRemoved(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", filepath.Join(t.TempDir(), "data[1]*"))
	first, err := RenderConfig(nil, 42)
	require.NoError(t, err)

	_, err = RenderConfig(nil, 42)
	require.NoError(t, err)

	_, err = os.Stat(first)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func assertConfigPathUnderDataDir(t *testing.T, dataDir, path string) {
	t.Helper()

	wantDir := filepath.Join(dataDir, "piagent", "ext", "cfg")
	rel, err := filepath.Rel(wantDir, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || rel == ".." || filepath.IsAbs(rel) {
		t.Fatalf("config path not under %s: %s", wantDir, path)
	}
}

// Given 同一条会话的进程换过一次, When 新进程又渲染了一次配置, Then 两次落在两个不同的
// 文件上,且新一次把旧的那份清掉了:含 token 的残留每个会话最多一份。
func TestRenderConfig_GivenTheSameSessionRendersAgain_ThenOnlyTheNewFileIsLeft(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	specs := []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/mcp/org/"}}
	first, err := RenderConfig(specs, 42)
	require.NoError(t, err)
	second, err := RenderConfig(specs, 42)
	require.NoError(t, err)

	assert.NotEqual(t, first, second, "两次渲染共用一个路径,先起来的进程收尾就会删掉后起来那份")
	_, err = os.Stat(first)
	assert.ErrorIs(t, err, os.ErrNotExist, "被顶掉的进程的配置该由新一次渲染清掉")
	_, err = os.Stat(second)
	require.NoError(t, err, "新进程的配置必须留着")
}

// Given 会话 11、12 的配置都在, When 会话 1 渲染自己的配置, Then 别人的文件一个都不动:
// 文件名按 <sessionID>-<random>.json 认领,1 不会匹配到 11、12。
func TestRenderConfig_GivenSessionOne_ThenOtherSessionsFilesSurvive(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	specs := []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/mcp/org/"}}
	eleven, err := RenderConfig(specs, 11)
	require.NoError(t, err)
	twelve, err := RenderConfig(specs, 12)
	require.NoError(t, err)

	_, err = RenderConfig(specs, 1)
	require.NoError(t, err)

	for _, path := range []string{eleven, twelve} {
		_, err := os.Stat(path)
		require.NoError(t, err, "会话 1 的渲染删掉了另一个会话的配置: %s", path)
	}
}

// Given 会话 5 已经渲染过, When 一次性运行(sessionID 0)渲染自己的配置, Then 什么都不清:
// 一次性运行可能并发,互相删配置就等于删掉对方正在读的那份。
func TestRenderConfig_GivenAOneOffRun_ThenNoOtherFileIsRemoved(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	specs := []agentruntime.MCPServerSpec{{Name: "org", URL: "http://127.0.0.1:1/mcp/org/"}}
	sessionFile, err := RenderConfig(specs, 5)
	require.NoError(t, err)

	first, err := RenderConfig(specs, 0)
	require.NoError(t, err)
	second, err := RenderConfig(specs, 0)
	require.NoError(t, err)

	assert.NotEqual(t, first, second, "两次一次性运行共用一个路径")
	for _, path := range []string{sessionFile, first, second} {
		_, err := os.Stat(path)
		require.NoError(t, err, "一次性运行的渲染删掉了别人的配置: %s", path)
	}
}

// Given 渲染出来的配置里带 bearer token, When 看落盘的目录与文件, Then 目录 0700、文件
// 0600:别人连看都不该看到一眼。
func TestRenderConfig_GivenTheConfigFile_ThenOnlyTheOwnerCanReadIt(t *testing.T) {
	t.Setenv("AGENTRE_DATA_DIR", t.TempDir())
	specs := []agentruntime.MCPServerSpec{{
		Name:    "org",
		URL:     "http://127.0.0.1:1/mcp/org/",
		Headers: map[string]string{"Authorization": "Bearer tok"},
	}}
	path, err := RenderConfig(specs, 42)
	require.NoError(t, err)

	fileInfo, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm(), "含 token 的配置不能对别人可读")
	dirInfo, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
}
