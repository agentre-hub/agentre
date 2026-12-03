package device_pref_svc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/paired_agentred_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/repository/remote_device_repo/mock_remote_device_repo"
	"github.com/agentre-hub/agentre/internal/service/device_pref_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/remote_device_svc/mock_remote_device_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
)

// accountServer 是账号设备清单的来源，每次列设备都现读一次。
type accountServer struct {
	server_svc.ServerSvc
	devices []server_svc.Device
	err     error
}

func (s *accountServer) ListDevices(context.Context) ([]server_svc.Device, error) {
	return s.devices, s.err
}

// productionSource 接上生产的设备来源：真实的 remote_device_svc（配对表是 mock 仓储）+ 假的
// 账号服务。配对表里一行收编来的纯中转行 boxA 与一行手动 LAN 配对 boxB。
func productionSource(t *testing.T, server *accountServer) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mock_remote_device_repo.NewMockPairedAgentredRepo(ctrl)
	now := time.Now().UnixMilli()
	repo.EXPECT().List(gomock.Any()).Return([]*paired_agentred_entity.PairedAgentred{
		{ID: 7, Name: "机房", DaemonFingerprint: boxA, LastSeenAt: now},
		{ID: 8, Name: "实验室", URL: "ws://lan/rpc", DaemonFingerprint: boxB, LastSeenAt: now},
	}, nil).AnyTimes()
	kc := keychain.NewMemory()
	_ = kc.Set("agentre-device-fingerprint", string(self))
	rds := remote_device_svc.New(repo, mock_remote_device_svc.NewMockDaemonDialPort(ctrl), kc, nil)

	prevRDS, prevServer := remote_device_svc.Default(), server_svc.Server()
	remote_device_svc.SetDefault(rds)
	server_svc.SetDefault(server)
	t.Cleanup(func() {
		remote_device_svc.SetDefault(prevRDS)
		server_svc.SetDefault(prevServer)
	})

	h := setupDevices(t, fakeDevices{})
	h.svc = device_pref_svc.New(device_pref_svc.WithTxRunner(directTx{})) // 生产的设备来源
	h.prefs.EXPECT().List(h.ctx).Return(nil, nil).AnyTimes()
	h.settings.EXPECT().Get(h.ctx, app_setting_entity.KeyDeviceLocalFirst).Return(nil, nil).AnyTimes()
	return h
}

var selfInAccount = server_svc.Device{Fingerprint: self, Name: "my-mac", Kind: "desktop", IsThisDevice: true}

// 参与派发的设备与新会话派发方案是同一组：只靠账号存在的配对行（收编来的纯中转行、账号直连行）
// 离开账号之后不再列出，成员的设备约束也就不会把它当候选。判据在 remote_device_svc。
func TestListDevices_GivenAnAdoptedDeviceThatLeftTheAccount(t *testing.T) {
	convey.Convey("Given 这次读到的账号清单里已经没有收编来的那台 When 列设备 Then 不列它，手动 LAN 配对照旧", t, func() {
		h := productionSource(t, &accountServer{devices: []server_svc.Device{selfInAccount}})

		res, err := h.svc.ListDevices(h.ctx)

		require.NoError(t, err)
		assert.NotContains(t, fingerprints(res.Items), boxA)
		assert.Contains(t, fingerprints(res.Items), boxB)
	})

	convey.Convey("Given 账号清单里还有它 When 列设备 Then 照旧列出", t, func() {
		h := productionSource(t, &accountServer{devices: []server_svc.Device{
			selfInAccount, {Fingerprint: boxA, Name: "机房", Kind: "agentred"},
		}})

		res, err := h.svc.ListDevices(h.ctx)

		require.NoError(t, err)
		assert.Contains(t, fingerprints(res.Items), boxA)
	})

	convey.Convey("Given 账号清单读失败（还没成功读过） When 列设备 Then 什么都不藏", t, func() {
		h := productionSource(t, &accountServer{err: errors.New("server offline")})

		res, err := h.svc.ListDevices(h.ctx)

		require.NoError(t, err)
		assert.Contains(t, fingerprints(res.Items), boxA)
		assert.Contains(t, fingerprints(res.Items), boxB)
	})
}
