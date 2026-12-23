package sync_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/internal/model/entity/model_price_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/model_price_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 本文件是自定义单价那组用例的舞台：一个账号，几台各有自己单价表、队列与设置的设备，跑真的
// modelPriceAdapter。断言落在「每台设备与账号里最后是哪个价」上。

// priceAccount 在 accountServer 之上补 server 对自然键的规则：同一个键只留后推上来的那行，
// 另一行落墓碑，墓碑的版本号在胜者之前。
type priceAccount struct {
	*accountServer
}

func (a *priceAccount) SyncPush(ctx context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	if a.results != nil {
		return a.accountServer.SyncPush(ctx, items)
	}
	var out []syncwire.PushResult
	for _, it := range items {
		results, err := a.accountServer.SyncPush(ctx, []syncwire.PushItem{it})
		if err != nil {
			return nil, err
		}
		res := results[0]
		if it.Kind == syncwire.KindModelPrice && it.DeletedAt == 0 && res.Status != syncwire.PushStatusRejected {
			row := a.rows[it.Kind+":"+it.SyncID]
			row.ScopeSyncID = it.ScopeSyncID
			for _, dup := range a.rows {
				if dup.Kind == it.Kind && dup.SyncID != it.SyncID && dup.DeletedAt == 0 && dup.ScopeSyncID == it.ScopeSyncID {
					res.MergedSyncID, res.MergedVersion = dup.SyncID, dup.Version
					dup.Version, dup.DeletedAt = row.Version, 1700
					a.head++
					row.Version, res.Version = a.head, a.head
				}
			}
		}
		out = append(out, res)
	}
	return out, nil
}

// putPrice 是账号里已经有的一条（控制台或另一台设备写的）。
func (a *priceAccount) putPrice(syncID, provider, name string, input float64) {
	a.put(syncwire.KindModelPrice, syncID, priceJSON(provider, name, input))
	a.rows[syncwire.KindModelPrice+":"+syncID].ScopeSyncID = syncwire.ModelPriceKey(provider, usagekit.Normalize(name))
}

// prices 是账号里存活的单价：「供应商|名字=输入价」。
func (a *priceAccount) prices(t *testing.T) []string {
	t.Helper()
	out := []string{}
	for _, row := range a.rows {
		if row.Kind != syncwire.KindModelPrice || row.DeletedAt != 0 {
			continue
		}
		var p syncwire.ModelPricePayload
		require.NoError(t, json.Unmarshal(row.Payload, &p))
		out = append(out, fmt.Sprintf("%s|%s=%v", p.ProviderKey, p.Name, p.Input))
	}
	slices.Sort(out)
	return out
}

func priceJSON(provider, name string, input float64) string {
	body, _ := json.Marshal(syncwire.ModelPricePayload{ProviderKey: provider, Name: name, Input: input, Output: input * 2})
	return string(body)
}

// memPrices 是内存里的单价表，带着与真表相同的两条唯一约束。
type memPrices struct {
	model_price_repo.ModelPriceRepo
	rows []*model_price_entity.ModelPrice
}

func (m *memPrices) FindByKey(_ context.Context, providerKey, nameKey string) (*model_price_entity.ModelPrice, error) {
	for _, row := range m.rows {
		if row.IsActive() && row.ProviderKey == providerKey && row.NameKey == nameKey {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memPrices) Create(ctx context.Context, p *model_price_entity.ModelPrice) error {
	p.EnsureSyncID()
	if held, _ := m.FindByKey(ctx, p.ProviderKey, p.NameKey); held != nil || m.bySyncID(p.SyncID) != nil {
		return fmt.Errorf("UNIQUE constraint failed: %s", p.NameKey)
	}
	p.ID = int64(len(m.rows) + 1)
	cp := *p
	m.rows = append(m.rows, &cp)
	return nil
}

func (m *memPrices) Update(_ context.Context, p *model_price_entity.ModelPrice) error {
	row := m.rows[p.ID-1]
	if !row.IsActive() {
		return gorm.ErrRecordNotFound
	}
	meta, key, provider := row.SyncMeta, row.NameKey, row.ProviderKey
	*row = *p
	row.SyncMeta, row.NameKey, row.ProviderKey = meta, key, provider
	return nil
}

func (m *memPrices) SetSyncID(_ context.Context, id int64, syncID string) error {
	m.rows[id-1].SyncID = syncID
	return nil
}

func (m *memPrices) Delete(_ context.Context, id int64) error {
	m.rows[id-1].Status = consts.DELETE
	return nil
}

func (m *memPrices) bySyncID(syncID string) *model_price_entity.ModelPrice {
	for _, row := range m.rows {
		if row.SyncID == syncID {
			return row
		}
	}
	return nil
}

// priceState 让单价的同步元数据就住在那张表的行上；别的类型走 fakeSyncState。
type priceState struct {
	*fakeSyncState
	prices *memPrices
}

func (s *priceState) FindRow(_ context.Context, kind, syncID string, dest any) (bool, error) {
	row := s.prices.bySyncID(syncID)
	if kind != syncwire.KindModelPrice || row == nil {
		return false, nil
	}
	*dest.(*model_price_entity.ModelPrice) = *row
	return true, nil
}

func (s *priceState) FindLocalID(ctx context.Context, kind, syncID string) (int64, error) {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.FindLocalID(ctx, kind, syncID)
	}
	if row := s.prices.bySyncID(syncID); row != nil {
		return row.ID, nil
	}
	return 0, nil
}

func (s *priceState) FindVersion(ctx context.Context, kind, syncID string) (int64, bool, bool, error) {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.FindVersion(ctx, kind, syncID)
	}
	row := s.prices.bySyncID(syncID)
	if row == nil {
		return 0, false, false, nil
	}
	return row.SyncVersion, row.SyncDeletedAt > 0, true, nil
}

func (s *priceState) SaveMeta(ctx context.Context, kind, syncID string, meta syncmeta_entity.SyncMeta) error {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.SaveMeta(ctx, kind, syncID, meta)
	}
	if row := s.prices.bySyncID(syncID); row != nil {
		row.SyncMeta = meta
	}
	return nil
}

func (s *priceState) ClaimForAccount(ctx context.Context, kind string, accountID int64, except ...string) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.ClaimForAccount(ctx, kind, accountID, except...)
	}
	var out []syncstate_repo.ClaimedRow
	for _, row := range s.prices.rows {
		if row.IsActive() && row.SyncAccountID != accountID {
			row.SyncAccountID, row.SyncVersion = accountID, 0
			out = append(out, syncstate_repo.ClaimedRow{SyncID: row.SyncID})
		}
	}
	return out, nil
}

func (s *priceState) ResetVersions(ctx context.Context, kind string) error {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.ResetVersions(ctx, kind)
	}
	for _, row := range s.prices.rows {
		if row.IsActive() {
			row.SyncVersion = 0
		}
	}
	return nil
}

func (s *priceState) ListUnversioned(ctx context.Context, kind string, accountID int64) ([]string, error) {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.ListUnversioned(ctx, kind, accountID)
	}
	var out []string
	for _, row := range s.prices.rows {
		if row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion == 0 {
			out = append(out, row.SyncID)
		}
	}
	return out, nil
}

func (s *priceState) ListUnsyncedTombstones(ctx context.Context, kind string, accountID int64) ([]syncstate_repo.ClaimedRow, error) {
	if kind != syncwire.KindModelPrice {
		return s.fakeSyncState.ListUnsyncedTombstones(ctx, kind, accountID)
	}
	var out []syncstate_repo.ClaimedRow
	for _, row := range s.prices.rows {
		if !row.IsActive() && row.SyncAccountID == accountID && row.SyncVersion != 0 && row.SyncDeletedAt == 0 {
			out = append(out, syncstate_repo.ClaimedRow{SyncID: row.SyncID, Version: row.SyncVersion})
		}
	}
	return out, nil
}

// priceDevice 是一台设备。仓储是包级单例，所以每个动作之前先换成这台的。
type priceDevice struct {
	*harness
	t        *testing.T
	ctx      context.Context
	account  *priceAccount
	prices   *memPrices
	settings *fakeSettings
	emitted  [][]string
}

func newPriceAccount() *priceAccount { return &priceAccount{accountServer: newAccountServer()} }

// newPriceDevice 造一台还没跑过同步的设备；登录状态由 login 切换。
func newPriceDevice(t *testing.T, account *priceAccount) *priceDevice {
	t.Helper()
	d := &priceDevice{
		harness: newHarness(t, false), t: t, ctx: context.Background(), account: account,
		prices: &memPrices{}, settings: newFakeSettings(),
	}
	d.svc = &service{
		adapters: map[string]adapter{
			d.adapter.kind():        d.adapter,
			syncwire.KindModelPrice: &modelPriceAdapter{},
		},
		now:        func() int64 { return d.nowMs },
		background: func(f func()) { f() },
		transport:  account,
	}
	d.svc.SetEmitter(func(kinds []string) { d.emitted = append(d.emitted, kinds) })
	return d
}

func (d *priceDevice) use() {
	model_price_repo.RegisterModelPrice(d.prices)
	syncstate_repo.RegisterSyncState(&priceState{fakeSyncState: d.state, prices: d.prices})
	syncqueue_repo.RegisterOutboundQueue(d.outbound)
	syncqueue_repo.RegisterInboundQueue(d.inbound)
	syncqueue_repo.RegisterLostChange(d.lost)
	app_setting_repo.RegisterAppSetting(d.settings)
}

func (d *priceDevice) login() *priceDevice {
	d.row.ServerURL, d.row.ServerUserID, d.row.DeviceID, d.row.KeychainAccount = serverA, 7, 3, "k"
	return d
}

func (d *priceDevice) poll() {
	d.t.Helper()
	d.use()
	require.NoError(d.t, d.svc.SyncOnce(d.ctx))
}

// set 是一次本机保存（与 model_price_svc.Set 同义）。
func (d *priceDevice) set(provider, name string, input float64) {
	d.t.Helper()
	d.use()
	output := input * 2
	row, err := model_price_entity.New(provider, name, usagekit.PriceDraft{Input: &input, Output: &output})
	require.NoError(d.t, err)
	held, _ := d.prices.FindByKey(d.ctx, row.ProviderKey, row.NameKey)
	if held == nil {
		require.NoError(d.t, d.prices.Create(d.ctx, row))
		d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindModelPrice, Op: OpCreate, Meta: row.SyncMeta})
		return
	}
	row.ID = held.ID
	require.NoError(d.t, d.prices.Update(d.ctx, row))
	d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindModelPrice, Op: OpUpdate, Meta: held.SyncMeta})
}

// clear 是一次「恢复官方价」。
func (d *priceDevice) clear(provider, name string) {
	d.t.Helper()
	d.use()
	held, _ := d.prices.FindByKey(d.ctx, provider, usagekit.Normalize(name))
	require.NotNil(d.t, held)
	require.NoError(d.t, d.prices.Delete(d.ctx, held.ID))
	d.svc.NotifyLocalChange(d.ctx, LocalChange{Kind: syncwire.KindModelPrice, Op: OpDelete, Meta: held.SyncMeta})
}

// list 是本机现在的单价，写法同 priceAccount.prices。
func (d *priceDevice) list() []string {
	out := []string{}
	for _, row := range d.prices.rows {
		if row.IsActive() {
			out = append(out, fmt.Sprintf("%s|%s=%v", row.ProviderKey, row.Name, row.InputRate.Float64()))
		}
	}
	slices.Sort(out)
	return out
}
