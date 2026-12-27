package sync_svc

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/model/entity/session_dispatch_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/session_dispatch_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件是派发记录那组用例的舞台：一个账号（linkAccount，知道哪些会话保存着），几台各有自己
// 派发表与队列的设备，跑真的 sessionDispatchAdapter。

// dispatches 是账号里存活的派发记录：「派发方→被派发方:状态」，没保存的一端是空的。
func (a *linkAccount) dispatches(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, row := range a.rows {
		if row.Kind != syncwire.KindSessionDispatch || row.DeletedAt != 0 {
			continue
		}
		var p syncwire.SessionDispatchPayload
		require.NoError(t, json.Unmarshal(row.Payload, &p))
		out = append(out, p.DispatcherConversationID+"→"+p.DispatchedConversationID+":"+p.Status)
	}
	slices.Sort(out)
	return out
}

// memDispatches 是内存里的派发表。
type memDispatches struct {
	session_dispatch_repo.SessionDispatchRepo
	rows []*session_dispatch_entity.SessionDispatch
}

func (m *memDispatches) bySyncID(syncID string) *session_dispatch_entity.SessionDispatch {
	for _, row := range m.rows {
		if syncID != "" && row.SyncID == syncID {
			return row
		}
	}
	return nil
}

func (m *memDispatches) SaveFromSync(_ context.Context, row *session_dispatch_entity.SessionDispatch) error {
	cp := *row
	if row.ID == 0 {
		cp.ID, cp.Remote, cp.RowStatus = int64(len(m.rows)+1), true, consts.ACTIVE
		m.rows = append(m.rows, &cp)
		return nil
	}
	*m.rows[row.ID-1] = cp
	return nil
}

func (m *memDispatches) DeleteBySyncID(_ context.Context, syncID string) error {
	if row := m.bySyncID(syncID); row != nil {
		row.RowStatus = consts.DELETE
	}
	return nil
}

func (m *memDispatches) ListPending(_ context.Context, accountID int64) ([]*session_dispatch_entity.SessionDispatch, error) {
	var out []*session_dispatch_entity.SessionDispatch
	for _, row := range m.rows {
		if !row.Remote && row.IsActive() && row.SyncDeletedAt == 0 && row.SyncID != "" &&
			(row.SyncAccountID != accountID || row.SyncPending || !row.DispatcherSaved || !row.DispatchedSaved) {
			out = append(out, row)
		}
	}
	return out, nil
}

func (m *memDispatches) Claim(_ context.Context, accountID int64, claims []session_dispatch_repo.UploadClaim) error {
	for _, c := range claims {
		row := m.rows[c.ID-1]
		if c.New {
			row.SyncAccountID, row.SyncVersion = accountID, 0
		}
		row.DispatcherSaved, row.DispatchedSaved, row.SyncPending = c.DispatcherSaved, c.DispatchedSaved, false
	}
	return nil
}

func (m *memDispatches) ReleaseUnversioned(_ context.Context, accountID int64) error {
	for _, row := range m.rows {
		if row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion == 0 {
			row.SyncAccountID = 0
		}
	}
	return nil
}

// dispatchState 让派发记录的同步元数据就住在那张表的行上；别的类型走 fakeSyncState。
type dispatchState struct {
	*fakeSyncState
	dispatches *memDispatches
}

func (s *dispatchState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	row := s.dispatches.bySyncID(syncID)
	if kind != syncwire.KindSessionDispatch || row == nil {
		return false, nil
	}
	*dest.(*session_dispatch_entity.SessionDispatch) = *row
	return true, nil
}

func (s *dispatchState) FindVersion(ctx context.Context, kind, syncID string) (int64, bool, bool, error) {
	if kind != syncwire.KindSessionDispatch {
		return s.fakeSyncState.FindVersion(ctx, kind, syncID)
	}
	row := s.dispatches.bySyncID(syncID)
	if row == nil {
		return 0, false, false, nil
	}
	return row.SyncVersion, row.SyncDeletedAt > 0, true, nil
}

func (s *dispatchState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if kind != syncwire.KindSessionDispatch {
		return s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta)
	}
	if row := s.dispatches.bySyncID(syncID); row != nil {
		row.SyncMeta = meta
	}
	return nil
}

func (s *dispatchState) ClaimForAccount(ctx context.Context, kind string, accountID int64, except ...string) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindSessionDispatch {
		return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
	}
	panic("dispatch records are only claimed once an end is saved")
}

func (s *dispatchState) ResetVersions(ctx context.Context, kind string) error {
	if kind != syncwire.KindSessionDispatch {
		return s.fakeSyncState.ResetVersions(ctx, kind)
	}
	for _, row := range s.dispatches.rows {
		if row.IsActive() && row.SyncDeletedAt == 0 {
			row.SyncVersion = 0
		}
	}
	return nil
}

func (s *dispatchState) ListUnsyncedTombstones(ctx context.Context, kind string, accountID int64) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindSessionDispatch {
		return s.fakeSyncState.ListUnsyncedTombstones(ctx, kind, accountID)
	}
	var out []syncstate_repo.ClaimedRow
	for _, row := range s.dispatches.rows {
		if !row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion != 0 && row.SyncDeletedAt == 0 {
			out = append(out, syncstate_repo.ClaimedRow{SyncID: row.SyncID, Version: row.SyncVersion})
		}
	}
	return out, nil
}

// dispatchDevice 是一台设备。仓储是包级单例，所以每个动作之前先换成这台的。
type dispatchDevice struct {
	*harness
	t          *testing.T
	ctx        context.Context
	dispatches *memDispatches
	settings   *fakeSettings
	name       string
}

func newDispatchDevice(t *testing.T, name string, account Transport) *dispatchDevice {
	t.Helper()
	d := &dispatchDevice{
		harness: newHarness(t, true), t: t, ctx: context.Background(), name: name,
		dispatches: &memDispatches{}, settings: newFakeSettings(),
	}
	d.svc = &service{
		adapters: map[string]adapter{
			d.adapter.kind():             d.adapter,
			syncwire.KindSessionDispatch: &sessionDispatchAdapter{},
		},
		now:        func() int64 { return d.nowMs },
		background: func(f func()) { f() },
		transport:  account,
		tx:         &countingTx{},
	}
	return d
}

func (d *dispatchDevice) use() {
	session_dispatch_repo.RegisterSessionDispatch(d.dispatches)
	syncstate_repo.RegisterSyncState(&dispatchState{fakeSyncState: d.state, dispatches: d.dispatches})
	syncqueue_repo.RegisterOutboundQueue(d.outbound)
	syncqueue_repo.RegisterInboundQueue(d.inbound)
	syncqueue_repo.RegisterLostChange(d.lost)
	app_setting_repo.RegisterAppSetting(d.settings)
}

// poll 是一次周期同步。
func (d *dispatchDevice) poll() {
	d.t.Helper()
	d.use()
	require.NoError(d.t, d.svc.SyncOnce(d.ctx))
}

// store 只写本机这一行，不通知同步。
func (d *dispatchDevice) store(dispatcher, dispatched string) *session_dispatch_entity.SessionDispatch {
	row := &session_dispatch_entity.SessionDispatch{
		ID: int64(len(d.dispatches.rows) + 1), DispatcherConversationID: dispatcher, DispatchedConversationID: dispatched,
		Method: session_dispatch_entity.MethodAgrctlSend, Task: "secret task text", Isolated: true,
		Status: session_dispatch_entity.StatusQueued, ReplyMessageID: 41, Createtime: 1000,
		RowStatus: consts.ACTIVE, SyncPending: true,
	}
	row.SyncID = d.name + "-" + strconv.FormatInt(row.ID, 10)
	d.dispatches.rows = append(d.dispatches.rows, row)
	return row
}

// dispatch 是一次派发（与 chat_svc 同义）。
func (d *dispatchDevice) dispatch(dispatcher, dispatched string) *session_dispatch_entity.SessionDispatch {
	d.t.Helper()
	d.use()
	row := d.store(dispatcher, dispatched)
	d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindSessionDispatch, LocalID: row.ID, Op: OpCreate, Meta: row.SyncMeta})
	return row
}

// advance 推进状态，notify 为 false 是没有通知到同步（登出、启动时的收尾）。
func (d *dispatchDevice) advance(row *session_dispatch_entity.SessionDispatch, status string, finishtime int64, notify bool) {
	d.t.Helper()
	d.use()
	row.Status, row.Finishtime, row.SyncPending = status, finishtime, true
	if notify {
		d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindSessionDispatch, LocalID: row.ID, Op: OpUpdate, Meta: row.SyncMeta})
	}
}

// list 是本机存活的记录，写法同 linkAccount.dispatches。
func (d *dispatchDevice) list() []string {
	out := []string{}
	for _, row := range d.dispatches.rows {
		if row.IsActive() {
			out = append(out, row.DispatcherConversationID+"→"+row.DispatchedConversationID+":"+row.Status)
		}
	}
	slices.Sort(out)
	return out
}
