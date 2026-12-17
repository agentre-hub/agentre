package pluginstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeMinimalPlugin(t *testing.T, dir, name, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "name": "` + name + `",
  "version": "` + version + `",
  "description": "demo plugin",
  "extensions": {
    "com.agentrehub": {
      "displayName": "Demo Plugin",
      "publisher": "Agentre",
      "categories": ["dev"],
      "permissions": ["network"],
      "domains": ["api.example.com"],
      "events": ["turn.ended"],
      "callbacks": ["reply"],
      "config": {
        "API_KEY": {
          "title": "API Key",
          "type": "string",
          "secret": true,
          "required": true
        }
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	mcp := `{
  "mcpServers": {
    "main": {
      "type": "stdio",
      "command": "node",
      "args": ["${PLUGIN_ROOT}/index.js"]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(mcp), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeMinimalApp(t *testing.T, dir, id, version string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
  "id": "` + id + `",
  "name": "Demo App",
  "description": "demo app",
  "version": "` + version + `",
  "kind": "program",
  "run": ["node", "server.mjs"],
  "entry": "/",
  "autostart": true,
  "usesAgents": true
}`
	if err := os.WriteFile(filepath.Join(dir, "app.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStore_DirectorySourceAndLifecycle(t *testing.T) {
	t.Run("Given a local plugin directory When Fetch is called Then it is used in place and never copied or deleted", func(t *testing.T) {
		root := t.TempDir()
		localDir := filepath.Join(t.TempDir(), "local-demo")
		writeMinimalPlugin(t, localDir, "local-demo", "1.0.0")

		st := New(root)
		got, err := st.Fetch(context.Background(), Source{
			Type: SourceTypeDirectory,
			Path: localDir,
		})
		if err != nil {
			t.Fatalf("Fetch directory: %v", err)
		}
		absLocal, _ := filepath.Abs(localDir)
		if got.Dir != absLocal {
			t.Fatalf("Dir = %q, want in-place %q", got.Dir, absLocal)
		}
		if got.ID != "local-demo" || got.Kind != KindPlugin || got.Plugin == nil {
			t.Fatalf("unexpected fetched metadata: %+v", got)
		}

		// Store root should not have a copy of local-demo.
		if _, err := os.Stat(filepath.Join(root, "local-demo")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no copy under store root, stat err = %v", err)
		}

		// Remove on the store must never delete the external directory.
		if err := st.Remove("local-demo"); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if _, err := os.Stat(filepath.Join(localDir, "plugin.json")); err != nil {
			t.Fatalf("local directory must remain intact after Remove: %v", err)
		}
	})

	t.Run("Given a local directory source When CheckUpdate is called Then it reports no update", func(t *testing.T) {
		st := New(t.TempDir())
		info, err := st.CheckUpdate(context.Background(), Source{
			Type: SourceTypeDirectory,
			Path: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("CheckUpdate: %v", err)
		}
		if info.HasUpdate {
			t.Fatalf("expected HasUpdate=false for directory source")
		}
	})

	t.Run("Given multiple revisions on disk When Prune and Remove run Then only kept revision remains and invalid ids are rejected", func(t *testing.T) {
		root := t.TempDir()
		st := New(root)

		rev1 := filepath.Join(root, "demo-plug", "rev1")
		rev2 := filepath.Join(root, "demo-plug", "rev2")
		staleTmp := filepath.Join(root, "demo-plug", ".tmp-leftover")
		for _, d := range []string{rev1, rev2, staleTmp} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		if err := st.Prune("demo-plug", "rev2"); err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if _, err := os.Stat(rev2); err != nil {
			t.Fatalf("kept revision missing: %v", err)
		}
		if _, err := os.Stat(rev1); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rev1 should be pruned, stat err = %v", err)
		}
		if _, err := os.Stat(staleTmp); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale temp dir should be pruned, stat err = %v", err)
		}

		if err := st.Remove("demo-plug"); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		if _, err := os.Stat(filepath.Join(root, "demo-plug")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("demo-plug should be removed, stat err = %v", err)
		}

		for _, badID := range []string{"", "../escape", "_catalogs", "UPPER"} {
			if err := st.Remove(badID); !errors.Is(err, ErrInvalidSource) {
				t.Fatalf("Remove(%q) err = %v, want ErrInvalidSource", badID, err)
			}
			if err := st.Prune(badID, "rev1"); !errors.Is(err, ErrInvalidSource) {
				t.Fatalf("Prune(%q) err = %v, want ErrInvalidSource", badID, err)
			}
		}

		// CheckUpdate 也必须拒绝非法 src.ID，避免拼接缓存路径越出 store 根目录。
		if _, err := st.CheckUpdate(context.Background(), Source{
			ID:   "../escape",
			Type: SourceTypeGit,
			URL:  "https://example.com/repo.git",
		}); !errors.Is(err, ErrInvalidSource) {
			t.Fatalf("CheckUpdate with traversal ID err = %v, want ErrInvalidSource", err)
		}
	})
}

func assertNoTempDirs(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("unexpected leftover temp entry %s in %s", e.Name(), dir)
		}
	}
}
