package engine_profile_svc

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo"
	"github.com/agentre-hub/agentre/internal/repository/device_pref_repo/mock_device_pref_repo"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

const remoteTestFingerprint = "sha256:remote-test-device"

// fakeRemoteCLI 是 remoteCLIPort 的测试替身：记录调用次数 / 入参，
// 按 setup 时塞的 resp/err 回应。
type fakeRemoteCLI struct {
	resolveCalls       int
	resolveDeviceID    int64
	resolveBackendType string
	resolveResp        *ResolveCLIPathResponse
	resolveErr         error

	probeCalls int
	probeResp  *handlers.CLIProbeResult
	probeErr   error

	// ScanCLIs 会并发拨多台设备，所以计数用原子量。
	scanCalls atomic.Int32
	scan      func(deviceID int64) ([]string, error)
}

func (f *fakeRemoteCLI) ScanCLIs(_ context.Context, deviceID int64) ([]string, error) {
	f.scanCalls.Add(1)
	return f.scan(deviceID)
}

func (f *fakeRemoteCLI) ResolveCLIPath(_ context.Context, deviceID int64, backendType string) (*ResolveCLIPathResponse, error) {
	f.resolveCalls++
	f.resolveDeviceID = deviceID
	f.resolveBackendType = backendType
	return f.resolveResp, f.resolveErr
}

func (f *fakeRemoteCLI) Probe(_ context.Context, _ int64, _ handlers.CLIProbeParams) (*handlers.CLIProbeResult, error) {
	f.probeCalls++
	return f.probeResp, f.probeErr
}

func newSvcWithRemote(t *testing.T, remote remoteCLIPort) *engineDeviceSvc {
	installRemoteDeviceFixture(t)
	return &engineDeviceSvc{remoteCLI: remote}
}

func installRemoteDeviceFixture(t *testing.T) {
	t.Helper()
	ctrl := gomock.NewController(t)
	rd := mock_remote_device_svc.NewMockRemoteDeviceSvc(ctrl)
	rd.EXPECT().DeviceFingerprint().Return(devicefp.Carrier("sha256:local-test-device"), nil).AnyTimes()
	rd.EXPECT().List(gomock.Any()).Return([]*remote_device_svc.DeviceView{{
		ID: 42, DaemonFingerprint: remoteTestFingerprint, Name: "remote-test-device", Online: true,
	}}, nil).AnyTimes()
	previous := remote_device_svc.Default()
	remote_device_svc.SetDefault(rd)
	t.Cleanup(func() { remote_device_svc.SetDefault(previous) })
}

func assertRemoteProbeSoftFail(
	t *testing.T,
	probeErr error,
	messageContains string,
) {
	t.Helper()
	fake := &fakeRemoteCLI{probeErr: probeErr}
	svc := setupSvcWithRemoteForTest(t, fake)
	resp, err := svc.Test(context.Background(), remoteTestDraft(remoteTestFingerprint))
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.False(t, resp.OK)
	assert.Contains(t, resp.Message, messageContains)
	assert.Equal(t, 1, fake.probeCalls)
}

func TestResolveCLIPath_RemoteDispatch(t *testing.T) {
	convey.Convey("ResolveCLIPath 远端分支（DeviceID 非空）", t, func() {
		ctx := context.Background()

		convey.Convey("DeviceID 空 → 不调远端", func() {
			fake := &fakeRemoteCLI{}
			s := newSvcWithRemote(t, fake)
			paths := mock_device_pref_repo.NewMockCLIPathRepo(gomock.NewController(t))
			paths.EXPECT().Find(gomock.Any(), "claudecode", gomock.Any()).Return(nil, nil).AnyTimes()
			prev := device_pref_repo.CLIPath()
			device_pref_repo.RegisterCLIPath(paths)
			t.Cleanup(func() { device_pref_repo.RegisterCLIPath(prev) })
			resp, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: ""})
			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, 0, fake.resolveCalls)
		})

		convey.Convey("DeviceID 非空 → 调远端，透传 path/found", func() {
			fake := &fakeRemoteCLI{resolveResp: &ResolveCLIPathResponse{Path: "/remote/bin/claude", Found: true}}
			s := newSvcWithRemote(t, fake)
			resp, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: remoteTestFingerprint})
			require.NoError(t, err)
			assert.Equal(t, 1, fake.resolveCalls)
			assert.Equal(t, int64(42), fake.resolveDeviceID)
			assert.Equal(t, "claudecode", fake.resolveBackendType)
			assert.Equal(t, "/remote/bin/claude", resp.Path)
			assert.True(t, resp.Found)
		})

		convey.Convey("DeviceID 非法 → InvalidParameter，且不调远端", func() {
			fake := &fakeRemoteCLI{}
			s := newSvcWithRemote(t, fake)
			_, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: "not-a-number"})
			require.Error(t, err)
			assert.Equal(t, 0, fake.resolveCalls)
		})

		convey.Convey("远端 device 不存在 → 映射到 RemoteDeviceNotFound", func() {
			fake := &fakeRemoteCLI{resolveErr: ErrRemoteDeviceNotFound}
			s := newSvcWithRemote(t, fake)
			_, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: remoteTestFingerprint})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.RemoteDeviceNotFound, httpErr.Code)
		})

		convey.Convey("远端拨号失败 → 映射到 RemoteDeviceDialFailed", func() {
			fake := &fakeRemoteCLI{resolveErr: ErrRemoteDialFailed}
			s := newSvcWithRemote(t, fake)
			_, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: remoteTestFingerprint})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.RemoteDeviceDialFailed, httpErr.Code)
		})

		convey.Convey("ctx 超时 → 映射到 RemoteDeviceTimeout", func() {
			fake := &fakeRemoteCLI{resolveErr: context.DeadlineExceeded}
			s := newSvcWithRemote(t, fake)
			_, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: remoteTestFingerprint})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.RemoteDeviceTimeout, httpErr.Code)
		})

		convey.Convey("其它远端错误 → 映射到 RemoteCLIDetectFailed，并带上原文", func() {
			fake := &fakeRemoteCLI{resolveErr: errors.New("rpc: io.EOF")}
			s := newSvcWithRemote(t, fake)
			_, err := s.ResolveCLIPath(ctx, &ResolveCLIPathRequest{Type: "claudecode", DeviceID: remoteTestFingerprint})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, code.RemoteCLIDetectFailed, httpErr.Code)
			assert.Contains(t, httpErr.Msg, "rpc: io.EOF")
			assert.NotContains(t, httpErr.Msg, "MISSING")
		})
	})
}

// setupSvcWithRemoteForTest 构造一个注入了 fake remoteCLI 的 engineDeviceSvc（配对表里有
// remoteTestFingerprint 那台设备），返回 svc 让用例可继续注入 gateway / prober 等。
func setupSvcWithRemoteForTest(t *testing.T, remote remoteCLIPort) *engineDeviceSvc {
	t.Helper()
	installRemoteDeviceFixture(t)
	return &engineDeviceSvc{
		remoteCLI: remote,
		probes:    map[string]context.CancelFunc{},
	}
}

// remoteTestDraft 返回一份能通过 entity.Check 的最小 claudecode 草稿，指定在 device 上试。
func remoteTestDraft(device string) *TestEngineProfileRequest {
	return &TestEngineProfileRequest{Type: string(engine_profile_entity.TypeClaudeCode), Name: "remote-cc", DeviceID: device}
}

func TestTest_RemotePath_CallsRemoteProbe(t *testing.T) {
	convey.Convey("远端 device → 调 daemon cli.probe，透传 pong", t, func() {
		fake := &fakeRemoteCLI{probeResp: &handlers.CLIProbeResult{Text: "pong"}}
		svc := setupSvcWithRemoteForTest(t, fake)
		resp, err := svc.Test(context.Background(), remoteTestDraft(remoteTestFingerprint))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.True(t, resp.OK)
		assert.Equal(t, "pong", resp.Message)
		assert.Equal(t, 1, fake.probeCalls)
		assert.Equal(t, 0, fake.resolveCalls, "Probe 路径不应触碰 ResolveCLIPath")
	})
}

func TestTest_LocalPath_DoesNotCallRemoteProbe(t *testing.T) {
	convey.Convey("本地 device（DeviceID 空）→ 不拨远端", t, func() {
		fake := &fakeRemoteCLI{}
		// 本地分支会拉起真的 CLI 子进程做版本探测（这台机器上冷启动要好几秒），而这条
		// 用例问的是「本机走本地探针、不拨远端」。按生产自己的接缝（s.prober，见
		// engineDevice.go 的「单测用 s.prober 注入 fake」）换上探针替身：探针恰好跑一次
		// （证明真的走完了本地分支，而不是提前报错返回），远端调用次数照数，也不再
		// 依赖这台机器装没装 claude。
		prober := NewmockProber(gomock.NewController(t))
		prober.EXPECT().Run(gomock.Any(), gomock.Any(), gomock.Any()).Return("pong", nil).Times(1)
		svc := &engineDeviceSvc{remoteCLI: fake, probes: map[string]context.CancelFunc{}, prober: prober}
		_, _ = svc.Test(context.Background(), &TestEngineProfileRequest{
			Type:           string(engine_profile_entity.TypeClaudeCode),
			Name:           "local-cc",
			LLMProviderKey: "",
		})
		assert.Equal(t, 0, fake.probeCalls)
	})
}

func TestTest_RemoteDeviceNotFound_ReturnsSoftFailWithI18n(t *testing.T) {
	convey.Convey("远端 device 不存在 → OK:false + RemoteDeviceNotFound 文案", t, func() {
		assertRemoteProbeSoftFail(t, ErrRemoteDeviceNotFound, "远端设备")
	})
}

func TestTest_RemoteDialFailed_ReturnsSoftFailWithI18n(t *testing.T) {
	convey.Convey("远端拨号失败 → OK:false + RemoteDeviceDialFailed 文案", t, func() {
		assertRemoteProbeSoftFail(t, ErrRemoteDialFailed, "agentred")
	})
}

func TestTest_RemoteTimeout_ReturnsSoftFailWithI18n(t *testing.T) {
	convey.Convey("远端响应超时 → OK:false + RemoteDeviceTimeout 文案", t, func() {
		fake := &fakeRemoteCLI{probeErr: context.DeadlineExceeded}
		svc := setupSvcWithRemoteForTest(t, fake)
		resp, err := svc.Test(context.Background(), remoteTestDraft(remoteTestFingerprint))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.False(t, resp.OK)
		assert.Contains(t, resp.Message, "超时")
	})
}

func TestTest_RemoteGenericError_WrappedInProbeFailedI18n(t *testing.T) {
	convey.Convey("远端 cli.probe 返回非 sentinel 错误 → RemoteCLIProbeFailed 包装原文", t, func() {
		fake := &fakeRemoteCLI{probeErr: errors.New("claude exited code 1")}
		svc := setupSvcWithRemoteForTest(t, fake)
		resp, err := svc.Test(context.Background(), remoteTestDraft(remoteTestFingerprint))
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.False(t, resp.OK)
		assert.Contains(t, resp.Message, "远端测试连接失败")
		assert.Contains(t, resp.Message, "claude exited code 1")
	})
}

func TestTest_RemoteInvalidDeviceID_ReturnsInvalidParameter(t *testing.T) {
	convey.Convey("DeviceID 非法字符串 → InvalidParameter，不拨远端", t, func() {
		fake := &fakeRemoteCLI{}
		svc := setupSvcWithRemoteForTest(t, fake)
		_, err := svc.Test(context.Background(), remoteTestDraft("not-a-number"))
		require.Error(t, err)
		assert.Equal(t, 0, fake.probeCalls)
	})
}

// Given 远端 agentred 报与 server 的同步版本不一致,When 测试连接,Then 软失败并写出两端版本,
// 不套「远端测试连接失败」的模板。
func TestTest_RemoteSyncVersionMismatch_ReturnsSoftFailWithBothVersions(t *testing.T) {
	assertRemoteProbeSoftFail(t, fmt.Errorf("rpc cli.probe: %w", rpcerror.SyncVersionMismatch("0.2.0", "0.1.0")),
		"agentred 与 server 版本不一致：server 使用 0.2.0，agentred 使用 0.1.0。两端需要使用同一版本。")
}
