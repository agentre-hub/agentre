package piagent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
)

// Given 一条会话的 RPC 进程已经渲染过 MCP 桥配置, When 启动参数变了、池里换上新进程之后
// 旧进程才在后台收尾, Then 新进程那份配置还在,内容也还是新的。
//
// 按会话固定路径(<sessionID>.json)时,新进程写的正是旧进程要删的那一份:Pi 只在启动时
// 读一次配置,于是新进程起来时组织、子代理与 hook 工具全丢。
func TestAcquireSession_GivenTheProcessIsReplaced_ThenTheRetiredProcessKeepsItsOwnMCPConfig(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("AGENTRE_DATA_DIR", dataDir)
	r := NewWithPool(agentruntime.NewCLISessionPool(8))
	cwd := t.TempDir()

	req := agentruntime.RunRequest{
		Backend:   piBackend(""),
		SessionID: 93,
		Cwd:       cwd,
		MCPServers: []agentruntime.MCPServerSpec{{
			Name: "org", URL: "http://127.0.0.1:1/mcp/org/",
		}},
	}
	old, key, err := r.acquireSession(req, map[string]string{}, cwd)
	require.NoError(t, err)
	require.NotEmpty(t, key)
	r.pool.MarkIdle(key)

	// 换思考档位:启动身份变了,池里那一条当场被驱逐,另开一个进程。
	replaced := req
	backend := *req.Backend
	backend.ReasoningEffort = "high"
	replaced.Backend = &backend
	replaced.MCPServers = []agentruntime.MCPServerSpec{{
		Name: "org", URL: "http://127.0.0.1:1/mcp/org-new/",
	}}
	current, _, err := r.acquireSession(replaced, map[string]string{}, cwd)
	require.NoError(t, err)
	require.NotSame(t, old, current)

	// 旧进程的收尾(池在后台跑的那一次)到这里一定结束了。
	require.NoError(t, old.Close(context.Background()))

	paths, err := filepath.Glob(filepath.Join(dataDir, "piagent", "ext", "cfg", "93*.json"))
	require.NoError(t, err)
	require.Len(t, paths, 1, "新进程的 MCP 配置被它顶掉的进程收尾时删掉了")
	raw, err := os.ReadFile(paths[0])
	require.NoError(t, err)
	assert.Contains(t, string(raw), "mcp/org-new/", "留下的配置不是新进程写的那份")

	require.NoError(t, current.Close(context.Background()))
	_, err = os.Stat(paths[0])
	assert.ErrorIs(t, err, os.ErrNotExist, "进程关掉之后,它那份含 token 的配置还留着")
}
