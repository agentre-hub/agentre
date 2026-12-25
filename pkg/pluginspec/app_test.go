package pluginspec

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func TestParseApp_HappyPaths(t *testing.T) {
	t.Run("program app", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "icon.png", "png")
		writeTestFile(t, dir, "app.json", `{
			"id": "status-board",
			"name": "Status Board",
			"description": "Monitors URLs",
			"icon": "./icon.png",
			"version": "1.0.0",
			"kind": "program",
			"run": ["node", "server.mjs"],
			"entry": "/dashboard",
			"autostart": true,
			"usesAgents": true,
			"visitorAware": true,
			"config": {
				"API_SECRET": {"title": "Secret", "type": "string", "secret": true, "required": true}
			}
		}`)

		app, err := ParseApp(dir)
		if err != nil {
			t.Fatalf("ParseApp failed: %v", err)
		}
		if app.ID != "status-board" || app.Kind != AppKindProgram || app.Entry != "/dashboard" {
			t.Fatalf("unexpected app: %+v", app)
		}
		if !app.Autostart || !app.UsesAgents || !app.VisitorAware {
			t.Fatalf("unexpected booleans: %+v", app)
		}
		if len(app.Config) != 1 || app.Config[0].Key != "API_SECRET" {
			t.Fatalf("unexpected config: %+v", app.Config)
		}
	})

	t.Run("config order preserved", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "app.json", `{
			"id": "ordered-app",
			"name": "Ordered",
			"version": "1.0.0",
			"kind": "program",
			"run": ["node", "server.mjs"],
			"config": {
				"Z_OPT": {"title": "Z"},
				"A_OPT": {"title": "A"},
				"M_OPT": {"title": "M"}
			}
		}`)

		app, err := ParseApp(dir)
		if err != nil {
			t.Fatalf("ParseApp failed: %v", err)
		}
		want := []string{"Z_OPT", "A_OPT", "M_OPT"}
		if len(app.Config) != len(want) {
			t.Fatalf("got %d config items, want %d", len(app.Config), len(want))
		}
		for i, k := range want {
			if app.Config[i].Key != k {
				t.Fatalf("config[%d].Key = %q, want %q", i, app.Config[i].Key, k)
			}
		}
	})

	t.Run("web app", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "index.html", "<html></html>")
		writeTestFile(t, dir, "app.json", `{
			"id": "calc-web",
			"name": "Calculator",
			"version": "0.2.0",
			"kind": "web",
			"html": "index.html"
		}`)

		app, err := ParseApp(dir)
		if err != nil {
			t.Fatalf("ParseApp failed: %v", err)
		}
		if app.Kind != AppKindWeb || app.HTML != "index.html" {
			t.Fatalf("unexpected web app: %+v", app)
		}
	})
}

// Given 清单里 panel 与 shareable 的各种写法，When 解析，Then 写了的值原样到达，没写的
// 用默认值：右上、跟随设备、不要任何浏览器权限、可以分享。
func TestParseApp_PanelAndShareable(t *testing.T) {
	cases := []struct {
		name      string
		fields    string
		wantPanel syncwire.AppPanel
		wantShare bool
	}{
		{"not declared", ``, syncwire.AppPanel{DefaultSlot: "rightTop", Follow: true}, true},
		{"null is not declared", `,"panel":null,"shareable":null`, syncwire.AppPanel{DefaultSlot: "rightTop", Follow: true}, true},
		{"empty panel", `,"panel":{}`, syncwire.AppPanel{DefaultSlot: "rightTop", Follow: true}, true},
		{
			"everything declared",
			`,"panel":{"defaultSlot":"bottomRight","follow":false,"permissions":["clipboard-read","clipboard-write","fullscreen"]},"shareable":false`,
			syncwire.AppPanel{DefaultSlot: "bottomRight", Permissions: []string{"clipboard-read", "clipboard-write", "fullscreen"}},
			false,
		},
		{"follow stays on", `,"panel":{"defaultSlot":"rightBottom"},"shareable":true`, syncwire.AppPanel{DefaultSlot: "rightBottom", Follow: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program","run":["node","a.js"]`+tc.fields+`}`)
			app, err := ParseApp(dir)
			if err != nil {
				t.Fatalf("ParseApp failed: %v", err)
			}
			if !reflect.DeepEqual(app.Panel, tc.wantPanel) || app.Shareable != tc.wantShare {
				t.Fatalf("got panel=%+v shareable=%v, want %+v %v", app.Panel, app.Shareable, tc.wantPanel, tc.wantShare)
			}
		})
	}
}

// Given panel 或 shareable 里有非法值，When 解析，Then 整份清单被拒，错误里指出是哪个字段。
func TestParseApp_InvalidPanelAndShareable(t *testing.T) {
	for _, tc := range []struct{ name, fields, wantField string }{
		{"unknown slot", `"panel":{"defaultSlot":"left"}`, "panel.defaultSlot"},
		{"empty slot", `"panel":{"defaultSlot":""}`, "panel.defaultSlot"},
		{"slot of another type", `"panel":{"defaultSlot":1}`, "panel.defaultSlot"},
		{"follow is not a boolean", `"panel":{"follow":"false"}`, "panel.follow"},
		{"unknown permission next to a known one", `"panel":{"permissions":["fullscreen","camera"]}`, "panel.permissions"},
		{"permission with a policy list", `"panel":{"permissions":["clipboard-read *"]}`, "panel.permissions"},
		{"permissions is not a list", `"panel":{"permissions":"fullscreen"}`, "panel.permissions"},
		{"panel is not an object", `"panel":["fullscreen"]`, "panel"},
		{"shareable is not a boolean", `"shareable":"false"`, "shareable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "index.html", "<html/>")
			writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web","html":"index.html",`+tc.fields+`}`)
			_, err := ParseApp(dir)
			var se *SpecError
			if !errors.Is(err, ErrInvalidField) || !errors.As(err, &se) {
				t.Fatalf("expected ErrInvalidField, got %v", err)
			}
			if se.Field != tc.wantField || !strings.Contains(err.Error(), tc.wantField) {
				t.Fatalf("field = %q (%v), want %q", se.Field, err, tc.wantField)
			}
		})
	}
}

func TestParseApp_ValidationErrors(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantErr   error
		wantField string
	}{
		{
			name:      "invalid id",
			raw:       `{"id":"Bad_ID","name":"X","version":"1.0.0","kind":"web","html":"index.html"}`,
			wantErr:   ErrInvalidField,
			wantField: "id",
		},
		{
			name:      "missing name",
			raw:       `{"id":"ok-1","version":"1.0.0","kind":"web","html":"index.html"}`,
			wantErr:   ErrMissingField,
			wantField: "name",
		},
		{
			name:      "invalid kind",
			raw:       `{"id":"ok-1","name":"X","version":"1.0.0","kind":"daemon"}`,
			wantErr:   ErrInvalidField,
			wantField: "kind",
		},
		{
			name:      "program missing run",
			raw:       `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program"}`,
			wantErr:   ErrMissingField,
			wantField: "run",
		},
		{
			name:      "web missing html",
			raw:       `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web"}`,
			wantErr:   ErrMissingField,
			wantField: "html",
		},
		{
			name:      "web html path escape",
			raw:       `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web","html":"../secret.html"}`,
			wantErr:   ErrPathEscape,
			wantField: "html",
		},
		{
			name:      "duplicate config key",
			raw:       `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program","run":["node","a.js"],"config":{"K":{"type":"string"},"K":{"type":"string"}}}`,
			wantErr:   ErrDuplicateKey,
			wantField: "config.K",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "app.json", tc.raw)
			_, err := ParseApp(dir)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected %v, got %v", tc.wantErr, err)
			}
			var se *SpecError
			if errors.As(err, &se) && tc.wantField != "" && !strings.Contains(se.Field, tc.wantField) {
				t.Fatalf("expected field %q, got %q", tc.wantField, se.Field)
			}
		})
	}

	t.Run("symlink escape in app dir", func(t *testing.T) {
		outside := t.TempDir()
		target := writeTestFile(t, outside, "x.html", "<html/>")
		dir := t.TempDir()
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web","html":"index.html"}`)
		if err := os.Symlink(target, filepath.Join(dir, "index.html")); err != nil {
			t.Fatal(err)
		}
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrSymlinkEscape) {
			t.Fatalf("expected ErrSymlinkEscape, got %v", err)
		}
	})

	t.Run("web html missing file", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web","html":"missing.html"}`)
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrInvalidField) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected ErrInvalidField wrapping os.ErrNotExist, got %v", err)
		}
	})

	t.Run("web html exceeds 1 MiB", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "index.html", strings.Repeat("a", (1<<20)+1))
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"web","html":"index.html"}`)
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("expected ErrTooLarge, got %v", err)
		}
	})

	t.Run("app icon missing file", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program","run":["node","a.js"],"icon":"missing.svg"}`)
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrInvalidField) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected ErrInvalidField wrapping os.ErrNotExist, got %v", err)
		}
	})

	t.Run("app icon exceeds 64 KiB", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "icon.svg", strings.Repeat("a", (64<<10)+1))
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program","run":["node","a.js"],"icon":"icon.svg"}`)
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("expected ErrTooLarge, got %v", err)
		}
	})

	t.Run("app icon unsupported extension", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "icon.gif", "gif")
		writeTestFile(t, dir, "app.json", `{"id":"ok-1","name":"X","version":"1.0.0","kind":"program","run":["node","a.js"],"icon":"icon.gif"}`)
		_, err := ParseApp(dir)
		if !errors.Is(err, ErrInvalidField) {
			t.Fatalf("expected ErrInvalidField, got %v", err)
		}
	})
}
