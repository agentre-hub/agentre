package sync_svc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/project_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncmeta_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/syncqueue_entity"
	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/internal/repository/project_repo"
	"github.com/agentre-hub/agentre/internal/repository/project_repo/mock_project_repo"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// newerSyncVersion 是恢复检查时 healthz 报告的又一个版本：由当前版本推导，升版本时永远不会与它相等。
const newerSyncVersion = syncwire.ContractVersion + "-newer"

// otherSyncVersion 是 server 报告的另一个同步契约版本:由当前版本推导,升版本时永远不会与它相等。
const otherSyncVersion = syncwire.ContractVersion + "-other"

// versionGateTransport 给 fakeTransport 接上引擎消费的版本状态口。
type versionGateTransport struct {
	*fakeTransport
	mu       sync.Mutex
	mismatch *syncwire.VersionMismatch
	next     *syncwire.VersionMismatch
	checkErr error
	checks   int
}

func (v *versionGateTransport) SyncVersionMismatch() *syncwire.VersionMismatch {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.mismatch == nil {
		return nil
	}
	cp := *v.mismatch
	return &cp
}

func (v *versionGateTransport) CheckSyncVersion(context.Context) (*syncwire.VersionMismatch, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.checks++
	if v.checkErr != nil {
		return nil, v.checkErr
	}
	v.mismatch = v.next
	if v.next == nil {
		return nil, nil
	}
	cp := *v.next
	return &cp, nil
}

func (v *versionGateTransport) setPaused(paused bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.mismatch, v.next = nil, nil
	if paused {
		m := &syncwire.VersionMismatch{ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion}
		v.mismatch, v.next = m, m
	}
}

var errMismatchSeen = errors.New("version mismatch")

// errAsMismatch 把「链上有版本不一致」折成一个哨兵，供 require.ErrorIs 断言。
func errAsMismatch(err error) error {
	var mismatch *syncwire.VersionMismatchError
	if errors.As(err, &mismatch) {
		return errMismatchSeen
	}
	return err
}

func (v *versionGateTransport) checkCount() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checks
}

func withVersionGate(h *harness, mismatch *syncwire.VersionMismatch) *versionGateTransport {
	gate := &versionGateTransport{fakeTransport: h.transport, mismatch: mismatch, next: mismatch}
	h.svc.transport = gate
	return gate
}

func TestSyncOnce_GivenPaused_RechecksHealthzBeforeDoingAnySyncWork(t *testing.T) {
	h := newHarness(t, true)
	gate := withVersionGate(h, &syncwire.VersionMismatch{ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion})

	// 仍然不同：这一轮一行都不发，展示的版本更新为最新一次 healthz 的答案。
	gate.next = &syncwire.VersionMismatch{ServerVersion: newerSyncVersion, ClientVersion: syncwire.ContractVersion}
	err := h.svc.SyncOnce(context.Background())
	require.Error(t, err)
	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.Equal(t, newerSyncVersion, mismatch.ServerVersion)
	assert.Equal(t, 1, gate.checkCount())
	assert.Empty(t, h.transport.pushed)
	assert.Empty(t, h.transport.pulledAt)

	status, err := h.svc.Status(context.Background())
	require.NoError(t, err)
	require.NotNil(t, status.VersionMismatch)
	assert.Equal(t, newerSyncVersion, status.VersionMismatch.ServerVersion)
	assert.Equal(t, syncwire.ContractVersion, status.VersionMismatch.ClientVersion)

	// healthz 够不着：网络错误，保留暂停和上一次已知版本，不冒充新的版本不一致。
	gate.checkErr = ErrVersionNetworkForTest
	err = h.svc.SyncOnce(context.Background())
	require.ErrorIs(t, err, ErrVersionNetworkForTest)
	assert.Equal(t, 2, gate.checkCount())
	assert.Empty(t, h.transport.pulledAt)
	status, err = h.svc.Status(context.Background())
	require.NoError(t, err)
	require.NotNil(t, status.VersionMismatch)
	assert.Equal(t, newerSyncVersion, status.VersionMismatch.ServerVersion)

	// healthz 一致：清掉暂停，这一轮照常跑。
	gate.checkErr = nil
	gate.next = nil
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	assert.Equal(t, 3, gate.checkCount())
	assert.NotEmpty(t, h.transport.pulledAt, "recovery without a restart runs that round normally")
	status, err = h.svc.Status(context.Background())
	require.NoError(t, err)
	assert.Nil(t, status.VersionMismatch)
}

var ErrVersionNetworkForTest = errors.New("healthz down")

// 账号通道的信号不能把恢复检查变成请求风暴：暂停期间由通道触发的 SyncOnce 不敲
// healthz；轮询 / 用户「立即重试」仍按既有节奏检查。
func TestAccountChannelSignal_WhilePaused_DoesNotStormHealthz(t *testing.T) {
	h := newHarness(t, true)
	gate := withVersionGate(h, &syncwire.VersionMismatch{ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion})

	for i := 0; i < 10; i++ {
		h.svc.syncOnceForSignal(context.Background(), "signal")
	}
	assert.Zero(t, gate.checkCount(), "channel signals do not drive recovery")
	assert.Empty(t, h.transport.pulledAt)

	require.Error(t, h.svc.SyncOnce(context.Background()))
	assert.Equal(t, 1, gate.checkCount(), "the existing retry rhythm still asks healthz")
}

// 下行页里遇到版本不一致：这一页的游标不前进、这一条也不进暂缓队列；恢复后同一
// 条会重新投递并正常落地（头像也一起取到）。
func TestPull_GivenVersionMismatch_ThenCursorAndDeferredQueueStayPut(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	stopped := &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
		ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion,
	}}

	page := &syncwire.PullPage{
		Items: []syncwire.PullItem{{
			Kind: syncwire.KindProject, SyncID: "p-1", Version: 9,
			Payload: []byte(`{"name":"Remote","default_device_fingerprint":""}`),
		}},
		NextCursor: 9,
	}
	h.transport.pages = []*syncwire.PullPage{page, page}
	calls := 0
	h.adapter.applyFn = func(*inbound) error {
		calls++
		if calls == 1 {
			return stopped
		}
		return nil
	}

	err := h.svc.SyncOnce(context.Background())
	require.Error(t, err)
	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, err, &mismatch)

	st, err := h.svc.loadCursor(context.Background(), 7)
	require.NoError(t, err)
	assert.Equal(t, int64(0), st.Cursor, "the page cursor must not advance past an item the mismatch stopped")
	assert.Empty(t, h.inbound.rows, "a mismatch is not an item failure and must not be deferred")
	assert.NotContains(t, h.state.meta, "project:p-1", "no row metadata is saved for the stopped item")

	// 恢复后同一页重新来一遍，这一条正常落地。
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	assert.Len(t, h.adapter.applied, 1)
	assert.Equal(t, int64(9), h.state.meta["project:p-1"].SyncVersion)
}

// 上行遇到版本不一致：出站队列原样留着，等恢复后同一条再发。
func TestPush_GivenVersionMismatch_ThenQueueIsNotDropped(t *testing.T) {
	h := newHarness(t, true)
	h.adapter.rows["p-1"] = "Local"
	require.NoError(t, h.outbound.Create(context.Background(), &syncqueue_entity.OutboundQueueItem{
		SyncAccountID: 7, EntityType: syncwire.KindProject, LocalID: 1,
		EntitySyncID: "p-1", Op: OpCreate, BaseVersion: 0, QueuedAt: h.nowMs,
	}))

	withVersionGate(h, nil)
	h.transport.results = func([]syncwire.PushItem) ([]syncwire.PushResult, error) {
		return nil, &syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
			ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion,
		}}
	}

	err := h.svc.SyncOnce(context.Background())
	require.Error(t, err)
	require.Len(t, h.outbound.rows, 1, "the queued change stays put")
	require.Len(t, h.transport.pushed, 1, "this first call is the one that discovered the mismatch")

	h.transport.results = nil
	require.NoError(t, h.svc.SyncOnce(context.Background()))
	require.Len(t, h.transport.pushed, 2, "the same item is retried after recovery")
	assert.Empty(t, h.outbound.rows)
}

// 本机路径上报串行化：第一份快照卡在网络里时路径变了，第二份必须等第一份走完才
// 读路径，最后送到 server 的一定是最新那份。
//
// synctest.Wait 返回时，第二份一定已经停在等待上（而不是还没被调度到）：少了串行化，
// 它此刻已经读过路径、也进了网络请求。
func TestReportLocalPathsOnce_SerializesTheWholeReadSendSaveSequence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, true)
		repo := mock_project_repo.NewMockProjectRepo(gomock.NewController(t))
		project_repo.RegisterProject(repo)
		path, reads := "/work/old", 0
		repo.EXPECT().List(gomock.Any()).DoAndReturn(func(context.Context) ([]*project_entity.Project, error) {
			reads++
			return []*project_entity.Project{{Path: path, SyncMeta: syncmeta_entity.SyncMeta{SyncID: "p-1"}}}, nil
		}).AnyTimes()
		transport := &blockingLocalPathTransport{release: make(chan struct{})}
		h.svc.transport = transport

		done := make(chan error, 2)
		go func() { done <- h.svc.reportLocalPathsOnce(context.Background()) }()
		synctest.Wait()
		path = "/work/new"
		go func() { done <- h.svc.reportLocalPathsOnce(context.Background()) }()
		synctest.Wait()
		assert.Equal(t, 1, reads, "第一份走完之前，第二份不许读路径")
		assert.Len(t, transport.reports, 1)
		assert.True(t, h.svc.syncing.TryLock(), "等待与网络请求期间都不占着同步锁")
		h.svc.syncing.Unlock()

		close(transport.release)
		require.NoError(t, <-done)
		require.NoError(t, <-done)
		require.Len(t, transport.reports, 2)
		assert.Equal(t, "/work/old", transport.reports[0][0].Path)
		assert.Equal(t, "/work/new", transport.reports[1][0].Path, "the last snapshot sent must be the newest")
	})
}

// 等待也要尊重 ctx：第一份卡住时，取消第二份的 ctx 就让它返回，而且它什么都没读、没发。
func TestReportLocalPathsOnce_GivenCanceledContext_WhileAnotherReportRuns_ThenReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t, true)
		registerProjects(t, []*project_entity.Project{projectRow("p-1", "/work/old", false)})
		transport := &blockingLocalPathTransport{release: make(chan struct{})}
		h.svc.transport = transport

		first := make(chan error, 1)
		go func() { first <- h.svc.reportLocalPathsOnce(context.Background()) }()
		synctest.Wait()
		ctx, cancel := context.WithCancel(context.Background())
		second := make(chan error, 1)
		go func() { second <- h.svc.reportLocalPathsOnce(ctx) }()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-second, context.Canceled)
		assert.Len(t, transport.reports, 1)

		close(transport.release)
		require.NoError(t, <-first)
	})
}

// blockingLocalPathTransport 让第一次上报卡住，直到 release 关闭。
type blockingLocalPathTransport struct {
	*fakeTransport
	mu      sync.Mutex
	reports [][]syncwire.LocalPathItem
	release chan struct{}
}

func (b *blockingLocalPathTransport) ReportLocalPaths(_ context.Context, items []syncwire.LocalPathItem) error {
	b.mu.Lock()
	b.reports = append(b.reports, append([]syncwire.LocalPathItem(nil), items...))
	first := len(b.reports) == 1
	b.mu.Unlock()
	if first {
		<-b.release
	}
	return nil
}

// 重建被版本不一致打断时，下一轮接着拉完快照，再把 server 不认识的本地行重推。
// 待续标记落库，所以进程重启也不会把它忘掉。
func TestRebase_GivenMismatchMidSnapshot_ThenTheNextRoundFinishesIt(t *testing.T) {
	h := newHarness(t, true)
	withVersionGate(h, nil)
	ctx := context.Background()
	h.adapter.rows["p-mine"] = "only local"
	h.state.meta["project:p-mine"] = syncmeta_entity.SyncMeta{
		SyncID: "p-mine", SyncAccountID: 7, SyncVersion: 500,
	}
	require.NoError(t, h.svc.saveCursor(ctx, cursorState{AccountID: 7, Cursor: 500}))

	remote := &syncwire.PullPage{
		Items: []syncwire.PullItem{{
			Kind: syncwire.KindProject, SyncID: "p-remote", Version: 2,
			Payload: []byte(`{"name":"remote","default_device_fingerprint":""}`),
		}},
		NextCursor: 2,
	}
	h.transport.pullErrs = []error{
		localsync.ErrCursorUnknown,
		nil,
		&syncwire.VersionMismatchError{VersionMismatch: syncwire.VersionMismatch{
			ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion,
		}},
	}
	h.transport.pages = []*syncwire.PullPage{remote}

	err := h.svc.SyncOnce(ctx)
	require.Error(t, err)
	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	pending, err := h.svc.loadRebasePending(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), pending, "the interrupted rebuild must be resumed next round")

	// 恢复后：接着把快照拉完，收工前把 server 不认识的本地行重推。
	h.transport.pages = []*syncwire.PullPage{remote, {NextCursor: 2}}
	require.NoError(t, h.svc.SyncOnce(ctx))

	pending, err = h.svc.loadRebasePending(ctx)
	require.NoError(t, err)
	assert.Zero(t, pending)
	require.NotEmpty(t, h.transport.pushed)
	assert.Contains(t, pushedSyncIDs(h.transport.pushed[0]), "p-mine")
	assert.Zero(t, h.transport.pushed[0][0].BaseVersion)
	assert.Equal(t, int64(2), h.state.meta["project:p-remote"].SyncVersion)
}
