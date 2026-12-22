package engine_profile_svc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// TestResolveCLIPath_LocalDispatch 覆盖本地分支（DeviceID 空）：
//   - claudecode / codex / 含空白 / builtin / 未知类型 / nil 请求；
//   - 真正的 PATH 扫描细节归 cliprober 包测试，这里只验 svc 层的派发。
func TestResolveCLIPath_LocalDispatch(t *testing.T) {
	convey.Convey("ResolveCLIPath 本地分支（DeviceID 空）", t, func() {
		svc := &engineDeviceSvc{}
		ctx := context.Background()

		convey.Convey("claudecode：err == nil（具体 Found/Path 取决于宿主机 PATH）", func() {
			resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode"})
			assert.NoError(t, err)
			assert.NotNil(t, resp)
		})

		convey.Convey("codex：err == nil", func() {
			resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "codex"})
			assert.NoError(t, err)
			assert.NotNil(t, resp)
		})

		convey.Convey("Type 含两侧空白：TrimSpace 后仍能识别", func() {
			resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "  claudecode  "})
			assert.NoError(t, err)
			assert.NotNil(t, resp)
		})

		convey.Convey("非 CLI 类型 builtin → EngineProfileInvalidType", func() {
			_, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "builtin"})
			assert.Error(t, err)
		})

		convey.Convey("未知类型 → EngineProfileInvalidType", func() {
			_, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "wat"})
			assert.Error(t, err)
		})

		convey.Convey("nil 请求 → InvalidParameter", func() {
			_, err := svc.ResolveCLIPath(ctx, nil)
			assert.Error(t, err)
		})
	})
}

// 用户在「设备」里给本机固定过 CLI 路径时，会话用的就是那条路径；类型选择器的「已安装 /
// 未安装」必须说同一件事，不能只看 PATH。
func TestResolveCLIPath_GivenPathPinnedOnThisDevice(t *testing.T) {
	setup := func(t *testing.T) (*engineDeviceSvc, *mock_device_pref_repo.MockCLIPathRepo) {
		withSelfDevice(t)
		paths := mock_device_pref_repo.NewMockCLIPathRepo(gomock.NewController(t))
		prev := device_pref_repo.CLIPath()
		device_pref_repo.RegisterCLIPath(paths)
		t.Cleanup(func() { device_pref_repo.RegisterCLIPath(prev) })
		return &engineDeviceSvc{}, paths
	}
	ctx := context.Background()
	self := devicefp.Carrier("sha256:self")

	convey.Convey("When 固定的文件可执行, Then 返回它", t, func() {
		svc, paths := setup(t)
		pinned := filepath.Join(t.TempDir(), "my-claude")
		require.NoError(t, os.WriteFile(pinned, []byte("#!/bin/sh\n"), 0o755))
		paths.EXPECT().Find(ctx, "claudecode", self).Return(&device_pref_entity.CLIPathOverride{CLIPath: pinned}, nil)

		resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode"})

		require.NoError(t, err)
		assert.Equal(t, &ResolveCLIPathResponse{Path: pinned, Found: true}, resp)
	})
	convey.Convey("When 固定的文件不存在, Then 报没找到：会话也起不来，不拿 PATH 里的顶替", t, func() {
		svc, paths := setup(t)
		paths.EXPECT().Find(ctx, "claudecode", self).
			Return(&device_pref_entity.CLIPathOverride{CLIPath: filepath.Join(t.TempDir(), "gone")}, nil)

		resp, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode"})

		require.NoError(t, err)
		assert.False(t, resp.Found)
	})
	convey.Convey("When 读固定路径失败, Then 报错，不谎报未安装", t, func() {
		svc, paths := setup(t)
		paths.EXPECT().Find(ctx, "claudecode", self).Return(nil, errors.New("db down"))

		_, err := svc.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode"})

		require.Error(t, err)
	})
}
