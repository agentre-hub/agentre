package piagent

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	pkgpiagent "github.com/agentre-hub/agentre/pkg/piagent"
)

// TestRun_ForkFromMissingNativeSessionIsSessionNotFound 钉住分支首轮派生源会话已不在
// 时这一轮的交出物。
//
// 分支对话的第一轮要求从原对话的 Pi 原生会话里 clone 一份出来。原会话文件被删掉 /
// 清理之后,`pi --session <gone-id>` 起来就以 stderr "No session found matching
// '<id>'" + exit 1 收场(见 pkg/piagent.missingSessionIdentity)。这一轮必须收在
// agentruntime.ErrSessionNotFound 上:chat_svc 靠它把失败卡写成「原对话的 CLI 会话
// 已不存在,无法分叉」,而不是把一段英文 stderr 摆给用户。断在哪一头(pkg 的分类
// 或 runtime 的 mapSessionError)都会让这一轮退回普通失败。
func TestRun_ForkFromMissingNativeSessionIsSessionNotFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake Pi is not portable to windows")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "pi")
	require.NoError(t, os.WriteFile(binary, []byte(`#!/bin/sh
echo "No session found matching 'pi-native-gone'" >&2
exit 1
`), 0o755))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	r := NewWithPool(nil)
	defer r.CloseAllSessions(context.Background())

	events, result, err := r.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type:    string(engine_profile_entity.TypePiAgent),
				EnvJSON: "{}",
			},
			CLIPath: binary,
		},
		SessionID:         91,
		ProviderSessionID: "pi-native-gone",
		ForkSession:       true,
		Cwd:               dir,
		UserText:          "branch first turn",
	})

	require.Error(t, err)
	assert.Nil(t, events)
	assert.Nil(t, result)
	assert.ErrorIs(t, err, agentruntime.ErrSessionNotFound)
	assert.ErrorIs(t, err, pkgpiagent.ErrSessionNotFound, "runtime 是在 pkg 分类之上叠加哨兵,不能把它替掉")
	assert.Contains(t, err.Error(), "pi-native-gone", "原始会话标识要留在错误链里,便于排查")
}
