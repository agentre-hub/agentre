package server_svc_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre/internal/pkg/code"
	"github.com/agentre-hub/agentre/internal/pkg/ctlclient"
)

// countRequests 换掉默认 transport：只计数、不联网。
func countRequests(t *testing.T) *int {
	t.Helper()
	n := 0
	old := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		n++
		return nil, errors.New("no network in tests")
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	return &n
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Given AGENTRE_ENV=test，When 核对或登录官方 server（包括 net/http 最后会连到同一台的各种
// 写法），Then 不发任何请求、不动本机状态，直接说明原因。
func TestLogin_GivenTheTestEnv_ThenEveryFormOfTheOfficialServerIsRefusedBeforeAnyRequest(t *testing.T) {
	for _, env := range []string{"test", " TEST "} {
		for _, address := range []string{
			"https://app.agentrehub.com/",
			ctlclient.DefaultServerURL,
			" https://app.agentrehub.com ",
			"HTTPS://APP.AgentreHub.COM",
			"http://app.agentrehub.com",
			"https://app.agentrehub.com:443",
			"https://app.agentrehub.com:8443/path?q=1#f",
			"https://app.agentrehub.com.",
			"https://app.agentrehub.com..",
			"https://APP.AGENTREHUB.COM..",
			"https://user:pw@app.agentrehub.com",
			"https://ａｐｐ.agentrehub.com",
			"https://app。agentrehub。com",
			"https://app\u00ad.agentrehub.com",
			"app.agentrehub.com",
			"app.agentrehub.com:443",
			"//app.agentrehub.com",
		} {
			t.Run(env+" "+address, func(t *testing.T) {
				t.Setenv("AGENTRE_ENV", env)
				requests := countRequests(t)
				svc, _, _ := setupServerSvc(t, "") // repo 没有任何预期：读写状态都会失败

				_, err := svc.CheckURL(context.Background(), address)
				assertOfficialRefused(t, err)
				_, err = svc.StartLogin(context.Background(), address)
				assertOfficialRefused(t, err)
				assert.Zero(t, *requests)
			})
		}
	}
}

func assertOfficialRefused(t *testing.T, err error) {
	t.Helper()
	var coded *httputils.Error
	require.ErrorAs(t, err, &coded)
	assert.Equal(t, code.ServerOfficialInTestEnv, coded.Code)
}

// 只像、不是官方 server 的地址照常核对与登录。
func TestLogin_GivenTheTestEnv_ThenOtherServersAreNotRefused(t *testing.T) {
	for _, address := range []string{
		"http://127.0.0.1:8443",
		"https://app.agentrehub.com.example.test",
		"https://xapp.agentrehub.com",
		"https://agentrehub.com",
		"https://app.agentrehub.com@127.0.0.1:8443",
		"https://example.test/app.agentrehub.com?u=https://app.agentrehub.com",
	} {
		t.Run(address, func(t *testing.T) {
			t.Setenv("AGENTRE_ENV", "test")
			assertRequested(t, address)
		})
	}
}

// 其它环境不受影响。
func TestLogin_GivenAnyOtherEnv_ThenTheOfficialServerIsNotRefused(t *testing.T) {
	for _, env := range []string{"", "dev", "prod", "pre", "testing"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("AGENTRE_ENV", env)
			assertRequested(t, ctlclient.DefaultServerURL)
		})
	}
}

func assertRequested(t *testing.T, address string) {
	t.Helper()
	requests := countRequests(t)
	svc, repo, _ := setupServerSvc(t, "")
	repo.EXPECT().Get(gomock.Any()).Return(nil, nil)
	_, err := svc.CheckURL(context.Background(), address)
	require.Error(t, err)
	assert.Equal(t, 1, *requests)
	_, err = svc.StartLogin(context.Background(), address)
	require.Error(t, err)
	assert.Equal(t, 2, *requests)
}

// 拒绝的就是登录框默认的那一台：两处常量改了一处，这道保护就失效。
func TestLogin_TheRefusedServerIsTheLoginDialogsDefault(t *testing.T) {
	src, err := os.ReadFile("../../../frontend/src/components/agentre/remote-devices/login-dialog.tsx")
	require.NoError(t, err)
	found := regexp.MustCompile(`DEFAULT_SERVER_URL = "([^"]+)"`).FindSubmatch(src)
	require.Len(t, found, 2)
	dialog, err := url.Parse(string(found[1]))
	require.NoError(t, err)
	official, err := url.Parse(ctlclient.DefaultServerURL)
	require.NoError(t, err)
	assert.Equal(t, official.Host, dialog.Host)
}
