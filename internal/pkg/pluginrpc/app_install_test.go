package pluginrpc_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/pluginstore"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
)

// gatedStore 的 Fetch 停在 release 上，像真的下载一样听从自己拿到的 ctx。
type gatedStore struct {
	fakeStore
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (g *gatedStore) Fetch(ctx context.Context, src pluginstore.Source) (pluginstore.Fetched, error) {
	g.calls.Add(1)
	g.entered <- struct{}{}
	select {
	case <-ctx.Done():
		return pluginstore.Fetched{}, ctx.Err()
	case <-g.release:
		if strings.Contains(src.URL, "other") {
			return pluginstore.Fetched{}, errors.New("unreachable")
		}
		return g.fetched, g.fetchErr
	}
}

func gitInstall(url string) *agentrewire.AppInstallRequest {
	return &agentrewire.AppInstallRequest{Source: &agentrewire.AppInstallSource{Type: "git", Url: url, Path: "status-panel"}}
}

// 手机锁屏、页面刷新都会断开连接，连接一断在飞请求的 ctx 就被取消；安装要继续做完。
func TestAppInstall_GivenTheConnectionDrops_ThenTheInstallStillFinishes(t *testing.T) {
	t.Parallel()
	h, _, _, _, apps, store, _, _, _, _ := newTestHandlers()
	gated := &gatedStore{fakeStore: *store, entered: make(chan struct{}, 1), release: make(chan struct{})}
	h.Store = gated

	ctx, disconnect := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := h.AppPort().Install(ctx, gitInstall("https://example.com/repo.git"))
		done <- err
	}()
	<-gated.entered
	disconnect()
	close(gated.release)

	require.NoError(t, <-done)
	assert.NotNil(t, apps.installReq)
}

// 重连后再发一次同样的安装，并入还在做的那一次，拿到同一个结果，不重复下载。
func TestAppInstall_GivenTheSameInstallIsStillRunning_ThenTheSecondRequestJoinsIt(t *testing.T) {
	t.Parallel()
	h, _, _, _, _, store, _, _, _, _ := newTestHandlers()
	gated := &gatedStore{fakeStore: *store, entered: make(chan struct{}, 3), release: make(chan struct{})}
	h.Store = gated

	var wg sync.WaitGroup
	ids := make([]string, 2)
	install := func(i int) {
		defer wg.Done()
		resp, err := h.AppPort().Install(context.Background(), gitInstall("https://example.com/repo.git"))
		if assert.NoError(t, err) {
			ids[i] = resp.App.Id
		}
	}
	wg.Add(2)
	go install(0)
	<-gated.entered
	go install(1)

	// 换一个来源不并入，照常自己下载。
	other := make(chan struct{})
	go func() {
		_, _ = h.AppPort().Install(context.Background(), gitInstall("https://example.com/other.git"))
		close(other)
	}()
	<-gated.entered
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int32(2), gated.calls.Load())

	close(gated.release)
	wg.Wait()
	<-other
	assert.Equal(t, []string{"new-app", "new-app"}, ids)
}
