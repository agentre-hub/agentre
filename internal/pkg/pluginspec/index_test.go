package pluginspec

import (
	"errors"
	"strings"
	"testing"
)

func TestParseIndex_ValidAndBadEntryIsolation(t *testing.T) {
	validSHA := strings.Repeat("a1", 32)
	raw := []byte(`{
		"plugins": [
			{"id": "telegram", "path": "plugins/telegram"},
			{"id": "linear", "archive": "https://cdn.example.com/linear.tar.gz", "sha256": "` + strings.ToUpper(validSHA) + `"},
			{"id": "telegram", "path": "plugins/dup"},
			{"id": "bad-http", "archive": "http://insecure.example.com/a.tar.gz", "sha256": "` + validSHA + `"},
			{"id": "bad-sha", "archive": "https://cdn.example.com/a.tar.gz", "sha256": "short"},
			{"id": "bad-path-abs", "path": "/etc/passwd"},
			{"id": "bad-path-escape", "path": "../outside"},
			{"id": "both-src", "path": "plugins/x", "archive": "https://cdn.example.com/x.tar.gz", "sha256": "` + validSHA + `"},
			{"id": "no-src"},
			"not-an-object"
		],
		"apps": [
			{"id": "status-board", "path": "apps/status-board"},
			{"id": "BAD_ID", "path": "apps/bad"}
		]
	}`)

	idx, entryErrs, err := ParseIndex(raw)
	if err != nil {
		t.Fatalf("unexpected top-level error: %v", err)
	}
	if len(idx.Plugins) != 2 {
		t.Fatalf("expected 2 valid plugins, got %+v", idx.Plugins)
	}
	if idx.Plugins[0].ID != "telegram" || idx.Plugins[0].Path != "plugins/telegram" {
		t.Fatalf("unexpected plugin[0]: %+v", idx.Plugins[0])
	}
	if idx.Plugins[1].ID != "linear" || idx.Plugins[1].SHA256 != validSHA {
		t.Fatalf("expected sha256 normalized to lowercase, got %+v", idx.Plugins[1])
	}
	if len(idx.Apps) != 1 || idx.Apps[0].ID != "status-board" {
		t.Fatalf("expected 1 valid app, got %+v", idx.Apps)
	}
	// 8 bad plugins + 1 bad app = 9 entry errors
	if len(entryErrs) != 9 {
		t.Fatalf("expected 9 entry errors, got %d: %+v", len(entryErrs), entryErrs)
	}

	// 检查各条目的哨兵错误
	wantSentinels := []error{
		ErrDuplicateKey,
		ErrInvalidField,
		ErrInvalidField,
		ErrPathEscape,
		ErrPathEscape,
		ErrInvalidField,
		ErrMissingField,
		ErrInvalidJSON,
		ErrInvalidField,
	}
	for i, want := range wantSentinels {
		if !errors.Is(entryErrs[i].Err, want) {
			t.Fatalf("entryErrs[%d] = %+v, want sentinel %v", i, entryErrs[i], want)
		}
	}
}

func TestParseIndex_TopLevelErrors(t *testing.T) {
	t.Run("invalid json", func(t *testing.T) {
		_, _, err := ParseIndex([]byte(`{bad`))
		if !errors.Is(err, ErrInvalidJSON) {
			t.Fatalf("expected ErrInvalidJSON, got %v", err)
		}
	})

	t.Run("null json", func(t *testing.T) {
		_, _, err := ParseIndex([]byte(`null`))
		if !errors.Is(err, ErrInvalidJSON) {
			t.Fatalf("expected ErrInvalidJSON, got %v", err)
		}
	})

	t.Run("accepts index above 256 KiB up to MaxIndexBytes", func(t *testing.T) {
		medium := []byte(`{"plugins":[{"id":"demo","path":"plugins/demo","description":"` + strings.Repeat("a", MaxManifestBytes+1024) + `"}]}`)
		idx, entryErrs, err := ParseIndex(medium)
		if err != nil {
			t.Fatalf("expected index > 256 KiB and <= 5 MiB to succeed, got %v", err)
		}
		if len(entryErrs) != 0 || len(idx.Plugins) != 1 {
			t.Fatalf("unexpected parse result: idx=%+v errs=%+v", idx, entryErrs)
		}
	})

	t.Run("too large", func(t *testing.T) {
		big := []byte(`{"plugins":[],"pad":"` + strings.Repeat("a", MaxIndexBytes) + `"}`)
		_, _, err := ParseIndex(big)
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("expected ErrTooLarge, got %v", err)
		}
	})
}
