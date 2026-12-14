package pluginstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

type tarItem struct {
	name     string
	body     []byte
	mode     int64
	typeflag byte
	linkname string
}

func buildTarGz(t *testing.T, items []tarItem) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, it := range items {
		tf := it.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		mode := it.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{
			Name:     it.name,
			Mode:     mode,
			Size:     int64(len(it.body)),
			Typeflag: tf,
			Linkname: it.linkname,
		}
		if tf != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg && len(it.body) > 0 {
			if _, err := tw.Write(it.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func minimalPluginTarItems(name, version string) []tarItem {
	return []tarItem{
		{
			name: "plugin.json",
			body: []byte(`{"name":"` + name + `","version":"` + version + `","description":"archive plugin"}`),
			mode: 0o644,
		},
		{
			name: "bin/run.sh",
			body: []byte("#!/bin/sh\necho ok\n"),
			mode: 0o4755, // has setuid + exec bit; setuid must be dropped, exec bit kept
		},
	}
}

func TestArchiveFetch_HTTPSChecksumCacheAndPermissions(t *testing.T) {
	raw, sum := buildTarGz(t, minimalPluginTarItems("arch-demo", "1.0.0"))
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	root := t.TempDir()
	st := New(root, WithHTTPClient(srv.Client()))

	got, err := st.Fetch(context.Background(), Source{
		ID:      "arch-demo",
		Type:    SourceTypeIndex,
		Archive: srv.URL + "/arch-demo.tar.gz",
		SHA256:  sum,
	})
	if err != nil {
		t.Fatalf("Fetch archive: %v", err)
	}
	if got.ID != "arch-demo" || got.SHA256 != sum || got.Plugin == nil {
		t.Fatalf("unexpected Fetched: %+v", got)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// Verify exec bit preserved and setuid dropped on Unix.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(got.Dir, "bin", "run.sh"))
		if err != nil {
			t.Fatalf("stat run.sh: %v", err)
		}
		if info.Mode()&0o100 == 0 {
			t.Fatalf("expected exec bit preserved, mode=%o", info.Mode())
		}
		if info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
			t.Fatalf("expected setuid/setgid dropped, mode=%o", info.Mode())
		}
	}

	// Second fetch with same sha256 -> cache hit, no network.
	got2, err := st.Fetch(context.Background(), Source{
		ID:      "arch-demo",
		Type:    SourceTypeIndex,
		Archive: srv.URL + "/arch-demo.tar.gz",
		SHA256:  sum,
	})
	if err != nil {
		t.Fatalf("cached Fetch: %v", err)
	}
	if got2.Dir != got.Dir || hits.Load() != 1 {
		t.Fatalf("expected cache hit with hits=1, got hits=%d", hits.Load())
	}
}

func TestArchiveFetch_ChecksumMismatchAndRedirectDowngrade(t *testing.T) {
	raw, _ := buildTarGz(t, minimalPluginTarItems("arch-bad", "1.0.0"))
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer tlsSrv.Close()

	root := t.TempDir()
	st := New(root, WithHTTPClient(tlsSrv.Client()))

	wrongSum := "0000000000000000000000000000000000000000000000000000000000000000"
	_, err := st.Fetch(context.Background(), Source{
		ID:      "arch-bad",
		Type:    SourceTypeIndex,
		Archive: tlsSrv.URL + "/bad.tar.gz",
		SHA256:  wrongSum,
	})
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("err = %v, want ErrChecksumMismatch", err)
	}
	assertNoTempDirs(t, root)

	// Redirect downgrade: HTTPS -> HTTP must be rejected.
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer plainSrv.Close()

	redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+"/downgraded.tar.gz", http.StatusFound)
	}))
	defer redirSrv.Close()

	stRedir := New(t.TempDir(), WithHTTPClient(redirSrv.Client()), WithAllowLoopbackHTTP(true))
	_, err = stRedir.Fetch(context.Background(), Source{
		ID:      "arch-bad",
		Type:    SourceTypeIndex,
		Archive: redirSrv.URL + "/start.tar.gz",
		SHA256:  wrongSum,
	})
	if !errors.Is(err, ErrRedirectDowngrade) {
		t.Fatalf("redirect downgrade err = %v, want ErrRedirectDowngrade", err)
	}

	// Non-loopback plain HTTP must be rejected even with loopback option enabled.
	_, err = stRedir.Fetch(context.Background(), Source{
		ID:      "arch-bad",
		Type:    SourceTypeIndex,
		Archive: "http://example.com/a.tar.gz",
		SHA256:  wrongSum,
	})
	if !errors.Is(err, ErrInvalidSource) {
		t.Fatalf("non-loopback http err = %v, want ErrInvalidSource", err)
	}
}

func TestArchiveFetch_UnsafeTarEntriesRejected(t *testing.T) {
	cases := []struct {
		name  string
		items []tarItem
	}{
		{
			name: "absolute path",
			items: []tarItem{
				{name: "/etc/evil", body: []byte("x")},
			},
		},
		{
			name: "dotdot traversal",
			items: []tarItem{
				{name: "../escape.txt", body: []byte("x")},
			},
		},
		{
			name: "symlink escape",
			items: []tarItem{
				{name: "badlink", typeflag: tar.TypeSymlink, linkname: "../../etc/passwd"},
			},
		},
		{
			name: "device file",
			items: []tarItem{
				{name: "devnull", typeflag: tar.TypeChar},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, sum := buildTarGz(t, tc.items)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(raw)
			}))
			defer srv.Close()

			root := t.TempDir()
			st := New(root, WithAllowLoopbackHTTP(true))
			_, err := st.Fetch(context.Background(), Source{
				ID:      "unsafe-test",
				Type:    SourceTypeIndex,
				Archive: srv.URL + "/bad.tar.gz",
				SHA256:  sum,
			})
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("%s: err = %v, want ErrUnsafeArchive", tc.name, err)
			}
			assertNoTempDirs(t, root)
		})
	}
}

func TestArchiveFetch_SizeAndEntryCaps(t *testing.T) {
	t.Run("compressed size cap", func(t *testing.T) {
		raw, sum := buildTarGz(t, []tarItem{
			{name: "plugin.json", body: bytes.Repeat([]byte("a"), 2048)},
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(raw)
		}))
		defer srv.Close()

		st := New(t.TempDir(), WithAllowLoopbackHTTP(true))
		st.maxCompressedBytes = 10
		_, err := st.Fetch(context.Background(), Source{
			ID:      "big-comp",
			Type:    SourceTypeIndex,
			Archive: srv.URL + "/a.tar.gz",
			SHA256:  sum,
		})
		if !errors.Is(err, ErrArchiveTooLarge) {
			t.Fatalf("err = %v, want ErrArchiveTooLarge", err)
		}
	})

	t.Run("extracted size cap", func(t *testing.T) {
		raw, sum := buildTarGz(t, []tarItem{
			{name: "plugin.json", body: bytes.Repeat([]byte("a"), 4096)},
		})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(raw)
		}))
		defer srv.Close()

		st := New(t.TempDir(), WithAllowLoopbackHTTP(true))
		st.maxExtractedBytes = 1024
		_, err := st.Fetch(context.Background(), Source{
			ID:      "big-ext",
			Type:    SourceTypeIndex,
			Archive: srv.URL + "/a.tar.gz",
			SHA256:  sum,
		})
		if !errors.Is(err, ErrArchiveTooLarge) {
			t.Fatalf("err = %v, want ErrArchiveTooLarge", err)
		}
	})

	t.Run("entry count cap", func(t *testing.T) {
		items := make([]tarItem, 5)
		for i := range items {
			items[i] = tarItem{name: "f" + string(rune('a'+i)) + ".txt", body: []byte("x")}
		}
		raw, sum := buildTarGz(t, items)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(raw)
		}))
		defer srv.Close()

		st := New(t.TempDir(), WithAllowLoopbackHTTP(true))
		st.maxArchiveEntries = 3
		_, err := st.Fetch(context.Background(), Source{
			ID:      "many-ent",
			Type:    SourceTypeIndex,
			Archive: srv.URL + "/a.tar.gz",
			SHA256:  sum,
		})
		if !errors.Is(err, ErrArchiveTooLarge) {
			t.Fatalf("err = %v, want ErrArchiveTooLarge", err)
		}
	})
}

func TestArchiveFetch_ReturnsArchiveURLOnFetched(t *testing.T) {
	raw, sum := buildTarGz(t, []tarItem{
		{name: "plugin.json", body: []byte(`{"name":"demo","version":"2.0.0"}`)},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(raw)
	}))
	defer srv.Close()

	archiveURL := srv.URL + "/demo-2.0.0.tar.gz"
	st := New(t.TempDir(), WithAllowLoopbackHTTP(true))
	fetched, err := st.Fetch(context.Background(), Source{
		ID:      "demo",
		Kind:    KindPlugin,
		Type:    SourceTypeIndex,
		Archive: archiveURL,
		SHA256:  sum,
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if fetched.Archive != archiveURL {
		t.Fatalf("fetched.Archive = %q, want %q", fetched.Archive, archiveURL)
	}
}
