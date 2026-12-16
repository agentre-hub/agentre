package desktop

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/service/automation_svc"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/internal/service/sync_svc"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件锁住自动化端口读「这台机器是谁、账号里有哪些桌面端」以及定义变化进同步层的那两条映射。

// installIdentitySeams 换掉设备身份的两个外部接缝，用例结束还原。
func installIdentitySeams(t *testing.T,
	state func(context.Context) (*server_state_entity.ServerState, error),
	devices func(context.Context) ([]server_svc.Device, error),
) {
	t.Helper()
	prevState, prevDevices := serverStateOf, accountDevicesOf
	t.Cleanup(func() { serverStateOf, accountDevicesOf = prevState, prevDevices })
	if state != nil {
		serverStateOf = state
	}
	if devices != nil {
		accountDevicesOf = devices
	}
}

// Given 本机登录着账号 When 取身份 Then 指纹与登录态都来自 server_state，账号设备只留桌面端。
func TestDeviceIdentity_ReadsThisDesktopAndTheAccountDesktops(t *testing.T) {
	installIdentitySeams(t,
		func(context.Context) (*server_state_entity.ServerState, error) {
			return &server_state_entity.ServerState{DeviceFingerprint: "sha256:self", DeviceID: 7, ServerUserID: 3, KeychainAccount: "acct"}, nil
		},
		func(context.Context) ([]server_svc.Device, error) {
			return []server_svc.Device{
				{Kind: "desktop", Fingerprint: "sha256:self", Name: "本机 Mac", Online: true, IsThisDevice: true},
				{Kind: "desktop", Fingerprint: "sha256:box", Name: "build-box"},
				{Kind: "agentred", Fingerprint: "sha256:daemon", Name: "runner", Online: true},
				{Kind: "desktop", Name: "no fingerprint"},
			}, nil
		})

	identity := DeviceIdentity{}
	fp, err := identity.SelfFingerprint(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "sha256:self", string(fp))
	loggedIn, err := identity.LoggedIn(t.Context())
	require.NoError(t, err)
	assert.True(t, loggedIn)

	devices, err := identity.DesktopDevices(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []automation_svc.AccountDevice{
		{Fingerprint: "sha256:self", Name: "本机 Mac", Online: true},
		{Fingerprint: "sha256:box", Name: "build-box"},
	}, devices, "agentred 不能做执行设备，没有指纹的行也不列")
}

// Given 本机没登录过账号 When 取身份 Then 指纹为空、未登录、没有别的设备（不报错）。
func TestDeviceIdentity_NotLoggedIn(t *testing.T) {
	installIdentitySeams(t,
		func(context.Context) (*server_state_entity.ServerState, error) { return nil, nil },
		func(context.Context) ([]server_svc.Device, error) {
			t.Fatal("未登录时不该去问账号设备清单")
			return nil, nil
		})

	identity := DeviceIdentity{}
	fp, err := identity.SelfFingerprint(t.Context())
	require.NoError(t, err)
	assert.Empty(t, fp)
	loggedIn, err := identity.LoggedIn(t.Context())
	require.NoError(t, err)
	assert.False(t, loggedIn)
}

// Given 服务端够不着（离线、退避重试中）When 取账号设备清单 Then 把错误交回去而不是空清单：
// 空清单会被读成「账号里没有别的桌面端」，界面就分不清「没读到」与「已移除」。
func TestDeviceIdentity_OfflineReportsTheListAsUnknown(t *testing.T) {
	installIdentitySeams(t, nil,
		func(context.Context) ([]server_svc.Device, error) {
			return nil, server_svc.ErrServerUnreachable
		})

	devices, err := DeviceIdentity{}.DesktopDevices(t.Context())
	require.ErrorIs(t, err, server_svc.ErrServerUnreachable)
	assert.Empty(t, devices)
}

// recordingSync 只记下交给同步层的改动。
type recordingSync struct {
	sync_svc.SyncSvc
	changes []sync_svc.LocalChange
}

func (r *recordingSync) NotifyLocalChange(_ context.Context, ch sync_svc.LocalChange) {
	r.changes = append(r.changes, ch)
}

// Given 一次定义写入成功 When 通知同步层 Then 按同步标识读出这一行的本地主键与同步元数据，
// 以 automation 种类交给同步层；删除也照样能读到（那一行只是软删）。
func TestChangeNotifier_HandsTheAutomationChangeToTheSyncLayer(t *testing.T) {
	prevRepo, prevSync := automationBySyncID, sync_svc.Default()
	rec := &recordingSync{}
	sync_svc.SetDefault(rec)
	t.Cleanup(func() {
		automationBySyncID = prevRepo
		sync_svc.SetDefault(prevSync)
	})
	automationBySyncID = func(_ context.Context, syncID string) (*automation_entity.Automation, error) {
		require.Equal(t, "01H", syncID)
		return &automation_entity.Automation{
			ID: 12, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "01H", SyncAccountID: 4, SyncVersion: 9},
		}, nil
	}

	ctx := t.Context()
	notifier := ChangeNotifier{}
	notifier.Created(ctx, "01H")
	notifier.Updated(ctx, "01H")
	notifier.Deleted(ctx, "01H")

	require.Len(t, rec.changes, 3)
	for i, op := range []string{sync_svc.OpCreate, sync_svc.OpUpdate, sync_svc.OpDelete} {
		assert.Equal(t, syncwire.KindAutomation, rec.changes[i].Kind)
		assert.Equal(t, int64(12), rec.changes[i].LocalID)
		assert.Equal(t, op, rec.changes[i].Op)
		assert.Equal(t, "01H", rec.changes[i].Meta.SyncID)
		assert.Equal(t, int64(4), rec.changes[i].Meta.SyncAccountID)
	}
}

// Given 同步标识对不上任何一行（本地已彻底删掉）When 通知 Then 什么都不发：凭空推一条墓碑只会
// 占掉那个标识。
func TestChangeNotifier_IgnoresAnUnknownSyncID(t *testing.T) {
	prevRepo, prevSync := automationBySyncID, sync_svc.Default()
	rec := &recordingSync{}
	sync_svc.SetDefault(rec)
	t.Cleanup(func() {
		automationBySyncID = prevRepo
		sync_svc.SetDefault(prevSync)
	})
	automationBySyncID = func(context.Context, string) (*automation_entity.Automation, error) {
		return nil, errors.New("gone")
	}

	ChangeNotifier{}.Deleted(t.Context(), "01H")
	assert.Empty(t, rec.changes)
}
