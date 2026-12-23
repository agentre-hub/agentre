package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/project_location_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_location_repo/mock_project_location_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo"
	"github.com/agentre-hub/agentre/internal/repository/review_repo/mock_review_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/sync_account_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncqueue_repo"
	"github.com/agentre-hub/agentre/internal/repository/syncstate_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
)

// ── 测试替身 ────────────────────────────────────────────────────────────────

// fakeTransport 是同步的网络出入口替身：记下每一次上行、按脚本回应。
type fakeTransport struct {
	pushed   [][]syncwire.PushItem
	results  func(items []syncwire.PushItem) ([]syncwire.PushResult, error)
	pages    []*syncwire.PullPage
	pulledAt []int64
	pullErr  error
	// pullErrs 按调用次序消耗一次：第 i 次 SyncPull 取 pullErrs[i]，非 nil 就返回它。
	// 与 pullErr（每一次都返回）互补——server 只在第一次拒绝，之后照常应答。
	pullErrs []error

	// 本机路径上报（R16）与头像（R16a）的替身状态。
	localPathReports [][]syncwire.LocalPathItem
	localPathErr     error
	avatarsPut       []avatarPutCall
	avatarsGet       map[string]avatarGetResult
	avatarGetErr     error
}

type avatarPutCall struct {
	Hash        string
	ContentType string
	Content     string
}

type avatarGetResult struct {
	Content     string
	ContentType string
}

func (f *fakeTransport) SyncPush(_ context.Context, items []syncwire.PushItem) ([]syncwire.PushResult, error) {
	cp := make([]syncwire.PushItem, len(items))
	copy(cp, items)
	f.pushed = append(f.pushed, cp)
	if f.results != nil {
		return f.results(items)
	}
	out := make([]syncwire.PushResult, 0, len(items))
	for i, it := range items {
		out = append(out, syncwire.PushResult{
			SyncID: it.SyncID, Kind: it.Kind,
			Version: int64(100 + i), Status: syncwire.PushStatusAccepted,
		})
	}
	return out, nil
}

func (f *fakeTransport) SyncPull(_ context.Context, cursor int64, _ int) (*syncwire.PullPage, error) {
	f.pulledAt = append(f.pulledAt, cursor)
	if len(f.pullErrs) > 0 {
		err := f.pullErrs[0]
		f.pullErrs = f.pullErrs[1:]
		if err != nil {
			return nil, err
		}
	}
	if f.pullErr != nil {
		return nil, f.pullErr
	}
	if len(f.pages) == 0 {
		return &syncwire.PullPage{NextCursor: cursor}, nil
	}
	page := f.pages[0]
	f.pages = f.pages[1:]
	return page, nil
}

func (f *fakeTransport) ReportLocalPaths(_ context.Context, items []syncwire.LocalPathItem) error {
	if f.localPathErr != nil {
		return f.localPathErr
	}
	cp := make([]syncwire.LocalPathItem, len(items))
	copy(cp, items)
	f.localPathReports = append(f.localPathReports, cp)
	return nil
}

func (f *fakeTransport) PutAvatar(_ context.Context, contentHash, contentType, content string) error {
	f.avatarsPut = append(f.avatarsPut, avatarPutCall{Hash: contentHash, ContentType: contentType, Content: content})
	return nil
}

func (f *fakeTransport) GetAvatar(_ context.Context, contentHash string) (string, string, error) {
	if f.avatarGetErr != nil {
		return "", "", f.avatarGetErr
	}
	if r, ok := f.avatarsGet[contentHash]; ok {
		return r.Content, r.ContentType, nil
	}
	return "", "", errors.New("fakeTransport: avatar not found")
}

// fakeAdapter 是一种对象类型的替身：本地行存在内存里，引用按 needRef 声明。
type fakeAdapter struct {
	name    string
	rows    map[string]string // syncID → 载荷里的 name 字段
	needRef ref
	applied []string
	removed []string
	applyFn func(in *inbound) error
	loadFn  func(syncID string) (*outbound, error)
	deps    []relatedRow
	kids    []relatedRow
	// naturalKey 模拟「账号内自然键上现在站着哪个同步标识」（R4b），键是
	// 「项目同步标识|指纹」。
	naturalKey map[string]string
}

func newFakeAdapter(name string) *fakeAdapter {
	return &fakeAdapter{name: name, rows: map[string]string{}, naturalKey: map[string]string{}}
}

func (f *fakeAdapter) syncIDAtNaturalKey(_ context.Context, in *inbound) (string, error) {
	return f.naturalKey[in.ScopeSyncID+"|"+string(in.AgentredFingerprint)], nil
}

func (f *fakeAdapter) kind() string { return f.name }

func (f *fakeAdapter) load(_ context.Context, syncID string) (*outbound, error) {
	if f.loadFn != nil {
		return f.loadFn(syncID)
	}
	name, ok := f.rows[syncID]
	if !ok {
		return nil, nil
	}
	// 替身也要发一份完整的载荷:上行守卫对必填字段的要求与真实 adapter 相同。
	payload := map[string]any{"name": name}
	switch f.name {
	case syncwire.KindProject:
		payload["default_device_fingerprint"] = ""
	case syncwire.KindDepartment:
		payload["default_engine_profile_sync_id"] = ""
	case syncwire.KindAgent:
		payload["memory_enabled"] = false
		payload["engine"] = map[string]any{"exec_constraint": map[string]any{"mode": "any"}}
	case syncwire.KindIssue:
		payload["device_fingerprint"] = ""
	case syncwire.KindLLMProvider:
		payload["reach"] = map[string]any{"mode": "any"}
	}
	encoded, _ := json.Marshal(payload)
	return &outbound{SyncID: syncID, UpdatedAt: 1, Payload: encoded}, nil
}

func (f *fakeAdapter) refs(*inbound) []ref { return []ref{f.needRef} }

func (f *fakeAdapter) apply(_ context.Context, in *inbound, _ map[string]int64) error {
	if f.applyFn != nil {
		if err := f.applyFn(in); err != nil {
			return err
		}
	}
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(in.Payload, &p)
	f.rows[in.SyncID] = p.Name
	f.applied = append(f.applied, in.SyncID+"@"+p.Name)
	return nil
}

func (f *fakeAdapter) remove(_ context.Context, in *inbound) error {
	delete(f.rows, in.SyncID)
	f.removed = append(f.removed, in.SyncID)
	return nil
}

func (f *fakeAdapter) dependents(context.Context, string) ([]relatedRow, error) {
	return f.deps, nil
}

// dependentsOnClaim 默认什么都不重发：只有项目那一种适配器有「引用它、却在本行还没
// 有标识时上过行」的行（见 TestClaimForCurrentAccount_GivenClaimedProject_RequeuesItsRefHolders）。
func (f *fakeAdapter) dependentsOnClaim(context.Context, string) ([]relatedRow, error) {
	return nil, nil
}

func (f *fakeAdapter) children(context.Context, string) ([]relatedRow, error) {
	return f.kids, nil
}

// harness 把七个仓储替身与引擎装配起来。
type harness struct {
	svc            *service
	transport      *fakeTransport
	adapter        *fakeAdapter
	outbound       *fakeOutboundQueue
	inbound        *fakeInboundQueue
	lost           *fakeLostChange
	state          *fakeSyncState
	nowMs          int64
	backgroundRuns int
	// row 是 server_state 那一行本身。测试可以就地改它（换 server / 换账号），
	// mockgen 替身按 AnyTimes 返回同一个指针，因此改动对下一次读立即可见。
	row *server_state_entity.ServerState
}

func newHarness(t *testing.T, loggedIn bool) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)

	stateRepo := mock_server_state_repo.NewMockServerStateRepo(ctrl)
	row := &server_state_entity.ServerState{ID: 1}
	if loggedIn {
		row = &server_state_entity.ServerState{
			ID: 1, ServerURL: serverA, ServerUserID: 7, DeviceID: 3, KeychainAccount: "k",
		}
	}
	stateRepo.EXPECT().Get(gomock.Any()).Return(row, nil).AnyTimes()
	server_state_repo.RegisterServerState(stateRepo)

	app_setting_repo.RegisterAppSetting(newFakeSettings())
	// 账号键的替身。播成 (serverA, 7) → 7，登录后就该有这一行：所有用例里的账号 7
	// 因此原样成立。
	accounts := newFakeSyncAccounts()
	accounts.keys[serverA+"|7"] = 7
	accounts.next = 7
	sync_account_repo.RegisterSyncAccount(accounts)

	h := &harness{
		transport: &fakeTransport{},
		adapter:   newFakeAdapter("project"),
		outbound:  &fakeOutboundQueue{},
		inbound:   &fakeInboundQueue{},
		lost:      &fakeLostChange{},
		state:     newFakeSyncState(),
		nowMs:     1_700_000_000_000,
		row:       row,
	}
	h.inbound.lost = h.lost
	syncqueue_repo.RegisterOutboundQueue(h.outbound)
	syncqueue_repo.RegisterInboundQueue(h.inbound)
	syncqueue_repo.RegisterLostChange(h.lost)
	syncstate_repo.RegisterSyncState(h.state)

	h.svc = &service{
		adapters:  map[string]adapter{h.adapter.kind(): h.adapter},
		now:       func() int64 { return h.nowMs },
		transport: h.transport,
	}
	h.svc.background = func(f func()) { h.backgroundRuns++; f() }
	return h
}

// ── ① 编辑当场上行 ──────────────────────────────────────────────────────────

// TestNotifyLocalChange_PushesImmediately R3：上行由编辑当场触发——一次本地改动
// 落库后，它当场就被推上去，不等 30 秒轮询。
func TestNotifyLocalChange_PushesImmediately(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Alpha"

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", LocalID: 1, Op: OpCreate,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})

	require.Len(t, h.transport.pushed, 1, "编辑当场就有一次上行")
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, "p-1", h.transport.pushed[0][0].SyncID)
	assert.Empty(t, h.outbound.rows, "上行成功后出队")
	assert.Equal(t, int64(100), h.state.meta["project:p-1"].SyncVersion,
		"server 分配的版本写回本行，它是下一次上行的基版本")
}

// TestNotifyLocalChange_GivenLoggedOut_DoesNothing R12：未登录时不入队、不发请求。
func TestNotifyLocalChange_GivenLoggedOut_DoesNothing(t *testing.T) {
	h := newHarness(t, false)
	h.adapter.rows["p-1"] = "Alpha"

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})

	assert.Empty(t, h.outbound.rows)
	assert.Empty(t, h.transport.pushed)
}

// TestNotifyLocalChange_GivenLoggedOutDeleteOfSyncedRow_QueuesTombstoneForItsAccount
// R6 压过 R12 的那半步：一行已经归属某个账号，就意味着 server 上有它的副本。登出
// 期间把它删掉，这条删除必须留在出站队列里等下一次登录送达。
//
// 当场丢掉的后果不是「晚一点再同步」，而是**这次删除永远不会发生**：本地行只是
// status = DELETE，sync_account_id 与 sync_version 都还在，此后 ClaimForAccount 收不到
// 它（只收**存活**的行），ListUnversioned 也收不到它（只认 sync_version = 0 的存活
// 行）。server 那份就一直活着，控制台一直列着一个用户明明删过的对象。
func TestNotifyLocalChange_GivenLoggedOutDeleteOfSyncedRow_QueuesTombstoneForItsAccount(t *testing.T) {
	h := newHarness(t, false)

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", LocalID: 1, Op: OpDelete,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 7, SyncVersion: 42},
	})

	require.Len(t, h.outbound.rows, 1, "登出期间的删除进出站队列，等登录后送达")
	assert.Equal(t, int64(7), h.outbound.rows[0].SyncAccountID, "排在它本来属于的那个账号下")
	assert.Equal(t, OpDelete, h.outbound.rows[0].Op)
	assert.Equal(t, "p-1", h.outbound.rows[0].EntitySyncID)
	assert.Equal(t, int64(42), h.outbound.rows[0].BaseVersion)
	assert.Empty(t, h.transport.pushed, "登出期间一个请求都不发")
}

// TestNotifyLocalChange_GivenLoggedOutDeleteOfUnownedRow_DoesNothing R12 在删除上的
// 边界：一行从没归属过任何账号，server 上就没有它的副本，这次删除没有任何东西需要
// 送达——入队只会在下次登录时凭空推一条墓碑上去。
func TestNotifyLocalChange_GivenLoggedOutDeleteOfUnownedRow_DoesNothing(t *testing.T) {
	h := newHarness(t, false)

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", LocalID: 1, Op: OpDelete,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})

	assert.Empty(t, h.outbound.rows)
	assert.Empty(t, h.transport.pushed)
}

// TestSyncOnce_GivenTombstoneQueuedWhileLoggedOut_PushesAfterLogin 队列里那条墓碑在
// 下一次登录的第一轮同步里真的送达。这一条盯的是入队时用的账号键（行上记的
// sync_account_id）与登录后解析出来的账号键必须是同一个数——错开一位，队列里那条
// 墓碑就永远不在 flush 的取数范围里，静默留在本机。
func TestSyncOnce_GivenTombstoneQueuedWhileLoggedOut_PushesAfterLogin(t *testing.T) {
	h := newHarness(t, true)
	require.NoError(t, h.outbound.Create(context.Background(), &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 7, EntityType: "project", LocalID: 1,
		EntitySyncID: "p-1", Op: OpDelete, BaseVersion: 42,
	}))

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.transport.pushed, 1)
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, "p-1", h.transport.pushed[0][0].SyncID)
	assert.NotZero(t, h.transport.pushed[0][0].DeletedAt, "送上去的是一条墓碑")
	assert.Empty(t, h.outbound.rows, "送达之后出队")
}

// TestSyncOnce_GivenLocallyDeletedRowNeverTombstonedOnServer_PushesTombstone 补齐存量
// 的那一半：修好入队只让**此后**的删除不再丢，已经丢掉的那些行还躺在本机——软删了，
// 却从没有一条墓碑送达过 server。每一轮同步都把它们补上行一次（R6：删除必须到达各端）。
func TestSyncOnce_GivenLocallyDeletedRowNeverTombstonedOnServer_PushesTombstone(t *testing.T) {
	h := newHarness(t, true)
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{
		SyncID: "p-1", SyncAccountID: 7, SyncVersion: 42,
	}
	h.state.softDeleted["project:p-1"] = true

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.transport.pushed, 1)
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, "p-1", h.transport.pushed[0][0].SyncID)
	assert.NotZero(t, h.transport.pushed[0][0].DeletedAt, "补上去的是一条墓碑")
	assert.Equal(t, int64(42), h.transport.pushed[0][0].BaseVersion,
		"基版本是行上那一个，否则 server 判成冲突")
	assert.NotZero(t, h.state.meta["project:p-1"].SyncDeletedAt,
		"送达之后记下删除时刻——下一轮不再补，这条补齐不能变成每 30 秒一次的空转")
}

// TestSyncOnce_GivenLocallyDeletedRowAlreadyTombstoned_PushesNothing 已经送达过的删除
// 不重推：sync_deleted_at 非零就是「那条墓碑 server 收到了」。
func TestSyncOnce_GivenLocallyDeletedRowAlreadyTombstoned_PushesNothing(t *testing.T) {
	h := newHarness(t, true)
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{
		SyncID: "p-1", SyncAccountID: 7, SyncVersion: 42, SyncDeletedAt: 1_600_000_000_000,
	}
	h.state.softDeleted["project:p-1"] = true

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Empty(t, h.transport.pushed)
}

// TestSyncOnce_GivenLocallyDeletedRowServerNeverSaw_PushesNothing 版本号为 0 = server
// 从没见过这一行，没有什么要删的。凭空推一条墓碑上去只会占掉那个同步标识，而 R6 说
// 墓碑不会被复活——那个标识此后再也建不回来。
func TestSyncOnce_GivenLocallyDeletedRowServerNeverSaw_PushesNothing(t *testing.T) {
	h := newHarness(t, true)
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 7}
	h.state.softDeleted["project:p-1"] = true

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Empty(t, h.transport.pushed)
}

// TestClaimAnonymousQueue_GivenSeveralRows_ReassignsThemInOneWrite 要求 15：匿名出站
// 队列认领是一次写入。此前是先 ListByAccount(0) 整批读出来,再逐行 Create + Delete，
// 3 行就是 1 次读 + 6 次写事务,且这一对不是原子的。改成集合 UPDATE 后原行的 id、
// EntitySyncID、Op、QueuedAt 都不变——只有 SyncAccountID 换了主人。
func TestClaimAnonymousQueue_GivenSeveralRows_ReassignsThemInOneWrite(t *testing.T) {
	h := newHarness(t, false)
	seeded := make([]*syncqueue_entity.OutboundQueueItem, 0, 3)
	for i := range 3 {
		row := &syncqueue_entity.OutboundQueueItem{
			SyncAccountID: 0, EntityType: "project", LocalID: int64(i + 1),
			EntitySyncID: fmt.Sprintf("anon-%d", i), Op: OpDelete, QueuedAt: h.nowMs + int64(i),
		}
		require.NoError(t, h.outbound.Create(context.Background(), row))
		seeded = append(seeded, row)
	}
	h.outbound.resetCounters()

	require.NoError(t, h.svc.claimAnonymousQueue(context.Background(), 7))

	assert.Equal(t, 1, h.outbound.reassigns, "认领是一次批量写入,不随行数增长")
	require.Len(t, h.outbound.rows, 3, "原有的行都还在,不是删了重建")
	for i, row := range h.outbound.rows {
		assert.Equal(t, seeded[i].ID, row.ID, "认领沿用原 id,不分配新 id")
		assert.Equal(t, int64(7), row.SyncAccountID, "归属换成新账号")
		assert.Equal(t, seeded[i].EntitySyncID, row.EntitySyncID)
		assert.Equal(t, seeded[i].Op, row.Op)
		assert.Equal(t, seeded[i].QueuedAt, row.QueuedAt)
	}
}

// TestNotifyLocalChange_GivenAnotherAccountsRowDeleted_QueuesTombstoneForThatAccount
// R13a 管的是「不上行到**当前**账号」，不是「这条删除不存在」。
//
// 换账号之后上一个账号的行还留在本机，界面照常列着它们（各域的 List 只按 status
// 过滤，不按账号），用户于是看得见、也删得掉。这条删除欠的是**原账号**一个墓碑：
// 排进它的队列，等哪天再登回那个账号时送达。丢掉它，原账号的其它端就永远看得见
// 一个这台机器上早已删掉的对象。
//
// 排进原账号的队列与 R13a 不冲突：flush 只取当前登录账号的队列行，这一条一个字节
// 也不会发给现在登录的这个账号。
func TestNotifyLocalChange_GivenAnotherAccountsRowDeleted_QueuesTombstoneForThatAccount(t *testing.T) {
	h := newHarness(t, true) // 当前登录的是账号 7

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", LocalID: 1, Op: OpDelete,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 999, SyncVersion: 42},
	})

	require.Len(t, h.outbound.rows, 1, "删除进队列，不是被丢掉")
	assert.Equal(t, int64(999), h.outbound.rows[0].SyncAccountID, "排在它本来属于的那个账号下")
	assert.Equal(t, OpDelete, h.outbound.rows[0].Op)
	assert.Equal(t, int64(42), h.outbound.rows[0].BaseVersion)
	assert.Empty(t, h.transport.pushed, "一个字节都不发给当前登录的这个账号")
}

// TestSyncOnce_GivenAnotherAccountsQueuedTombstone_DoesNotPushIt 上一条的另一半：
// 那条排在别的账号名下的墓碑，在当前账号的同步轮次里必须原样躺着（R13a）。
func TestSyncOnce_GivenAnotherAccountsQueuedTombstone_DoesNotPushIt(t *testing.T) {
	h := newHarness(t, true) // 当前登录的是账号 7
	require.NoError(t, h.outbound.Create(context.Background(), &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 999, EntityType: "project", LocalID: 1,
		EntitySyncID: "p-1", Op: OpDelete, BaseVersion: 42,
	}))

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Empty(t, h.transport.pushed, "别的账号的队列行不在这一轮的取数范围里")
	require.Len(t, h.outbound.rows, 1, "留着，等那个账号自己登回来")
	assert.Equal(t, int64(999), h.outbound.rows[0].SyncAccountID)
}

// TestNotifyLocalChange_GivenRowOfAnotherAccount_DoesNotUpload R13a：本地行记录的
// 账号与当前登录账号不同时不上行、也不携带原同步标识。
func TestNotifyLocalChange_GivenRowOfAnotherAccount_DoesNotUpload(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Alpha"

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpUpdate,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncAccountID: 999},
	})

	assert.Empty(t, h.outbound.rows)
	assert.Empty(t, h.transport.pushed)
}

// ── ⑧ 同步不阻塞本地写 ─────────────────────────────────────────────────────

// TestNotifyLocalChange_GivenServerUnreachable_KeepsChangeQueued R7/R8：server 不
// 可达时本地改动照常成立，改动留在队列里等联网，且这条路径不返回任何错误。
func TestNotifyLocalChange_GivenServerUnreachable_KeepsChangeQueued(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Alpha"
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, errors.New("dial tcp: connection refused")
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})

	require.Len(t, h.outbound.rows, 1, "推不上去就留在队列里")
	assert.Equal(t, "p-1", h.outbound.rows[0].EntitySyncID)
	assert.Empty(t, h.state.meta, "没有任何本地状态因为同步失败被改写")
}

// ── ⑥ 离线入队恢复后按序补齐且不重复应用 ───────────────────────────────────

// TestFlush_GivenOfflineBacklog_UploadsInOrderOnce R7：断连期间的增删改入队，恢复
// 后按入队顺序一次上行；同一行的多次改动折叠成一条，不重复投递。
func TestFlush_GivenOfflineBacklog_UploadsInOrderOnce(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Alpha"
	h.adapter.rows["p-2"] = "Beta"
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, errors.New("offline")
	}
	ctx := context.Background()
	for _, ch := range []LocalChange{
		{Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"}},
		{Kind: "project", Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"}},
		{Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-2"}},
	} {
		h.svc.NotifyLocalChange(ctx, ch)
	}
	require.Len(t, h.outbound.rows, 3, "离线期间三条改动都入了队")

	h.transport.results = nil // 恢复连通
	require.NoError(t, h.svc.SyncOnce(ctx))

	last := h.transport.pushed[len(h.transport.pushed)-1]
	require.Len(t, last, 2, "同一行的两次改动折叠成一条，不重复投递")
	assert.Equal(t, "p-1", last[0].SyncID, "按入队顺序上行")
	assert.Equal(t, "p-2", last[1].SyncID)
	assert.Empty(t, h.outbound.rows, "补齐后队列清空")
}

// ── ③ 并发改同一行：两种到达顺序都收敛 ─────────────────────────────────────

// TestApplyInbound_ConvergesUnderBothArrivalOrders R4：两端并发改同一行时，两种到达
// 顺序下最终版本相同——版本号较大者胜，先到的更大版本不被后到的旧版本盖掉。
func TestApplyInbound_ConvergesUnderBothArrivalOrders(t *testing.T) {
	older := syncwire.PullItem{
		Kind: "project", SyncID: "p-1", Version: 5, OriginFingerprint: "fp-1",
		Payload: []byte(`{"name":"from-A","default_device_fingerprint":""}`),
	}
	newer := syncwire.PullItem{
		Kind: "project", SyncID: "p-1", Version: 6, OriginFingerprint: "fp-2",
		Payload: []byte(`{"name":"from-B","default_device_fingerprint":""}`),
	}

	for _, tc := range []struct {
		name  string
		order []syncwire.PullItem
	}{
		{"旧的先到", []syncwire.PullItem{older, newer}},
		{"新的先到", []syncwire.PullItem{newer, older}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, true)
			h.transport.pages = []*syncwire.PullPage{{Items: tc.order, NextCursor: 6}}

			require.NoError(t, h.svc.SyncOnce(context.Background()))

			assert.Equal(t, "from-B", h.adapter.rows["p-1"], "两种到达顺序收敛到同一版本")
			assert.Equal(t, int64(6), h.state.meta["project:p-1"].SyncVersion)
		})
	}
}

// TestPull_GivenSomethingLanded_AnnouncesTheKinds 下行落地后要有人喊一声。
//
// 界面没有别的办法知道「另一台设备刚建了个项目」：项目树没有任何推送通道，此前
// 全靠项目页那条 1 秒轮询兜着，轮询随单一会话索引一起删掉之后，同步过来的项目
// 会一直不出现，直到用户碰巧做了点别的事。
func TestPull_GivenSomethingLanded_AnnouncesTheKinds(t *testing.T) {
	h := newHarness(t, true)
	var announced [][]string
	h.svc.SetEmitter(func(kinds []string) {
		announced = append(announced, kinds)
	})
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "p-1", Version: 5, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`),
		}},
		NextCursor: 5,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, announced, 1, "落地了就喊一声")
	assert.Equal(t, []string{"project"}, announced[0])
}

// TestPull_GivenNothingLanded_StaysQuiet 空转的那些轮次不喊 —— 30 秒一次的轮询
// 如果每轮都喊，界面就会每 30 秒无谓地重拉一遍项目树。
func TestPull_GivenNothingLanded_StaysQuiet(t *testing.T) {
	h := newHarness(t, true)
	var announced [][]string
	h.svc.SetEmitter(func(kinds []string) {
		announced = append(announced, kinds)
	})
	item := syncwire.PullItem{
		Kind: "project", SyncID: "p-1", Version: 5, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`),
	}
	h.transport.pages = []*syncwire.PullPage{
		{Items: []syncwire.PullItem{item}, NextCursor: 5},
		{Items: []syncwire.PullItem{item}, NextCursor: 5},
	}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx))
	require.NoError(t, h.svc.SyncOnce(ctx))

	// 第二轮是重复投递，被版本守卫挡下——它没有改变本机任何东西，也就没什么可喊的。
	assert.Len(t, announced, 1, "只有真落地的那一轮喊")
}

// TestApplyInbound_GivenDuplicateDelivery_AppliesOnce R7：重复投递只应用一次。
func TestApplyInbound_GivenDuplicateDelivery_AppliesOnce(t *testing.T) {
	h := newHarness(t, true)
	item := syncwire.PullItem{
		Kind: "project", SyncID: "p-1", Version: 5, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`),
	}
	h.transport.pages = []*syncwire.PullPage{
		{Items: []syncwire.PullItem{item}, NextCursor: 5},
		{Items: []syncwire.PullItem{item}, NextCursor: 5},
	}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx))
	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Len(t, h.adapter.applied, 1, "同一条下行项落地一次")
}

// ── ④ 删除不复活 ───────────────────────────────────────────────────────────

// TestApplyInbound_GivenTombstone_RemovesLocalRow R6：A 端删除、本端持旧副本时，
// 墓碑到达即删除本地行。
func TestApplyInbound_GivenTombstone_RemovesLocalRow(t *testing.T) {
	h := newHarness(t, true)
	// 本机已经有这一行（早先某一轮下行落的，因此也有它的同步元数据）。
	h.adapter.rows["p-1"] = "Alpha"
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 4}
	h.transport.pages = []*syncwire.PullPage{{
		Items:      []syncwire.PullItem{{Kind: "project", SyncID: "p-1", Version: 9, DeletedAt: 1700}},
		NextCursor: 9,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.NotContains(t, h.adapter.rows, "p-1")
	assert.Equal(t, []string{"p-1"}, h.adapter.removed)
	assert.Positive(t, h.state.meta["project:p-1"].SyncDeletedAt, "本地留下墓碑标记")
}

// TestApplyInbound_GivenTombstoneForUnknownRow_DoesNothing 本机从来没有这一行时，
// 墓碑既不需要删什么，也不该为了等它的引用目标挂进暂缓队列白等 30 天。
func TestApplyInbound_GivenTombstoneForUnknownRow_DoesNothing(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "parent-1"} // 本机解析不出
	h.transport.pages = []*syncwire.PullPage{{
		Items:      []syncwire.PullItem{{Kind: "project", SyncID: "ghost", Version: 9, DeletedAt: 1700}},
		NextCursor: 9,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Empty(t, h.adapter.removed)
	assert.Empty(t, h.inbound.rows, "不为一条无处可删的墓碑排队")
}

// TestFlush_GivenPushRejectedAsDeleted_DoesNotResurrect R6/R5a：持旧副本的一端把它
// 推上去时被拒（server 上已是墓碑），本端跟着落墓碑而不是把它复活；那一版内容进
// 「没能同步的改动」，界面据此给「按这份内容新建」。
func TestFlush_GivenPushRejectedAsDeleted_DoesNotResurrect(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Alpha"
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		return []syncwire.PushResult{{
			SyncID: items[0].SyncID, Kind: items[0].Kind, Version: 9,
			Status: syncwire.PushStatusRejected, Reason: syncwire.PushRejectReasonDeleted,
		}}, nil
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpUpdate,
		Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 4},
	})

	assert.NotContains(t, h.adapter.rows, "p-1", "被拒的这一条不复活对象")
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonRejected, h.lost.rows[0].Reason)
	assert.JSONEq(t, `{"name":"Alpha","default_device_fingerprint":""}`, h.lost.rows[0].PayloadJSON, "内容留住，供「按这份内容新建」")
	assert.Empty(t, h.outbound.rows)
}

// TestEnqueue_GivenDelete_CascadesChildren R6：删项目时它名下的子行一并落墓碑。
func TestEnqueue_GivenDelete_CascadesChildren(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.kids = []relatedRow{{Kind: "project", SyncID: "loc-1", Version: 2}}
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, errors.New("offline")
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpDelete, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 3},
	})

	require.Len(t, h.outbound.rows, 2)
	assert.Equal(t, OpDelete, h.outbound.rows[0].Op)
	assert.Equal(t, "loc-1", h.outbound.rows[1].EntitySyncID)
	assert.Equal(t, OpDelete, h.outbound.rows[1].Op, "子行跟着落墓碑")
}

// ── ⑤ 乱序引用暂缓落地 ─────────────────────────────────────────────────────

// TestApplyInbound_GivenMissingReference_DefersInsteadOfDanglingWrite R2a：引用的
// 目标尚未到达时该行暂缓落地，不写悬空引用；目标到达后自动完成。
func TestApplyInbound_GivenMissingReference_DefersInsteadOfDanglingWrite(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "parent-1"}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "child-1", Version: 5, Payload: []byte(`{"name":"Child","default_device_fingerprint":""}`),
		}},
		NextCursor: 5,
	}}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Empty(t, h.adapter.applied, "引用目标没到，绝不写悬空引用")
	require.Len(t, h.inbound.rows, 1)
	assert.Equal(t, "child-1", h.inbound.rows[0].EntitySyncID)

	// 目标到达：暂缓的那一行自动完成。
	h.state.ids["project:parent-1"] = 42
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 5}}
	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Equal(t, "Child", h.adapter.rows["child-1"])
	assert.Empty(t, h.inbound.rows, "落地后出队")
}

// TestGCDeferred_GivenExpiredRow_DiscardsWithLostChange R2a：暂缓的行保留 30 天，
// 超期仍等不到目标就丢弃，并以「引用丢失」进 R5 的列表。
func TestGCDeferred_GivenExpiredRow_DiscardsWithLostChange(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "parent-1"}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "child-1", Version: 5, Payload: []byte(`{"name":"Child","default_device_fingerprint":""}`),
		}},
		NextCursor: 5,
	}}
	ctx := context.Background()
	require.NoError(t, h.svc.SyncOnce(ctx))
	require.Len(t, h.inbound.rows, 1)

	// 未到期：留着。
	h.nowMs += TombstoneWindow.Milliseconds() - int64(time.Hour/time.Millisecond)
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 5}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.Len(t, h.inbound.rows, 1, "30 天之内照常等着")

	// 到期：丢弃并留记录。
	h.nowMs += int64(2 * time.Hour / time.Millisecond)
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 5}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.Empty(t, h.inbound.rows)
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonDiscarded, h.lost.rows[0].Reason)
}

// TestPull_GivenNaturalKeyMergeLoss_RecordsOverwritten R4b/R5：server 按自然键把两端
// 各自建的路径记录合并成一行，**落败的那份**要进「没能同步的改动」。落败那一份的
// 主人是另一台桌面端——它只收得到一份墓碑，server 的 MergedSyncID 只回给推上来的
// 那一端。判据是墓碑落地之后，同一个自然键上站着的是**另一个同步标识**的活行。
func TestPull_GivenNaturalKeyMergeLoss_RecordsOverwritten(t *testing.T) {
	h := newHarness(t, true)
	loc := newFakeAdapter(syncwire.KindProjectLocation)
	loc.rows["loc-mine"] = "/srv/mine"
	loc.loadFn = func(syncID string) (*outbound, error) {
		return &outbound{
			SyncID: syncID, ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
			Payload: []byte(`{"path":"/srv/mine"}`),
		}, nil
	}
	h.svc.adapters[loc.kind()] = loc
	h.state.meta["project_location:loc-mine"] = syncmeta_entity.SyncMeta{
		SyncID: "loc-mine", SyncVersion: 3,
	}
	loc.naturalKey["proj-1|fp-builder"] = "loc-winner"

	// server 一次合并发两条：先墓碑（较小版本），再胜者。
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{
			{Kind: syncwire.KindProjectLocation, SyncID: "loc-mine", Version: 10,
				ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder", DeletedAt: 1700},
			{Kind: syncwire.KindProjectLocation, SyncID: "loc-winner", Version: 11,
				ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
				Payload: []byte(`{"path":"/srv/theirs"}`)},
		},
		NextCursor: 11,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.NotContains(t, loc.rows, "loc-mine", "落败那一行照常落墓碑（R6）")
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonOverwritten, h.lost.rows[0].Reason)
	assert.Equal(t, "loc-mine", h.lost.rows[0].EntitySyncID)
	assert.JSONEq(t, `{"path":"/srv/mine"}`, h.lost.rows[0].PayloadJSON)
	assert.Equal(t, devicefp.Carrier("fp-builder"), h.lost.rows[0].AgentredFingerprint)
}

// TestPull_GivenPlainTombstone_RecordsNothing 反面守卫：一次普通的远端删除不是
// 合并落败，不该往列表里塞东西——「列表为空是常态」。
func TestPull_GivenPlainTombstone_RecordsNothing(t *testing.T) {
	h := newHarness(t, true)
	loc := newFakeAdapter(syncwire.KindProjectLocation)
	loc.rows["loc-mine"] = "/srv/mine"
	loc.loadFn = func(syncID string) (*outbound, error) {
		return &outbound{
			SyncID: syncID, ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder",
			Payload: []byte(`{"path":"/srv/mine"}`),
		}, nil
	}
	h.svc.adapters[loc.kind()] = loc
	h.state.meta["project_location:loc-mine"] = syncmeta_entity.SyncMeta{
		SyncID: "loc-mine", SyncVersion: 3,
	}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: syncwire.KindProjectLocation, SyncID: "loc-mine", Version: 10,
			ScopeSyncID: "proj-1", AgentredFingerprint: "fp-builder", DeletedAt: 1700,
		}},
		NextCursor: 10,
	}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.NotContains(t, loc.rows, "loc-mine")
	assert.Empty(t, h.lost.rows, "自然键上没有别人站着，就只是一次普通删除")
}

// TestGCLostChanges_DropsRowsPastTheWindow R5/决策 5：「没能同步的改动」本地留存
// **30 天**。此前只有入站暂缓队列会到期回收，这份列表只增不减，30 天那个承诺在
// 界面上就是一句空话。
func TestGCLostChanges_DropsRowsPastTheWindow(t *testing.T) {
	h := newHarness(t, true)
	h.lost.rows = []*syncqueue_entity.LostChange{
		{ID: 1, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-fresh",
			Reason: syncqueue_entity.ReasonOverwritten, Createtime: h.nowMs},
		{ID: 2, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-stale",
			Reason:     syncqueue_entity.ReasonOverwritten,
			Createtime: h.nowMs - TombstoneWindow.Milliseconds() - 1},
	}
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "p-fresh", h.lost.rows[0].EntitySyncID, "未到期的照常留着")
}

// TestGCDeferred_GivenExpiredRow_KeepsBarePayloadAndNaturalKey R2a/R5：丢弃一条暂缓
// 行时，进列表的是**载荷正文**本身，不是暂缓队列存的那层信封——列表要「可展开查看
// 内容并恢复」，恢复走的又是 adapter.apply，喂信封给它只会解出一个空对象。路径记录
// 的自然键（项目同步标识 + 指纹）同样要留住，否则恢复时解析不出它属于谁（R5a）。
func TestGCDeferred_GivenExpiredRow_KeepsBarePayloadAndNaturalKey(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "parent-1"}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "loc-1", Version: 5,
			ScopeSyncID: "proj-9", AgentredFingerprint: "fp-abc",
			Payload: []byte(`{"path":"/srv/work"}`),
		}},
		NextCursor: 5,
	}}
	ctx := context.Background()
	require.NoError(t, h.svc.SyncOnce(ctx))
	require.Len(t, h.inbound.rows, 1)

	h.nowMs += TombstoneWindow.Milliseconds() + 1
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 5}}
	require.NoError(t, h.svc.SyncOnce(ctx))

	require.Len(t, h.lost.rows, 1)
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(h.lost.rows[0].PayloadJSON), &body))
	assert.Equal(t, "/srv/work", body["path"], "存的是载荷正文，不是 inbound 信封")
	assert.NotContains(t, body, "sync_id", "信封字段不该混进正文")
	assert.Equal(t, "proj-9", h.lost.rows[0].ScopeSyncID)
	assert.Equal(t, devicefp.Carrier("fp-abc"), h.lost.rows[0].AgentredFingerprint)
}

// seedDeferred 直接往入站队列里放一条暂缓行（账号 7），模拟前几轮留下的积压。
func seedDeferred(t *testing.T, h *harness, in *inbound, receivedAt int64) {
	t.Helper()
	body, err := json.Marshal(in)
	require.NoError(t, err)
	require.NoError(t, h.inbound.Create(context.Background(), &syncqueue_entity.InboundQueueItem{
		SyncAccountID: 7, EntityType: in.Kind, EntitySyncID: in.SyncID,
		PayloadJSON: string(body), ReceivedAt: receivedAt,
	}))
}

// TestDefer_GivenRowDeferredAgain_KeepsTheFirstReceivedAt R2a：30 天窗口从「第一次
// 等不到引用」开始算。重放再挂回去、更新的版本再次下行又暂缓，都不许把收到时间
// 刷新成现在——否则一行永远等不到的引用会被每一轮续命，永远进不了 R5 的列表。
func TestDefer_GivenRowDeferredAgain_KeepsTheFirstReceivedAt(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "parent-1"}
	ctx := context.Background()
	first := h.nowMs
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "child-1", Version: 5, Payload: []byte(`{"name":"Child","default_device_fingerprint":""}`),
		}},
		NextCursor: 5,
	}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	require.Len(t, h.inbound.rows, 1)
	require.Equal(t, first, h.inbound.rows[0].ReceivedAt)

	// 一小时后只有重放：它把这一行又挂回去一次。
	h.nowMs += int64(time.Hour / time.Millisecond)
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 5}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	require.Len(t, h.inbound.rows, 1)
	assert.Equal(t, first, h.inbound.rows[0].ReceivedAt, "重放重新暂缓不刷新收到时间")

	// 又一小时后更新的版本下行，引用目标依旧没到。
	h.nowMs += int64(time.Hour / time.Millisecond)
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "child-1", Version: 6, Payload: []byte(`{"name":"Child v6","default_device_fingerprint":""}`),
		}},
		NextCursor: 6,
	}}
	require.NoError(t, h.svc.SyncOnce(ctx))
	require.Len(t, h.inbound.rows, 1, "同一个同步标识只留一份")
	assert.Equal(t, first, h.inbound.rows[0].ReceivedAt, "新版本替换旧副本，但窗口仍从第一次算")
	var kept inbound
	require.NoError(t, json.Unmarshal([]byte(h.inbound.rows[0].PayloadJSON), &kept))
	assert.Equal(t, int64(6), kept.Version, "留下的是最新那一份")
}

// TestGCLostChanges_GivenCreatetimeAtTheCutoff_DeletesItAndKeepsOneMsLater 回收边界：
// 恰好 30 天整的那一条已经到期，晚 1 毫秒的还在窗口里。
func TestGCLostChanges_GivenCreatetimeAtTheCutoff_DeletesItAndKeepsOneMsLater(t *testing.T) {
	h := newHarness(t, true)
	cutoff := h.nowMs - TombstoneWindow.Milliseconds()
	h.lost.rows = []*syncqueue_entity.LostChange{
		{ID: 1, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-at-cutoff",
			Reason: syncqueue_entity.ReasonOverwritten, Createtime: cutoff},
		{ID: 2, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-one-ms-later",
			Reason: syncqueue_entity.ReasonOverwritten, Createtime: cutoff + 1},
	}
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "p-one-ms-later", h.lost.rows[0].EntitySyncID)
}

// TestGCDeferred_GivenReceivedAtAtTheCutoff_DiscardsItAndKeepsOneMsLater 暂缓行的
// 回收边界与「没能同步的改动」同一个窗口、同一个判据。
func TestGCDeferred_GivenReceivedAtAtTheCutoff_DiscardsItAndKeepsOneMsLater(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "never-arrives"}
	cutoff := h.nowMs - TombstoneWindow.Milliseconds()
	seedDeferred(t, h, &inbound{Kind: "project", SyncID: "c-at-cutoff", Version: 1,
		Payload: json.RawMessage(`{"name":"A","default_device_fingerprint":""}`)}, cutoff)
	seedDeferred(t, h, &inbound{Kind: "project", SyncID: "c-one-ms-later", Version: 2,
		Payload: json.RawMessage(`{"name":"B","default_device_fingerprint":""}`)}, cutoff+1)
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.inbound.rows, 1)
	assert.Equal(t, "c-one-ms-later", h.inbound.rows[0].EntitySyncID)
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "c-at-cutoff", h.lost.rows[0].EntitySyncID)
	assert.Equal(t, syncqueue_entity.ReasonDiscarded, h.lost.rows[0].Reason)
}

// seedTwoExpiredRowsWithoutAdapter 预置两条早已到期的暂缓行。没有 adapter 的对象
// 类型：重放跳过它们，只剩回收在动这两行。
func seedTwoExpiredRowsWithoutAdapter(t *testing.T, h *harness) {
	t.Helper()
	expired := h.nowMs - TombstoneWindow.Milliseconds() - 1
	seedDeferred(t, h, &inbound{Kind: "gone-kind", SyncID: "c-1", Version: 1}, expired)
	seedDeferred(t, h, &inbound{Kind: "gone-kind", SyncID: "c-2", Version: 2}, expired)
}

func lostSyncIDs(h *harness) []string {
	out := make([]string, 0, len(h.lost.rows))
	for _, row := range h.lost.rows {
		out = append(out, row.EntitySyncID)
	}
	return out
}

// TestGCDeferred_GivenRecordingTheLossFails_KeepsEveryRowForTheNextRound R2a 的「一行
// 也不会被悄悄丢掉」：记录与出队同进同退。有一行记不下时这一批一行都不出队、一条都
// 不记，下一轮整批重来，每一行只记一次。
func TestGCDeferred_GivenRecordingTheLossFails_KeepsEveryRowForTheNextRound(t *testing.T) {
	h := newHarness(t, true)
	seedTwoExpiredRowsWithoutAdapter(t, h)
	h.lost.createErr = errors.New("disk full")
	h.lost.createErrFor = "c-2"
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.Error(t, h.svc.SyncOnce(context.Background()))
	assert.Empty(t, h.lost.rows, "这一批没能整体落下，一条都不该留下")
	require.Len(t, h.inbound.rows, 2, "记不下丢失的行不许被删")

	h.lost.createErr = nil
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	assert.ElementsMatch(t, []string{"c-1", "c-2"}, lostSyncIDs(h), "每一行恰好记一次")
	assert.Empty(t, h.inbound.rows)
}

// TestGCDeferred_GivenDequeueFailsAfterRecording_DoesNotRecordTheLossAgain 丢失记下了、
// 出队却失败（写锁等超时、ctx 在中途被取消）时，下一轮不许把同一行再记一遍——否则
// 「没能同步的改动」里同一件事会出现两次，积压多少行就重复多少条。
func TestGCDeferred_GivenDequeueFailsAfterRecording_DoesNotRecordTheLossAgain(t *testing.T) {
	h := newHarness(t, true)
	seedTwoExpiredRowsWithoutAdapter(t, h)
	h.inbound.dequeueErr = errors.New("database is locked")
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.Error(t, h.svc.SyncOnce(context.Background()))

	h.inbound.dequeueErr = nil
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	assert.ElementsMatch(t, []string{"c-1", "c-2"}, lostSyncIDs(h), "每一行恰好记一次")
	assert.Empty(t, h.inbound.rows)
}

// replayCost 预置 n 条引用目标永远不到的暂缓行，跑一次 SyncOnce，交回这一轮对入站
// 队列的读写计数。
func replayCost(t *testing.T, n int) *fakeInboundQueue {
	t.Helper()
	h := newHarness(t, true)
	h.adapter.needRef = ref{Kind: "project", SyncID: "never-arrives"}
	for i := range n {
		seedDeferred(t, h, &inbound{
			Kind: "project", SyncID: fmt.Sprintf("child-%d", i), Version: int64(i + 1),
			Payload: json.RawMessage(`{"name":"Child","default_device_fingerprint":""}`),
		}, h.nowMs)
	}
	h.inbound.resetCounters()
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.inbound.rows, n, "引用目标没到，一行都不丢")
	return h.inbound
}

// TestSyncOnce_GivenDeferredRowsThatNeverResolve_QueueCostDoesNotGrowWithTheQueue
// 要求 14：重放一轮对队列的读取次数不随行数增长，回收不读未到期的行。桌面端每一条
// 写语句都是一次 BEGIN IMMEDIATE，与流式落库抢同一把写锁，所以写也不许超过每行一条。
func TestSyncOnce_GivenDeferredRowsThatNeverResolve_QueueCostDoesNotGrowWithTheQueue(t *testing.T) {
	one := replayCost(t, 1)
	five := replayCost(t, 5)

	assert.Equal(t, one.queries, five.queries, "读语句条数与队列行数无关")
	assert.Equal(t, 5, five.rowsRead, "重放把每一行读一次，回收一行未到期的都不读")
	assert.LessOrEqual(t, one.writes, 1)
	assert.LessOrEqual(t, five.writes, 5)
}

// TestReplayDeferred_GivenRowsThatLand_DequeuesThemInOneWrite 一轮里落地的暂缓行
// 一条删除语句出队，而不是每行一个写事务。
func TestReplayDeferred_GivenRowsThatLand_DequeuesThemInOneWrite(t *testing.T) {
	h := newHarness(t, true)
	for i := range 5 {
		seedDeferred(t, h, &inbound{
			Kind: "project", SyncID: fmt.Sprintf("child-%d", i), Version: int64(i + 1),
			Payload: json.RawMessage(fmt.Sprintf(`{"name":"Child %d","default_device_fingerprint":""}`, i)),
		}, h.nowMs)
	}
	h.inbound.resetCounters()
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Len(t, h.adapter.applied, 5)
	assert.Empty(t, h.inbound.rows, "落地的全部出队")
	assert.Equal(t, 1, h.inbound.writes, "五行出队只取一次写锁")
}

// TestGCLostChanges_GivenOnlyUnexpiredRows_ReadsNoneOfThem 要求 14：回收只读取过期行。
// 列表里躺着 50 条都没到期时，这一轮一行都不该读回来。
func TestGCLostChanges_GivenOnlyUnexpiredRows_ReadsNoneOfThem(t *testing.T) {
	h := newHarness(t, true)
	for i := range 50 {
		h.lost.rows = append(h.lost.rows, &syncqueue_entity.LostChange{
			ID: int64(i + 1), SyncAccountID: 7, EntityType: "project",
			EntitySyncID: fmt.Sprintf("p-%d", i), Reason: syncqueue_entity.ReasonOverwritten,
			Createtime: h.nowMs,
		})
	}
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Len(t, h.lost.rows, 50)
	assert.Equal(t, 0, h.lost.rowsRead)
}

// TestGCLostChanges_GivenTwoExpiredRows_DeletesThemInOneWrite 要求 14：过期的批量删。
func TestGCLostChanges_GivenTwoExpiredRows_DeletesThemInOneWrite(t *testing.T) {
	h := newHarness(t, true)
	expired := h.nowMs - TombstoneWindow.Milliseconds() - 1
	h.lost.rows = []*syncqueue_entity.LostChange{
		{ID: 1, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-old-1", Createtime: expired},
		{ID: 2, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-old-2", Createtime: expired},
		{ID: 3, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-fresh", Createtime: h.nowMs},
	}
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "p-fresh", h.lost.rows[0].EntitySyncID)
	assert.Equal(t, 1, h.lost.deletes)
}

// TestGCDeferred_GivenTwoExpiredRows_RecordsBothThenDeletesInOneWrite 要求 14：暂缓行
// 回收先记录丢失、再一条语句出队。
func TestGCDeferred_GivenTwoExpiredRows_RecordsBothThenDeletesInOneWrite(t *testing.T) {
	h := newHarness(t, true)
	expired := h.nowMs - TombstoneWindow.Milliseconds() - 1
	seedDeferred(t, h, &inbound{Kind: "gone-kind", SyncID: "c-1", Version: 1}, expired)
	seedDeferred(t, h, &inbound{Kind: "gone-kind", SyncID: "c-2", Version: 2}, expired)
	h.inbound.resetCounters()
	h.transport.pages = []*syncwire.PullPage{{NextCursor: 1}}

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	assert.Empty(t, h.inbound.rows)
	require.Len(t, h.lost.rows, 2)
	assert.Equal(t, syncqueue_entity.ReasonDiscarded, h.lost.rows[0].Reason)
	assert.Equal(t, syncqueue_entity.ReasonDiscarded, h.lost.rows[1].Reason)
	assert.Equal(t, 1, h.inbound.deletes)
}

// ── ② 30 秒轮询下行 ────────────────────────────────────────────────────────

// TestPull_AdvancesCursorAcrossRuns R3：下行按游标增量，游标持久化——下一轮从上次
// 停下的版本继续，不重复拉全量。
func TestPull_AdvancesCursorAcrossRuns(t *testing.T) {
	h := newHarness(t, true)
	h.transport.pages = []*syncwire.PullPage{{
		Items:      []syncwire.PullItem{{Kind: "project", SyncID: "p-1", Version: 11, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`)}},
		NextCursor: 11,
	}}
	ctx := context.Background()
	require.NoError(t, h.svc.SyncOnce(ctx))

	h.transport.pages = []*syncwire.PullPage{{NextCursor: 11}}
	require.NoError(t, h.svc.SyncOnce(ctx))

	// 第一轮：从 0 拉到那一条，然后补一次收尾空拉（R6a，见 resync_window_test.go）；
	// 第二轮：从 11 继续，第一页就是空的，不再补。
	assert.Equal(t, []int64{0, 11, 11}, h.transport.pulledAt, "第二轮从游标 11 继续")
	st, err := h.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(11), st.Cursor)
	assert.Equal(t, h.nowMs, st.LastSuccessAt)
}

// TestPull_GivenItemsOfUnknownKinds_DropsThemAndKeepsPulling 不认识的对象类型落不了地，
// 也不该进暂缓队列或「没能同步的改动」——那只会每一轮重试、30 天后再报一次失败；游标
// 照常越过它们（不论是改动还是删除），同一页里认识的行照常落地。
func TestPull_GivenItemsOfUnknownKinds_DropsThemAndKeepsPulling(t *testing.T) {
	h := newHarness(t, true)
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{
			{Kind: "unknown_kind", SyncID: "u-1", Version: 8, Payload: []byte(`{"name":"A"}`)},
			{Kind: "unknown_scoped_kind", SyncID: "u-2", Version: 9, ScopeSyncID: "u-1",
				AgentredFingerprint: "fp-1", Payload: []byte(`{"name":"B"}`)},
			{Kind: "unknown_kind", SyncID: "u-3", Version: 10, DeletedAt: 1},
			{Kind: "project", SyncID: "p-1", Version: 11, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`)},
		},
		NextCursor: 11,
	}}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx), "不认识的对象类型不该让这一轮失败")

	assert.Equal(t, []string{"p-1@A"}, h.adapter.applied, "同一页里认识的行照常落地")
	assert.Empty(t, h.inbound.rows, "不认识的对象类型不进暂缓队列")
	assert.Empty(t, h.lost.rows, "也不进「没能同步的改动」")
	st, err := h.svc.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(11), st.Cursor, "游标越过它们，下一轮不会再拉回来")
}

// TestPollIntervalIsThirtySeconds R3：下行按 30 秒周期轮询。
// TestBackoff_GrowsOnFailureAndResetsOnSuccess R7/R16：「同步失败**按退避重试**」。
// 轮询周期本身不变，退让体现在「失败后跳过几个周期」上——server 长时间不可达时
// 不该每 30 秒原样再撞一次，而设置里那条文案早就写着退避。
func TestBackoff_GrowsOnFailureAndResetsOnSuccess(t *testing.T) {
	var b backoff
	assert.True(t, b.due(), "没失败过就照常跑")

	b.fail()
	assert.False(t, b.due(), "第一次失败：跳过一个周期")
	assert.True(t, b.due())

	b.fail()
	assert.False(t, b.due())
	assert.False(t, b.due(), "第二次连续失败：退让窗口翻倍")
	assert.True(t, b.due())

	b.succeed()
	assert.True(t, b.due(), "成功即复位")

	for i := 0; i < 20; i++ {
		b.fail()
	}
	skipped := 0
	for !b.due() {
		skipped++
		require.Less(t, skipped, maxBackoffTicks+2, "退让有上限，不会退到永不重试")
	}
	assert.LessOrEqual(t, skipped, maxBackoffTicks)
}

func TestPollIntervalIsThirtySeconds(t *testing.T) {
	assert.Equal(t, 30*time.Second, PollInterval)
}

// ── ⑦ 超窗口设备先重同步 ───────────────────────────────────────────────────

// TestFlush_GivenResyncRequired_PullsSnapshotThenFiltersQueue R6a：超窗口设备的上行
// 被拒后先拉全量快照；队列里基版本为空的新建照常上行，基版本对不上的被拦下并以
// 「超时未上传」进 R5 列表。
func TestFlush_GivenResyncRequired_PullsSnapshotThenFiltersQueue(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-new"] = "Fresh"  // 离线期间新建：基版本为空
	h.adapter.rows["p-old"] = "Edited" // 离线期间改的旧行：基版本 4
	ctx := context.Background()

	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, errors.New("offline")
	}
	h.svc.NotifyLocalChange(ctx, LocalChange{
		Kind: "project", Op: OpCreate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-new"},
	})
	h.svc.NotifyLocalChange(ctx, LocalChange{
		Kind: "project", Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-old", SyncVersion: 4},
	})

	// 联网后 server 判超窗口：先重同步。快照里 p-old 已经被别人改到版本 9。
	attempted := 0
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		attempted++
		if attempted == 1 {
			return nil, localsync.ErrResyncRequired
		}
		out := make([]syncwire.PushResult, 0, len(items))
		for _, it := range items {
			out = append(out, syncwire.PushResult{
				SyncID: it.SyncID, Kind: it.Kind, Version: 20, Status: syncwire.PushStatusAccepted,
			})
		}
		return out, nil
	}
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "p-old", Version: 9, Payload: []byte(`{"name":"Theirs","default_device_fingerprint":""}`),
		}},
		NextCursor: 9,
	}, {NextCursor: 9}}

	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Equal(t, int64(0), h.transport.pulledAt[0], "先拉一份全量快照")
	last := h.transport.pushed[len(h.transport.pushed)-1]
	require.Len(t, last, 1)
	assert.Equal(t, "p-new", last[0].SyncID, "基版本为空的新建照常上行")
	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, "p-old", h.lost.rows[0].EntitySyncID)
	assert.Equal(t, syncqueue_entity.ReasonRejected, h.lost.rows[0].Reason, "对不上快照的那条以「超时未上传」进列表")
	assert.Equal(t, "Theirs", h.adapter.rows["p-old"], "快照为准")
}

// ── 冲突落记录（R4a/R5） ───────────────────────────────────────────────────

// TestFlush_GivenConflict_RecordsOverwrittenChange R4a/R5：基版本不符时本次上行照常
// 生效，被覆盖的那一版按「被覆盖」进列表，并记下来源设备。
func TestFlush_GivenConflict_RecordsOverwrittenChange(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Mine"
	h.transport.results = func(items []syncwire.PushItem) ([]syncwire.PushResult, error) {
		return []syncwire.PushResult{{
			SyncID: items[0].SyncID, Kind: items[0].Kind, Version: 12,
			Status: syncwire.PushStatusConflict, OverwrittenVersion: 11, OverwrittenOriginFingerprint: "fp-5",
		}}, nil
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 8},
	})

	require.Len(t, h.lost.rows, 1)
	assert.Equal(t, syncqueue_entity.ReasonOverwritten, h.lost.rows[0].Reason)
	assert.Equal(t, int64(11), h.lost.rows[0].BaseVersion)
	assert.Equal(t, "fp-5", h.lost.rows[0].OriginDevice)
	assert.Equal(t, int64(12), h.state.meta["project:p-1"].SyncVersion, "本次上行照常生效")
}

// TestSyncOnce_GivenRowsFromBeforeLogin_ClaimsThemAndUploadsOnce R12a：登录前已有的
// 行（还不属于任何账号）在登录后归入当前账号，并带着自己那个同步标识正常上行。
// 不做这一步的话，一个先用后登录的用户要挨个去碰每一行才能把工作区带上云。
func TestSyncOnce_GivenRowsFromBeforeLogin_ClaimsThemAndUploadsOnce(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-old"] = "登录前建的项目"
	h.state.unowned["project"] = []syncstate_repo.ClaimedRow{{SyncID: "p-old"}}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx))

	require.Len(t, h.transport.pushed, 1)
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, "p-old", h.transport.pushed[0][0].SyncID)
	assert.Equal(t, int64(0), h.transport.pushed[0][0].BaseVersion, "server 没见过它，按新建走（R4a）")
	assert.Equal(t, int64(7), h.state.claimedBy["project:p-old"], "行归入当前账号")

	// 第二轮：已经归属了，不再重复认领、也不再重复上行。
	require.NoError(t, h.svc.SyncOnce(ctx))
	assert.Len(t, h.transport.pushed, 1)
	assert.Empty(t, h.outbound.rows)
}

// TestClaimForCurrentAccount_GivenClaimedProject_RequeuesItsRefHolders 项目刚被认领
// （它此前没有同步标识）时，**引用它的那些行**要跟着重发一次。
//
// 它们上行时项目还没有标识，引用只能写成空串：server 上那份因此是不属于任何项目的
// 孤儿成员行（web 控制台的项目成员清单靠引用归集，孤儿行一个都不显示——「这个项目
// 还没有成员」）。而它们在本机已经同步过（版本非 0），不会再自己上行，也不是认领的
// 对象（它们早就属于这个账号了）。认领是它们唯一能被重发的机会。
func TestClaimForCurrentAccount_GivenClaimedProject_RequeuesItsRefHolders(t *testing.T) {
	h := newHarness(t, true)
	// 真项目适配器：重发名单由它报出（认领本身也走它）。
	h.svc.adapters[syncwire.KindProject] = projectAdapter{}
	h.state.unowned[syncwire.KindProject] = []syncstate_repo.ClaimedRow{{SyncID: "p-legacy"}}
	// 本机 11 就是 "p-legacy" 那一行的自增主键。重发名单由项目适配器自己拿同步标识
	// 去查（与 dependents / children 同一个形状）。
	h.state.ids["project:p-legacy"] = 11

	ctrl := gomock.NewController(t)
	members := mock_project_repo.NewMockProjectAgentRepo(ctrl)
	members.EXPECT().ListByProject(gomock.Any(), int64(11)).Return([]*project_entity.ProjectAgent{{
		ID: 21, ProjectID: 11, AgentID: 2,
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pa-1", SyncVersion: 43},
	}}, nil)
	project_repo.RegisterProjectAgent(members)

	locations := mock_project_location_repo.NewMockProjectLocationRepo(ctrl)
	locations.EXPECT().ListByProject(gomock.Any(), int64(11)).Return([]*project_location_entity.ProjectLocation{{
		ID: 31, ProjectID: 11, DeviceFingerprint: "fp-builder", Path: "/srv/repo",
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "pl-1", SyncVersion: 12},
	}}, nil)
	project_location_repo.RegisterProjectLocation(locations)

	// 审阅模块并入同步组之后，名下审阅也在重发名单里（载荷的 project_sync_id 在
	// 项目还没有标识时只能写成空串）。这条用例只关心成员 / 路径 / 子项目，返回空。
	reviews := mock_review_repo.NewMockReviewRepo(ctrl)
	reviews.EXPECT().ListUntombstonedByProject(gomock.Any(), int64(11)).Return(nil, nil)
	review_repo.RegisterReview(reviews)

	// 子项目：父项目还没有标识时，它上行只能把 parent_sync_id 写成空串。
	children := mock_project_repo.NewMockProjectRepo(ctrl)
	children.EXPECT().ListByParent(gomock.Any(), int64(11)).Return([]*project_entity.Project{{
		ID: 41, ParentID: 11, Name: "grayeye-server",
		SyncMeta: syncmeta_entity.SyncMeta{SyncID: "p-child", SyncVersion: 14},
	}}, nil)
	project_repo.RegisterProject(children)

	require.NoError(t, h.svc.claimForCurrentAccount(context.Background(), 7, nil))

	bySyncID := map[string]*syncqueue_entity.OutboundQueueItem{}
	for _, row := range h.outbound.rows {
		bySyncID[row.EntitySyncID] = row
	}
	member, ok := bySyncID["pa-1"]
	require.True(t, ok, "成员关系跟着项目一起重发")
	assert.Equal(t, syncwire.KindProjectAgent, member.EntityType)
	assert.Equal(t, int64(43), member.BaseVersion,
		"基版本是它在本机那一版：server 才把它当一次更新，而不是把别人的版本盖掉")

	location, ok := bySyncID["pl-1"]
	require.True(t, ok, "路径记录同理：它的自然键一半就是项目标识")
	assert.Equal(t, syncwire.KindProjectLocation, location.EntityType)
	assert.Equal(t, int64(12), location.BaseVersion)

	// 子项目：父项目还没有标识时，它上行只能把 parent_sync_id 写成空串，server 上
	// 就这样被落成了**顶层项目**——控制台的项目树里那一层父子关系整个消失，挂在
	// 父项目上的成员也就继承不到子项目（「这个项目还没有成员」）。父项目拿到标识
	// 之后不重发一次，这个层级永远接不回去。
	child, ok := bySyncID["p-child"]
	require.True(t, ok, "子项目跟着父项目一起重发，parent_sync_id 这次才写得出来")
	assert.Equal(t, syncwire.KindProject, child.EntityType)
	assert.Equal(t, int64(14), child.BaseVersion,
		"基版本是它在本机那一版：server 收到的是一次更新，不是一条新建")
}

// TestSyncOnce_GivenManyRowsFromBeforeLogin_ClaimsThemInOneWrite 要求 15：同一 kind
// 的认领入队是一次批量写入。此前 claimForCurrentAccount 对每一行都单独调用一次
// enqueue,而 enqueue 又是逐行 Create——5 个还没归属账号的项目就是 5 次独立的
// BEGIN IMMEDIATE。
func TestSyncOnce_GivenManyRowsFromBeforeLogin_ClaimsThemInOneWrite(t *testing.T) {
	h := newHarness(t, true)
	for i := range 5 {
		syncID := fmt.Sprintf("p-old-%d", i)
		h.adapter.rows[syncID] = "Project " + syncID
		h.state.unowned["project"] = append(h.state.unowned["project"], syncstate_repo.ClaimedRow{SyncID: syncID})
	}
	ctx := context.Background()

	require.NoError(t, h.svc.SyncOnce(ctx))

	require.Len(t, h.transport.pushed, 1)
	assert.Len(t, h.transport.pushed[0], 5, "五行都跟着这一轮一起上行")
	assert.Equal(t, 1, h.outbound.writes, "同一 kind 的认领入队只取一次写锁,不随行数增长")
}

// TestFlush_GivenDownlinkBetweenEditAndPush_CarriesEditTimeBaseVersion R4a/决策 27：
// 上行带的基版本是「本端**编辑时**见到的那一版」——入队时记下的那个，而不是推送时
// 重新读一遍行上的版本。编辑与出队之间落了一次他端下行时，后者恰好等于当前版本，
// server 判不出冲突，R5 的「被覆盖」永不写——那正是决策 27 要兜住的场景。
func TestFlush_GivenDownlinkBetweenEditAndPush_CarriesEditTimeBaseVersion(t *testing.T) {
	h := newHarness(t, true)
	h.svc.transport = nil // 先只入队，不推送
	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 5},
	})
	require.Len(t, h.outbound.rows, 1)
	require.Equal(t, int64(5), h.outbound.rows[0].BaseVersion)

	// 他端的一次更新在这中间落地：行上的 SyncVersion 已经被推到了 server 分配的 9。
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 9}
	h.adapter.loadFn = func(syncID string) (*outbound, error) {
		return &outbound{SyncID: syncID, UpdatedAt: 2,
			Payload: []byte(`{"name":"Mine","default_device_fingerprint":""}`)}, nil
	}
	h.svc.transport = h.transport

	require.NoError(t, h.svc.SyncOnce(context.Background()))

	require.Len(t, h.transport.pushed, 1)
	assert.Equal(t, int64(5), h.transport.pushed[0][0].BaseVersion,
		"带的是编辑时那一版，server 才判得出这次编辑被他端覆盖过")
}

// TestRestoreLostChange_GivenTombstonedTarget_RefusesAndOffersRecreate R5a：恢复的
// 目标已被删除时明确失败、不复活；「按这份内容新建」分配新的同步标识正常上行。
func TestRestoreLostChange_GivenTombstonedTarget_RefusesAndOffersRecreate(t *testing.T) {
	h := newHarness(t, true)
	h.lost.rows = []*syncqueue_entity.LostChange{{
		ID: 1, SyncAccountID: 7, EntityType: "project", EntitySyncID: "p-1",
		Reason: syncqueue_entity.ReasonRejected, PayloadJSON: `{"name":"Alpha","default_device_fingerprint":""}`,
	}}
	h.state.meta["project:p-1"] = syncmeta_entity.SyncMeta{SyncID: "p-1", SyncVersion: 9, SyncDeletedAt: 1}
	ctx := context.Background()

	outcome, err := h.svc.RestoreLostChange(ctx, 1)
	require.NoError(t, err)
	assert.True(t, outcome.TargetDeleted, "恢复不会让被删除的对象回来")
	assert.False(t, outcome.Restored)
	assert.NotContains(t, h.adapter.rows, "p-1")

	require.NoError(t, h.svc.RecreateFromLostChange(ctx, 1))
	require.Len(t, h.adapter.applied, 1)
	newSyncID := h.transport.pushed[0][0].SyncID
	assert.NotEqual(t, "p-1", newSyncID, "新建分配的是一个新的同步标识")
	assert.Empty(t, h.lost.rows, "处理完就从列表里消失")
}

// TestBuildPushItem_GivenPayloadWithLocalID_SkipsItem R2 的守卫断言：载荷里混进本地
// 自增 ID 时这一条根本发不出去。
func TestBuildPushItem_GivenPayloadWithLocalID_SkipsItem(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.loadFn = func(syncID string) (*outbound, error) {
		return &outbound{SyncID: syncID, Payload: []byte(`{"name":"x","parent_id":7}`)}, nil
	}

	h.svc.NotifyLocalChange(context.Background(), LocalChange{
		Kind: "project", Op: OpUpdate, Meta: syncmeta_entity.SyncMeta{SyncID: "p-1"},
	})

	assert.Empty(t, h.transport.pushed, "带本地自增 ID 的载荷不上行")
	assert.Empty(t, h.outbound.rows, "也不会永远堵在队列里")
}

// ── 换账号：本机的行归入当前账号（规格 2026-09-04）─────────────────────────────
//
// 此前这些行留在本机、一个字节也不上行（R13a），而四个域的读取都不带账号条件，
// 于是界面上列着上一个账号的项目、web 控制台却没有它们——两边对不上，而设置里
// 待同步是 0、没有任何错误可循。

// TestSyncOnce_GivenRowOfAnotherAccount_ClaimsItAndUploads 决策 1 与决策 2：属于
// 上一个账号的存活行归入当前账号、版本号清零、按新建上行。
func TestSyncOnce_GivenRowOfAnotherAccount_ClaimsItAndUploads(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.adapter.rows["p-from-a"] = "Alpha"
	h.state.meta["project:p-from-a"] = syncmeta_entity.SyncMeta{
		SyncID: "p-from-a", SyncAccountID: 7, SyncVersion: 900,
	}
	require.NoError(t, h.svc.saveCursor(ctx, cursorState{AccountID: 7, Cursor: 900}))

	h.row.ServerUserID = 8 // 换账号：(serverA, 8) 在替身里解成本地账号 8

	require.NoError(t, h.svc.SyncOnce(ctx))

	require.Len(t, h.transport.pushed, 1)
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, "p-from-a", h.transport.pushed[0][0].SyncID, "带着自己原有的同步标识过去")
	assert.Zero(t, h.transport.pushed[0][0].BaseVersion,
		"上一个账号的版本号不是这个账号的基版本：按 R4a 当新建（决策 2）")
	assert.Equal(t, int64(8), h.state.meta["project:p-from-a"].SyncAccountID, "归属改成当前账号")
}

// TestSyncOnce_GivenSoftDeletedRowOfAnotherAccount_DoesNotClaimIt 决策 3：本机已软删
// 的行不收。给一个账号推它从没有过的墓碑会按 R6 永久占掉那个同步标识；而那条删除
// 本身是欠着**上一个**账号的债，必须留在它名下等它登回来。
func TestSyncOnce_GivenSoftDeletedRowOfAnotherAccount_DoesNotClaimIt(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	h.state.meta["project:p-dead"] = syncmeta_entity.SyncMeta{
		SyncID: "p-dead", SyncAccountID: 7, SyncVersion: 900,
	}
	h.state.softDeleted["project:p-dead"] = true
	require.NoError(t, h.svc.saveCursor(ctx, cursorState{AccountID: 7, Cursor: 900}))

	h.row.ServerUserID = 8

	require.NoError(t, h.svc.SyncOnce(ctx))

	assert.Empty(t, h.transport.pushed, "一条新账号从没有过的墓碑不该被推上去")
	got := h.state.meta["project:p-dead"]
	assert.Equal(t, int64(7), got.SyncAccountID, "债务留在原账号名下")
	assert.Equal(t, int64(900), got.SyncVersion,
		"版本号是 ListUnsyncedTombstones 认「server 见过这一行」的唯一凭据，清掉它等于静默擦掉这条删除")
}

// TestSyncOnce_GivenLLMProviderOfAnotherAccount_ClaimsIt 决策 6 的守卫：凭据类型
// **不**被排除在跨账号认领之外。api_key 就在 llm_provider 的同步载荷里，因此它跟着
// 一起过账号边界——这是明确选择，不是疏漏，后来的人不该把它当成漏洞「顺手修掉」。
func TestSyncOnce_GivenLLMProviderOfAnotherAccount_ClaimsIt(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	providers := newFakeAdapter(syncwire.KindLLMProvider)
	providers.rows["prov-1"] = "OpenAI"
	h.svc.adapters[syncwire.KindLLMProvider] = providers
	h.state.meta[syncwire.KindLLMProvider+":prov-1"] = syncmeta_entity.SyncMeta{
		SyncID: "prov-1", SyncAccountID: 7, SyncVersion: 42,
	}

	h.row.ServerUserID = 8

	require.NoError(t, h.svc.SyncOnce(ctx))

	require.Len(t, h.transport.pushed, 1)
	require.Len(t, h.transport.pushed[0], 1)
	assert.Equal(t, syncwire.KindLLMProvider, h.transport.pushed[0][0].Kind)
	assert.Equal(t, "prov-1", h.transport.pushed[0][0].SyncID)
}
