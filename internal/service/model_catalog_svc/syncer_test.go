package model_catalog_svc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

const (
	serverA = "https://a.example"
	serverB = "https://b.example"
)

func answer(revision string, length int) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"revision": revision, "models": []any{map[string]any{"name": "house-model", "context_length": length}},
	})
	return b
}

// harness 是一份可控的环境:账号、应答、时钟与换上的资料。
type harness struct {
	t     *testing.T
	store model_catalog_svc.Store

	mu       sync.Mutex
	server   string
	answer   json.RawMessage
	err      error
	asked    []string // 每次请求带的版本号
	applied  usagekit.Catalog
	block    chan struct{} // 非 nil 时请求停在这里
	started  chan struct{}
	inflight int
	maxSeen  int

	delays chan time.Duration
	tick   chan time.Time
}

func newHarness(t *testing.T) *harness {
	return &harness{
		t: t, server: serverA, answer: answer("r1", 111_000),
		store:   model_catalog_svc.NewFileStore(filepath.Join(t.TempDir(), "model-catalog.json")),
		started: make(chan struct{}, 100), delays: make(chan time.Duration, 100), tick: make(chan time.Time),
	}
}

func (h *harness) syncer() *model_catalog_svc.Syncer {
	s := model_catalog_svc.New(model_catalog_svc.Options{
		Server: func(context.Context) (string, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.server, nil
		},
		Fetch: func(ctx context.Context, revision string) (json.RawMessage, error) {
			h.mu.Lock()
			h.asked = append(h.asked, revision)
			h.inflight++
			h.maxSeen = max(h.maxSeen, h.inflight)
			block, data, err := h.block, h.answer, h.err
			h.mu.Unlock()
			defer func() {
				h.mu.Lock()
				h.inflight--
				h.mu.Unlock()
			}()
			h.started <- struct{}{}
			if block != nil {
				select {
				case <-block:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return data, err
		},
		Store: h.store,
		Apply: func(c usagekit.Catalog) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.applied = c
		},
		After: func(d time.Duration) <-chan time.Time {
			h.delays <- d
			return h.tick
		},
		Jitter: func() float64 { return 0.5 },
	})
	h.t.Cleanup(s.Stop)
	return s
}

func (h *harness) set(f func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f()
}

// length 是换上的资料里 house-model 的长度;内置资料里没有这个名字,为 0。
func (h *harness) length() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	m, _ := h.applied.Context("house-model")
	return m.Length
}

func (h *harness) revisions() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.asked...)
}

func (h *harness) delay() time.Duration {
	h.t.Helper()
	select {
	case d := <-h.delays:
		return d
	case <-time.After(5 * time.Second):
		h.t.Fatal("the schedule did not arm its timer")
		return 0
	}
}

func TestSyncer_WhenSignedOut_ThenNeverFetchesAndUsesTheBuiltinCatalog(t *testing.T) {
	h := newHarness(t)
	h.server = ""
	s := h.syncer()
	s.Start(context.Background())
	h.delay()
	require.NoError(t, s.Refresh(context.Background()))
	assert.Empty(t, h.revisions())
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Equal(t, builtin.BuiltinCatalog(), h.applied)
}

func TestSyncer_GivenAFetch_ThenItIsAppliedSavedAndAskedConditionally(t *testing.T) {
	h := newHarness(t)
	s := h.syncer()
	require.NoError(t, s.Refresh(context.Background()))
	assert.Equal(t, 111_000, h.length())

	h.set(func() { h.answer = json.RawMessage(`{"revision":"r1","unchanged":true}`) })
	require.NoError(t, s.Refresh(context.Background()))
	assert.Equal(t, 111_000, h.length())
	assert.Equal(t, []string{"", "r1"}, h.revisions())

	// 下次启动:网络不通也用存下的这一份,且版本号接着用。
	h.set(func() { h.err = errors.New("offline") })
	h.applied = usagekit.Catalog{}
	next := h.syncer()
	next.Start(context.Background())
	assert.Equal(t, 111_000, h.length(), "Start 返回时存下的一份已经换上,不等网络")
	h.delay()
	assert.Equal(t, "r1", h.revisions()[2])
}

func TestSyncer_WhenTheAnswerIsBad_ThenTheCurrentCatalogStays(t *testing.T) {
	h := newHarness(t)
	s := h.syncer()
	require.NoError(t, s.Refresh(context.Background()))
	for _, bad := range []string{
		`{"revision":"r2","models":[]}`,
		`{"revision":"r2","unchanged":true}`, // 问的是 r1,答没变却是另一个版本号。
		`nonsense`,
	} {
		h.set(func() { h.answer = json.RawMessage(bad) })
		assert.Error(t, s.Refresh(context.Background()), bad)
		assert.Equal(t, 111_000, h.length(), bad)
	}
	h.set(func() { h.err = errors.New("boom") })
	assert.Error(t, s.Refresh(context.Background()))
	assert.Equal(t, 111_000, h.length())
}

func TestSyncer_WhenTheSavedCopyIsCorrupt_ThenTheBuiltinCatalogAndAFullFetch(t *testing.T) {
	h := newHarness(t)
	path := filepath.Join(t.TempDir(), "model-catalog.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"server":"`+serverA+`","catalog":{"revision":`), 0o600))
	h.store = model_catalog_svc.NewFileStore(path)
	h.err = errors.New("offline")
	s := h.syncer()
	s.Start(context.Background())
	h.delay()
	assert.Zero(t, h.length())
	assert.Equal(t, []string{""}, h.revisions())

	h.set(func() { h.err = nil })
	require.NoError(t, s.Refresh(context.Background()))
	assert.Equal(t, 111_000, h.length())
}

// 资料不是账号数据,但它属于一台 server:登出用内置的,换一台 server 不沿用上一台的。
func TestSyncer_WhenSignedOutOrMovedToAnotherServer_ThenTheSavedCopyIsNotUsed(t *testing.T) {
	h := newHarness(t)
	s := h.syncer()
	s.Start(context.Background())
	h.delay()
	require.Equal(t, 111_000, h.length())

	h.set(func() { h.server = "" })
	s.AccountChanged(context.Background())
	assert.Zero(t, h.length(), "登出:内置的一份")
	h.delay()

	h.set(func() { h.server, h.err = serverB, errors.New("offline") })
	s.AccountChanged(context.Background())
	h.delay()
	assert.Zero(t, h.length(), "另一台 server 还没取到:内置的一份")
	assert.Equal(t, "", h.revisions()[len(h.revisions())-1], "不拿上一台的版本号去问")

	h.set(func() { h.server = serverA })
	s.AccountChanged(context.Background())
	assert.Equal(t, 111_000, h.length(), "回到原来那台:存下的一份立刻可用")
}

func TestSyncer_WhenTheAccountChangesDuringAFetch_ThenThatAnswerIsDropped(t *testing.T) {
	h := newHarness(t)
	block := make(chan struct{})
	h.block = block
	s := h.syncer()
	done := make(chan error, 1)
	go func() { done <- s.Refresh(context.Background()) }()
	<-h.started
	h.set(func() { h.server = "" })
	s.AccountChanged(context.Background())
	close(block)
	require.NoError(t, <-done)
	assert.Zero(t, h.length())
	_, err := h.store.Load()
	assert.ErrorIs(t, err, os.ErrNotExist, "丢掉的应答也不存")
}

func TestSyncer_WhenAskedWhileFetching_ThenOneRequestInFlight(t *testing.T) {
	h := newHarness(t)
	block := make(chan struct{})
	h.block = block
	s := h.syncer()
	var wg sync.WaitGroup
	wg.Go(func() { assert.NoError(t, s.Refresh(context.Background())) })
	<-h.started
	for range 5 {
		wg.Go(func() { assert.NoError(t, s.Refresh(context.Background())) })
	}
	// 等的一方自己的 ctx 结束就先走,不影响那一次请求。
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, s.Refresh(gone), context.Canceled)
	close(block)
	wg.Wait()
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Equal(t, 1, h.maxSeen)
}

func TestSyncer_Schedule_HourlyWithJitterAndBackoffOnFailure(t *testing.T) {
	h := newHarness(t)
	h.err = errors.New("offline")
	s := h.syncer()
	s.Start(context.Background())

	jittered := func(d time.Duration) time.Duration { return d - d/20 } // Jitter()=0.5,最多早 10%
	for _, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute,
		16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
		assert.Equal(t, jittered(want), h.delay())
		if want != time.Hour {
			h.tick <- time.Time{}
			continue
		}
		h.tick <- time.Time{}
	}
	h.delay()
	h.set(func() { h.err = nil })
	h.tick <- time.Time{}
	assert.Equal(t, jittered(time.Hour), h.delay(), "取到了就回到每小时")
}

func TestSyncer_Stop_CancelsTheFetchAndEndsTheSchedule(t *testing.T) {
	h := newHarness(t)
	h.block = make(chan struct{})
	s := h.syncer()
	s.Start(context.Background())
	<-h.started
	s.Stop()
	assert.Zero(t, func() int { h.mu.Lock(); defer h.mu.Unlock(); return h.inflight }(), "Stop 返回时请求已经收掉")
	require.NoError(t, s.Refresh(context.Background()))
	assert.Len(t, h.revisions(), 1, "停了就不再发")
}
