package app_svc_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/app_svc"
)

// Given 本机运行着一个应用，When 查它此刻的进程，Then 拿到端口与凭据；给前端的视图、日志与设备情况
// 里都没有凭据。停掉后查不到。
func TestRunningApp_IsOnlyReachableInsideTheProcess(t *testing.T) {
	ctx := context.Background()
	svc := newTestAppService(t, app_svc.Deps{})
	view, err := svc.RegisterDirectoryApp(ctx, app_svc.AppRegisterDirectoryInput{
		Path: writeHelperProgramAppDir(t, "vnc", "VNC", "serve", false, ""),
	})
	require.NoError(t, err)

	running, ok := svc.RunningApp("vnc")
	require.True(t, ok)
	require.NotEmpty(t, running.Key.Reveal())
	require.True(t, running.Shareable(), "端口转发按它判断访客能不能进")
	svc.SetAppForwarder(&fakeForwarder{})
	opened, err := svc.OpenApp(ctx, "vnc", "", app_svc.OpenModeEmbed)
	require.NoError(t, err)
	log, err := svc.GetAppLog(ctx, "vnc", "")
	require.NoError(t, err)
	list, err := svc.ListApps(ctx)
	require.NoError(t, err)
	for _, out := range []any{view, opened, log, list, svc.DeviceFactsApps(ctx), running} {
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), running.Key.Reveal())
	}

	_, err = svc.ControlApp(ctx, "vnc", "", "stop")
	require.NoError(t, err)
	_, ok = svc.RunningApp("vnc")
	assert.False(t, ok)
	_, ok = svc.RunningApp("missing")
	assert.False(t, ok)
}

// Wails 绑定层的公开方法会原样生成给前端：那里不许碰 RunningApp。
func TestRunningApp_IsNotUsedByTheWailsBindings(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", "app", "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, file := range files {
		raw, err := os.ReadFile(file) //nolint:gosec // 守卫读取仓库内固定相对路径。
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "RunningApp", file)
	}
}
