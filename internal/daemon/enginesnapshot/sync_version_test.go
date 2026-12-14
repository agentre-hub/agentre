package enginesnapshot

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// otherVersion 是 server 报告的另一个版本:由当前契约版本推导,升版本时永远不会与它相等。
const otherVersion = syncwire.ContractVersion + "-other"

// versionDoer 是进程内的 server：healthz 可以停住，按 version 答三种请求。
type versionDoer struct {
	mu       sync.Mutex
	version  string
	gate     chan struct{}
	requests []string
}

func (d *versionDoer) Do(r *http.Request) (*http.Response, error) {
	d.mu.Lock()
	d.requests = append(d.requests, r.URL.Path)
	version, gate := d.version, d.gate
	d.mu.Unlock()
	status, body := http.StatusOK, encodeSnapshot(syncwire.EngineSnapshot{
		EngineProfiles: []syncwire.SnapshotEngineProfile{profile("eng-x", "codex", syncwire.EngineProfileConfig{Sandbox: "read-only"})},
	})
	switch {
	case r.URL.Path == "/v1/healthz":
		if gate != nil {
			<-gate
		}
		body = `{"code":0,"data":{"status":"ok","sync_version":"` + version + `"}}`
	case version != syncwire.ContractVersion:
		status, body = http.StatusUpgradeRequired, `{"code":30506,"data":{"server_version":"`+version+`"}}`
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (d *versionDoer) set(version string, gate chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.version, d.gate = version, gate
}

func (d *versionDoer) take() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.requests
	d.requests = nil
	return out
}

func versionManager(t *testing.T, d *versionDoer, opts Options) *Manager {
	t.Helper()
	opts.State = loggedInState(t)
	opts.ServerURL = func() string { return "https://account.example" }
	opts.AccessToken = func() string { return testAccessToken }
	opts.HTTPClient = d
	opts.Logf = func(string, ...any) {}
	return New(opts)
}

// Given 暂停，When 三十个触发在一次核对途中到达，Then 它们合起来只再核对一次（那一次在它们
// 全部到达之后才发出），没有别的请求；不是每个触发一次。
func TestManager_GivenABurstOfTriggersWhilePaused_ThenTheyShareOneMoreCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &versionDoer{version: otherVersion}
		m := versionManager(t, d, Options{})
		require.Error(t, m.Pull(t.Context()))
		d.take()

		gate := make(chan struct{})
		d.set(otherVersion, gate)
		m.PullAsync(context.Background(), "first")
		synctest.Wait()
		require.Equal(t, []string{"/v1/healthz"}, d.take())
		for range 30 {
			m.PullAsync(context.Background(), "account_signal")
		}
		close(gate)
		synctest.Wait()

		assert.Equal(t, []string{"/v1/healthz"}, d.take())
		m.PullAsync(context.Background(), "a later trigger")
		synctest.Wait()
		assert.Equal(t, []string{"/v1/healthz"}, d.take(), "a later trigger asks again")
	})
}

// 恢复后的第一份快照走 OnRecovered（补报），平时走 OnApplied；没有 OnRecovered 时退回 OnApplied。
func TestManager_GivenRecovery_ThenItIsAnnouncedOnceInsteadOfAnOrdinaryApply(t *testing.T) {
	var applied, recovered atomic.Int32
	d := &versionDoer{version: syncwire.ContractVersion}
	m := versionManager(t, d, Options{
		OnApplied: func() { applied.Add(1) }, OnRecovered: func() { recovered.Add(1) },
	})
	require.NoError(t, m.Pull(t.Context()))
	d.set(otherVersion, nil)
	require.Error(t, m.Pull(t.Context()))
	d.set(syncwire.ContractVersion, nil)
	require.NoError(t, m.Pull(t.Context()))
	require.NoError(t, m.Pull(t.Context()))
	assert.Equal(t, []int32{2, 1}, []int32{applied.Load(), recovered.Load()})

	applied.Store(0)
	m = versionManager(t, d, Options{OnApplied: func() { applied.Add(1) }})
	d.set(otherVersion, nil)
	require.Error(t, m.Pull(t.Context()))
	d.set(syncwire.ContractVersion, nil)
	require.NoError(t, m.Pull(t.Context()))
	assert.Equal(t, int32(1), applied.Load())
}

// 被删配置的最后副本在暂停期间不能用；同一个账号恢复并重新拉取之后，钉住它的会话仍能继续。
func TestManager_GivenALastCopy_WhenPausedAndResumed_ThenItIsHiddenAndThenServedAgain(t *testing.T) {
	d := &versionDoer{version: syncwire.ContractVersion}
	m := versionManager(t, d, Options{})
	require.NoError(t, m.Pull(t.Context()))
	m.mu.Lock()
	m.removed["eng-deleted"] = Profile{Type: "codex"}
	m.mu.Unlock()
	resolves := func() bool { _, ok := m.ResolvePinnedEngineProfile("eng-deleted"); return ok }
	require.True(t, resolves())

	d.set(otherVersion, nil)
	require.Error(t, m.Pull(t.Context()))
	assert.False(t, resolves())
	d.set(syncwire.ContractVersion, nil)
	require.NoError(t, m.Pull(t.Context()))
	assert.True(t, resolves())
}

// 没有共用 Gate（agentred login 那一次拉取）时，它自己那份同样按账号连接走。
func TestManager_GivenItsOwnGate_WhenTheAccountIsLoggedInAgain_ThenTheOldSnapshotIsNotUsed(t *testing.T) {
	d := &versionDoer{version: syncwire.ContractVersion}
	m := versionManager(t, d, Options{})
	require.NoError(t, m.Pull(t.Context()))
	m.state.Login("account-1", state.AccountCredential{AccessToken: testAccessToken})
	_, ok := m.ResolveEngineProfile("eng-x")
	assert.False(t, ok)
	require.NoError(t, m.Pull(t.Context()))
	_, ok = m.ResolveEngineProfile("eng-x")
	assert.True(t, ok)
}

// Given 暂停，When 取完 server 地址与凭据、还没核对版本时换了账号，Then 用旧凭据拉到的快照不落
// 到新账号上：凭条认的是取凭据之前的那个连接。
func TestManager_GivenTheAccountChangesBeforeTheRecheck_ThenTheOldAccountsSnapshotIsNotApplied(t *testing.T) {
	d := &versionDoer{version: otherVersion}
	m := versionManager(t, d, Options{})
	require.Error(t, m.Pull(t.Context()))
	d.set(syncwire.ContractVersion, nil)
	token := m.accessToken
	m.accessToken = func() string {
		old := token()
		m.state.Login("account-2", state.AccountCredential{AccessToken: "new"})
		return old
	}

	require.Error(t, m.Pull(t.Context()))
	_, ok := m.ResolveEngineProfile("eng-x")
	assert.False(t, ok)
}
