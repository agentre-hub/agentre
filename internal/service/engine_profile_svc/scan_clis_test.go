package engine_profile_svc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/device_pref_entity"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// 规格 2026-12-18「扫描 CLI」的桌面端一侧：本机带绝对路径并遵守用户固定的路径，
// 远程设备只说找到了哪些；一台设备问不到不拖累其余。

// scanRemote 记下拨过哪几台；find 决定一台设备上某个类型找没找到。多台并发问，所以加锁。
type scanRemote struct {
	mu     sync.Mutex
	dialed map[int64]bool
	find   func(deviceID int64, backendType string) (bool, error)
}

func (r *scanRemote) ResolveCLIPath(_ context.Context, deviceID int64, backendType string) (*ResolveCLIPathResponse, error) {
	r.mu.Lock()
	if r.dialed == nil {
		r.dialed = map[int64]bool{}
	}
	r.dialed[deviceID] = true
	r.mu.Unlock()
	found, err := r.find(deviceID, backendType)
	if err != nil {
		return nil, err
	}
	return &ResolveCLIPathResponse{Path: "/remote/bin/" + backendType, Found: found}, nil
}

func (r *scanRemote) Probe(context.Context, int64, handlers.CLIProbeParams) (*handlers.CLIProbeResult, error) {
	return nil, errors.New("scanning must not run a probe")
}

func onlyCodex(_ int64, backendType string) (bool, error) { return backendType == "codex", nil }

// pinLocalCLI 给本机固定一条 claude 路径，其余类型没有固定。
func pinLocalCLI(t *testing.T, path string, err error) {
	t.Helper()
	paths := mock_device_pref_repo.NewMockCLIPathRepo(gomock.NewController(t))
	paths.EXPECT().Find(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, runtime string, _ devicefp.Carrier) (*device_pref_entity.CLIPathOverride, error) {
			if err != nil {
				return nil, err
			}
			if runtime == "claudecode" {
				return &device_pref_entity.CLIPathOverride{CLIPath: path}, nil
			}
			return nil, nil
		}).AnyTimes()
	previous := device_pref_repo.CLIPath()
	device_pref_repo.RegisterCLIPath(paths)
	t.Cleanup(func() { device_pref_repo.RegisterCLIPath(previous) })
}

func installDevices(t *testing.T, devices []*remote_device_svc.DeviceView, err error) {
	t.Helper()
	rd := mock_remote_device_svc.NewMockRemoteDeviceSvc(gomock.NewController(t))
	rd.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:self"), nil).AnyTimes()
	rd.EXPECT().List(gomock.Any()).Return(devices, err).AnyTimes()
	previous := remote_device_svc.Default()
	remote_device_svc.SetDefault(rd)
	t.Cleanup(func() { remote_device_svc.SetDefault(previous) })
}

func executable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o700))
	return path
}

func TestScanCLIs_GivenAPinnedPath_WhenScanningThisMachine_ThenThatPathIsReported(t *testing.T) {
	pinned := executable(t)
	pinLocalCLI(t, pinned, nil)
	installDevices(t, []*remote_device_svc.DeviceView{{ID: 1, Name: "box", Online: true}}, nil)
	remote := &scanRemote{find: onlyCodex}

	resp, err := (&engineDeviceSvc{remoteCLI: remote}).ScanCLIs(context.Background(), &ScanCLIsRequest{LocalOnly: true})

	require.NoError(t, err)
	require.Len(t, resp.Devices, 1, "只扫本机")
	local := resp.Devices[0]
	assert.True(t, local.IsLocal)
	assert.Equal(t, CLIScanScanned, local.Status)
	assert.Contains(t, local.CLIs, &CLIScanItem{Type: "claudecode", Path: pinned})
	assert.Empty(t, remote.dialed)
}

func TestScanCLIs_GivenAPinnedPathThatNoLongerExists_WhenScanning_ThenTheRuntimeIsNotFound(t *testing.T) {
	pinLocalCLI(t, filepath.Join(t.TempDir(), "gone"), nil)
	installDevices(t, nil, nil)

	resp, err := (&engineDeviceSvc{}).ScanCLIs(context.Background(), &ScanCLIsRequest{LocalOnly: true})

	require.NoError(t, err)
	for _, cli := range resp.Devices[0].CLIs {
		assert.NotEqual(t, "claudecode", cli.Type)
	}
}

func TestScanCLIs_GivenOnlineOfflineAndBrokenDevices_WhenScanningAll_ThenEachReportsItsOwnState(t *testing.T) {
	pinLocalCLI(t, executable(t), nil)
	installDevices(t, []*remote_device_svc.DeviceView{
		{ID: 1, Name: "build", DaemonFingerprint: "sha256:build", Online: true},
		{ID: 2, Name: "laptop", DaemonFingerprint: "sha256:laptop"},
		{ID: 3, Name: "broken", DaemonFingerprint: "sha256:broken", Online: true},
		{ID: 4, Name: "me again", DaemonFingerprint: "sha256:self", Online: true},
	}, nil)
	remote := &scanRemote{find: func(id int64, backendType string) (bool, error) {
		if id == 3 {
			return false, errors.New("rpc cli.resolvePath: timeout")
		}
		return onlyCodex(id, backendType)
	}}

	resp, err := (&engineDeviceSvc{remoteCLI: remote}).ScanCLIs(context.Background(), &ScanCLIsRequest{})

	require.NoError(t, err)
	require.Len(t, resp.Devices, 4, "本机 + 三台远程；配对清单里的本机自己不重复扫")
	assert.True(t, resp.Devices[0].IsLocal)
	assert.Equal(t, []*CLIScanDevice{
		{Name: "build", Status: CLIScanScanned, CLIs: []*CLIScanItem{{Type: "codex"}}},
		{Name: "laptop", Status: CLIScanOffline, CLIs: []*CLIScanItem{}},
		{Name: "broken", Status: CLIScanFailed, CLIs: []*CLIScanItem{}},
	}, resp.Devices[1:])
	assert.Equal(t, map[int64]bool{1: true, 3: true}, remote.dialed, "离线设备与本机自己不拨号")
}

func TestScanCLIs_GivenADeviceThatLeftTheAccount_WhenScanningAll_ThenItIsNotListed(t *testing.T) {
	pinLocalCLI(t, executable(t), nil)
	installDevices(t, []*remote_device_svc.DeviceView{
		{ID: 1, Name: "removed", DaemonFingerprint: "sha256:removed", LeftAccount: true},
		{ID: 2, Name: "build", DaemonFingerprint: "sha256:build", Online: true},
	}, nil)

	resp, err := (&engineDeviceSvc{remoteCLI: &scanRemote{find: onlyCodex}}).ScanCLIs(context.Background(), &ScanCLIsRequest{})

	require.NoError(t, err)
	require.Len(t, resp.Devices, 2, "已从账号移除的设备不该报成「离线，未扫描」")
	assert.Equal(t, "build", resp.Devices[1].Name)
}

func TestScanCLIs_GivenThisMachineCannotBeRead_WhenScanningAll_ThenRemoteResultsAreStillReturned(t *testing.T) {
	pinLocalCLI(t, "", errors.New("db is locked"))
	installDevices(t, []*remote_device_svc.DeviceView{{ID: 1, Name: "build", DaemonFingerprint: "sha256:build", Online: true}}, nil)
	remote := &scanRemote{find: onlyCodex}

	resp, err := (&engineDeviceSvc{remoteCLI: remote}).ScanCLIs(context.Background(), &ScanCLIsRequest{})

	require.NoError(t, err)
	require.Len(t, resp.Devices, 2)
	assert.Equal(t, CLIScanFailed, resp.Devices[0].Status)
	assert.Equal(t, CLIScanScanned, resp.Devices[1].Status)
}

func TestScanCLIs_GivenNoRequest_ThenItIsRejected(t *testing.T) {
	_, err := (&engineDeviceSvc{}).ScanCLIs(context.Background(), nil)
	assert.Error(t, err)
}
