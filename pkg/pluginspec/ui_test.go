package pluginspec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const uiFieldPrefix = "extensions.com.agentrehub.ui"

// writeUIPlugin 写出一个带界面部分的插件目录：ui 是清单里 ui 一节的 JSON。
func writeUIPlugin(t *testing.T, ui string) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFile(t, dir, "ui/index.html", "<!doctype html><p>quill</p>")
	writeTestFile(t, dir, "ui/engine.js", "export const engine = 1")
	writeTestFile(t, dir, "ui/a.css", "p{color:red}")
	writeTestFile(t, dir, "plugin.json",
		`{"name":"quill","version":"1.0.0","extensions":{"com.agentrehub":{"ui":`+ui+`}}}`)
	return dir
}

// uiJSON 在一份合法声明上覆盖（值为 nil 时删去）指定的键。
func uiJSON(t *testing.T, overrides map[string]any) string {
	t.Helper()
	ui := map[string]any{
		"api":    1,
		"entry":  "ui/index.html",
		"claims": []any{map[string]any{"placement": "tag", "name": "quill"}},
	}
	for k, v := range overrides {
		if v == nil {
			delete(ui, k)
			continue
		}
		ui[k] = v
	}
	raw, err := json.Marshal(ui)
	if err != nil {
		t.Fatalf("marshal ui: %v", err)
	}
	return string(raw)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func mustParseUI(t *testing.T, dir string) (*Plugin, *syncwire.PluginManifestUI) {
	t.Helper()
	p, _, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	if p.Agentre.UI == nil {
		t.Fatal("expected a UI section")
	}
	return p, p.Agentre.UI
}

// Given 一份用到全部字段的界面声明，When 解析并规范化，
// Then 三个使用方拿到同一份：文件带哈希与大小、顺序固定，名称与域名已规范化。
func TestParsePlugin_GivenAUISection_ThenNormalizesItForEveryHost(t *testing.T) {
	dir := writeUIPlugin(t, uiJSON(t, map[string]any{
		"entry":  "./ui/index.html",
		"assets": []string{"ui/engine.js", "./ui/a.css"},
		"claims": []any{
			map[string]any{"placement": "tag", "name": "quill-2"},
			map[string]any{"placement": "fence", "name": "SketchLang"},
		},
		"actions": []string{"open-link", "message", "message", "expand", "draft", "remote-images"},
		"domains": []string{"Tiles.Example.com", "https://tiles.example.com:443", "https://api.example.com:8443"},
	}))
	p, ui := mustParseUI(t, dir)

	want := &syncwire.PluginManifestUI{
		API:   1,
		Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: sha256Hex("<!doctype html><p>quill</p>"), Size: 27},
		Assets: []syncwire.PluginUIFile{
			{Path: "ui/a.css", SHA256: sha256Hex("p{color:red}"), Size: 12},
			{Path: "ui/engine.js", SHA256: sha256Hex("export const engine = 1"), Size: 23},
		},
		Claims: []syncwire.PluginUIClaim{
			{Placement: "fence", Name: "sketchlang"},
			{Placement: "tag", Name: "quill-2"},
		},
		Actions: []string{"draft", "expand", "message", "open-link", "remote-images"},
		Domains: []string{"https://api.example.com:8443", "https://tiles.example.com"},
	}
	if !reflect.DeepEqual(ui, want) {
		t.Fatalf("unexpected UI:\n got %+v\nwant %+v", ui, want)
	}
	m := Normalize(p)
	if !reflect.DeepEqual(m.UI, want) {
		t.Fatalf("Normalize dropped or changed the UI: %+v", m.UI)
	}
	m.UI.Claims[0].Name = "tampered"
	if ui.Claims[0].Name != "sketchlang" {
		t.Fatal("the normalized manifest must not share slices with the parsed plugin")
	}
}

func TestParsePlugin_GivenNoUISection_ThenThePluginHasNoUI(t *testing.T) {
	dir := writeUIPlugin(t, `null`)
	p, _, err := ParsePlugin(dir)
	if err != nil {
		t.Fatalf("ParsePlugin failed: %v", err)
	}
	if p.Agentre.UI != nil || Normalize(p).UI != nil {
		t.Fatalf("expected no UI, got %+v", p.Agentre.UI)
	}
}

// 每种非法写法都拒绝，并指出是哪一项。
func TestParsePlugin_GivenAnInvalidUISection_ThenNamesTheOffendingItem(t *testing.T) {
	claims := func(items ...any) map[string]any { return map[string]any{"claims": items} }
	claim := func(placement, name any) map[string]any {
		return map[string]any{"placement": placement, "name": name}
	}
	cases := []struct {
		name      string
		overrides map[string]any
		sentinel  error
		field     string
		detail    string
	}{
		{"missing api", map[string]any{"api": nil}, ErrMissingField, ".api", ""},
		{"api below one", map[string]any{"api": 0}, ErrInvalidField, ".api", "0"},
		{"api of the wrong type", map[string]any{"api": "1"}, ErrInvalidField, ".api", "string"},
		{"missing entry", map[string]any{"entry": nil}, ErrMissingField, ".entry", ""},
		{"entry not a web page", map[string]any{"entry": "ui/engine.js"}, ErrInvalidField, ".entry", "ui/engine.js"},
		{"entry not in the package", map[string]any{"entry": "ui/none.html"}, ErrInvalidField, ".entry", "ui/none.html"},
		{"entry outside the plugin", map[string]any{"entry": "../index.html"}, ErrPathEscape, ".entry", "../index.html"},
		{"empty asset path", map[string]any{"assets": []string{""}}, ErrMissingField, ".assets[0]", ""},
		{"missing asset", map[string]any{"assets": []string{"ui/a.css", "ui/none.js"}}, ErrInvalidField, ".assets[1]", "ui/none.js"},
		{"asset is a directory", map[string]any{"assets": []string{"ui"}}, ErrInvalidField, ".assets[0]", "ui"},
		{"asset with an absolute path", map[string]any{"assets": []string{"/etc/hosts"}}, ErrPathEscape, ".assets[0]", "/etc/hosts"},
		{"asset listed twice", map[string]any{"assets": []string{"ui/a.css", "ui/./a.css"}}, ErrDuplicateKey, ".assets[1]", "ui/a.css"},
		{"asset is the entry", map[string]any{"assets": []string{"ui/index.html"}}, ErrDuplicateKey, ".assets[0]", "ui/index.html"},
		{"no claims", map[string]any{"claims": nil}, ErrMissingField, ".claims", ""},
		{"claim without a placement", claims(claim("", "quill")), ErrMissingField, ".claims[0].placement", ""},
		{"claim without a name", claims(claim("tag", "")), ErrMissingField, ".claims[0].name", ""},
		{"tag with an uppercase letter", claims(claim("tag", "Quill")), ErrInvalidField, ".claims[0].name", "Quill"},
		{"tag starting with a digit", claims(claim("tag", "2quill")), ErrInvalidField, ".claims[0].name", "2quill"},
		{"tag with an underscore", claims(claim("tag", "qu_ill")), ErrInvalidField, ".claims[0].name", "qu_ill"},
		{"tag of 33 characters", claims(claim("tag", strings.Repeat("q", 33))), ErrInvalidField, ".claims[0].name", strings.Repeat("q", 33)},
		{"tag that is an HTML element", claims(claim("tag", "quill"), claim("tag", "details")), ErrInvalidField, ".claims[1].name", "details"},
		{"fence name with a space", claims(claim("fence", "sketch lang")), ErrInvalidField, ".claims[0].name", "sketch lang"},
		{"fence name with a backtick", claims(claim("fence", "sk`tch")), ErrInvalidField, ".claims[0].name", "sk`tch"},
		{"same tag twice", claims(claim("tag", "quill"), claim("tag", "quill")), ErrDuplicateKey, ".claims[1].name", "quill"},
		{"same fence in another case", claims(claim("fence", "sketch"), claim("fence", "SKETCH")), ErrDuplicateKey, ".claims[1].name", "SKETCH"},
		{"unknown action", map[string]any{"actions": []string{"message", "teleport"}}, ErrInvalidField, ".actions[1]", "teleport"},
		{"domain with a wildcard", map[string]any{"domains": []string{"ok.example.com", "*.example.com"}}, ErrInvalidField, ".domains[1]", "*.example.com"},
		{"plain http domain", map[string]any{"domains": []string{"http://example.com"}}, ErrInvalidField, ".domains[0]", "http://example.com"},
		{"unknown skill", map[string]any{"claims": []map[string]any{{"placement": "tag", "name": "quill", "requiredBySkills": []string{"draw"}}}}, ErrInvalidField, ".claims[0].requiredBySkills[0]", "draw"},
		{"plugin call without a server", map[string]any{"actions": []string{"call"}}, ErrInvalidCapability, ".actions", "call"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := ParsePlugin(writeUIPlugin(t, uiJSON(t, c.overrides)))
			var se *SpecError
			if !errors.As(err, &se) {
				t.Fatalf("expected a SpecError, got %v", err)
			}
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("expected %v, got %v", c.sentinel, err)
			}
			if se.Path != "plugin.json" || se.Field != uiFieldPrefix+c.field {
				t.Fatalf("error names %q %q, want plugin.json %q", se.Path, se.Field, uiFieldPrefix+c.field)
			}
			if !strings.Contains(se.Detail, c.detail) {
				t.Fatalf("detail %q does not mention %q", se.Detail, c.detail)
			}
		})
	}
}

func TestParsePlugin_GivenNamesAtTheLimit_ThenAccepts(t *testing.T) {
	longest := "q" + strings.Repeat("-2", 15) + "x"
	_, ui := mustParseUI(t, writeUIPlugin(t, uiJSON(t, map[string]any{"claims": []any{
		map[string]any{"placement": "tag", "name": longest},
		map[string]any{"placement": "tag", "name": "z"},
		map[string]any{"placement": "fence", "name": "c++"},
		// 位置不同就不是同一项内容；网页标签名的限制只针对标签。
		map[string]any{"placement": "fence", "name": "table"},
	}})))
	if len(longest) != 32 || len(ui.Claims) != 4 {
		t.Fatalf("expected 4 claims with a 32-character tag, got %+v", ui.Claims)
	}
}

// 恰好到上限的收下，多一个字节就拒绝；合计上限只算附带文件。
func TestParsePlugin_GivenUIFilesAroundTheSizeLimits_ThenEnforcesEach(t *testing.T) {
	cases := []struct {
		name   string
		sizes  map[string]int64
		field  string
		assets []string
	}{
		{"entry at the limit", map[string]int64{"ui/index.html": 1 << 20}, "", nil},
		{"entry over the limit", map[string]int64{"ui/index.html": 1<<20 + 1}, ".entry", nil},
		{"asset at the limit", map[string]int64{"a.bin": 10 << 20}, "", []string{"a.bin"}},
		{"asset over the limit", map[string]int64{"a.bin": 10<<20 + 1}, ".assets[0]", []string{"a.bin"}},
		{"assets at the total", map[string]int64{"a.bin": 10 << 20, "b.bin": 10 << 20}, "", []string{"a.bin", "b.bin"}},
		{"assets over the total", map[string]int64{"a.bin": 10 << 20, "b.bin": 10 << 20, "c.bin": 1}, ".assets", []string{"a.bin", "b.bin", "c.bin"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := writeUIPlugin(t, uiJSON(t, map[string]any{"assets": c.assets}))
			for path, size := range c.sizes {
				full := writeTestFile(t, dir, path, "")
				if err := os.Truncate(full, size); err != nil {
					t.Fatalf("truncate: %v", err)
				}
			}
			_, _, err := ParsePlugin(dir)
			if c.field == "" {
				if err != nil {
					t.Fatalf("expected files at the limit to pass, got %v", err)
				}
				return
			}
			var se *SpecError
			if !errors.As(err, &se) || !errors.Is(err, ErrTooLarge) || se.Field != uiFieldPrefix+c.field {
				t.Fatalf("expected ErrTooLarge on %s, got %v", c.field, err)
			}
		})
	}
}

func TestParsePlugin_GivenAUIFileThroughASymlink_ThenItMustStayInsideThePlugin(t *testing.T) {
	dir := writeUIPlugin(t, uiJSON(t, map[string]any{"assets": []string{"linked.js"}}))
	if err := os.Symlink(filepath.Join("ui", "engine.js"), filepath.Join(dir, "linked.js")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, ui := mustParseUI(t, dir); ui.Assets[0].SHA256 != sha256Hex("export const engine = 1") {
		t.Fatalf("expected the hash of the link target, got %+v", ui.Assets)
	}

	outside := writeTestFile(t, t.TempDir(), "secret.js", "secret")
	if err := os.Remove(filepath.Join(dir, "linked.js")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "linked.js")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, _, err := ParsePlugin(dir); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape, got %v", err)
	}
}

// 不认识的接管位置不拦安装：它可以带着当前版本读不懂的字段，其余部分照常。
func TestParsePlugin_GivenAnUnknownPlacement_ThenIgnoresAndReportsIt(t *testing.T) {
	_, ui := mustParseUI(t, writeUIPlugin(t, uiJSON(t, map[string]any{"claims": []any{
		map[string]any{"placement": "sidebar", "name": 7},
		map[string]any{"placement": "tag", "name": "quill"},
		map[string]any{"placement": "preview", "extensions": []string{".qll"}},
		map[string]any{"placement": "sidebar"},
	}})))
	if want := []syncwire.PluginUIClaim{{Placement: "tag", Name: "quill"}}; !reflect.DeepEqual(ui.Claims, want) {
		t.Fatalf("unexpected claims %+v", ui.Claims)
	}
	if want := []string{"preview", "sidebar"}; !reflect.DeepEqual(ui.UnsupportedPlacements, want) {
		t.Fatalf("unexpected unsupported placements %+v", ui.UnsupportedPlacements)
	}
}

// 更高的接口版本照常解析、可以安装，只是标为不支持；它可能带有当前版本没有的动作。
func TestParsePlugin_GivenANewerAPI_ThenParsesAndReportsItUnsupported(t *testing.T) {
	overrides := map[string]any{"api": syncwire.PluginUIAPIVersion + 1, "actions": []string{"teleport", "message"}}
	_, ui := mustParseUI(t, writeUIPlugin(t, uiJSON(t, overrides)))
	if ui.APISupported() {
		t.Fatal("a newer API must not be reported as supported")
	}
	if want := []string{"message", "teleport"}; !reflect.DeepEqual(ui.Actions, want) {
		t.Fatalf("unexpected actions %+v", ui.Actions)
	}

	overrides["entry"] = "ui/none.html"
	if _, _, err := ParsePlugin(writeUIPlugin(t, uiJSON(t, overrides))); !errors.Is(err, ErrInvalidField) {
		t.Fatalf("files are still checked for a newer API, got %v", err)
	}
}

func TestParsePlugin_GivenAServer_ThenTheUIMayCallThePlugin(t *testing.T) {
	dir := writeUIPlugin(t, uiJSON(t, map[string]any{"actions": []string{"call"}}))
	writeTestFile(t, dir, "mcp.json", `{"mcpServers":{"main":{"type":"http","url":"https://api.example.com/mcp"}}}`)
	if _, ui := mustParseUI(t, dir); !reflect.DeepEqual(ui.Actions, []string{"call"}) {
		t.Fatalf("unexpected actions %+v", ui.Actions)
	}
}

// 技能写在它要用的那一项接管上；不认识的位置也算，那一项永远不会由这个插件显示。
func TestParsePlugin_GivenSkillsThatTeachAClaim_ThenEachIsTiedToItsClaims(t *testing.T) {
	dir := writeUIPlugin(t, uiJSON(t, map[string]any{"claims": []map[string]any{
		{"placement": "tag", "name": "quill", "requiredBySkills": []string{"draw", "both"}},
		{"placement": "fence", "name": "SketchLang", "requiredBySkills": []string{"both"}},
		{"placement": "sidebar", "requiredBySkills": []string{"side", "not-here"}},
		{"placement": "panel", "requiredBySkills": 3},
	}}))
	for _, name := range []string{"both", "count", "draw", "side"} {
		writeTestFile(t, dir, "skills/"+name+"/SKILL.md", "---\ndescription: D\n---\n")
	}
	p, _ := mustParseUI(t, dir)
	quill := syncwire.PluginUIClaim{Placement: "tag", Name: "quill"}
	sketch := syncwire.PluginUIClaim{Placement: "fence", Name: "sketchlang"}
	want := map[string][]syncwire.PluginUIClaim{
		"both": {quill, sketch}, "count": nil, "draw": {quill}, "side": {{Placement: "sidebar"}},
	}
	got := map[string][]syncwire.PluginUIClaim{}
	for _, sk := range p.Skills {
		got[sk.Name] = sk.RequiresClaims
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected skills %+v", got)
	}
}

// 存取界面文件的一端按清单里的条目读：内容与哈希不符、或路径指向目录外时不交出内容。
func TestReadUIFile_ReturnsOnlyTheDeclaredContent(t *testing.T) {
	dir := writeUIPlugin(t, uiJSON(t, map[string]any{"assets": []string{"ui/engine.js"}}))
	_, ui := mustParseUI(t, dir)

	for _, f := range ui.Files() {
		data, err := ReadUIFile(dir, f)
		if err != nil || sha256Hex(string(data)) != f.SHA256 {
			t.Fatalf("ReadUIFile(%s) = %q, %v", f.Path, data, err)
		}
	}

	writeTestFile(t, dir, "ui/engine.js", "export const engine = 2")
	if _, err := ReadUIFile(dir, ui.Assets[0]); !errors.Is(err, ErrContentMismatch) {
		t.Fatalf("expected ErrContentMismatch, got %v", err)
	}

	outside := ui.Entry
	outside.Path = "../index.html"
	if _, err := ReadUIFile(dir, outside); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape, got %v", err)
	}
}

func TestDiff_GivenUIChanges_ThenReportsOnlyWhatWasAdded(t *testing.T) {
	claim := func(placement, name string) syncwire.PluginUIClaim {
		return syncwire.PluginUIClaim{Placement: placement, Name: name}
	}
	oldM := syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
		Claims:  []syncwire.PluginUIClaim{claim("fence", "sketch"), claim("tag", "quill")},
		Actions: []string{"message"},
		Domains: []string{"https://a.example.com"},
	}}
	newM := syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
		Claims:  []syncwire.PluginUIClaim{claim("fence", "quill"), claim("fence", "sketch")},
		Actions: []string{"call", "message"},
		Domains: []string{"https://a.example.com", "https://b.example.com"},
	}}

	want := []syncwire.PluginChange{
		{Kind: syncwire.PluginChangeClaimAdded, Target: "fence:quill"},
		{Kind: syncwire.PluginChangeActionAdded, Target: "call"},
		{Kind: syncwire.PluginChangeUIDomainAdded, Target: "https://b.example.com"},
	}
	if got := Diff(oldM, newM); !reflect.DeepEqual(got, want) {
		t.Fatalf("Diff = %+v, want %+v", got, want)
	}
	if got := Diff(syncwire.PluginManifest{}, oldM); len(got) != 4 {
		t.Fatalf("a newly added UI reports everything it declares, got %+v", got)
	}
	if got := Diff(oldM, syncwire.PluginManifest{}); len(got) != 0 {
		t.Fatalf("removing the UI needs no confirmation, got %+v", got)
	}

	files := *newM.UI
	files.Entry.SHA256 = "changed"
	if got := Diff(newM, syncwire.PluginManifest{UI: &files}); len(got) != 0 {
		t.Fatalf("new file contents alone are not a capability change, got %+v", got)
	}
}
