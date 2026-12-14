package daemon

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

func (r *versionRig) assertPaused() {
	r.t.Helper()
	_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
	requireVersionRefusal(r.t, err)
	_, ok := r.daemon.engineSnapshot.ResolveEngineProfile("eng-plan")
	assert.False(r.t, ok)
	_, ok = r.daemon.state.Snapshot().LookupProvider(accountKey)
	assert.False(r.t, ok)
}

func (r *versionRig) assertRunning() {
	r.t.Helper()
	_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
	require.NoError(r.t, err)
	_, ok := r.daemon.engineSnapshot.ResolveEngineProfile("eng-plan")
	assert.True(r.t, ok)
	_, ok = r.daemon.state.Snapshot().LookupProvider(accountKey)
	assert.True(r.t, ok)
}

func (r *versionRig) waitFor(path string, n int) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.server.count(path) >= n }, 5*time.Second, 2*time.Millisecond, path)
}

// startRelay 起真的中继链路与它的重连触发，等第一次连上触发的快照与情况上报都落地。
func (r *versionRig) startRelay() (drop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r.t.Cleanup(cancel)
	r.daemon.startEngineSnapshotPulls(ctx)
	go func() { _ = r.daemon.hub.Run(ctx) }()
	conn := <-r.server.relays
	r.waitFor(syncwire.PathEngineSnapshot, 1)
	r.settleReport(1) // 连上报一次，应用快照后的检查又报一次
	return func() {
		r.t.Helper()
		require.NoError(r.t, conn.Close())
		select {
		case conn = <-r.server.relays:
		case <-time.After(10 * time.Second):
			r.t.Fatal("the relay did not reconnect")
		}
	}
}

// Given 暂停，When 中继重连而版本仍不同，Then 只有一次 healthz；版本相同后再重连，Then 一次
// healthz、一次快照、补报一次情况，账号数据与租约恢复，不用重启。
func TestSyncVersion_WhenTheRelayReconnects_ThenOneHealthCheckDecidesAndRecoveryPullsTheSnapshotFirst(t *testing.T) {
	r := newVersionRig(t)
	drop := r.startRelay()
	r.pause()
	collected := r.collected.Load()

	drop()
	r.waitFor(healthPath, 1)
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx)) // 排在重连那次之后：它已经做完了
	assert.Equal(t, []string{"/v1/relay/daemon", healthPath, healthPath}, r.server.take(), "the second check is this test's own Pull")
	assert.Equal(t, collected, r.collected.Load(), "a paused reconnect collects nothing to upload")
	r.assertPaused()

	r.server.setVersion(syncwire.ContractVersion)
	defer r.settleReport(r.reports())
	drop()
	r.waitFor(syncwire.PathDeviceFacts, 1)
	assert.Equal(t, []string{"/v1/relay/daemon", healthPath, syncwire.PathEngineSnapshot, syncwire.PathDeviceFacts}, r.server.take())
	r.assertRunning()
}

// signalChannel 依次交出几帧账号信号，然后关闭。
type signalChannel struct {
	frames chan []byte
	done   chan struct{}
}

func (c *signalChannel) ReadPayload() ([]byte, error) {
	frame, ok := <-c.frames
	if !ok {
		return nil, io.EOF
	}
	return frame, nil
}
func (*signalChannel) WritePayload([]byte) error { return nil }
func (*signalChannel) Close() error              { return nil }
func (c *signalChannel) Done() <-chan struct{}   { return c.done }

func (r *versionRig) signal(n int) {
	r.t.Helper()
	channel := &signalChannel{frames: make(chan []byte, n), done: make(chan struct{})}
	for i := range n {
		channel.frames <- accountSyncVersionFrame(r.t, uint64(i+1))
	}
	close(channel.frames)
	r.daemon.serveAccountSignal(r.ctx, channel)
}

// Given 暂停，When 账号信号到达而版本仍不同，Then 只有一次 healthz（一串信号怎么合并见
// enginesnapshot 的用例）；版本相同之后的一个信号就恢复。
func TestSyncVersion_WhenAnAccountSignalArrives_ThenItChecksOnceAndRecoversWhenEqual(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	r.pause()

	r.signal(1)
	r.waitFor(healthPath, 1)
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
	assert.LessOrEqual(t, len(r.server.take()), 2, "the signal's check, and this test's own Pull")
	r.assertPaused()

	r.server.setVersion(syncwire.ContractVersion)
	defer r.settleReport(r.reports())
	r.signal(1)
	r.waitFor(syncwire.PathDeviceFacts, 1)
	assert.Equal(t, []string{healthPath, syncwire.PathEngineSnapshot, syncwire.PathDeviceFacts}, r.server.take())
	r.assertRunning()
}

// Given 中继一直连着、也没有账号信号，When 只有 server 的版本变了，Then 设备情况的检查周期就
// 能恢复：每一拍最多一次 healthz，不采集；恢复后补报情况。没有暂停时这一拍照常检查情况。
func TestSyncVersion_WhenOnlyTheServerVersionChanges_ThenTheFactsCheckRecovers(t *testing.T) {
	r := newVersionRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	tick := make(chan time.Time)
	stopped := make(chan struct{})
	go func() { defer close(stopped); r.daemon.runAccountChecks(ctx, tick) }()
	t.Cleanup(func() { cancel(); <-stopped })

	r.pull()
	before := r.reports()
	tick <- time.Now()
	r.settleReport(before)
	r.pause()
	collected := r.collected.Load()

	for n := 1; n <= 3; n++ {
		tick <- time.Now()
		r.waitFor(healthPath, n)
	}
	assert.Equal(t, []string{healthPath, healthPath, healthPath}, r.server.take())
	assert.Equal(t, collected, r.collected.Load())
	r.assertPaused()

	r.server.setVersion(syncwire.ContractVersion)
	defer r.settleReport(r.reports())
	tick <- time.Now()
	r.waitFor(syncwire.PathDeviceFacts, 1)
	assert.Equal(t, []string{healthPath, syncwire.PathEngineSnapshot, syncwire.PathDeviceFacts}, r.server.take())
	r.assertRunning()
}

// 连不上、healthz 不健康、快照拉不到或又被 426 拒绝，都不解除暂停；网络失败也不会开始暂停。
func TestSyncVersion_GivenRecoveryIsNotComplete_ThenItStaysPausedAndDataIsNotUsed(t *testing.T) {
	for name, broken := range map[string]struct {
		apply func(*versionServer)
		want  []string
	}{
		"the server is down":         {func(s *versionServer) { s.down = true }, []string{healthPath}},
		"health is down":             {func(s *versionServer) { s.fail = healthPath }, []string{healthPath}},
		"the snapshot is down":       {func(s *versionServer) { s.fail = syncwire.PathEngineSnapshot }, []string{healthPath, syncwire.PathEngineSnapshot}},
		"the version is missing":     {func(s *versionServer) { s.version = "" }, []string{healthPath}},
		"the version is not trimmed": {func(s *versionServer) { s.version = syncwire.ContractVersion + " " }, []string{healthPath}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newVersionRig(t)
			r.pull()
			_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			require.NoError(t, err)
			r.pause()
			before := r.stateFile()
			r.server.setVersion(syncwire.ContractVersion)
			r.server.set(broken.apply)

			require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))

			assert.Equal(t, broken.want, r.server.take())
			_, ok := r.daemon.engineSnapshot.ResolvePinnedEngineProfile("eng-plan")
			assert.False(t, ok)
			_, err = r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			assert.NotNil(t, rpcerror.AsSyncVersionMismatch(err), "%v", err)
			assert.Equal(t, before, r.stateFile())
			assert.Empty(t, r.server.take())
		})
	}

	t.Run("a network failure does not start a pause", func(t *testing.T) {
		r := newVersionRig(t)
		r.pull()
		r.server.set(func(s *versionServer) { s.down = true })
		require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
		_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
		require.ErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
		_, err = r.daemon.deviceFacts.Refresh(r.ctx)
		require.NoError(t, err)
		r.server.set(func(s *versionServer) { s.down = false })
		r.assertRunning()
	})
}

// 核对发出之后又有一个「不一致」到达：这次核对答的「相同」可能更旧，拉到的快照也不落地。
func TestSyncVersion_GivenAMismatchArrivesAfterTheCheckWasSent_ThenTheStaleCheckDoesNotRecover(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	releaseLease := r.server.hold(syncwire.PathProviderLease)
	defer releaseLease()
	leased := make(chan error, 1)
	r.server.setVersion(otherVersion) // 这个租约请求会被拒绝，只是答得晚
	go func() {
		_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
		leased <- err
	}()
	r.server.waitArrived(t, syncwire.PathProviderLease)
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))

	r.server.setVersion(syncwire.ContractVersion)
	releaseHealth := r.server.hold(healthPath)
	defer releaseHealth()
	pulled := make(chan error, 1)
	go func() { pulled <- r.daemon.engineSnapshot.Pull(r.ctx) }()
	r.server.waitArrived(t, healthPath)
	releaseLease()
	requireVersionRefusal(t, <-leased)
	releaseHealth()

	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, <-pulled, &mismatch)
	r.assertPaused()
	r.pull() // 下一次触发重新核对就恢复
	r.assertRunning()
}

// 登出、换账号、换 server、重新登录同一个账号都是新的连接：不继承暂停，也不继承旧连接的
// 快照与租约；旧连接迟到的 426、key、快照与核对结果都改不到它。
func TestSyncVersion_GivenAnotherAccountConnection_ThenItInheritsNothing(t *testing.T) {
	login := func(id string) func(*versionRig) {
		return func(r *versionRig) { r.daemon.state.Login(id, state.AccountCredential{AccessToken: "device-token"}) }
	}
	for name, change := range map[string]func(*versionRig){
		"another account": login("43"),
		"another server": func(r *versionRig) {
			r.daemon.state.Mutate(func(s *state.State) { s.AccountServerURL += "https://other.example/" })
		},
		"the same account again": func(r *versionRig) { r.daemon.state.Logout(); login("42")(r) },
	} {
		t.Run(name+" while paused", func(t *testing.T) {
			r := newVersionRig(t)
			r.pull()
			_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			require.NoError(t, err)
			r.pause()
			r.server.setVersion(syncwire.ContractVersion)

			change(r)

			_, ok := r.daemon.engineSnapshot.ResolvePinnedEngineProfile("eng-plan")
			assert.False(t, ok, "the old connection's snapshot")
			lease, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			require.NoError(t, err, "the pause is not inherited")
			assert.Equal(t, accountSecret+"-2", lease.APIKey, "the old connection's key is not served")
			r.pull()
			assert.Zero(t, r.server.count(healthPath), "a new connection has nothing to recheck")
			r.assertRunning()
		})
		for _, path := range []string{syncwire.PathEngineSnapshot, syncwire.PathProviderLease, syncwire.PathDeviceFacts} {
			t.Run(name+", a late 426 from "+path, func(t *testing.T) {
				r := newVersionRig(t)
				r.pull()
				done := r.requestAndHold(path, otherVersion)
				change(r)
				r.server.setVersion(syncwire.ContractVersion)
				done()
				assert.NoError(t, r.daemon.syncGate.Refusal(), "the old connection's refusal must not pause the new one")
			})
		}
		t.Run(name+", late answers are dropped", func(t *testing.T) {
			r := newVersionRig(t)
			r.pull()
			before := r.stateFile()
			r.server.set(func(s *versionServer) { s.snapshot.Providers[0].Name = "Late" })
			for _, path := range []string{syncwire.PathEngineSnapshot, syncwire.PathProviderLease} {
				done := r.requestAndHold(path, syncwire.ContractVersion)
				change(r)
				done()
			}
			_, ok := r.daemon.engineSnapshot.ResolveEngineProfile("eng-plan")
			assert.False(t, ok)
			assert.Equal(t, before, r.stateFile(), "a late snapshot is not written")
			lease, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			require.NoError(t, err)
			assert.Equal(t, accountSecret+"-2", lease.APIKey, "the late key is not kept")
		})
		t.Run(name+", a late check does not clear the new pause", func(t *testing.T) {
			r := newVersionRig(t)
			r.pull()
			r.pause()
			r.server.setVersion(syncwire.ContractVersion)
			release := r.server.hold(healthPath)
			defer release()
			pulled := make(chan error, 1)
			go func() { pulled <- r.daemon.engineSnapshot.Pull(r.ctx) }()
			r.server.waitArrived(t, healthPath)
			change(r)
			r.server.set(func(s *versionServer) { s.version, s.only = otherVersion, syncwire.PathProviderLease })
			_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			requireVersionRefusal(t, err)
			r.server.setVersion(syncwire.ContractVersion)
			release()
			require.Error(t, <-pulled)
			r.assertPaused()
		})
	}

	t.Run("a refreshed credential is the same connection", func(t *testing.T) {
		r := newVersionRig(t)
		r.pull()
		r.pause()
		r.daemon.state.Mutate(func(s *state.State) { s.Credential.AccessToken = "rotated" })
		require.NoError(t, r.daemon.state.Save())
		r.assertPaused()
	})
}

// requestAndHold 发一个请求并让 server 按 version 准备好答复但先不给，交回的函数放行并等
// 这个请求结束。
func (r *versionRig) requestAndHold(path, version string) (finish func()) {
	r.t.Helper()
	r.server.setVersion(version)
	release := r.server.hold(path)
	done := make(chan struct{})
	go func() {
		defer close(done)
		switch path {
		case syncwire.PathEngineSnapshot:
			_ = r.daemon.engineSnapshot.Pull(r.ctx)
		case syncwire.PathProviderLease:
			_, _ = r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
		case syncwire.PathDeviceFacts:
			_, _ = r.daemon.deviceFacts.Refresh(r.ctx)
		}
	}()
	r.server.waitArrived(r.t, path)
	return func() { release(); <-done }
}

// Given 盘上有上次留下的账号供应商，When 重启，Then 还没有请求报不一致时照常可查（只有元数据，
// 用它还得先申请租约）；一报不一致就不用了，盘上不变；恢复后照常。
func TestSyncVersion_GivenARestartWithDataOnDisk_ThenTheFirstMismatchStopsItsUse(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	require.NoError(t, r.daemon.state.Save())
	closeDB(r.daemon.db)
	before := r.stateFile()

	r = newVersionRigOn(t, r.dir, r.server)
	_, ok := r.daemon.state.Snapshot().LookupProvider(accountKey)
	assert.True(t, ok)
	_, ok = r.daemon.engineSnapshot.ResolvePinnedEngineProfile("eng-plan")
	assert.False(t, ok, "profiles are never on disk")

	r.server.setVersion(otherVersion)
	requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: fullProfile(accountKey)}))
	assert.Empty(t, r.rt.ran, "the disk copy cannot start a turn: its key needs a gated request first")
	_, ok = r.daemon.state.Snapshot().LookupProvider(accountKey)
	assert.False(t, ok)
	assert.Equal(t, before, r.stateFile())

	r.server.setVersion(syncwire.ContractVersion)
	r.pull()
	r.assertRunning()
}

// Given 手上有一份含账号引擎的设备情况，When 暂停，Then 已配对的桌面端仍能读，但读到的是不含
// 账号引擎、不按账号 CLI 路径探的新情况，也不上报；读第二次不再采集；恢复后账号引擎回来。
func TestSyncVersion_GivenCachedFacts_WhenPaused_ThenReadersGetFactsWithoutAccountEngines(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	report, err := r.daemon.deviceFacts.Current(r.ctx)
	require.NoError(t, err)
	require.Len(t, report.ACPEngines, 1)
	r.pause()

	collected := r.collected.Load()
	facts := handlers.NewDeviceFactsHandlers(r.daemon.deviceFacts)
	for range 2 {
		got, err := facts.Facts(r.ctx, &agentrewire.DeviceFactsRequest{})
		require.NoError(t, err)
		assert.Len(t, got.GetRuntimes(), 1)
		assert.Empty(t, got.GetAcpEngines())
	}
	assert.Equal(t, collected+1, r.collected.Load())
	_, err = facts.Facts(r.ctx, &agentrewire.DeviceFactsRequest{Refresh: true})
	require.NoError(t, err)
	assert.Empty(t, r.server.take())

	r.server.setVersion(syncwire.ContractVersion)
	r.pull()
	report, err = r.daemon.deviceFacts.Current(r.ctx)
	require.NoError(t, err)
	assert.Len(t, report.ACPEngines, 1)
}

// Given 手上有一份旧账号的情况，When 换了账号、新的一份还在采集（探测 CLI 要好几秒），
// Then 旧的那份已经不算数，读的人等新的，不会拿到上一个账号的引擎。
func TestSyncVersion_GivenAnotherAccount_WhileNewFactsAreBeingCollected_ThenTheOldOnesAreNotServed(t *testing.T) {
	r := newVersionRig(t)
	probe, whileCollecting := r.daemon.opts.DeviceFactsRuntimes, func() {}
	r.daemon.opts.DeviceFactsRuntimes = func(ctx context.Context) []syncwire.RuntimeFact {
		whileCollecting()
		return probe(ctx)
	}
	r.daemon.deviceFacts = r.daemon.newDeviceFactsReporter()
	r.pull()
	report, ok := r.daemon.deviceFacts.usable()
	require.True(t, ok)
	require.Len(t, report.ACPEngines, 1)

	r.daemon.state.Login("43", state.AccountCredential{AccessToken: "device-token"})
	served := true
	whileCollecting = func() { _, served = r.daemon.deviceFacts.usable() }
	report, err := r.daemon.deviceFacts.Current(r.ctx)
	require.NoError(t, err)
	assert.Empty(t, report.ACPEngines)
	assert.False(t, served, "the old account's facts while the new ones are collected")
	_, ok = r.daemon.deviceFacts.usable()
	assert.True(t, ok)
}

// 情况是在旧连接上采集的：不交给新连接的 server。
func TestSyncVersion_GivenFactsCollectedForAnotherConnection_ThenTheyAreNotUploaded(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	_, err := r.daemon.deviceFacts.Current(r.ctx)
	require.NoError(t, err)
	r.server.take()
	relogin := sync.OnceFunc(func() { r.daemon.state.Login("43", state.AccountCredential{AccessToken: "device-token"}) })
	r.daemon.opts.DeviceFactsRuntimes = func(context.Context) []syncwire.RuntimeFact { relogin(); return nil }
	r.daemon.deviceFacts = r.daemon.newDeviceFactsReporter()

	require.ErrorContains(t, r.daemon.deviceFacts.Connected(r.ctx), "account connection changed")
	assert.Empty(t, r.server.take())
	require.NoError(t, r.daemon.deviceFacts.Connected(r.ctx))
	assert.Equal(t, []string{syncwire.PathDeviceFacts}, r.server.take())
}

// Given 暂停，When 经真实 RPC 调用需要账号 key 的每个入口，Then 都是同一个码，两端版本在
// Details 里过线；本机供应商不受影响。
func TestSyncVersion_OverTheRealRPCSurface_ThenEveryEntryReturnsTheStableCodeAndVersions(t *testing.T) {
	r := newVersionRig(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":[{"id":"local-model"}]}`)
	}))
	t.Cleanup(upstream.Close)
	require.NoError(t, r.daemon.state.UpsertLocalLLMProvider("pk-local-openai", state.LocalLLMProvider{
		LLMProviderMeta: state.LLMProviderMeta{Type: "openai-chat", BaseURL: upstream.URL}, APIKey: "sk-local",
	}))
	r.pull()
	_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTest)
	require.NoError(t, err)
	r.pause()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	clientSide, serverSide := relaypeer.Pipe()
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverSide), r.daemon.protobufRegistry.Clone())
	server.SetAuth(protorpc.AuthState{Authenticated: true, DeviceFingerprint: "desk-a"})
	r.daemon.bindProtobufConn(server)
	go server.Serve(ctx)
	conn := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientSide), protorpc.NewRegistry())
	go conn.Serve(ctx)

	for name, call := range map[string]struct {
		method agentrewire.RpcMethod
		req    proto.Message
		resp   proto.Message
	}{
		"engine.test":       {agentrewire.RpcMethod_RPC_METHOD_ENGINE_TEST, &agentrewire.EngineTestRequest{ProviderKey: accountKey}, &agentrewire.EngineTestResponse{}},
		"engine.discover":   {agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER, &agentrewire.EngineDiscoverRequest{ProviderKey: accountKey}, &agentrewire.EngineDiscoverResponse{}},
		"cli.probe":         {agentrewire.RpcMethod_RPC_METHOD_CLI_PROBE, &agentrewire.CLIProbeRequest{BackendType: "claudecode", LlmProviderKey: accountKey}, &agentrewire.CLIProbeResponse{}},
		"runtime.run, stub": {agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN, &agentrewire.RuntimeRunRequest{ConversationId: r.conversation(), EngineProfile: &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-plan"}}, &agentrewire.RuntimeRunResponse{}},
		"runtime.run, full": {agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN, &agentrewire.RuntimeRunRequest{ConversationId: r.conversation(), EngineProfile: fullProfile(accountKey)}, &agentrewire.RuntimeRunResponse{}},
	} {
		t.Run(name, func(t *testing.T) {
			requireVersionRefusal(t, protorpc.CallMessage(ctx, conn, uint32(call.method), call.req, call.resp))
		})
	}
	discovered := &agentrewire.EngineDiscoverResponse{}
	require.NoError(t, protorpc.CallMessage(ctx, conn, uint32(agentrewire.RpcMethod_RPC_METHOD_ENGINE_DISCOVER),
		&agentrewire.EngineDiscoverRequest{ProviderKey: "pk-local-openai"}, discovered))
	assert.Len(t, discovered.GetModels(), 1)
	assert.Empty(t, r.server.take())
}

// captureAllLogs 收下经 ctx 记的 zap 日志（Debug 起）与标准库 log 的全部输出。不换全局 logger：
// 别的用例留下的后台探测可能还在用它。
func captureAllLogs(t *testing.T, ctx context.Context) (context.Context, func() string) {
	t.Helper()
	var mu sync.Mutex
	var out bytes.Buffer
	sink := zapcore.Lock(zapcore.AddSync(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return out.Write(p)
	})))
	oldWriter := log.Writer()
	log.SetOutput(sink)
	t.Cleanup(func() { log.SetOutput(oldWriter) })
	captured := zap.New(zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), sink, zapcore.DebugLevel))
	return logger.WithContextLogger(ctx, captured), func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// 两端版本只在开始暂停与版本变化时各记一次，恢复记一次；请求、触发、被拒的一轮都不重复记，
// 任何日志都不带凭据、key 与配置内容。
func TestSyncVersion_LogsBothVersionsOncePerChangeAndNoSecrets(t *testing.T) {
	r := newVersionRig(t)
	ctx, logs := captureAllLogs(t, r.ctx)
	r.ctx = ctx
	r.server.set(func(s *versionServer) { s.snapshot.EngineProfiles[0].EnvJSON = `{"SECRET":"env-secret"}` })
	r.pull()
	_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
	require.NoError(t, err)

	finishLease := func() func() {
		r.server.setVersion(otherVersion)
		release := r.server.hold(syncwire.PathProviderLease)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = r.daemon.leases.Get(r.ctx, "pk-second", syncwire.LeasePurposeTurn)
		}()
		r.server.waitArrived(t, syncwire.PathProviderLease)
		return func() { release(); <-done }
	}()
	_, err = r.daemon.deviceFacts.Refresh(r.ctx)
	require.NoError(t, err)
	finishLease()
	for range 3 {
		checks := r.server.count(healthPath)
		r.signal(1)
		r.waitFor(healthPath, checks+1)
		require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
		requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-plan"}}))
		requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: fullProfile(accountKey)}))
	}
	assert.Equal(t, 1, strings.Count(logs(), otherVersion), logs())
	assert.Equal(t, 1, strings.Count(logs(), `"serverSyncVersion":"`+otherVersion+`","agentredSyncVersion":"`+syncwire.ContractVersion+`"`))

	secondOtherVersion := syncwire.ContractVersion + "-v2"
	r.server.setVersion(secondOtherVersion)
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
	assert.Equal(t, 1, strings.Count(logs(), secondOtherVersion))
	r.server.setVersion(syncwire.ContractVersion)
	r.pull()
	assert.Equal(t, 1, strings.Count(logs(), "sync versions match again"))
	for _, secret := range []string{accountSecret, "device-token", "sk-local", "env-secret", "account-acp-agent"} {
		assert.NotContains(t, logs(), secret)
	}
}

// 并发的申请、读取、一轮、情况与反复切换的版本：没有竞争、没有死锁，最后一次暂停之后什么都
// 不再用，恢复之后一切照常。
func TestSyncVersion_UnderConcurrentUse_ThenTheLastStateGoverns(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	for _, work := range []func(){
		func() { _, _ = r.daemon.leases.Get(ctx, accountKey, syncwire.LeasePurposeTurn) },
		func() { _, _ = r.daemon.leases.Get(ctx, "pk-second", syncwire.LeasePurposeTurn) },
		func() { _, _ = r.daemon.engineSnapshot.ResolvePinnedEngineProfile("eng-plan") },
		func() { _ = r.daemon.state.Snapshot().ProviderCatalog() },
		func() { _, _ = r.daemon.deviceFacts.Current(ctx) },
		func() { _, _ = r.daemon.providerLookup().FindByKey(ctx, accountKey) },
		func() { _ = r.daemon.engineSnapshot.Pull(ctx) },
		func() { r.daemon.state.Mutate(func(s *state.State) { s.Credential.AccessToken = "device-token" }) },
	} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for ctx.Err() == nil {
				work()
			}
		}()
	}
	for i := range 20 {
		if i%2 == 0 {
			r.server.setVersion(otherVersion)
		} else {
			r.server.setVersion(syncwire.ContractVersion)
		}
		_ = r.daemon.engineSnapshot.Pull(r.ctx)
	}
	cancel()
	workers.Wait()

	r.server.setVersion(otherVersion)
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))
	r.assertPaused()
	r.server.setVersion(syncwire.ContractVersion)
	// 上报一次只有一个：等发给版本不一致的 server 的那个答完。它迟到的 426 会让这次核对不算数。
	_, err := r.daemon.deviceFacts.Refresh(r.ctx)
	require.NoError(t, err)
	r.pull()
	r.assertRunning()
}

// accountDevicePresenceFrame 编一帧设备上线通知（不带数据），与 server 广播、
// internal/pkg/syncwire.DecodeAccountChannelFrame 解码的是同一份 WireFrame 编码。
func accountDevicePresenceFrame(t *testing.T) []byte {
	t.Helper()
	payload, err := proto.Marshal(&agentrewire.WireFrame{
		Body: &agentrewire.WireFrame_Notification{Notification: &agentrewire.Notification{
			Payload: &agentrewire.Notification_AccountDevicePresence{
				AccountDevicePresence: &agentrewire.AccountDevicePresence{},
			},
		}},
	})
	require.NoError(t, err)
	return payload
}

// Given 账号通道上来了设备上线通知，When agentred 消费它，Then 不拉引擎快照：
// 那个通知只让桌面端重读设备清单。只有 sync_version 才意味着账号快照变了。
func TestServeAccountSignal_GivenDevicePresence_ThenItDoesNotPullTheEngineSnapshot(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	r.server.take()

	channel := &signalChannel{frames: make(chan []byte, 2), done: make(chan struct{})}
	channel.frames <- accountDevicePresenceFrame(t)
	channel.frames <- accountSyncVersionFrame(t, 1)
	close(channel.frames)
	r.daemon.serveAccountSignal(r.ctx, channel)

	require.Eventually(t, func() bool { return r.server.count(syncwire.PathEngineSnapshot) >= 1 },
		5*time.Second, time.Millisecond, "sync_version 那一帧仍要拉快照")
	assert.Never(t, func() bool { return r.server.count(syncwire.PathEngineSnapshot) > 1 },
		100*time.Millisecond, 5*time.Millisecond, "设备上线通知不该拉快照")
}
