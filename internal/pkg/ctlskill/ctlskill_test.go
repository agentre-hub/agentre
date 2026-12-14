package ctlskill

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testAgrctl = "/tmp/agentre-data/bin/agrctl"

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) // #nosec G304 -- 测试内部构造的 temp 路径。
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(readFileString(t, path)), &out); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return out
}

func writeFileString(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeJSONMap(t *testing.T, path string, v map[string]any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	writeFileString(t, path, string(data))
}

func mustInstall(t *testing.T, home, version string) {
	t.Helper()
	if err := Install(Options{Home: home, AgrctlPath: testAgrctl, Version: version}); err != nil {
		t.Fatalf("Install(%s): %v", version, err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestInstall_WritesBothForms(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	marketplaceManifest := filepath.Join(marketplaceDir(home), ".claude-plugin", "marketplace.json")
	pluginManifest := filepath.Join(pluginDir(home), ".claude-plugin", "plugin.json")
	pluginAgrctlSkill := filepath.Join(pluginDir(home), "skills", "agrctl", "SKILL.md")
	pluginAgrctlRef := filepath.Join(pluginDir(home), "skills", "agrctl", "references", "commands.md")
	pluginVisualizeSkill := filepath.Join(pluginDir(home), "skills", "agentre-visualize", "SKILL.md")
	pluginAppSkill := filepath.Join(pluginDir(home), "skills", "agentre-app", "SKILL.md")

	universalAgrctlSkill := filepath.Join(universalSkillDir(home, "agrctl"), "SKILL.md")
	universalAgrctlRef := filepath.Join(universalSkillDir(home, "agrctl"), "references", "commands.md")
	universalVisualizeSkill := filepath.Join(universalSkillDir(home, "agentre-visualize"), "SKILL.md")
	universalAppSkill := filepath.Join(universalSkillDir(home, "agentre-app"), "SKILL.md")

	for _, path := range []string{
		marketplaceManifest, pluginManifest,
		pluginAgrctlSkill, pluginAgrctlRef, pluginVisualizeSkill, pluginAppSkill,
		universalAgrctlSkill, universalAgrctlRef, universalVisualizeSkill, universalAppSkill,
	} {
		if !exists(path) {
			t.Fatalf("missing installed file %s", path)
		}
	}

	skill := readFileString(t, pluginAgrctlSkill)
	if !strings.Contains(skill, testAgrctl) {
		t.Fatalf("SKILL.md does not carry the injected agrctl path:\n%s", skill)
	}
	if strings.Contains(skill, "{{") {
		t.Fatalf("SKILL.md still carries a placeholder:\n%s", skill)
	}
	if got := readFileString(t, universalAgrctlSkill); got != skill {
		t.Fatal("universal agrctl SKILL.md differs from the plugin SKILL.md")
	}
	// Codex / Pi 的技能目录是全局的，正文要先查标记；Claude Code 插件只有 Agentre 启动的会话看得到，
	// 再查一次会在默认权限模式下先弹一张审批，所以那份不带这一步。
	universalVisualize, pluginVisualize := readFileString(t, universalVisualizeSkill), readFileString(t, pluginVisualizeSkill)
	if !strings.Contains(universalVisualize, "printenv AGENTRE_UI") {
		t.Fatal("universal agentre-visualize SKILL.md must check the AGENTRE_UI marker")
	}
	if strings.Contains(pluginVisualize, "AGENTRE_UI") || strings.Contains(pluginVisualize, "outside-agentre") || strings.Contains(universalVisualize, "outside-agentre") {
		t.Fatal("plugin agentre-visualize SKILL.md must not ask for a shell check, and no template marker may remain")
	}
	if !strings.HasSuffix(universalVisualize, pluginVisualize[strings.Index(pluginVisualize, "## 什么时候画"):]) {
		t.Fatal("both agentre-visualize variants must share the same body")
	}
	if got := readFileString(t, universalAppSkill); got != readFileString(t, pluginAppSkill) {
		t.Fatal("universal agentre-app SKILL.md differs from the plugin SKILL.md")
	}

	manifest := readJSONMap(t, marketplaceManifest)
	if manifest["name"] != marketplaceName {
		t.Fatalf("marketplace name = %v, want %q", manifest["name"], marketplaceName)
	}
	if readJSONMap(t, pluginManifest)["name"] != pluginName {
		t.Fatalf("plugin name = %v, want %q", readJSONMap(t, pluginManifest)["name"], pluginName)
	}
	// 通用形态不带插件专有的 commands/。
	if exists(filepath.Join(universalSkillDir(home, "agrctl"), "commands")) {
		t.Fatal("universal form must not carry a commands/ directory")
	}
}

func TestInstall_RegistersPluginDisabled(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	installed := readJSONMap(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	entries, _ := plugins[pluginID].([]any)
	if len(entries) != 1 {
		t.Fatalf("installed_plugins entries for %s = %v, want exactly one", pluginID, plugins[pluginID])
	}
	entry, _ := entries[0].(map[string]any)
	if entry["scope"] != "user" {
		t.Fatalf("entry scope = %v, want user", entry["scope"])
	}
	if entry["installPath"] != pluginDir(home) {
		t.Fatalf("entry installPath = %v, want %q", entry["installPath"], pluginDir(home))
	}
	if entry["version"] != "v1" {
		t.Fatalf("entry version = %v, want v1", entry["version"])
	}
	for _, key := range []string{"installedAt", "lastUpdated"} {
		ts, ok := entry[key].(string)
		if !ok || ts == "" {
			t.Fatalf("entry %s missing or not a non-empty string: %v", key, entry)
		}
	}

	known := readJSONMap(t, filepath.Join(home, ".claude", "plugins", "known_marketplaces.json"))
	mkt, _ := known[marketplaceName].(map[string]any)
	if mkt == nil {
		t.Fatalf("known_marketplaces missing %s: %v", marketplaceName, known)
	}
	if mkt["installLocation"] != marketplaceDir(home) {
		t.Fatalf("installLocation = %v, want %q", mkt["installLocation"], marketplaceDir(home))
	}
	source, _ := mkt["source"].(map[string]any)
	if source["source"] != "directory" || source["path"] != marketplaceDir(home) {
		t.Fatalf("marketplace source = %v", mkt["source"])
	}

	settings := readJSONMap(t, filepath.Join(home, ".claude", "settings.json"))
	enabled, _ := settings["enabledPlugins"].(map[string]any)
	got, ok := enabled[pluginID]
	if !ok {
		t.Fatalf("enabledPlugins missing %s: %v", pluginID, settings["enabledPlugins"])
	}
	if got != false {
		t.Fatalf("enabledPlugins[%s] = %v, want false", pluginID, got)
	}
	extra, _ := settings["extraKnownMarketplaces"].(map[string]any)
	if extra[marketplaceName] == nil {
		t.Fatalf("extraKnownMarketplaces missing %s: %v", marketplaceName, settings["extraKnownMarketplaces"])
	}
}

func TestInstall_KeepsForeignRegistryEntries(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, ".claude", "plugins")
	writeFileString(t, filepath.Join(pluginsDir, "installed_plugins.json"),
		`{"version":2,"plugins":{"other@shop":[{"scope":"user","installPath":"/keep","version":"9","extraField":"keep-me"}]}}`)
	writeFileString(t, filepath.Join(pluginsDir, "known_marketplaces.json"),
		`{"shop":{"installLocation":"/keep","source":{"source":"github","repo":"a/b"}}}`)
	writeFileString(t, filepath.Join(home, ".claude", "settings.json"),
		`{"model":"opus","enabledPlugins":{"other@shop":true},"extraKnownMarketplaces":{"shop":{"source":{"source":"github","repo":"a/b"}}}}`)

	mustInstall(t, home, "v1")

	installed := readJSONMap(t, filepath.Join(pluginsDir, "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	foreign, _ := plugins["other@shop"].([]any)
	if len(foreign) != 1 {
		t.Fatalf("foreign plugin entries lost: %v", plugins)
	}
	foreignEntry, _ := foreign[0].(map[string]any)
	if foreignEntry["installPath"] != "/keep" || foreignEntry["extraField"] != "keep-me" {
		t.Fatalf("foreign plugin entry mutated: %v", foreignEntry)
	}
	if plugins[pluginID] == nil {
		t.Fatal("our plugin was not registered alongside the foreign one")
	}

	known := readJSONMap(t, filepath.Join(pluginsDir, "known_marketplaces.json"))
	if known["shop"] == nil || known[marketplaceName] == nil {
		t.Fatalf("known_marketplaces = %v, want both shop and %s", known, marketplaceName)
	}

	settings := readJSONMap(t, filepath.Join(home, ".claude", "settings.json"))
	if settings["model"] != "opus" {
		t.Fatalf("unrelated setting lost: %v", settings)
	}
	enabled, _ := settings["enabledPlugins"].(map[string]any)
	if enabled["other@shop"] != true {
		t.Fatalf("foreign enabledPlugins entry lost: %v", enabled)
	}
	extra, _ := settings["extraKnownMarketplaces"].(map[string]any)
	if extra["shop"] == nil || extra[marketplaceName] == nil {
		t.Fatalf("extraKnownMarketplaces = %v", extra)
	}
}

func TestInstall_SameVersionIsNoop(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	pluginSkill := filepath.Join(pluginDir(home), "skills", "agrctl", "SKILL.md")
	universalSkill := filepath.Join(universalSkillDir(home, "agrctl"), "SKILL.md")
	writeFileString(t, pluginSkill, "TOUCHED-PLUGIN")
	writeFileString(t, universalSkill, "TOUCHED-UNIVERSAL")

	mustInstall(t, home, "v1")

	if got := readFileString(t, pluginSkill); got != "TOUCHED-PLUGIN" {
		t.Fatalf("plugin SKILL.md rewritten on same-version reinstall")
	}
	if got := readFileString(t, universalSkill); got != "TOUCHED-UNIVERSAL" {
		t.Fatalf("universal SKILL.md rewritten on same-version reinstall")
	}
}

func TestInstall_VersionChangeRewrites(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	pluginSkill := filepath.Join(pluginDir(home), "skills", "agrctl", "SKILL.md")
	universalSkill := filepath.Join(universalSkillDir(home, "agrctl"), "SKILL.md")
	writeFileString(t, pluginSkill, "STALE")
	writeFileString(t, universalSkill, "STALE")

	mustInstall(t, home, "v2")

	if got := readFileString(t, pluginSkill); got == "STALE" {
		t.Fatal("plugin SKILL.md not rewritten on version bump")
	}
	if got := readFileString(t, universalSkill); got == "STALE" {
		t.Fatal("universal SKILL.md not rewritten on version bump")
	}
	installed := readJSONMap(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	entries, _ := plugins[pluginID].([]any)
	if len(entries) != 1 {
		t.Fatalf("version bump duplicated the registry entry: %v", plugins[pluginID])
	}
	entry, _ := entries[0].(map[string]any)
	if entry["version"] != "v2" {
		t.Fatalf("registry version = %v, want v2", entry["version"])
	}
}

func TestInstall_SkipsSymlinkedPluginTarget(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	writeFileString(t, filepath.Join(repo, "marker.txt"), "REPO-SOURCE")
	if err := os.MkdirAll(filepath.Dir(marketplaceDir(home)), 0o755); err != nil {
		t.Fatalf("mkdir marketplaces: %v", err)
	}
	if err := os.Symlink(repo, marketplaceDir(home)); err != nil {
		t.Fatalf("symlink marketplace dir: %v", err)
	}

	mustInstall(t, home, "v1")

	if exists(filepath.Join(repo, ".claude-plugin")) || exists(filepath.Join(repo, pluginName)) {
		t.Fatal("install wrote through the symlink into the source tree")
	}
	if exists(filepath.Join(home, ".claude", "plugins", "installed_plugins.json")) {
		t.Fatal("skipped plugin form must not register anything")
	}
	// 通用形态不受影响，仍然安装。
	for _, name := range skillNames {
		if !exists(filepath.Join(universalSkillDir(home, name), "SKILL.md")) {
			t.Fatalf("universal skill %s must still install when only the plugin target is symlinked", name)
		}
	}
}

func TestInstall_CorruptSettingsErrorsWithoutClobbering(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, ".claude", "plugins")
	writeFileString(t, filepath.Join(pluginsDir, "installed_plugins.json"),
		`{"version":2,"plugins":{"other@shop":[{"scope":"user","installPath":"/keep"}]}}`)
	writeFileString(t, filepath.Join(home, ".claude", "settings.json"), "{ this is not json")

	err := Install(Options{Home: home, AgrctlPath: testAgrctl, Version: "v1"})
	if err == nil {
		t.Fatal("Install with corrupt settings.json returned nil, want error")
	}

	installed := readJSONMap(t, filepath.Join(pluginsDir, "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	if plugins["other@shop"] == nil {
		t.Fatalf("foreign plugin entry lost after failed install: %v", installed)
	}
	if got := readFileString(t, filepath.Join(home, ".claude", "settings.json")); got != "{ this is not json" {
		t.Fatalf("corrupt settings.json was overwritten: %q", got)
	}
}

func TestInstall_UnwritableTargetErrors(t *testing.T) {
	home := t.TempDir()
	// ~/.agents 是普通文件 → 通用形态建目录必失败。
	writeFileString(t, filepath.Join(home, ".agents"), "not a directory")

	if err := Install(Options{Home: home, AgrctlPath: testAgrctl, Version: "v1"}); err == nil {
		t.Fatal("Install onto an unwritable target returned nil, want error")
	}
}

func TestInstall_RequiresHomeAndAgrctlPath(t *testing.T) {
	if err := Install(Options{Home: "", AgrctlPath: testAgrctl, Version: "v1"}); err == nil {
		t.Fatal("Install with empty home returned nil, want error")
	}
	if err := Install(Options{Home: t.TempDir(), AgrctlPath: "", Version: "v1"}); err == nil {
		t.Fatal("Install with empty agrctl path returned nil, want error")
	}
}

func TestUninstall_RemovesTreesAndOnlyOurKeys(t *testing.T) {
	home := t.TempDir()
	pluginsDir := filepath.Join(home, ".claude", "plugins")
	writeFileString(t, filepath.Join(pluginsDir, "installed_plugins.json"),
		`{"version":2,"plugins":{"other@shop":[{"scope":"user","installPath":"/keep"}]}}`)
	writeFileString(t, filepath.Join(pluginsDir, "known_marketplaces.json"), `{"shop":{"installLocation":"/keep"}}`)
	writeFileString(t, filepath.Join(home, ".claude", "settings.json"),
		`{"model":"opus","enabledPlugins":{"other@shop":true},"extraKnownMarketplaces":{"shop":{}}}`)
	foreignSkill := filepath.Join(universalSkillDir(home, "user-custom"), "SKILL.md")
	writeFileString(t, foreignSkill, "keep-me")
	mustInstall(t, home, "v1")

	if err := Uninstall(home); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}

	if exists(marketplaceDir(home)) {
		t.Fatal("marketplace tree still present after uninstall")
	}
	for _, name := range skillNames {
		if exists(universalSkillDir(home, name)) {
			t.Fatalf("universal skill %s still present after uninstall", name)
		}
	}
	if !exists(foreignSkill) {
		t.Fatal("uninstall removed a foreign universal skill")
	}

	installed := readJSONMap(t, filepath.Join(pluginsDir, "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	if plugins[pluginID] != nil {
		t.Fatalf("installed_plugins still carries %s: %v", pluginID, plugins)
	}
	if plugins["other@shop"] == nil {
		t.Fatalf("uninstall dropped the foreign plugin entry: %v", plugins)
	}

	known := readJSONMap(t, filepath.Join(pluginsDir, "known_marketplaces.json"))
	if known[marketplaceName] != nil {
		t.Fatalf("known_marketplaces still carries %s: %v", marketplaceName, known)
	}
	if known["shop"] == nil {
		t.Fatalf("uninstall dropped the foreign marketplace: %v", known)
	}

	settings := readJSONMap(t, filepath.Join(home, ".claude", "settings.json"))
	enabled, _ := settings["enabledPlugins"].(map[string]any)
	if _, ok := enabled[pluginID]; ok {
		t.Fatalf("enabledPlugins still carries %s: %v", pluginID, enabled)
	}
	if enabled["other@shop"] != true {
		t.Fatalf("uninstall dropped the foreign enabledPlugins entry: %v", enabled)
	}
	extra, _ := settings["extraKnownMarketplaces"].(map[string]any)
	if extra[marketplaceName] != nil {
		t.Fatalf("extraKnownMarketplaces still carries %s: %v", marketplaceName, extra)
	}
	if extra["shop"] == nil {
		t.Fatalf("uninstall dropped the foreign extraKnownMarketplaces entry: %v", extra)
	}
	if settings["model"] != "opus" {
		t.Fatalf("uninstall dropped an unrelated setting: %v", settings)
	}
}

func TestUninstall_OnCleanHomeIsNoop(t *testing.T) {
	home := t.TempDir()
	if err := Uninstall(home); err != nil {
		t.Fatalf("Uninstall on clean home: %v", err)
	}
}

func TestUninstall_SkipsSymlinkedTree(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	writeFileString(t, filepath.Join(repo, "marker.txt"), "REPO-SOURCE")
	if err := os.MkdirAll(filepath.Dir(marketplaceDir(home)), 0o755); err != nil {
		t.Fatalf("mkdir marketplaces: %v", err)
	}
	if err := os.Symlink(repo, marketplaceDir(home)); err != nil {
		t.Fatalf("symlink marketplace dir: %v", err)
	}

	if err := Uninstall(home); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}

	if !exists(filepath.Join(repo, "marker.txt")) {
		t.Fatal("uninstall deleted through the symlink into the source tree")
	}
}

func TestUninstall_CorruptRegistryErrors(t *testing.T) {
	home := t.TempDir()
	writeFileString(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"), "{ nope")

	if err := Uninstall(home); err == nil {
		t.Fatal("Uninstall with corrupt installed_plugins.json returned nil, want error")
	}
}

// TestInstall_KeepsUserEnabledPluginToggle 用户在 Claude Code 里手动打开过这个插件，
// 之后的版本升级重新登记不能把他的选择拍回 false。
func TestInstall_KeepsUserEnabledPluginToggle(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	settingsFile := filepath.Join(home, ".claude", "settings.json")
	config := readJSONMap(t, settingsFile)
	enabled, _ := config["enabledPlugins"].(map[string]any)
	enabled[pluginID] = true
	writeJSONMap(t, settingsFile, config)

	mustInstall(t, home, "v2")

	got, _ := readJSONMap(t, settingsFile)["enabledPlugins"].(map[string]any)
	if got[pluginID] != true {
		t.Fatalf("enabledPlugins[%s] = %v, want the user's own true preserved", pluginID, got[pluginID])
	}
}

// TestInstall_RepairsDroppedRegistryEntry 树和版本标记都还在、注册表里的键被外部摘掉了
// （用户在 CLI 里摘插件、settings.json 从备份恢复）时，同版本再装一次要把登记补回来——
// 否则设置页永远报「已安装」，而 claude 那边永远看不见这个插件。
func TestInstall_RepairsDroppedRegistryEntry(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	knownPath := filepath.Join(home, ".claude", "plugins", "known_marketplaces.json")
	known := readJSONMap(t, knownPath)
	delete(known, marketplaceName)
	writeJSONMap(t, knownPath, known)

	settingsFile := filepath.Join(home, ".claude", "settings.json")
	config := readJSONMap(t, settingsFile)
	extra, _ := config["extraKnownMarketplaces"].(map[string]any)
	delete(extra, marketplaceName)
	writeJSONMap(t, settingsFile, config)

	mustInstall(t, home, "v1")

	if readJSONMap(t, knownPath)[marketplaceName] == nil {
		t.Fatal("same-version install did not restore the dropped known_marketplaces entry")
	}
	restored, _ := readJSONMap(t, settingsFile)["extraKnownMarketplaces"].(map[string]any)
	if restored[marketplaceName] == nil {
		t.Fatal("same-version install did not restore the dropped extraKnownMarketplaces entry")
	}
}

// TestInstall_RequiresVersion 版本号会原样写进 plugin.json / marketplace.json 的 version
// 字段，空串是一份坏清单——和 home / agrctl 路径一样，它是必填输入。
func TestInstall_RequiresVersion(t *testing.T) {
	if err := Install(Options{Home: t.TempDir(), AgrctlPath: testAgrctl, Version: ""}); err == nil {
		t.Fatal("Install with empty version returned nil, want error")
	}
}

func TestStatus_ReportsBothForms(t *testing.T) {
	home := t.TempDir()

	got := Status(home)
	if got.PluginInstalled || got.UniversalInstalled {
		t.Fatalf("clean home reported installed: %+v", got)
	}
	if got.PluginPath != pluginDir(home) || got.UniversalPath != universalDir(home) {
		t.Fatalf("Status paths = %+v", got)
	}

	// 半装：只有通用目录的三个技能齐全。
	writeFileString(t, filepath.Join(universalSkillDir(home, "agrctl"), "SKILL.md"), "x")
	writeFileString(t, filepath.Join(universalSkillDir(home, "agrctl"), "references", "commands.md"), "x")
	writeFileString(t, filepath.Join(universalSkillDir(home, "agentre-visualize"), "SKILL.md"), "x")
	writeFileString(t, filepath.Join(universalSkillDir(home, "agentre-app"), "SKILL.md"), "x")
	got = Status(home)
	if got.PluginInstalled {
		t.Fatalf("plugin reported installed with only the universal form: %+v", got)
	}
	if !got.UniversalInstalled {
		t.Fatalf("universal form not reported installed: %+v", got)
	}

	mustInstall(t, home, "v1")
	got = Status(home)
	if !got.PluginInstalled || !got.UniversalInstalled {
		t.Fatalf("full install not reported: %+v", got)
	}
	if got.PluginID != PluginID {
		t.Fatalf("Status.PluginID = %q, want %q", got.PluginID, PluginID)
	}
}

// TestInstall_UpgradesFromLegacyAgrctlPlugin 验证升级清理：旧 agrctl 插件目录、marketplace 条目、
// installed_plugins 与 enabledPlugins 里的 agrctl@agentre 都被移除，用户的其他条目原样保留。
func TestInstall_UpgradesFromLegacyAgrctlPlugin(t *testing.T) {
	home := t.TempDir()
	legacyDir := filepath.Join(marketplaceDir(home), "agrctl")
	writeFileString(t, filepath.Join(legacyDir, ".claude-plugin", "plugin.json"), `{"name":"agrctl"}`)
	writeFileString(t, filepath.Join(marketplaceDir(home), ".claude-plugin", "marketplace.json"),
		`{"name":"agentre","plugins":[{"name":"agrctl","source":"./agrctl","version":"v0"}]}`)

	pluginsDirPath := filepath.Join(home, ".claude", "plugins")
	writeFileString(t, filepath.Join(pluginsDirPath, "installed_plugins.json"),
		`{"version":2,"plugins":{"agrctl@agentre":[{"scope":"user","installPath":"`+legacyDir+`","version":"v0"}],"other@shop":[{"scope":"user","installPath":"/keep","version":"9","extra":"keep"}]}}`)
	writeFileString(t, filepath.Join(pluginsDirPath, "known_marketplaces.json"),
		`{"agentre":{"installLocation":"`+marketplaceDir(home)+`"},"shop":{"installLocation":"/keep"}}`)
	writeFileString(t, filepath.Join(home, ".claude", "settings.json"),
		`{"model":"opus","enabledPlugins":{"agrctl@agentre":false,"other@shop":true},"extraKnownMarketplaces":{"agentre":{"source":{"source":"directory","path":"`+marketplaceDir(home)+`"}},"shop":{"source":{"source":"github","repo":"a/b"}}}}`)

	mustInstall(t, home, "v2")

	if exists(legacyDir) {
		t.Fatalf("legacy plugin dir %s was not removed", legacyDir)
	}
	if !exists(filepath.Join(pluginDir(home), ".claude-plugin", "plugin.json")) {
		t.Fatal("new agentre plugin was not installed")
	}

	installed := readJSONMap(t, filepath.Join(pluginsDirPath, "installed_plugins.json"))
	plugins, _ := installed["plugins"].(map[string]any)
	if _, hasLegacy := plugins[LegacyPluginID]; hasLegacy {
		t.Fatalf("installed_plugins still contains %s: %v", LegacyPluginID, plugins)
	}
	if plugins[PluginID] == nil {
		t.Fatalf("installed_plugins missing %s: %v", PluginID, plugins)
	}
	foreign, _ := plugins["other@shop"].([]any)
	if len(foreign) != 1 || foreign[0].(map[string]any)["extra"] != "keep" {
		t.Fatalf("foreign plugin entry altered: %v", plugins["other@shop"])
	}

	settings := readJSONMap(t, filepath.Join(home, ".claude", "settings.json"))
	if settings["model"] != "opus" {
		t.Fatalf("unrelated setting lost: %v", settings)
	}
	enabled, _ := settings["enabledPlugins"].(map[string]any)
	if _, hasLegacy := enabled[LegacyPluginID]; hasLegacy {
		t.Fatalf("enabledPlugins still contains %s: %v", LegacyPluginID, enabled)
	}
	if enabled[PluginID] != false {
		t.Fatalf("enabledPlugins[%s] = %v, want false", PluginID, enabled[PluginID])
	}
	if enabled["other@shop"] != true {
		t.Fatalf("foreign enabledPlugins entry altered: %v", enabled)
	}
}

// TestInstall_UpgradesLegacyGloballyEnabledToNewPlugin 用户原来在终端里手动启用过 agrctl@agentre，
// 升级后新包 agentre@agentre 保持全局启用，旧键被摘除。
func TestInstall_UpgradesLegacyGloballyEnabledToNewPlugin(t *testing.T) {
	home := t.TempDir()
	writeFileString(t, filepath.Join(home, ".claude", "settings.json"),
		`{"enabledPlugins":{"agrctl@agentre":true,"other@shop":true}}`)

	mustInstall(t, home, "v2")

	settings := readJSONMap(t, filepath.Join(home, ".claude", "settings.json"))
	enabled, _ := settings["enabledPlugins"].(map[string]any)
	if _, hasLegacy := enabled[LegacyPluginID]; hasLegacy {
		t.Fatalf("enabledPlugins still contains %s: %v", LegacyPluginID, enabled)
	}
	if enabled[PluginID] != true {
		t.Fatalf("enabledPlugins[%s] = %v, want true preserved from legacy", PluginID, enabled[PluginID])
	}
	if enabled["other@shop"] != true {
		t.Fatalf("foreign enabledPlugins entry altered: %v", enabled)
	}
}

// TestInstall_ReinstallsWhenContentMissing 版本标记还在、但某个技能文件缺失时，同版本再装一次
// （下次启动）必须补装回缺失内容，Status 也能如实报出未装全。
func TestInstall_ReinstallsWhenContentMissing(t *testing.T) {
	home := t.TempDir()
	mustInstall(t, home, "v1")

	missingPlugin := filepath.Join(pluginDir(home), "skills", "agentre-visualize", "SKILL.md")
	missingUniversal := filepath.Join(universalSkillDir(home, "agentre-app"), "SKILL.md")
	if err := os.Remove(missingPlugin); err != nil {
		t.Fatalf("remove plugin skill: %v", err)
	}
	if err := os.Remove(missingUniversal); err != nil {
		t.Fatalf("remove universal skill: %v", err)
	}

	got := Status(home)
	if got.PluginInstalled || got.UniversalInstalled {
		t.Fatalf("Status should report missing content as not installed: %+v", got)
	}

	mustInstall(t, home, "v1")

	if !exists(missingPlugin) || !exists(missingUniversal) {
		t.Fatal("same-version reinstall did not restore missing skill files")
	}
	got = Status(home)
	if !got.PluginInstalled || !got.UniversalInstalled {
		t.Fatalf("Status after restore = %+v, want both installed", got)
	}
}

// TestInstall_SkipsSymlinkedUniversalSkillDir 单个通用技能目录是软链时跳过它、不穿透覆写，
// 其他非软链的技能照常安装。
func TestInstall_SkipsSymlinkedUniversalSkillDir(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	writeFileString(t, filepath.Join(repo, "SKILL.md"), "REPO-VISUALIZE")

	skillsRoot := universalDir(home)
	if err := os.MkdirAll(skillsRoot, 0o755); err != nil {
		t.Fatalf("mkdir skills root: %v", err)
	}
	if err := os.Symlink(repo, universalSkillDir(home, "agentre-visualize")); err != nil {
		t.Fatalf("symlink visualize dir: %v", err)
	}

	mustInstall(t, home, "v1")

	if got := readFileString(t, filepath.Join(repo, "SKILL.md")); got != "REPO-VISUALIZE" {
		t.Fatalf("install overwrote symlinked skill dir: %q", got)
	}
	if !exists(filepath.Join(universalSkillDir(home, "agrctl"), "SKILL.md")) {
		t.Fatal("non-symlinked agrctl skill was not installed")
	}
	if !exists(filepath.Join(universalSkillDir(home, "agentre-app"), "SKILL.md")) {
		t.Fatal("non-symlinked agentre-app skill was not installed")
	}
}
