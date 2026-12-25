package bundled_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

func writeFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeDemo 写出一个带源码、测试与锁文件的插件目录，如同它在来源仓库里的样子。
func writeDemo(t *testing.T, dir, version string) {
	t.Helper()
	writeFile(t, dir, "plugin.json", `{"name":"demo","version":"`+version+`","extensions":{"com.agentrehub":{
		"icon":"./icon.svg","ui":{"api":1,"entry":"ui/index.html","assets":["ui/big.js"],
		"claims":[{"placement":"tag","name":"demo-box","requiredBySkills":["draw"]}]}}}}`)
	writeFile(t, dir, "ui/index.html", "<html>"+version+"</html>")
	writeFile(t, dir, "ui/big.js", "big()")
	writeFile(t, dir, "ui/notes.txt", "not declared")
	writeFile(t, dir, "icon.svg", "<svg/>")
	writeFile(t, dir, "skills/draw/SKILL.md", "---\nname: draw\ndescription: Draw\n---\nbody")
	writeFile(t, dir, "skills/draw/more/reference.md", "reference")
	writeFile(t, dir, "THIRD_PARTY_LICENSES.txt", "MIT")
	writeFile(t, dir, "src/main.ts", "source")
	writeFile(t, dir, "test/a.test.mjs", "test")
	writeFile(t, dir, "pnpm-lock.yaml", "lock")
}

func pack(t *testing.T, dir string) bundled.Plugin {
	t.Helper()
	p, err := bundled.Pack(dir, "demo", "")
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	return p
}

// Given 一个插件的来源目录，When 打包，Then 只带走安装后用得到的文件，重复打包逐字节相同，
// 解开后仍是合法的插件。
func TestPack_ShipsOnlyInstalledFilesDeterministically(t *testing.T) {
	dir := t.TempDir()
	writeDemo(t, dir, "1.0.0")
	p := pack(t, dir)

	paths := make([]string, 0, len(p.Files))
	for _, f := range p.Files {
		paths = append(paths, f.Path)
	}
	want := []string{
		"THIRD_PARTY_LICENSES.txt", "icon.svg", "plugin.json", "skills/draw/SKILL.md",
		"skills/draw/more/reference.md", "ui/big.js", "ui/index.html",
	}
	if !slices.Equal(paths, want) {
		t.Fatalf("shipped files = %v, want %v", paths, want)
	}
	if again := pack(t, dir); string(again.Archive()) != string(p.Archive()) || again.ContentHash != p.ContentHash {
		t.Fatal("packing the same directory twice must give the same bytes")
	}

	out := filepath.Join(t.TempDir(), "out")
	if err := p.Unpack(out); err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if err := p.Verify(out); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	parsed, _, err := pluginspec.ParsePlugin(out)
	if err != nil || parsed.Name != "demo" || len(parsed.Skills) != 1 {
		t.Fatalf("unpacked plugin = %+v, %v", parsed, err)
	}
}

// 内容哈希只随要安装的内容变：改源码不变，改技能就变。
func TestPack_ContentHashFollowsInstalledContentOnly(t *testing.T) {
	dir := t.TempDir()
	writeDemo(t, dir, "1.0.0")
	before := pack(t, dir).ContentHash
	writeFile(t, dir, "src/main.ts", "other source")
	if got := pack(t, dir).ContentHash; got != before {
		t.Fatal("a source change must not change the content hash")
	}
	writeFile(t, dir, "skills/draw/more/reference.md", "changed")
	if got := pack(t, dir).ContentHash; got == before {
		t.Fatal("a skill change must change the content hash")
	}
}

// 本地进程的命令会引用目录里的任意文件，打包时认不出是哪些，宁可拒绝也不附带跑不起来的插件。
func TestPack_RefusesWhatItCannotShipCompletely(t *testing.T) {
	dir := t.TempDir()
	writeDemo(t, dir, "1.0.0")
	writeFile(t, dir, "mcp.json", `{"mcpServers":{"main":{"type":"stdio","command":"node","args":["${PLUGIN_ROOT}/x.js"]}}}`)
	if _, err := bundled.Pack(dir, "demo", ""); err == nil || !strings.Contains(err.Error(), "main") {
		t.Fatalf("Pack with a local process = %v, want an error naming the server", err)
	}
}

// Given 解开后的目录少了文件或内容被改，Then 核对说出是哪个文件；大小相同的改动只有完整核对看得出。
func TestPlugin_VerifyFindsDamage(t *testing.T) {
	src := t.TempDir()
	writeDemo(t, src, "1.0.0")
	p := pack(t, src)
	for name, damage := range map[string]struct {
		do     func(dir string) error
		intact bool
	}{
		"missing":   {func(dir string) error { return os.Remove(filepath.Join(dir, "ui", "big.js")) }, false},
		"truncated": {func(dir string) error { return os.Truncate(filepath.Join(dir, "ui", "big.js"), 2) }, false},
		"altered": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "ui", "big.js"), []byte("bad()"), 0o600)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "out")
			if err := p.Unpack(dir); err != nil {
				t.Fatal(err)
			}
			if !p.Complete(dir) {
				t.Fatal("a fresh directory must be complete")
			}
			if err := damage.do(dir); err != nil {
				t.Fatal(err)
			}
			if err := p.Verify(dir); err == nil || !strings.Contains(err.Error(), "ui/big.js") {
				t.Fatalf("Verify = %v, want an error naming the file", err)
			}
			if p.Complete(dir) != damage.intact {
				t.Fatalf("Complete = %v, want %v", !damage.intact, damage.intact)
			}
		})
	}
}

// 同一个来源里的同一个插件才算「同一个插件的另一个版本」；内容哈希相同才算同一个版本。
func TestPlugin_Identity(t *testing.T) {
	src := t.TempDir()
	writeDemo(t, src, "1.0.0")
	p := pack(t, src)
	official := p.Source()
	if official.Type != syncwire.PluginSourceGit || official.URL != pluginspec.OfficialSourceURL ||
		official.Path != "demo" || official.SHA256 != p.ContentHash || official.Commit != "" {
		t.Fatalf("Source = %+v", official)
	}
	edit := func(change func(*syncwire.PluginSourceRef)) syncwire.PluginSourceRef {
		out := official
		change(&out)
		return out
	}
	otherVersion := edit(func(s *syncwire.PluginSourceRef) { s.SHA256 = ""; s.Commit = strings.Repeat("a", 40) })
	for name, c := range map[string]struct {
		key         string
		src         syncwire.PluginSourceRef
		same, equal bool
	}{
		"this version":        {"demo", official, true, true},
		"url spelling":        {"demo", edit(func(s *syncwire.PluginSourceRef) { s.URL += ".git/" }), true, true},
		"another version":     {"demo", otherVersion, true, false},
		"another key":         {"demo2", official, false, false},
		"another repository":  {"demo", edit(func(s *syncwire.PluginSourceRef) { s.URL = "https://example.com/extensions" }), false, false},
		"another path":        {"demo", edit(func(s *syncwire.PluginSourceRef) { s.Path = "forks/demo" }), false, false},
		"another source type": {"demo", edit(func(s *syncwire.PluginSourceRef) { s.Type = syncwire.PluginSourceIndex }), false, false},
		"added by hand":       {"demo", syncwire.PluginSourceRef{Type: syncwire.PluginSourceCommand}, false, false},
	} {
		if got := p.SamePlugin(c.key, c.src); got != c.same {
			t.Errorf("%s: SamePlugin = %v, want %v", name, got, c.same)
		}
		if got := p.SameVersion(c.key, c.src); got != c.equal {
			t.Errorf("%s: SameVersion = %v, want %v", name, got, c.equal)
		}
	}
	if a, b := p.SyncID(), bundled.SyncID("demo"); a != b || a == bundled.SyncID("other") {
		t.Fatalf("SyncID = %q / %q, want one stable identifier per key", a, b)
	}
}

// 随产品附带的那些：归档、逐个文件与登记的哈希一致，清单合法，第三方的许可文本在内。
func TestPlugins_EmbeddedDataAgrees(t *testing.T) {
	plugins := bundled.Plugins()
	if len(plugins) == 0 {
		t.Fatal("no plugin is bundled")
	}
	for _, p := range plugins {
		t.Run(p.Key, func(t *testing.T) {
			sum := sha256.Sum256(p.Archive())
			if hex.EncodeToString(sum[:]) != p.ArchiveSHA256 {
				t.Fatal("archive differs from the recorded hash")
			}
			dir := filepath.Join(t.TempDir(), "out")
			if err := p.Unpack(dir); err != nil {
				t.Fatalf("Unpack: %v", err)
			}
			if err := p.Verify(dir); err != nil {
				t.Fatalf("Verify: %v", err)
			}
			parsed, _, err := pluginspec.ParsePlugin(dir)
			if err != nil {
				t.Fatalf("ParsePlugin: %v", err)
			}
			if parsed.Name != p.Key || parsed.Version != p.Version {
				t.Fatalf("manifest is %s %s, recorded %s %s", parsed.Name, parsed.Version, p.Key, p.Version)
			}
			repacked, err := bundled.Pack(dir, p.Path, p.Commit)
			if err != nil || repacked.ContentHash != p.ContentHash {
				t.Fatalf("content hash = %s (%v), recorded %s", repacked.ContentHash, err, p.ContentHash)
			}
			if !slices.ContainsFunc(p.Files, func(f bundled.File) bool { return strings.Contains(f.Path, "LICENSE") }) {
				t.Fatal("no license text is shipped")
			}
		})
	}
}

// 登记与归档对不上时读取失败并说明原因。
func TestLoad_RefusesDataThatDisagrees(t *testing.T) {
	src := t.TempDir()
	writeDemo(t, src, "1.0.0")
	p := pack(t, src)
	write := func(t *testing.T, edit func(*bundled.Plugin), archive []byte) string {
		dir := t.TempDir()
		recorded := p
		recorded.Files = slices.Clone(p.Files)
		edit(&recorded)
		if err := bundled.WriteData(dir, []bundled.Plugin{recorded}); err != nil {
			t.Fatal(err)
		}
		if archive != nil {
			writeFile(t, dir, "demo.tar.gz", string(archive))
		}
		return dir
	}
	if got, err := bundled.Load(os.DirFS(write(t, func(*bundled.Plugin) {}, nil))); err != nil || len(got) != 1 || got[0].ContentHash != p.ContentHash {
		t.Fatalf("Load of consistent data = %v, %v", got, err)
	}
	for name, dir := range map[string]string{
		"archive":      write(t, func(*bundled.Plugin) {}, []byte("other")),
		"content hash": write(t, func(r *bundled.Plugin) { r.ContentHash = strings.Repeat("0", 64) }, nil),
		"file list":    write(t, func(r *bundled.Plugin) { r.Files[0].SHA256 = strings.Repeat("0", 64) }, nil),
	} {
		if _, err := bundled.Load(os.DirFS(dir)); err == nil || !strings.Contains(err.Error(), "demo") {
			t.Errorf("%s: Load = %v, want an error naming the plugin", name, err)
		}
	}
	var index []map[string]any
	raw, err := os.ReadFile(filepath.Join(write(t, func(*bundled.Plugin) {}, nil), "index.json"))
	if err != nil || json.Unmarshal(raw, &index) != nil || index[0]["key"] != "demo" {
		t.Fatalf("index = %s (%v)", raw, err)
	}
}
