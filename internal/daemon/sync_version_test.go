package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	remotewire "github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/conversationid"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

const (
	// otherVersion 是另一端的版本:由当前契约版本推导,升版本时永远不会与它相等。
	otherVersion  = syncwire.ContractVersion + "-other"
	accountKey    = "pk-acct"
	accountSecret = "sk-account-lease"
	healthPath    = "/v1/healthz"
)

// versionServer 是账号 server 替身：version 与本机不同就以 426 拒绝受约束的三个请求
// （only 非空时只有那一个拒绝），记下每个请求与它带的版本头。
type versionServer struct {
	mu       sync.Mutex
	version  string
	only     string
	down     bool
	fail     string // 只有这个路径答 502
	snapshot syncwire.EngineSnapshot
	relays   chan *websocket.Conn
	requests []string
	headers  map[string][]string
	leases   int
	reports  int // 收下的设备情况，不随 take 清零
	held     map[string]chan struct{}
	arrived  chan string
	server   *httptest.Server
}

func newVersionServer(t *testing.T) *versionServer {
	t.Helper()
	s := &versionServer{
		version: syncwire.ContractVersion, headers: map[string][]string{},
		held: map[string]chan struct{}{}, arrived: make(chan string, 64),
		relays:   make(chan *websocket.Conn, 8),
		snapshot: accountSnapshot(),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

func accountSnapshot() syncwire.EngineSnapshot {
	named := func(id, typ string, config syncwire.EngineProfileConfig) syncwire.SnapshotEngineProfile {
		return syncwire.SnapshotEngineProfile{SyncID: id, EngineProfilePayload: syncwire.EngineProfilePayload{Type: typ, Name: id, Config: config}}
	}
	return syncwire.EngineSnapshot{
		Providers: []syncwire.SnapshotProvider{{
			ProviderKey: accountKey, Name: "Account", Type: "anthropic", BaseURL: "http://127.0.0.1:1", DefaultModelKey: "mk",
			Models: []syncwire.LLMProviderModel{{ModelKey: "mk", ModelID: "account-model", Enabled: true}},
		}},
		EngineProfiles: []syncwire.SnapshotEngineProfile{
			named("eng-plan", "claudecode", syncwire.EngineProfileConfig{DefaultPermissionMode: "plan"}),
			named("eng-acp", "acp", syncwire.EngineProfileConfig{ACPCommand: "account-acp-agent"}),
		},
		CLIPaths: []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: "/account/claude"}},
	}
}

func (s *versionServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests = append(s.requests, r.URL.Path)
	s.headers[r.URL.Path] = append(s.headers[r.URL.Path], r.Header.Get(syncwire.HeaderContractVersion))
	version, refuses, down := s.version, s.version != syncwire.ContractVersion && (s.only == "" || s.only == r.URL.Path), s.down || s.fail == r.URL.Path
	snapshot, hold := s.snapshot, s.held[r.URL.Path]
	s.mu.Unlock()
	if hold != nil {
		s.arrived <- r.URL.Path
		<-hold
	}
	if down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	gated := r.URL.Path == syncwire.PathEngineSnapshot || r.URL.Path == syncwire.PathProviderLease || r.URL.Path == syncwire.PathDeviceFacts
	if gated && refuses {
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = fmt.Fprintf(w, `{"code":30506,"msg":"x","data":{"server_version":%q,"client_version":"echoed"}}`, version)
		return
	}
	switch r.URL.Path {
	case "/v1/relay/daemon":
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		s.relays <- conn
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	case healthPath:
		_, _ = fmt.Fprintf(w, `{"code":0,"data":{"status":"ok","version":"product","sync_version":%q}}`, version)
	case syncwire.PathEngineSnapshot:
		data, _ := json.Marshal(snapshot)
		_, _ = w.Write(envelope(string(data)))
	case syncwire.PathProviderLease:
		var request syncwire.LeaseRequest
		_ = json.NewDecoder(r.Body).Decode(&request)
		s.mu.Lock()
		s.leases++
		n := s.leases
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": syncwire.LeaseResponse{
			ProviderKey: request.ProviderKey, APIKey: fmt.Sprintf("%s-%d", accountSecret, n),
			ExpiresAt: time.Now().Add(30 * time.Minute).UnixMilli(),
		}})
	case syncwire.PathDeviceFacts:
		s.mu.Lock()
		s.reports++
		s.mu.Unlock()
		_, _ = w.Write(envelope(`{}`))
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": cliIntrospection()})
	}
}

func (s *versionServer) set(change func(*versionServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

func (s *versionServer) setVersion(version string) {
	s.set(func(s *versionServer) { s.version, s.only = version, "" })
}

// hold 让下一批打到 path 的请求停在 server 里，直到 release。
func (s *versionServer) hold(path string) (release func()) {
	gate := make(chan struct{})
	s.set(func(s *versionServer) { s.held[path] = gate })
	var once sync.Once
	return func() {
		once.Do(func() {
			s.set(func(s *versionServer) { delete(s.held, path) })
			close(gate)
		})
	}
}

func (s *versionServer) waitArrived(t *testing.T, path string) {
	t.Helper()
	select {
	case got := <-s.arrived:
		require.Equal(t, path, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("no request reached %s", path)
	}
}

// take 交回自上次以来的请求并清空记录。
func (s *versionServer) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.requests
	s.requests = nil
	return out
}

func (s *versionServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, got := range s.requests {
		if got == path {
			n++
		}
	}
	return n
}

// turnRT 记下每一轮收到的请求；turns 里有通道时这一轮挂着，直到测试关掉它。
type turnRT struct {
	ran   chan agentruntime.RunRequest
	turns chan chan agentruntime.Event
}

func (*turnRT) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *turnRT) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.ran <- req
	select {
	case events := <-r.turns:
		return events, &agentruntime.RunResult{}, nil
	default:
		events := make(chan agentruntime.Event)
		close(events)
		return events, &agentruntime.RunResult{}, nil
	}
}

type versionRig struct {
	t         *testing.T
	ctx       context.Context
	dir       string
	server    *versionServer
	daemon    *Daemon
	handlers  *handlers.RuntimeHandlers
	rt        *turnRT
	collected *atomic.Int32
	markers   []string // 每个开起来的一轮附带的记号租约，见 waitTurns
}

// newVersionRig 是真的 agentred（state.json、SQLite 会话行、handler、租约与快照），只有 CLI
// backend、运行时探测与 HTTP server 是假的；本机还有一个 `agentred llm add` 的供应商。
func newVersionRig(t *testing.T) *versionRig {
	t.Helper()
	server := newVersionServer(t)
	return newVersionRigOn(t, t.TempDir(), server)
}

func newVersionRigOn(t *testing.T, dir string, server *versionServer) *versionRig {
	t.Helper()
	rt := &turnRT{ran: make(chan agentruntime.RunRequest, 16), turns: make(chan chan agentruntime.Event, 4)}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))
	collected := &atomic.Int32{}
	d, err := New(Options{DataDir: dir, AccountServerURL: server.server.URL,
		DeviceFactsRuntimes: func(context.Context) []syncwire.RuntimeFact {
			n := collected.Add(1)
			// 不报「找到了」：找到的运行时会真的起本机的 CLI 去列技能包。
			return []syncwire.RuntimeFact{{Runtime: "claudecode", Version: fmt.Sprint(n)}}
		}})
	require.NoError(t, err)
	t.Cleanup(func() { closeDB(d.db) })
	if !d.state.IsLoggedIn() {
		d.state.Login("42", state.AccountCredential{AccessToken: "device-token"})
		require.NoError(t, d.state.UpsertLocalLLMProvider("pk-local", state.LocalLLMProvider{
			LLMProviderMeta: state.LLMProviderMeta{Name: "Local", Type: "anthropic", BaseURL: "http://127.0.0.1:1", DefaultModelKey: "lk",
				Models: []state.LLMModelMeta{{ModelKey: "lk", ModelID: "local-model", Enabled: true}}},
			APIKey: "sk-local",
		}))
	}
	r := &versionRig{t: t, ctx: context.Background(), dir: dir, server: server, daemon: d,
		handlers: d.newRuntimeHandlers(), rt: rt, collected: collected}
	t.Cleanup(r.waitTurns)
	return r
}

// pull 拉一份快照，并等它带起的那次情况上报完全结束（假探测每次都变，所以一定会报）：
// 之后的请求与日志才都是测试自己引起的。Refresh 与它争同一把锁，排在它后面。
func (r *versionRig) pull() {
	r.t.Helper()
	before := r.reports()
	require.NoError(r.t, r.daemon.engineSnapshot.Pull(r.ctx))
	r.settleReport(before)
}

func (r *versionRig) settleReport(before int) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.reports() > before }, 5*time.Second, time.Millisecond)
	_, err := r.daemon.deviceFacts.Refresh(r.ctx)
	require.NoError(r.t, err)
}

func (r *versionRig) reports() int {
	r.server.mu.Lock()
	defer r.server.mu.Unlock()
	return r.server.reports
}

// pause 让 server 换成另一个版本，并由一次快照拉取发现它。
func (r *versionRig) pause() {
	r.t.Helper()
	r.server.setVersion(otherVersion)
	require.Error(r.t, r.daemon.engineSnapshot.Pull(r.ctx))
	r.server.take()
}

func (r *versionRig) conversation() string {
	r.t.Helper()
	id, err := conversationid.New()
	require.NoError(r.t, err)
	return id
}

func (r *versionRig) run(request *agentrewire.RuntimeRunRequest) error {
	if request.ConversationId == "" {
		request.ConversationId = r.conversation()
	}
	marker := "marker-" + r.conversation()
	request.ProviderLeases = append(request.ProviderLeases[:len(request.ProviderLeases):len(request.ProviderLeases)], &agentrewire.ProviderLease{
		ProviderKey: marker, ApiKey: "marker", Type: "anthropic", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
	})
	_, err := r.handlers.Run(r.ctx, request)
	if err == nil {
		r.markers = append(r.markers, marker)
	}
	return err
}

// waitTurns 等开起来的每一轮**完全**收尾：会话落回 idle 之后 fanout 还要写转录，它返回了
// 附带的租约才会放掉。不等的话，下一条用例的 New 会与它争包级仓储。
func (r *versionRig) waitTurns() {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		attached := r.daemon.leases.AttachedProviders()
		for _, marker := range r.markers {
			if _, running := attached[marker]; running {
				return false
			}
		}
		return true
	}, 5*time.Second, time.Millisecond, "a turn never finished")
}

func (r *versionRig) ranTurn() agentruntime.RunRequest {
	r.t.Helper()
	select {
	case req := <-r.rt.ran:
		return req
	case <-time.After(5 * time.Second):
		r.t.Fatal("the turn never reached the backend")
		return agentruntime.RunRequest{}
	}
}

func (r *versionRig) waitIdle(conversation string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		row, err := r.daemon.sessionStore.Find(r.ctx, "", conversation)
		return err == nil && row != nil && row.LifecycleState == remotewire.SessionLifecycleIdle
	}, 5*time.Second, 5*time.Millisecond)
}

func (r *versionRig) stateFile() string {
	r.t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, "state.json"))
	require.NoError(r.t, err)
	return string(raw)
}

func fullProfile(providerKey string) *agentrewire.EngineProfile {
	return &agentrewire.EngineProfile{
		Type: "claudecode", SyncId: "eng-plan", Name: "Desktop profile",
		DefaultPermissionMode: "acceptEdits", LlmProviderKey: providerKey,
	}
}

func attachedLease(baseURL, key string) *agentrewire.ProviderLease {
	return &agentrewire.ProviderLease{
		ProviderKey: accountKey, ApiKey: key, BaseUrl: baseURL, ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
		Type: "anthropic", Name: "From the desktop", DefaultModelKey: "mk",
		Models: []*agentrewire.LLMModel{{ModelKey: "mk", ModelId: "desktop-model", Enabled: true}},
	}
}

func requireVersionRefusal(t *testing.T, err error) {
	t.Helper()
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, rpcerror.CodeSyncVersionMismatch, rpcErr.Code, "%v", err)
	server, agentred, ok := rpcerror.SyncVersions(err)
	require.True(t, ok, "both versions are structured, not only in the text")
	assert.Equal(t, otherVersion, server)
	assert.Equal(t, syncwire.ContractVersion, agentred)
	assert.Contains(t, rpcErr.Message, `"`+otherVersion+`"`)
	assert.Contains(t, rpcErr.Message, `"`+syncwire.ContractVersion+`"`)
	assert.NotContains(t, rpcErr.Message, "echoed", "our side's version is our own constant")
	assert.NotErrorIs(t, err, rpcerror.ErrProviderLeaseUnavailable)
}

// assertAccountDataUnused 逐个入口核对：账号快照与账号租约一样都不用，而且不发任何请求、
// 不为上报采集、不改 state.json；不需要账号数据的完整请求与本机供应商照常。
func (r *versionRig) assertAccountDataUnused(pinned string) {
	r.t.Helper()
	t, d := r.t, r.daemon
	before, collected := r.stateFile(), r.collected.Load()
	r.server.take()

	_, ok := d.engineSnapshot.ResolveEngineProfile("eng-plan")
	assert.False(t, ok)
	_, ok = d.engineSnapshot.ResolvePinnedEngineProfile("eng-plan")
	assert.False(t, ok)
	_, ok = d.engineSnapshot.ResolvePinnedEngineProfile("eng-deleted")
	assert.False(t, ok, "the last copy of a deleted profile")
	_, ok = d.engineSnapshot.ResolveCLIPath("claudecode")
	assert.False(t, ok)
	assert.Empty(t, d.engineSnapshot.Engines())

	for _, key := range []string{accountKey, "pk-never-leased"} {
		_, err := d.leases.Get(r.ctx, key, syncwire.LeasePurposeTurn)
		requireVersionRefusal(t, err)
	}

	rowsBefore := len(r.rt.ran)
	stub := &agentrewire.EngineProfile{Type: "claudecode"}
	named := &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-plan"}
	requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{ConversationId: pinned, EngineProfile: stub}))
	fresh := r.conversation()
	requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{ConversationId: fresh, EngineProfile: named}))
	requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{ConversationId: fresh, EngineProfile: named,
		LlmProviderKey: "pk-local", ProviderLeases: []*agentrewire.ProviderLease{attachedLease("http://127.0.0.1:1", "sk-desk")}}),
	)
	for _, request := range []*agentrewire.RuntimeRunRequest{
		{EngineProfile: fullProfile(accountKey)},
		{EngineProfile: fullProfile(""), LlmProviderKey: accountKey},
		{EngineProfile: fullProfile(""), LlmProviderKey: accountKey, LlmModelKey: "mk"},
		{EngineProfile: fullProfile("pk-local"), LlmProviderKey: "pk-unknown"},
	} {
		request.ConversationId = fresh
		requireVersionRefusal(t, r.run(request))
	}
	assert.Len(t, r.rt.ran, rowsBefore, "a refused turn never reaches the backend")
	row, err := d.sessionStore.Find(r.ctx, "", fresh)
	require.NoError(t, err)
	assert.Nil(t, row, "a refused turn leaves no session row")
	r.waitTurns()
	assert.Empty(t, d.leases.AttachedProviders(), "a refused turn keeps no attached lease")

	require.NoError(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: fullProfile(""), CliPath: "/desktop/claude"}))
	own := r.ranTurn()
	assert.Equal(t, "acceptEdits", own.Backend.DefaultPermissionMode, "a full request is not overlaid by the snapshot")
	assert.Equal(t, "/desktop/claude", own.Backend.CLIPath)
	assert.Nil(t, own.Provider)
	require.NoError(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: fullProfile("pk-local")}))
	local := r.ranTurn()
	require.NotNil(t, local.Provider)
	assert.Equal(t, "sk-local", local.Provider.APIKey)

	ping, err := handlers.NewHealthHandlers("u", d.state, nil).Ping(r.ctx)
	require.NoError(t, err)
	require.Len(t, ping.Providers, 1)
	assert.Equal(t, "pk-local", ping.Providers[0].Key)
	list, err := handlers.NewLLMHandlers(d.state).List(r.ctx)
	require.NoError(t, err)
	require.Len(t, list.Providers, 1)
	assert.Equal(t, "pk-local", list.Providers[0].ProviderKey)

	require.NoError(t, d.deviceFacts.CheckForChange(r.ctx))
	assert.Equal(t, collected, r.collected.Load(), "nothing is collected only for an upload")
	assert.Empty(t, r.server.take(), "no turn, lease, facts check or read sends a request")
	assert.Equal(t, before, r.stateFile(), "a mismatch neither deletes nor rewrites anything on disk")
}

// Given 三个受约束的请求，When 正常工作，Then 只有它们带同步契约版本头。
func TestSyncVersion_OnlyTheThreeGatedRequestsCarryTheVersionHeader(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
	require.NoError(t, err)
	require.NoError(t, r.daemon.deviceFacts.Connected(r.ctx))
	_, _ = r.daemon.auth.VerifyAccount(r.ctx, "peer-credential")
	r.daemon.directReconciler.reconcileOnce(r.ctx)
	_, _ = r.daemon.directReconciler.fetchDevices(r.ctx)
	r.daemon.credRefresher.serverURL = r.server.server.URL
	_, _, _ = r.daemon.credRefresher.refreshOnce(r.ctx, "refresh")

	r.server.mu.Lock()
	defer r.server.mu.Unlock()
	require.GreaterOrEqual(t, len(r.server.headers), 6)
	for path, values := range r.server.headers {
		want := ""
		if path == syncwire.PathEngineSnapshot || path == syncwire.PathProviderLease || path == syncwire.PathDeviceFacts {
			want = syncwire.ContractVersion
		}
		for _, got := range values {
			assert.Equal(t, want, got, path)
		}
	}
}

// Given 快照、账号租约、最后副本与钉住的会话都在手上，When 三个请求里任何一个先报版本不一致，
// Then 这个账号连接上的账号数据与账号租约从此都不用。
func TestSyncVersion_GivenAnyGatedRequestReportsTheMismatchFirst_ThenNoAccountDataOrLeaseIsUsed(t *testing.T) {
	for path, report := range map[string]func(*versionRig){
		syncwire.PathEngineSnapshot: func(r *versionRig) { require.Error(r.t, r.daemon.engineSnapshot.Pull(r.ctx)) },
		syncwire.PathProviderLease: func(r *versionRig) {
			_, err := r.daemon.leases.Get(r.ctx, "pk-second", syncwire.LeasePurposeTurn)
			requireVersionRefusal(r.t, err)
		},
		syncwire.PathDeviceFacts: func(r *versionRig) {
			_, err := r.daemon.deviceFacts.Refresh(r.ctx)
			require.NoError(r.t, err, "the reader still gets the facts just collected")
		},
	} {
		t.Run(path, func(t *testing.T) {
			r := newVersionRig(t)
			r.server.set(func(s *versionServer) {
				s.snapshot.EngineProfiles = append(s.snapshot.EngineProfiles, syncwire.SnapshotEngineProfile{
					SyncID: "eng-deleted", EngineProfilePayload: syncwire.EngineProfilePayload{Type: "claudecode", Name: "Deleted"},
				})
			})
			r.pull()
			r.server.set(func(s *versionServer) { s.snapshot = accountSnapshot() })
			r.pull()
			_, ok := r.daemon.engineSnapshot.ResolvePinnedEngineProfile("eng-deleted")
			require.True(t, ok)
			_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			require.NoError(t, err)
			pinned := r.conversation()
			require.NoError(t, r.run(&agentrewire.RuntimeRunRequest{ConversationId: pinned,
				EngineProfile: &agentrewire.EngineProfile{Type: "claudecode", SyncId: "eng-plan"}}))
			started := r.ranTurn()
			require.Equal(t, "plan", started.Backend.DefaultPermissionMode)
			require.Equal(t, "/account/claude", started.Backend.CLIPath)
			r.waitIdle(pinned)

			r.server.set(func(s *versionServer) { s.version, s.only = otherVersion, path })
			report(r)
			r.assertAccountDataUnused(pinned)
		})
	}
}

// Given 一份申请已经在路上、另有请求在排队等它，When 另一个请求发现版本不一致，Then 迟到的
// key 不交给任何一个，也不进缓存；恢复之后要重新申请。
func TestSyncVersion_GivenALeaseRequestInFlight_WhenTheMismatchStarts_ThenItsKeyIsNeverUsed(t *testing.T) {
	r := newVersionRig(t)
	r.pull()
	release := r.server.hold(syncwire.PathProviderLease)
	defer release()
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
			errs <- err
		}()
	}
	r.server.waitArrived(t, syncwire.PathProviderLease)
	r.server.set(func(s *versionServer) { s.version, s.only = otherVersion, syncwire.PathEngineSnapshot })
	require.Error(t, r.daemon.engineSnapshot.Pull(r.ctx))

	release()
	for range 3 {
		requireVersionRefusal(t, <-errs)
	}
	assert.Equal(t, 1, r.server.count(syncwire.PathProviderLease), "the waiting requests ask nothing")

	r.server.setVersion(syncwire.ContractVersion)
	r.pull()
	lease, err := r.daemon.leases.Get(r.ctx, accountKey, syncwire.LeasePurposeTurn)
	require.NoError(t, err)
	assert.Equal(t, accountSecret+"-2", lease.APIKey, "the key leased before the mismatch is not served after it either")
}

// callGateway 像 CLI 子进程那样经本机网关发一个请求。
func callGateway(t *testing.T, req agentruntime.RunRequest) (int, string) {
	t.Helper()
	require.NotEmpty(t, req.GatewayURL)
	httpReq, err := http.NewRequest(http.MethodPost, req.GatewayURL+"/v1/messages", bytes.NewReader([]byte(`{"model":"any"}`)))
	require.NoError(t, err)
	httpReq.Header.Set("x-api-key", req.GatewayToken)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(httpReq)
	require.NoError(t, err, "the gateway must answer, not hang")
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// Given 桌面端附带的租约（带着供应商自己的元数据），When 版本不一致，Then 已在跑的一轮与新的
// 一轮都照常经网关到达上游，用的是附带的 key、端点与模型；靠账号租约在跑的那一轮则明确失败。
func TestSyncVersion_GivenAttachedLeases_WhenPaused_ThenRunningAndNewTurnsKeepWorking(t *testing.T) {
	type call struct{ key, model string }
	calls := make(chan call, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		calls <- call{req.Header.Get("x-api-key"), body.Model}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(upstream.Close)

	r := newVersionRig(t)
	r.pull()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	require.NoError(t, r.daemon.gateway.Start(ctx))
	t.Cleanup(func() { _ = r.daemon.gateway.Stop(context.Background()) })

	// 靠账号租约的一轮先开起来。
	onAccountLease := make(chan agentruntime.Event)
	r.rt.turns <- onAccountLease
	r.server.set(func(s *versionServer) { s.snapshot.Providers[0].BaseURL = upstream.URL })
	r.pull()
	require.NoError(t, r.run(&agentrewire.RuntimeRunRequest{EngineProfile: fullProfile(accountKey)}))
	accountTurn := r.ranTurn()
	status, body := callGateway(t, accountTurn)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, call{accountSecret + "-1", "account-model"}, <-calls)

	// 没有附带租约时先确认账号那一轮会明确失败、不碰上游。
	r.pause()
	status, body = callGateway(t, accountTurn)
	assert.GreaterOrEqual(t, status, 400)
	assert.Contains(t, body, otherVersion)
	assert.Contains(t, body, syncwire.ContractVersion)
	assert.NotContains(t, body, accountSecret)
	assert.Empty(t, calls)
	close(onAccountLease)

	// 暂停期间开新的一轮。
	newTurn := make(chan agentruntime.Event)
	r.rt.turns <- newTurn
	require.NoError(t, r.run(&agentrewire.RuntimeRunRequest{
		EngineProfile:  fullProfile(accountKey),
		ProviderLeases: []*agentrewire.ProviderLease{attachedLease(upstream.URL, "sk-desk")},
	}))
	attachedTurn := r.ranTurn()
	require.NotNil(t, attachedTurn.Provider)
	assert.Equal(t, "From the desktop", attachedTurn.Provider.Name)
	require.NotNil(t, attachedTurn.Effective)
	assert.Equal(t, "desktop-model", attachedTurn.Effective.ModelID, "account metadata is not used")
	status, body = callGateway(t, attachedTurn)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, call{"sk-desk", "desktop-model"}, <-calls)

	// 恢复后再次不一致：已经在跑的、靠附带租约的那一轮不受影响。
	r.server.setVersion(syncwire.ContractVersion)
	r.pull()
	status, body = callGateway(t, attachedTurn)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, "sk-desk", (<-calls).key)
	r.pause()
	status, body = callGateway(t, attachedTurn)
	require.Equal(t, http.StatusOK, status, body)
	assert.Equal(t, call{"sk-desk", "desktop-model"}, <-calls)
	assert.Empty(t, r.server.take(), "no request while paused")
	close(newTurn)
}

// Given 一份过期的或不带供应商元数据的附带租约，When 版本不一致，Then 它供不了这一轮：报版本
// 不一致，不拿账号元数据补，也不留下这份租约。
func TestSyncVersion_GivenAnUnusableAttachedLease_WhenPaused_ThenTheTurnIsRefused(t *testing.T) {
	expired := attachedLease("http://127.0.0.1:1", "sk-desk")
	expired.ExpiresAt = time.Now().Add(-time.Minute).UnixMilli()
	bare := attachedLease("http://127.0.0.1:1", "sk-desk")
	bare.Type = ""
	for name, lease := range map[string]*agentrewire.ProviderLease{"expired": expired, "without metadata": bare} {
		t.Run(name, func(t *testing.T) {
			r := newVersionRig(t)
			r.pull()
			r.pause()
			requireVersionRefusal(t, r.run(&agentrewire.RuntimeRunRequest{
				EngineProfile: fullProfile(accountKey), ProviderLeases: []*agentrewire.ProviderLease{lease},
			}))
			assert.Empty(t, r.rt.ran)
			assert.Empty(t, r.daemon.leases.AttachedProviders())
		})
	}
}
