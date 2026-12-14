package pluginstore

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/pluginspec"
)

func TestCatalog_GitRepoWithManifestDetailsAndBrokenEntryIsolation(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)

	// Valid plugin with SVG icon.
	plugDir := filepath.Join(workDir, "plugins", "good-plug")
	writeMinimalPlugin(t, plugDir, "good-plug", "1.2.3")
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"></svg>`
	if err := os.WriteFile(filepath.Join(plugDir, "icon.svg"), []byte(svg), 0o644); err != nil {
		t.Fatal(err)
	}
	// Inject icon into plugin.json.
	plugJSONPath := filepath.Join(plugDir, "plugin.json")
	rawPlug, err := os.ReadFile(plugJSONPath) //nolint:gosec // G304: 测试临时目录内文件
	if err != nil {
		t.Fatal(err)
	}
	updatedPlug := strings.Replace(string(rawPlug), `"displayName": "Demo Plugin",`, `"displayName": "Demo Plugin", "icon": "./icon.svg",`, 1)
	if err := os.WriteFile(plugJSONPath, []byte(updatedPlug), 0o644); err != nil { //nolint:gosec // G703: 测试临时目录内文件
		t.Fatal(err)
	}

	// Broken plugin entry.
	brokenDir := filepath.Join(workDir, "plugins", "broken-plug")
	if err := os.MkdirAll(brokenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "plugin.json"), []byte(`{bad`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Valid app entry.
	appDir := filepath.Join(workDir, "apps", "good-app")
	writeMinimalApp(t, appDir, "good-app", "0.5.0")

	indexJSON := `{
  "plugins": [
    {"id": "good-plug", "path": "plugins/good-plug"},
    {"id": "broken-plug", "path": "plugins/broken-plug"}
  ],
  "apps": [
    {"id": "good-app", "path": "apps/good-app"}
  ]
}`
	if err := os.WriteFile(filepath.Join(workDir, "index.json"), []byte(indexJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	c1 := commitAndPush(t, workDir, "catalog v1")

	st := New(t.TempDir(), WithAllowFileGit(true))
	cat, err := st.Catalog(context.Background(), SourceRef{URL: bareURL, Ref: "main"}, false)
	if err != nil {
		t.Fatalf("Catalog git: %v", err)
	}
	if cat.Commit != c1 {
		t.Fatalf("Commit = %q, want %q", cat.Commit, c1)
	}
	if len(cat.Plugins) != 1 || cat.Plugins[0].ID != "good-plug" {
		t.Fatalf("Plugins = %+v, want 1 good-plug", cat.Plugins)
	}
	p := cat.Plugins[0]
	if p.DisplayName != "Demo Plugin" || p.Version != "1.2.3" || p.Publisher != "Agentre" {
		t.Fatalf("unexpected plugin summary: %+v", p)
	}
	if !strings.HasPrefix(p.Icon, "data:image/svg+xml;base64,") {
		t.Fatalf("Icon = %q, want svg data URI", p.Icon)
	}
	if p.Manifest == nil || len(p.Manifest.Servers) != 1 || len(p.Manifest.Config) != 1 || len(p.Manifest.Permissions) != 1 {
		t.Fatalf("Manifest missing details: %+v", p.Manifest)
	}
	if len(cat.Apps) != 1 || cat.Apps[0].ID != "good-app" || cat.Apps[0].AppKind != "program" {
		t.Fatalf("Apps = %+v, want 1 good-app", cat.Apps)
	}
	if len(cat.Errors) != 1 || cat.Errors[0].ID != "broken-plug" {
		t.Fatalf("Errors = %+v, want 1 error for broken-plug", cat.Errors)
	}
}

func TestCatalog_HTTPSIndexCacheTTLStaleOnErrorAndSingleflight(t *testing.T) {
	var (
		hits       atomic.Int32
		failServer atomic.Bool
		gate       = make(chan struct{})
	)
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var body atomic.Value
	body.Store(`{
  "plugins": [
    {
      "id": "inline-plug",
      "archive": "https://example.com/inline-plug.tar.gz",
      "sha256": "` + shaA + `",
      "name": "inline-plug",
      "display_name": "Inline Plugin",
      "version": "1.0.0",
      "categories": ["tools"]
    },
    {
      "id": "bare-plug",
      "archive": "https://example.com/bare-plug.tar.gz",
      "sha256": "` + shaA + `"
    }
  ]
}`)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		if failServer.Load() {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	root := t.TempDir()
	st := New(root, WithHTTPClient(srv.Client()), WithClock(clock))
	ref := SourceRef{URL: srv.URL + "/index.json"}

	// Concurrent calls must collapse into a single upstream request.
	const callers = 8
	var wg sync.WaitGroup
	results := make([]*Catalog, callers)
	errs := make([]error, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = st.Catalog(context.Background(), ref, false)
		}(i)
	}
	time.Sleep(40 * time.Millisecond)
	close(gate)
	wg.Wait()

	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d err: %v", i, errs[i])
		}
		if len(results[i].Plugins) != 2 {
			t.Fatalf("caller %d plugins len = %d, want 2", i, len(results[i].Plugins))
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("concurrent calls hit server %d times, want 1", hits.Load())
	}
	if results[0].Plugins[0].DisplayName != "Inline Plugin" || results[0].Plugins[1].ID != "bare-plug" {
		t.Fatalf("unexpected plugins: %+v", results[0].Plugins)
	}

	// Within 1 hour: returns cached immediately without network.
	clockMu.Lock()
	now = now.Add(30 * time.Minute)
	clockMu.Unlock()
	cached, err := st.Catalog(context.Background(), ref, false)
	if err != nil || len(cached.Plugins) != 2 || hits.Load() != 1 {
		t.Fatalf("within TTL: err=%v hits=%d", err, hits.Load())
	}

	// After 1 hour, if upstream fails: returns cached catalog alongside error and preserves disk cache.
	clockMu.Lock()
	now = now.Add(45 * time.Minute)
	clockMu.Unlock()
	failServer.Store(true)

	stale, err := st.Catalog(context.Background(), ref, false)
	if err == nil {
		t.Fatalf("expected error on upstream failure")
	}
	if stale == nil || len(stale.Plugins) != 2 {
		t.Fatalf("expected cached catalog returned alongside error, got %+v", stale)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}

	// Force refresh succeeds when upstream recovers and updates cache.
	failServer.Store(false)
	body.Store(`{
  "plugins": [
    {
      "id": "inline-plug",
      "archive": "https://example.com/inline-plug-v2.tar.gz",
      "sha256": "` + shaB + `",
      "version": "2.0.0"
    }
  ]
}`)
	fresh, err := st.Catalog(context.Background(), ref, true)
	if err != nil {
		t.Fatalf("forced refresh: %v", err)
	}
	if len(fresh.Plugins) != 1 || fresh.Plugins[0].SHA256 != shaB {
		t.Fatalf("fresh = %+v, want updated shaB", fresh.Plugins)
	}

	// CheckUpdate against HTTPS index detects shaA -> shaB when installed version is empty.
	upd, err := st.CheckUpdate(context.Background(), Source{
		ID:     "inline-plug",
		Type:   SourceTypeIndex,
		URL:    ref.URL,
		SHA256: shaA,
	})
	if err != nil {
		t.Fatalf("CheckUpdate index: %v", err)
	}
	if !upd.HasUpdate || upd.SHA256 != shaB || upd.Version != "2.0.0" {
		t.Fatalf("upd = %+v, want HasUpdate=true SHA256=%s Version=2.0.0", upd, shaB)
	}
}

func TestCheckUpdate_IndexVersionPriorityAndSHA256Fallback(t *testing.T) {
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
  "plugins": [
    {
      "id": "versioned-plug",
      "archive": "https://example.com/versioned.tar.gz",
      "sha256": "` + shaB + `",
      "version": "1.0.0"
    },
    {
      "id": "unversioned-plug",
      "archive": "https://example.com/unversioned.tar.gz",
      "sha256": "` + shaB + `"
    }
  ]
}`))
	}))
	defer srv.Close()

	st := New(t.TempDir(), WithHTTPClient(srv.Client()))
	indexURL := srv.URL + "/index.json"

	// Same version, different sha256 -> no update because version takes precedence.
	updSameVer, err := st.CheckUpdate(context.Background(), Source{
		ID:      "versioned-plug",
		Type:    SourceTypeIndex,
		URL:     indexURL,
		Version: "1.0.0",
		SHA256:  shaA,
	})
	if err != nil {
		t.Fatalf("CheckUpdate same version: %v", err)
	}
	if updSameVer.HasUpdate || updSameVer.Version != "1.0.0" || updSameVer.SHA256 != shaB {
		t.Fatalf("updSameVer = %+v, want HasUpdate=false Version=1.0.0 SHA256=%s", updSameVer, shaB)
	}

	// Different version, same sha256 -> update exists.
	updDiffVer, err := st.CheckUpdate(context.Background(), Source{
		ID:      "versioned-plug",
		Type:    SourceTypeIndex,
		URL:     indexURL,
		Version: "0.9.0",
		SHA256:  shaB,
	})
	if err != nil {
		t.Fatalf("CheckUpdate diff version: %v", err)
	}
	if !updDiffVer.HasUpdate || updDiffVer.Version != "1.0.0" {
		t.Fatalf("updDiffVer = %+v, want HasUpdate=true Version=1.0.0", updDiffVer)
	}

	// Entry version unknown -> falls back to sha256.
	updNoEntryVer, err := st.CheckUpdate(context.Background(), Source{
		ID:      "unversioned-plug",
		Type:    SourceTypeIndex,
		URL:     indexURL,
		Version: "1.0.0",
		SHA256:  shaA,
	})
	if err != nil {
		t.Fatalf("CheckUpdate unversioned entry: %v", err)
	}
	if !updNoEntryVer.HasUpdate || updNoEntryVer.SHA256 != shaB {
		t.Fatalf("updNoEntryVer = %+v, want HasUpdate=true SHA256=%s", updNoEntryVer, shaB)
	}
}

func TestCatalog_IndexSizeLimit5MiB(t *testing.T) {
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	// > 256 KiB and <= 5 MiB must succeed for HTTPS index.
	pad300K := strings.Repeat("x", pluginspec.MaxManifestBytes+64*1024)
	mediumBody := `{"plugins":[{"id":"big-inline","archive":"https://example.com/a.tar.gz","sha256":"` + shaA + `","description":"` + pad300K + `"}]}`
	overLimitBody := `{"plugins":[],"pad":"` + strings.Repeat("x", pluginspec.MaxIndexBytes+1024) + `"}`

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/over.json" {
			_, _ = w.Write([]byte(overLimitBody))
			return
		}
		_, _ = w.Write([]byte(mediumBody))
	}))
	defer srv.Close()

	st := New(t.TempDir(), WithHTTPClient(srv.Client()), WithAllowFileGit(true))

	cat, err := st.Catalog(context.Background(), SourceRef{URL: srv.URL + "/medium.json"}, true)
	if err != nil {
		t.Fatalf("Catalog 300KiB HTTPS index failed: %v", err)
	}
	if len(cat.Plugins) != 1 || cat.Plugins[0].ID != "big-inline" {
		t.Fatalf("unexpected plugins: %+v", cat.Plugins)
	}

	_, err = st.Catalog(context.Background(), SourceRef{URL: srv.URL + "/over.json"}, true)
	if !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("Catalog >5MiB HTTPS index err = %v, want ErrArchiveTooLarge", err)
	}

	// Git repo index.json > 256 KiB and <= 5 MiB must also succeed.
	bareURL, workDir := initBareRepoWithWork(t)
	writeMinimalPlugin(t, filepath.Join(workDir, "plugins", "demo-big"), "demo-big", "1.0.0")
	gitIndex := `{"plugins":[{"id":"demo-big","path":"plugins/demo-big","note":"` + pad300K + `"}]}`
	if err := os.WriteFile(filepath.Join(workDir, "index.json"), []byte(gitIndex), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAndPush(t, workDir, "big index")

	gitCat, err := st.Catalog(context.Background(), SourceRef{URL: bareURL, Ref: "main"}, true)
	if err != nil {
		t.Fatalf("Catalog 300KiB git index failed: %v", err)
	}
	if len(gitCat.Plugins) != 1 || gitCat.Plugins[0].ID != "demo-big" {
		t.Fatalf("unexpected git plugins: %+v", gitCat.Plugins)
	}
}

func TestCatalog_HTTPSInlineSummaryShapeAndIconValidation(t *testing.T) {
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	validPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("fakepng"))
	oversizedPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString(make([]byte, pluginspec.MaxIconBytes+1))

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
  "plugins": [
    {
      "id": "snake-plug",
      "kind": "app",
      "archive": "https://example.com/snake.tar.gz",
      "sha256": "` + strings.ToUpper(shaA) + `",
      "display_name": "Snake Plugin",
      "version": "1.2.3",
      "icon": "` + validPNG + `"
    },
    {
      "id": "camel-plug",
      "archive": "https://example.com/camel.tar.gz",
      "sha256": "` + shaA + `",
      "displayName": "Should Be Ignored",
      "icon": "https://example.com/not-a-data-uri.png"
    }
  ],
  "apps": [
    {
      "id": "snake-app",
      "kind": "plugin",
      "archive": "https://example.com/app.tar.gz",
      "sha256": "` + shaA + `",
      "app_kind": "program",
      "uses_agents": true,
      "visitor_aware": true,
      "icon": "` + oversizedPNG + `"
    },
    {
      "id": "camel-app",
      "archive": "https://example.com/app2.tar.gz",
      "sha256": "` + shaA + `",
      "appKind": "program",
      "usesAgents": true,
      "visitorAware": true,
      "icon": "data:text/html;base64,PHNjcmlwdD48L3NjcmlwdD4="
    }
  ]
}`))
	}))
	defer srv.Close()

	st := New(t.TempDir(), WithHTTPClient(srv.Client()))
	cat, err := st.Catalog(context.Background(), SourceRef{URL: srv.URL + "/index.json"}, true)
	if err != nil {
		t.Fatalf("Catalog: %v", err)
	}
	if len(cat.Plugins) != 2 || len(cat.Apps) != 2 {
		t.Fatalf("unexpected counts: plugins=%d apps=%d", len(cat.Plugins), len(cat.Apps))
	}

	// Validated fields overwrite spoofed inline values; valid PNG data URI is kept.
	p0 := cat.Plugins[0]
	if p0.ID != "snake-plug" || p0.Kind != KindPlugin || p0.Path != "" || p0.SHA256 != shaA {
		t.Fatalf("validated fields not overwritten: %+v", p0)
	}
	if p0.DisplayName != "Snake Plugin" || p0.Icon != validPNG {
		t.Fatalf("unexpected snake-plug summary: %+v", p0)
	}

	// camelCase fields are ignored; non-data-URI icon is dropped.
	p1 := cat.Plugins[1]
	if p1.DisplayName != "" {
		t.Fatalf("camelCase displayName must be ignored, got %q", p1.DisplayName)
	}
	if p1.Icon != "" {
		t.Fatalf("non-data-URI icon must be dropped, got %q", p1.Icon)
	}

	// Oversized icon (> 64 KiB decoded) is dropped; validated kind overwrites spoofed kind.
	a0 := cat.Apps[0]
	if a0.Kind != KindApp || a0.AppKind != "program" || !a0.UsesAgents || !a0.VisitorAware {
		t.Fatalf("unexpected snake-app summary: %+v", a0)
	}
	if a0.Icon != "" {
		t.Fatalf("oversized icon must be dropped, got len=%d", len(a0.Icon))
	}

	// camelCase app fields are ignored; disallowed MIME type icon is dropped.
	a1 := cat.Apps[1]
	if a1.AppKind != "" || a1.UsesAgents || a1.VisitorAware || a1.Icon != "" {
		t.Fatalf("camelCase fields and text/html icon must be ignored/dropped: %+v", a1)
	}
}

func TestCatalog_CacheSaveFailureStillReturnsFreshCatalog(t *testing.T) {
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plugins":[{"id":"ok-plug","archive":"https://example.com/a.tar.gz","sha256":"` + shaA + `"}]}`))
	}))
	defer srv.Close()

	root := t.TempDir()
	// Occupy _catalogs with a regular file so saveCatalogCache fails.
	if err := os.WriteFile(filepath.Join(root, catalogCacheDirName), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := New(root, WithHTTPClient(srv.Client()))
	cat, err := st.Catalog(context.Background(), SourceRef{URL: srv.URL + "/index.json"}, true)
	if err != nil {
		t.Fatalf("Catalog should succeed even if cache save fails: %v", err)
	}
	if len(cat.Plugins) != 1 || cat.Plugins[0].ID != "ok-plug" {
		t.Fatalf("unexpected catalog: %+v", cat)
	}
}

func TestCatalog_GitIndexArchiveEntriesPreserveInlineSummariesAndTools(t *testing.T) {
	bareURL, workDir := initBareRepoWithWork(t)
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	validPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("png"))

	indexJSON := `{
  "plugins": [
    {
      "id": "third-party-plug",
      "archive": "https://example.com/third-party.tar.gz",
      "sha256": "` + shaA + `",
      "display_name": "Third Party",
      "description": "External plugin",
      "version": "2.1.0",
      "publisher": "Community",
      "homepage": "https://example.com/plugin",
      "categories": ["dev"],
      "icon": "` + validPNG + `",
      "tools": [{"name": "search_docs", "description": "Search docs", "read_only": true}]
    }
  ],
  "apps": [
    {
      "id": "third-party-app",
      "archive": "https://example.com/third-party-app.tar.gz",
      "sha256": "` + shaB + `",
      "name": "Third Party App",
      "description": "External app",
      "version": "1.0.0",
      "app_kind": "web",
      "icon": "javascript:alert(1)"
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(workDir, "index.json"), []byte(indexJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAndPush(t, workDir, "add third-party archive entries")

	st := New(t.TempDir(), WithAllowFileGit(true))
	cat, err := st.Catalog(context.Background(), SourceRef{URL: bareURL, Ref: "main"}, false)
	if err != nil {
		t.Fatalf("Catalog git: %v", err)
	}
	if len(cat.Plugins) != 1 {
		t.Fatalf("Plugins len = %d, want 1", len(cat.Plugins))
	}
	p := cat.Plugins[0]
	if p.DisplayName != "Third Party" || p.Version != "2.1.0" || p.Publisher != "Community" || p.Homepage != "https://example.com/plugin" || p.Icon != validPNG {
		t.Fatalf("archive plugin inline summary lost: %+v", p)
	}
	if len(p.Tools) != 1 || p.Tools[0].Name != "search_docs" || !p.Tools[0].ReadOnly {
		t.Fatalf("archive plugin tools lost: %+v", p.Tools)
	}
	if len(cat.Apps) != 1 {
		t.Fatalf("Apps len = %d, want 1", len(cat.Apps))
	}
	a := cat.Apps[0]
	if a.Name != "Third Party App" || a.Version != "1.0.0" || a.AppKind != "web" || a.Icon != "" {
		t.Fatalf("archive app inline summary unexpected: %+v", a)
	}
}

func TestStore_CachedCatalogAndValidateCatalogSource(t *testing.T) {
	const shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"plugins":[{"id":"ok-plug","archive":"https://example.com/a.tar.gz","sha256":"` + shaA + `"}]}`))
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	st := New(t.TempDir(), WithHTTPClient(srv.Client()), WithClock(func() time.Time { return now }))
	ref := SourceRef{URL: srv.URL + "/index.json"}

	if err := st.ValidateCatalogSource(ref); err != nil {
		t.Fatalf("ValidateCatalogSource valid https json failed: %v", err)
	}
	if err := st.ValidateCatalogSource(SourceRef{URL: "https://github.com/org/repo"}); err != nil {
		t.Fatalf("ValidateCatalogSource valid git failed: %v", err)
	}
	if err := st.ValidateCatalogSource(SourceRef{URL: "ftp://example.com/bad"}); !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("ValidateCatalogSource ftp = %v, want ErrInvalidSource", err)
	}

	// 冷缓存返回 nil + expired=true。
	cached, expired, err := st.CachedCatalog(ref)
	if err != nil || cached != nil || !expired {
		t.Fatalf("cold cache: cached=%v expired=%v err=%v", cached, expired, err)
	}

	if _, err := st.Catalog(context.Background(), ref, false); err != nil {
		t.Fatalf("Catalog: %v", err)
	}

	// 1 小时内返回缓存且未过期。
	now = now.Add(30 * time.Minute)
	cached, expired, err = st.CachedCatalog(ref)
	if err != nil || cached == nil || len(cached.Plugins) != 1 || expired {
		t.Fatalf("fresh cache: cached=%v expired=%v err=%v", cached, expired, err)
	}

	// 超过 1 小时仍立刻返回上次成功缓存，并标明已过期需后台刷新。
	now = now.Add(45 * time.Minute)
	cached, expired, err = st.CachedCatalog(ref)
	if err != nil || cached == nil || len(cached.Plugins) != 1 || !expired {
		t.Fatalf("stale cache: cached=%v expired=%v err=%v", cached, expired, err)
	}
}
