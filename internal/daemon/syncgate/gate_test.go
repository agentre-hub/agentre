package syncgate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

// newerSyncVersion 是恢复检查时 healthz 报告的又一个版本：由当前版本推导，升版本时永远不会与它相等。
const newerSyncVersion = syncwire.ContractVersion + "-newer"

// otherSyncVersion 是 server 报告的另一个同步契约版本:由当前版本推导,升版本时永远不会与它相等。
const otherSyncVersion = syncwire.ContractVersion + "-other"

type doer func(*http.Request) (*http.Response, error)

func (d doer) Do(r *http.Request) (*http.Response, error) { return d(r) }

func answer(status int, body string) doer {
	return func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	}
}

func send(t *testing.T, g *Gate, request Request, client HTTPDoer) (Response, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, "http://account.example", nil)
	require.NoError(t, err)
	return g.Do(client, request, req, 1<<10)
}

const refusal = `{"code":30506,"msg":"x","data":{"server_version":"` + otherSyncVersion + `","client_version":"echoed"}}`

func begin(t *testing.T, g *Gate) Request {
	t.Helper()
	request, err := g.Begin()
	require.NoError(t, err)
	return request
}

func equal(context.Context) error { return nil }
func nothing(uint64) error        { return nil }

// 只有 HTTP 426 加 30506 才是版本不一致：别的状态、别的码、读不出来的应答都照普通应答交回。
func TestGate_Do_OnlyA426WithTheBusinessCodePauses(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		pauses bool
	}{
		"426 and 30506":              {http.StatusUpgradeRequired, refusal, true},
		"426 without the code":       {http.StatusUpgradeRequired, `{"code":1,"data":{"server_version":"` + otherSyncVersion + `"}}`, false},
		"426 from a proxy":           {http.StatusUpgradeRequired, `<html>upgrade</html>`, false},
		"426 with an empty body":     {http.StatusUpgradeRequired, ``, false},
		"426 with a truncated body":  {http.StatusUpgradeRequired, refusal[:40], false},
		"426 with mistyped versions": {http.StatusUpgradeRequired, `{"code":30506,"data":{"server_version":2}}`, false},
		"400 with the code":          {http.StatusBadRequest, refusal, false},
		"200 with the code":          {http.StatusOK, refusal, false},
	} {
		t.Run(name, func(t *testing.T) {
			g := New(nil)
			var header string
			resp, err := send(t, g, begin(t, g), doer(func(r *http.Request) (*http.Response, error) {
				header = r.Header.Get(syncwire.HeaderContractVersion)
				return answer(tc.status, tc.body)(r)
			}))
			assert.Equal(t, syncwire.ContractVersion, header)
			if !tc.pauses {
				require.NoError(t, err)
				assert.Equal(t, tc.status, resp.StatusCode)
				assert.Equal(t, tc.body, string(resp.Body))
				assert.NoError(t, g.Refusal())
				return
			}
			var mismatch *syncwire.VersionMismatchError
			require.ErrorAs(t, err, &mismatch)
			assert.Equal(t, syncwire.VersionMismatch{ServerVersion: otherSyncVersion, ClientVersion: syncwire.ContractVersion}, mismatch.VersionMismatch)
			_, paused := g.Begin()
			require.ErrorAs(t, paused, &mismatch)
			server, agentred, ok := rpcerror.SyncVersions(g.Refusal())
			assert.True(t, ok)
			assert.Equal(t, []string{otherSyncVersion, syncwire.ContractVersion}, []string{server, agentred})
		})
	}
}

func TestGate_Do_GivenANetworkOrReadFailure_ThenItNeitherPausesNorResumes(t *testing.T) {
	broken := doer(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUpgradeRequired, Body: io.NopCloser(io.MultiReader(
			strings.NewReader(refusal), iotestErr{})), Request: r}, nil
	})
	unreachable := doer(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") })
	for _, client := range []HTTPDoer{broken, unreachable} {
		g := New(nil)
		_, err := send(t, g, begin(t, g), client)
		require.Error(t, err)
		require.NoError(t, g.Refusal())

		late := begin(t, g)
		_, err = send(t, g, late, answer(http.StatusUpgradeRequired, refusal))
		require.Error(t, err)
		_, err = send(t, g, late, client)
		require.Error(t, err)
		require.Error(t, g.Refusal())
	}
}

type iotestErr struct{}

func (iotestErr) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

// 暂停之前发出的请求，答得再成功也不能落地、不能解除暂停；段号在开始与解除暂停时都变。
func TestGate_Commit_GivenAnAnswerFromBeforeThePause_ThenItIsDropped(t *testing.T) {
	g := New(nil)
	stale := begin(t, g)
	_, err := send(t, g, begin(t, g), answer(http.StatusUpgradeRequired, refusal))
	require.Error(t, err)
	paused := g.Epoch()
	assert.NotEqual(t, stale.Epoch(), paused)

	applied := false
	apply := func(uint64) error { applied = true; return nil }
	_, err = g.Commit(t.Context(), stale, apply)
	var mismatch *syncwire.VersionMismatchError
	require.ErrorAs(t, err, &mismatch)
	assert.False(t, applied)

	blocked, _ := g.Begin()
	recheck, err := g.Recheck(t.Context(), blocked, equal)
	require.NoError(t, err)
	require.Error(t, g.Refusal(), "an equal version alone does not resume: the new snapshot has to be in place")
	var used uint64
	recovered, err := g.Commit(t.Context(), recheck, func(epoch uint64) error { used = epoch; return nil })
	require.NoError(t, err)
	assert.True(t, recovered)
	require.NoError(t, g.Refusal())
	assert.Equal(t, g.Epoch(), used, "the data applied by the recovery belongs to the resumed stretch")
	assert.NotEqual(t, paused, used)

	_, err = g.Commit(t.Context(), stale, apply)
	require.ErrorIs(t, err, ErrSuperseded, "nor after the recovery")
	assert.False(t, applied)
}

// 落地失败就还在暂停。
func TestGate_Commit_GivenApplyFails_ThenItStaysPaused(t *testing.T) {
	g := New(nil)
	_, _ = send(t, g, begin(t, g), answer(http.StatusUpgradeRequired, refusal))
	blocked, _ := g.Begin()
	recheck, err := g.Recheck(t.Context(), blocked, equal)
	require.NoError(t, err)
	epoch := g.Epoch()

	_, err = g.Commit(t.Context(), recheck, func(uint64) error { return errors.New("disk full") })
	require.ErrorContains(t, err, "disk full")
	require.Error(t, g.Refusal())
	assert.Equal(t, epoch, g.Epoch())
}

// 核对发出之后才到的「不一致」比它新；之后重新核对才能恢复。
func TestGate_Commit_GivenAMismatchAfterTheRecheckWasSent_ThenOnlyANewRecheckResumes(t *testing.T) {
	g := New(nil)
	inFlight := begin(t, g)
	_, _ = send(t, g, begin(t, g), answer(http.StatusUpgradeRequired, refusal))
	blocked, _ := g.Begin()
	recheck, err := g.Recheck(t.Context(), blocked, func(context.Context) error {
		_, err := send(t, g, inFlight, answer(http.StatusUpgradeRequired, refusal))
		require.Error(t, err)
		return nil
	})
	require.NoError(t, err)
	_, err = g.Commit(t.Context(), recheck, nothing)
	require.Error(t, err)
	require.Error(t, g.Refusal())

	recheck, err = g.Recheck(t.Context(), blocked, equal)
	require.NoError(t, err)
	_, err = g.Commit(t.Context(), recheck, nothing)
	require.NoError(t, err)
	require.NoError(t, g.Refusal())
}

func TestGate_Recheck_GivenANewVersionOrAFailure_ThenItUpdatesOrKeepsTheVersions(t *testing.T) {
	g := New(nil)
	_, _ = send(t, g, begin(t, g), answer(http.StatusUpgradeRequired, refusal))
	blocked, _ := g.Begin()

	_, err := g.Recheck(t.Context(), blocked, func(context.Context) error { return syncwire.CheckVersion(newerSyncVersion, syncwire.ContractVersion) })
	require.Error(t, err)
	server, _, _ := rpcerror.SyncVersions(g.Refusal())
	assert.Equal(t, newerSyncVersion, server)

	_, err = g.Recheck(t.Context(), blocked, func(context.Context) error { return errors.New("unreachable") })
	require.ErrorContains(t, err, "unreachable")
	server, _, _ = rpcerror.SyncVersions(g.Refusal())
	assert.Equal(t, newerSyncVersion, server, "a failure keeps the last known versions")
}

// 状态属于一个账号连接：换了连接（包括登出后重新登录同一个账号）就从零开始，旧连接上的
// 426、落地与核对都不算。
func TestGate_GivenAnotherConnection_ThenNothingOldCountsForIt(t *testing.T) {
	st, err := state.Load(t.TempDir())
	require.NoError(t, err)
	st.Login("42", state.AccountCredential{AccessToken: "a"})
	g := New(st.AccountConnection)
	old := begin(t, g)
	_, _ = send(t, g, old, answer(http.StatusUpgradeRequired, refusal))
	blocked, _ := g.Begin()
	recheck, err := g.Recheck(t.Context(), blocked, func(context.Context) error {
		st.Logout()
		st.Login("42", state.AccountCredential{AccessToken: "a"})
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, g.Refusal(), "the pause is not inherited")

	_, err = send(t, g, old, answer(http.StatusUpgradeRequired, refusal))
	require.ErrorIs(t, err, ErrSuperseded)
	require.NoError(t, g.Refusal(), "a late refusal does not pause the new connection")
	for _, request := range []Request{old, recheck} {
		_, err = g.Commit(t.Context(), request, nothing)
		require.ErrorIs(t, err, ErrSuperseded)
	}

	_, err = send(t, g, begin(t, g), answer(http.StatusUpgradeRequired, refusal))
	require.Error(t, err)
	_, err = g.Commit(t.Context(), recheck, nothing)
	require.ErrorIs(t, err, ErrSuperseded, "a late recheck does not resume it either")
	require.Error(t, g.Refusal())

	st.Mutate(func(s *state.State) { s.Credential.AccessToken = "rotated" })
	require.Error(t, g.Refusal(), "a refreshed credential is the same connection")
}

// 查的同时开始或解除暂停，都不能被当成「没有」；查到了就是查到了。
func TestFind_GivenThePauseChangesDuringTheLookup_ThenNotFoundIsARefusal(t *testing.T) {
	stop := errors.New("paused")
	refusals := func(values ...error) func() error {
		return func() error { next := values[0]; values = values[1:]; return next }
	}
	missing := func() (int, bool) { return 0, false }

	_, _, err := Find(refusals(stop), missing)
	require.ErrorIs(t, err, stop, "paused before, resumed meanwhile")
	_, _, err = Find(refusals(nil, stop), missing)
	require.ErrorIs(t, err, stop, "paused meanwhile")
	_, found, err := Find(refusals(nil, nil), missing)
	require.NoError(t, err)
	require.False(t, found)
	value, found, err := Find(refusals(stop), func() (int, bool) { return 7, true })
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 7, value)
	_, found, err = Find(nil, missing)
	require.NoError(t, err)
	require.False(t, found)
}

func TestCheckServer_SendsNeitherACredentialNorTheVersionHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/prefix/v1/healthz", r.URL.Path)
		assert.Empty(t, r.Header.Get(syncwire.HeaderContractVersion))
		assert.Empty(t, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"code":0,"data":{"status":"ok","sync_version":"`+syncwire.ContractVersion+`"}}`)
	}))
	t.Cleanup(server.Close)
	require.NoError(t, CheckServer(t.Context(), server.Client(), server.URL+"/prefix/"))
}
