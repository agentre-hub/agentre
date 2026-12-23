package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/plugin_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	"github.com/agentre-hub/agentre/internal/repository/plugin_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// pluginRows 是插件表的内存替身；引擎的落地结果要在下一步还读得到。
type pluginRows struct {
	rows map[string]*plugin_entity.Plugin
}

func (r *pluginRows) Create(_ context.Context, p *plugin_entity.Plugin) error {
	p.ID = int64(len(r.rows) + 1)
	return r.Update(context.Background(), p)
}

func (r *pluginRows) Update(_ context.Context, p *plugin_entity.Plugin) error {
	cp := *p
	r.rows[p.SyncID] = &cp
	return nil
}

func (r *pluginRows) Find(context.Context, int64) (*plugin_entity.Plugin, error) { return nil, nil }

func (r *pluginRows) FindByKey(_ context.Context, key string) (*plugin_entity.Plugin, error) {
	for _, row := range r.rows {
		if row.Key == key {
			cp := *row
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *pluginRows) FindBySyncID(_ context.Context, id string) (*plugin_entity.Plugin, error) {
	return r.rows[id], nil
}

func (r *pluginRows) List(context.Context) ([]*plugin_entity.Plugin, error) { return nil, nil }
func (r *pluginRows) Delete(context.Context, int64) error                   { return nil }

// pluginSyncState 让 FindRow 读得到 pluginRows 里的那一行。
type pluginSyncState struct {
	*fakeSyncState
	plugins *pluginRows
}

func (s *pluginSyncState) FindRow(_ context.Context, _, syncID string, dest any) (bool, error) {
	row, ok := s.plugins.rows[syncID]
	if ok {
		*dest.(*plugin_entity.Plugin) = *row
	}
	return ok, nil
}

// countingTx 直接调用回调，并记下事务是不是开着。
type countingTx struct {
	runs int
	open bool
}

func (c *countingTx) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	c.runs++
	c.open = true
	defer func() { c.open = false }()
	return fn(ctx)
}

type pluginHarness struct {
	*harness
	plugins *pluginRows
	tx      *countingTx
}

func newPluginHarness(t *testing.T, loggedIn bool) *pluginHarness {
	t.Helper()
	h := newHarness(t, loggedIn)
	plugins := &pluginRows{rows: map[string]*plugin_entity.Plugin{}}
	plugin_repo.RegisterPlugin(plugins)
	syncstate_repo.RegisterSyncState(&pluginSyncState{fakeSyncState: h.state, plugins: plugins})
	tx := &countingTx{}
	h.svc.tx = tx
	h.svc.adapters[syncwire.KindPlugin] = &pluginAdapter{}
	return &pluginHarness{harness: h, plugins: plugins, tx: tx}
}

func uiPluginPayload(t *testing.T, version string, enabled bool) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(syncwire.PluginPayload{
		Key: "quill", Name: "Quill", Version: version, Enabled: enabled,
		Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: "https://example.com/quill", Commit: "commit-" + version},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
		Manifest: syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
			API: 1, Entry: syncwire.PluginUIFile{Path: "index.html", SHA256: "sha-" + version, Size: 3},
			Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "quill"}},
		}},
	})
	require.NoError(t, err)
	return raw
}

func quillRow(t *testing.T, version int64, payloadVersion string) ServerRow {
	return ServerRow{
		AccountID: 7, Kind: syncwire.KindPlugin, SyncID: "p-1", Version: version,
		Payload: uiPluginPayload(t, payloadVersion, true),
	}
}

func noFollowUp(context.Context, bool) error { return nil }

// ── 先问登录状态 ────────────────────────────────────────────────────────────

// 走 server 还是走本机由它决定：读不出登录状态必须报错，不能当成「没有登录」。
func TestCurrentAccount_TellsSignedOutApartFromUnreadableState(t *testing.T) {
	ctx := context.Background()
	id, err := newPluginHarness(t, true).svc.CurrentAccount(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), id)

	h := newPluginHarness(t, false)
	id, err = h.svc.CurrentAccount(ctx)
	require.NoError(t, err)
	assert.Zero(t, id)

	broken := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
	broken.EXPECT().Get(gomock.Any()).Return(nil, errors.New("database is locked"))
	server_state_repo.RegisterServerState(broken)
	_, err = h.svc.CurrentAccount(ctx)
	require.Error(t, err)
}

// ── 落 server 给出的一行 ────────────────────────────────────────────────────

// Given server 装好了一个本机没有的插件，When 落它给出的结果，
// Then 同步标识、版本与正文在一个事务里一起落下，锁在落库期间持有，本机不把它当新行上行。
func TestLandServerRow_GivenNewRow_LandsIDVersionAndPayloadTogether(t *testing.T) {
	h := newPluginHarness(t, true)
	var lock sync.Mutex
	var landed, inTx, locked bool

	err := h.svc.LandServerRow(context.Background(), quillRow(t, 9, "1.0.0"), &lock, func(_ context.Context, l bool) error {
		landed, inTx, locked = l, h.tx.open, !lock.TryLock()
		return nil
	})
	require.NoError(t, err)
	assert.True(t, landed)
	assert.True(t, inTx, "调用方的写入与这一行同进同退")
	assert.True(t, locked)
	require.True(t, lock.TryLock(), "落完就放开")

	row := h.plugins.rows["p-1"]
	require.NotNil(t, row)
	assert.Equal(t, "1.0.0", row.Version)
	assert.True(t, row.Enabled)
	meta := h.state.meta["plugin:p-1"]
	assert.Equal(t, int64(9), meta.SyncVersion)
	assert.Equal(t, int64(7), meta.SyncAccountID)
	assert.Empty(t, h.transport.pushed)
	assert.Empty(t, h.outbound.rows)
	assert.Equal(t, []int64{0}, h.transport.pulledAt, "随后拉一次，收下 server 同时改动的别的行")
}

// Given 同一时刻的一次同步已经带回了更新的版本，When 落较早的结果，Then 不把新版本盖回去。
func TestLandServerRow_GivenNewerVersionAlreadyHere_KeepsIt(t *testing.T) {
	h := newPluginHarness(t, true)
	require.NoError(t, h.svc.LandServerRow(context.Background(), quillRow(t, 12, "2.0.0"), &sync.Mutex{}, noFollowUp))

	landed := true
	require.NoError(t, h.svc.LandServerRow(context.Background(), quillRow(t, 9, "1.0.0"), &sync.Mutex{},
		func(_ context.Context, l bool) error { landed = l; return nil }))
	assert.False(t, landed)
	assert.Equal(t, "2.0.0", h.plugins.rows["p-1"].Version)
	assert.Equal(t, int64(12), h.state.meta["plugin:p-1"].SyncVersion)
}

// Given 请求发出去之后换了账号，When 落结果，Then 拒绝，什么都不写。
func TestLandServerRow_GivenAnotherAccountNow_Refuses(t *testing.T) {
	h := newPluginHarness(t, true)
	h.row.ServerUserID = 8

	err := h.svc.LandServerRow(context.Background(), quillRow(t, 9, "1.0.0"), &sync.Mutex{}, noFollowUp)
	require.ErrorIs(t, err, ErrAccountChanged)
	assert.Empty(t, h.plugins.rows)
}

// Given 等结果期间用户在本机卸载了它、删除还没上行，When 落结果，Then 不把它建回来。
func TestLandServerRow_GivenPendingLocalDelete_DoesNotBringItBack(t *testing.T) {
	h := newPluginHarness(t, true)
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, errors.New("offline")
	}
	require.NoError(t, h.outbound.Create(context.Background(), &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 7, EntityType: syncwire.KindPlugin, EntitySyncID: "p-1", Op: OpDelete, BaseVersion: 4,
	}))

	require.NoError(t, h.svc.LandServerRow(context.Background(), quillRow(t, 9, "2.0.0"), &sync.Mutex{}, noFollowUp))
	assert.Empty(t, h.plugins.rows)
}

// ── 在同步之间调用 server ───────────────────────────────────────────────────

// Given 本机有一条还没上行的改动，When 在同步之间调用 server，
// Then 次序是先上行、再调用、再拉取：否则晚到的上行会把调用的结果盖掉。
func TestSyncAround_FlushesBeforeTheCallAndPullsAfterIt(t *testing.T) {
	h := newPluginHarness(t, true)
	ctx := context.Background()
	h.adapter.rows["p-9"] = "Alpha"
	require.NoError(t, h.outbound.Create(ctx, &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-9", Op: OpUpdate, BaseVersion: 1,
	}))

	pullsBefore := -1
	require.NoError(t, h.svc.SyncAround(ctx, 7, func(context.Context) error {
		require.Len(t, h.transport.pushed, 1)
		pullsBefore = len(h.transport.pulledAt)
		h.transport.pages = []*syncwire.PullPage{{
			Items: []syncwire.PullItem{{
				Kind: syncwire.KindPlugin, SyncID: "p-1", Version: 200, Payload: uiPluginPayload(t, "1.0.0", true),
			}}, NextCursor: 200,
		}}
		return nil
	}))
	assert.Greater(t, len(h.transport.pulledAt), pullsBefore)
	require.NotNil(t, h.plugins.rows["p-1"])

	refused := errors.New("refused")
	require.ErrorIs(t, h.svc.SyncAround(ctx, 7, func(context.Context) error { return refused }), refused)

	called := false
	h.transport.pullErr = errors.New("server: unreachable")
	require.Error(t, h.svc.SyncAround(ctx, 7, func(context.Context) error { called = true; return nil }))
	h.transport.pullErr = nil
	h.row.ServerUserID = 8
	require.ErrorIs(t, h.svc.SyncAround(ctx, 7, func(context.Context) error { called = true; return nil }), ErrAccountChanged)
	assert.False(t, called)
}

// ── 过期的整份上行 ──────────────────────────────────────────────────────────

// Given 本机还是旧版本的定义，When 它随一次停用整份上行、server 只取了能改的字段并把最终结果以更高的
// 版本发回，Then 来源、版本、清单与启停都以 server 的为准，本机不再上行一次。
func TestSyncOnce_GivenStalePluginPush_LandsTheServersFinalDefinition(t *testing.T) {
	h := newPluginHarness(t, true)
	ctx := context.Background()
	require.NoError(t, h.svc.LandServerRow(ctx, quillRow(t, 5, "1.0.0"), &sync.Mutex{}, noFollowUp))
	require.NoError(t, h.outbound.Create(ctx, &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 7, EntityType: syncwire.KindPlugin, EntitySyncID: "p-1", Op: OpUpdate, BaseVersion: 5,
	}))
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		require.Len(t, items, 1)
		h.transport.pages = []*syncwire.PullPage{{
			Items: []syncwire.PullItem{{
				Kind: syncwire.KindPlugin, SyncID: "p-1", Version: 9, Payload: uiPluginPayload(t, "2.0.0", false),
			}}, NextCursor: 9,
		}}
		return []syncwire.PushResult{{
			Kind: syncwire.KindPlugin, SyncID: "p-1", Status: syncwire.PushStatusConflict,
			Version: 8, OverwrittenVersion: 7, OverwrittenPayload: uiPluginPayload(t, "2.0.0", true),
		}}, nil
	}

	require.NoError(t, h.svc.SyncOnce(ctx))

	row := h.plugins.rows["p-1"]
	src, err := row.GetSource()
	require.NoError(t, err)
	manifest, err := row.GetManifest()
	require.NoError(t, err)
	assert.Equal(t, "2.0.0", row.Version)
	assert.Equal(t, "commit-2.0.0", src.Commit)
	assert.Equal(t, "sha-2.0.0", manifest.UI.Entry.SHA256)
	assert.False(t, row.Enabled)
	assert.Equal(t, syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 7, SyncVersion: 9}, h.state.meta["plugin:p-1"])

	pushes := len(h.transport.pushed)
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.Len(t, h.transport.pushed, pushes)
}
