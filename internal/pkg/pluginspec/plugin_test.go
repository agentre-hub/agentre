package pluginspec

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func TestParsePlugin_HappyPath(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "icon.svg", "<svg/>")
	writeTestFile(t, dir, "skills/hello/SKILL.md", "---\nname: hello\ndescription: Say hello\n---\n# Hello\n")
	writeTestFile(t, dir, "plugin.json", `{
		"$schema": "https://agentplugins.org/schema/1.0/plugin.json",
		"name": "telegram-bot",
		"version": "1.2.3",
		"description": "Telegram notifications and callbacks",
		"author": {"name": "Agentre", "url": "https://agentrehub.com", "email": "hi@agentrehub.com"},
		"homepage": "https://agentrehub.com/plugins/telegram",
		"repository": "https://github.com/agentre-hub/telegram",
		"license": "MIT",
		"keywords": ["telegram", "collab"],
		"extensions": {
			"com.othervendor": {"ignored": true},
			"com.agentrehub": {
				"displayName": "Telegram",
				"icon": "./icon.svg",
				"publisher": "Agentre",
				"categories": ["collab"],
				"placement": "session",
				"permissions": ["network", "subprocess"],
				"domains": ["api.telegram.org"],
				"config": {
					"TOKEN": {
						"title": "Bot Token",
						"description": "From BotFather",
						"type": "string",
						"secret": true,
						"required": true,
						"default": "",
						"header": {"name": "Authorization", "prefix": "Bearer "}
					},
					"MODE": {
						"title": "Mode",
						"type": "select",
						"options": ["poll", "webhook"],
						"default": "poll"
					}
				},
				"events": ["turn.ended", "session.waiting"],
				"eventBody": true,
				"callbacks": ["reply", "approve"]
			}
		}
	}`)
	writeTestFile(t, dir, "mcp.json", `{
		"$schema": "https://agentplugins.org/schema/1.0/mcp.json",
		"mcpServers": {
			"bot": {
				"type": "stdio",
				"command": "node",
				"args": ["${PLUGIN_ROOT}/index.js", "--data", "${PLUGIN_DATA}"],
				"cwd": "${PLUGIN_ROOT}",
				"env": {
					"DATA_DIR": "${PLUGIN_DATA}",
					"STATIC_FLAG": "1"
				}
			},
			"remote": {
				"type": "http",
				"url": "https://api.telegram.org/mcp",
				"headers": {
					"X-Static": "public-value"
				}
			}
		}
	}`)

	p, warnings, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %+v", warnings)
	}
	if p.Name != "telegram-bot" || p.Version != "1.2.3" {
		t.Fatalf("unexpected name/version: %q / %q", p.Name, p.Version)
	}
	if p.Author.Name != "Agentre" || p.Author.Email != "hi@agentrehub.com" {
		t.Fatalf("unexpected author: %+v", p.Author)
	}
	// events/callbacks 强制 placement=device
	if p.Agentre.Placement != PlacementDevice {
		t.Fatalf("expected placement forced to %q, got %q", PlacementDevice, p.Agentre.Placement)
	}
	if len(p.Servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(p.Servers))
	}
	if len(p.Skills) != 1 || p.Skills[0].Name != "hello" || p.Skills[0].Description != "Say hello" {
		t.Fatalf("unexpected skills: %+v", p.Skills)
	}
}

func TestParsePlugin_AuthorStringAndUnknownTopLevelWarning(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "plugin.json", `{
		"name": "simple",
		"version": "0.1.0",
		"author": "Alice",
		"futureField": 123,
		"anotherUnknown": "x"
	}`)

	p, warnings, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	if p.Author.Name != "Alice" {
		t.Fatalf("expected author name Alice, got %+v", p.Author)
	}
	if p.Agentre.Placement != PlacementSession {
		t.Fatalf("expected default placement %q, got %q", PlacementSession, p.Agentre.Placement)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings for unknown top-level fields, got %+v", warnings)
	}
	if warnings[0].Field != "anotherUnknown" || warnings[1].Field != "futureField" {
		t.Fatalf("warnings not sorted or unexpected: %+v", warnings)
	}
}

func TestParsePlugin_ValidationErrors(t *testing.T) {
	cases := []struct {
		name      string
		plugin    string
		mcp       string
		wantErr   error
		wantField string
	}{
		{
			name:      "missing name",
			plugin:    `{"version":"1.0.0"}`,
			wantErr:   ErrMissingField,
			wantField: "name",
		},
		{
			name:      "missing version",
			plugin:    `{"name":"demo"}`,
			wantErr:   ErrMissingField,
			wantField: "version",
		},
		{
			name:    "invalid json",
			plugin:  `{"name":`,
			wantErr: ErrInvalidJSON,
		},
		{
			name:      "duplicate config key",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"TOKEN":{"type":"string"},"TOKEN":{"type":"string"}}}}}`,
			wantErr:   ErrDuplicateKey,
			wantField: "config.TOKEN",
		},
		{
			name:      "invalid config key format",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"1BAD":{"type":"string"}}}}}`,
			wantErr:   ErrInvalidField,
			wantField: "config.1BAD",
		},
		{
			name:      "reserved config key PATH",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"PATH":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.PATH",
		},
		{
			name:      "reserved config key HOME",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"HOME":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.HOME",
		},
		{
			name:      "reserved config key LD_PRELOAD",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"LD_PRELOAD":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.LD_PRELOAD",
		},
		{
			name:      "reserved config key DYLD_INSERT_LIBRARIES",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"DYLD_INSERT_LIBRARIES":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.DYLD_INSERT_LIBRARIES",
		},
		{
			name:      "reserved config key PLUGIN_ROOT",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"PLUGIN_ROOT":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.PLUGIN_ROOT",
		},
		{
			name:      "reserved config key AGENTRE_CTL_TOKEN",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"AGENTRE_CTL_TOKEN":{"type":"string"}}}}}`,
			wantErr:   ErrReservedKey,
			wantField: "config.AGENTRE_CTL_TOKEN",
		},
		{
			name:      "select without options",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"MODE":{"type":"select"}}}}}`,
			wantErr:   ErrInvalidField,
			wantField: "config.MODE.options",
		},
		{
			name:      "default on secret",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"TOKEN":{"type":"string","secret":true,"default":"abc"}}}}}`,
			wantErr:   ErrInvalidField,
			wantField: "config.TOKEN.default",
		},
		{
			name:      "unknown placement",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"placement":"cloud"}}}`,
			wantErr:   ErrInvalidField,
			wantField: "placement",
		},
		{
			name:      "unknown event",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"events":["unknown.event"]}}}`,
			wantErr:   ErrInvalidField,
			wantField: "events",
		},
		{
			name:      "unknown callback",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"callbacks":["delete_all"]}}}`,
			wantErr:   ErrInvalidField,
			wantField: "callbacks",
		},
		{
			name:      "callbacks without stdio server",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"callbacks":["reply"]}}}`,
			mcp:       `{"mcpServers":{"r":{"type":"http","url":"https://example.com/mcp"}}}`,
			wantErr:   ErrInvalidCapability,
			wantField: "callbacks",
		},
		{
			name:      "icon absolute path",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"icon":"/etc/passwd"}}}`,
			wantErr:   ErrPathEscape,
			wantField: "icon",
		},
		{
			name:      "icon parent escape",
			plugin:    `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"icon":"../outside.svg"}}}`,
			wantErr:   ErrPathEscape,
			wantField: "icon",
		},
		{
			name:      "mcp server missing type",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"command":"node"}}}`,
			wantErr:   ErrMissingField,
			wantField: "mcpServers.s.type",
		},
		{
			name:      "mcp server invalid type",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"sse","url":"https://example.com"}}}`,
			wantErr:   ErrInvalidField,
			wantField: "mcpServers.s.type",
		},
		{
			name:      "mcp command contains variable",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"${PLUGIN_ROOT}/bin/run"}}}`,
			wantErr:   ErrUnsupportedVar,
			wantField: "mcpServers.s.command",
		},
		{
			name:      "mcp args contains unknown variable",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"node","args":["${HOME}/evil.js"]}}}`,
			wantErr:   ErrUnsupportedVar,
			wantField: "mcpServers.s.args",
		},
		{
			name:      "mcp env contains unknown variable",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"node","env":{"X":"${SECRET}"}}}}`,
			wantErr:   ErrUnsupportedVar,
			wantField: "mcpServers.s.env.X",
		},
		{
			name:      "mcp cwd absolute path",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"node","cwd":"/tmp"}}}`,
			wantErr:   ErrPathEscape,
			wantField: "mcpServers.s.cwd",
		},
		{
			name:      "mcp cwd escapes plugin root",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"node","cwd":"${PLUGIN_ROOT}/../../etc"}}}`,
			wantErr:   ErrPathEscape,
			wantField: "mcpServers.s.cwd",
		},
		{
			name:      "mcp cwd malformed var prefix escape",
			plugin:    `{"name":"demo","version":"1.0.0"}`,
			mcp:       `{"mcpServers":{"s":{"type":"stdio","command":"node","cwd":"${PLUGIN_ROOT}../etc"}}}`,
			wantErr:   ErrPathEscape,
			wantField: "mcpServers.s.cwd",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "plugin.json", tc.plugin)
			if tc.mcp != "" {
				writeTestFile(t, dir, "mcp.json", tc.mcp)
			}
			_, _, err := ParsePlugin(dir)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error %v, got %v", tc.wantErr, err)
			}
			if tc.wantField != "" {
				var se *SpecError
				if !errors.As(err, &se) {
					t.Fatalf("expected *SpecError, got %T: %v", err, err)
				}
				if !strings.Contains(se.Field, tc.wantField) {
					t.Fatalf("expected field containing %q, got %q (err=%v)", tc.wantField, se.Field, err)
				}
			}
		})
	}
}

func TestParsePlugin_ManifestTooLarge(t *testing.T) {
	dir := t.TempDir()
	big := `{"name":"big","version":"1.0.0","description":"` + strings.Repeat("a", MaxManifestBytes) + `"}`
	writeTestFile(t, dir, "plugin.json", big)

	_, _, err := ParsePlugin(dir)
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
}

func TestParsePlugin_SymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	outsideFile := writeTestFile(t, outside, "secret.txt", "top-secret")
	outsideDir := filepath.Join(outside, "extdir")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("file symlink escaping dir", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{"name":"sym","version":"1.0.0"}`)
		if err := os.Symlink(outsideFile, filepath.Join(dir, "leak.txt")); err != nil {
			t.Fatal(err)
		}
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrSymlinkEscape) {
			t.Fatalf("expected ErrSymlinkEscape, got %v", err)
		}
	})

	t.Run("dir symlink escaping dir", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{"name":"symdir","version":"1.0.0"}`)
		if err := os.Symlink(outsideDir, filepath.Join(dir, "skills")); err != nil {
			t.Fatal(err)
		}
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrSymlinkEscape) {
			t.Fatalf("expected ErrSymlinkEscape, got %v", err)
		}
	})

	t.Run("dangling symlink escaping dir", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{"name":"dangling","version":"1.0.0"}`)
		if err := os.Symlink(filepath.Join(outside, "missing.txt"), filepath.Join(dir, "dangling.txt")); err != nil {
			t.Fatal(err)
		}
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrSymlinkEscape) {
			t.Fatalf("expected ErrSymlinkEscape, got %v", err)
		}
	})

	t.Run("internal symlink inside dir is allowed", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{"name":"oksym","version":"1.0.0"}`)
		target := writeTestFile(t, dir, "real.txt", "ok")
		if err := os.Symlink(target, filepath.Join(dir, "alias.txt")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ParsePlugin(dir); err != nil {
			t.Fatalf("expected internal symlink to be allowed, got %v", err)
		}
	})
}

func TestExpand(t *testing.T) {
	srv := MCPServer{
		Type:    ServerTypeStdio,
		Command: "node",
		Args:    []string{"${PLUGIN_ROOT}/dist/server.js", "--db=${PLUGIN_DATA}/db.sqlite"},
		Cwd:     "${PLUGIN_ROOT}/dist",
		Env: map[string]string{
			"DATA":   "${PLUGIN_DATA}",
			"STATIC": "hello",
		},
	}

	got, err := Expand(srv, "/opt/plugins/demo", "/var/data/demo")
	if err != nil {
		t.Fatalf("Expand failed: %v", err)
	}
	if got.Command != "node" {
		t.Fatalf("unexpected command: %q", got.Command)
	}
	if got.Args[0] != "/opt/plugins/demo/dist/server.js" || got.Args[1] != "--db=/var/data/demo/db.sqlite" {
		t.Fatalf("unexpected args: %+v", got.Args)
	}
	if got.Cwd != "/opt/plugins/demo/dist" {
		t.Fatalf("unexpected cwd: %q", got.Cwd)
	}
	if got.Env["DATA"] != "/var/data/demo" || got.Env["STATIC"] != "hello" {
		t.Fatalf("unexpected env: %+v", got.Env)
	}
	// 原对象不能被修改
	if srv.Args[0] != "${PLUGIN_ROOT}/dist/server.js" {
		t.Fatalf("Expand mutated input server")
	}

	t.Run("rejects variable in command", func(t *testing.T) {
		bad := MCPServer{Type: ServerTypeStdio, Command: "${PLUGIN_ROOT}/run"}
		_, err := Expand(bad, "/r", "/d")
		if !errors.Is(err, ErrUnsupportedVar) {
			t.Fatalf("expected ErrUnsupportedVar, got %v", err)
		}
	})

	t.Run("rejects unknown variable in args", func(t *testing.T) {
		bad := MCPServer{Type: ServerTypeStdio, Command: "node", Args: []string{"${OTHER}/a.js"}}
		_, err := Expand(bad, "/r", "/d")
		if !errors.Is(err, ErrUnsupportedVar) {
			t.Fatalf("expected ErrUnsupportedVar, got %v", err)
		}
	})
}

func TestParsePlugin_ReservedConfigKeysExtended(t *testing.T) {
	reserved := []string{
		"USERPROFILE", "TMPDIR", "TEMP", "TMP", "SHELL",
		"NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "RUBYOPT", "PERL5OPT",
		"BASH_ENV", "ENV", "GIT_SSH_COMMAND",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy",
	}
	for _, key := range reserved {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"`+key+`":{"type":"string"}}}}}`)
			_, _, err := ParsePlugin(dir)
			if !errors.Is(err, ErrReservedKey) {
				t.Fatalf("expected ErrReservedKey for %q, got %v", key, err)
			}
		})
	}
}

func TestParsePlugin_ConfigHeaderValidation(t *testing.T) {
	cases := []struct {
		name      string
		header    string
		wantField string
	}{
		{"space in name", `{"name":"X Bad"}`, "header.name"},
		{"colon in name", `{"name":"X:Bad"}`, "header.name"},
		{"parens in name", `{"name":"X(Bad)"}`, "header.name"},
		{"forbidden Host", `{"name":"Host"}`, "header.name"},
		{"forbidden host lowercase", `{"name":"host"}`, "header.name"},
		{"forbidden Content-Length", `{"name":"Content-Length"}`, "header.name"},
		{"forbidden Transfer-Encoding", `{"name":"Transfer-Encoding"}`, "header.name"},
		{"forbidden Connection", `{"name":"Connection"}`, "header.name"},
		{"forbidden Cookie", `{"name":"Cookie"}`, "header.name"},
		{"prefix with LF", `{"name":"X-Token","prefix":"Bearer \nX-Evil: 1"}`, "header.prefix"},
		{"prefix with CR", `{"name":"X-Token","prefix":"Bearer \r"}`, "header.prefix"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"config":{"API_KEY":{"type":"string","header":`+tc.header+`}}}}}`)
			_, _, err := ParsePlugin(dir)
			if !errors.Is(err, ErrInvalidField) {
				t.Fatalf("expected ErrInvalidField, got %v", err)
			}
			var se *SpecError
			if !errors.As(err, &se) || !strings.Contains(se.Field, tc.wantField) {
				t.Fatalf("expected field containing %q, got %v", tc.wantField, err)
			}
		})
	}
}

func TestParsePlugin_DomainsValidation(t *testing.T) {
	t.Run("valid domains", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{
			"name":"demo","version":"1.0.0",
			"extensions":{"com.agentrehub":{
				"domains":["api.telegram.org","https://api.github.com","https://example.com:8443","localhost"]
			}}
		}`)
		if _, _, err := ParsePlugin(dir); err != nil {
			t.Fatalf("expected valid domains to pass, got %v", err)
		}
	})

	invalid := []string{
		"http://api.telegram.org",
		"https://api.telegram.org/v1",
		"https://api.telegram.org/",
		"*.telegram.org",
		"https://*.telegram.org",
		"api.telegram.org/v1",
		"https://api.telegram.org:abc",
		"api.telegram.org:abc",
		"https://api.telegram.org:",
		"https://user:pass@api.telegram.org",
		"https://api.telegram.org?a=1",
		"",
	}
	for _, d := range invalid {
		t.Run("invalid_"+d, func(t *testing.T) {
			dir := t.TempDir()
			writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"domains":["`+d+`"]}}}`)
			_, _, err := ParsePlugin(dir)
			if !errors.Is(err, ErrInvalidField) {
				t.Fatalf("expected ErrInvalidField for domain %q, got %v", d, err)
			}
			if d != "" && !strings.Contains(err.Error(), d) {
				t.Fatalf("expected error to name invalid domain %q, got %v", d, err)
			}
		})
	}
}

func TestParsePlugin_IconValidation(t *testing.T) {
	t.Run("missing icon file", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"icon":"./missing.svg"}}}`)
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrInvalidField) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected ErrInvalidField wrapping os.ErrNotExist, got %v", err)
		}
	})

	t.Run("icon exceeds 64 KiB", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "icon.png", strings.Repeat("a", (64<<10)+1))
		writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"icon":"icon.png"}}}`)
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrTooLarge) {
			t.Fatalf("expected ErrTooLarge, got %v", err)
		}
	})

	t.Run("icon unsupported extension", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "icon.jpg", "jpg")
		writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0","extensions":{"com.agentrehub":{"icon":"icon.jpg"}}}`)
		_, _, err := ParsePlugin(dir)
		if !errors.Is(err, ErrInvalidField) {
			t.Fatalf("expected ErrInvalidField, got %v", err)
		}
	})
}

func TestParsePlugin_SkillFrontmatterYAML(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "plugin.json", `{"name":"demo","version":"1.0.0"}`)
	writeTestFile(t, dir, "skills/folded/SKILL.md", "---\nname: folded\ndescription: >-\n  First line\n  second line\n---\n# Body\n")
	writeTestFile(t, dir, "skills/literal/SKILL.md", "---\nname: literal\ndescription: |\n  Line A\n  Line B\n---\n# Body\n")
	writeTestFile(t, dir, "skills/oversize/SKILL.md", "---\nname: oversize\npadding: "+strings.Repeat("x", 65<<10)+"\ndescription: hidden\n---\n# Body\n")

	p, _, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	byName := make(map[string]SkillRef, len(p.Skills))
	for _, s := range p.Skills {
		byName[s.Name] = s
	}
	if got := byName["folded"].Description; got != "First line second line" {
		t.Fatalf("folded description = %q, want %q", got, "First line second line")
	}
	if got := byName["literal"].Description; got != "Line A\nLine B" {
		t.Fatalf("literal description = %q, want %q", got, "Line A\nLine B")
	}
	if got := byName["oversize"].Description; got != "" {
		t.Fatalf("oversize frontmatter should yield empty description, got %q", got)
	}
}

func TestParsePlugin_ConfigOrderPreserved(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "plugin.json", `{
		"name": "ordered",
		"version": "1.0.0",
		"extensions": {
			"com.agentrehub": {
				"config": {
					"Z_LAST": {"title": "Z"},
					"A_FIRST": {"title": "A"},
					"M_MID": {"title": "M"}
				}
			}
		}
	}`)

	p, _, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	want := []string{"Z_LAST", "A_FIRST", "M_MID"}
	if len(p.Agentre.Config) != len(want) {
		t.Fatalf("got %d config items, want %d", len(p.Agentre.Config), len(want))
	}
	for i, key := range want {
		if p.Agentre.Config[i].Key != key {
			t.Fatalf("config[%d].Key = %q, want %q", i, p.Agentre.Config[i].Key, key)
		}
	}
}

func TestVerifyNoEscapingSymlinks_MaxEntriesLimit(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 6; i++ {
		writeTestFile(t, dir, filepath.Join("sub", "f"+string(rune('a'+i))+".txt"), "x")
	}
	rootReal, err := resolveRootDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyNoEscapingSymlinksLimit(rootReal, 5); !errors.Is(err, ErrTooManyEntries) {
		t.Fatalf("expected ErrTooManyEntries, got %v", err)
	}
	if err := verifyNoEscapingSymlinksLimit(rootReal, 10); err != nil {
		t.Fatalf("expected walk within limit to succeed, got %v", err)
	}
}
