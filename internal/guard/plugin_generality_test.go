package guard

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func writePluginGeneralityTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestPluginGenerality_GivenProductionSourceThatNamesAConcretePlugin_ThenEachViolationNamesFileLineMatchAndAdvice(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		rel       string
		content   string
		wantLine  int
		wantMatch string
	}{
		{
			name:      "content library package",
			rel:       "frontend/src/chart.ts",
			content:   "const lib = \"simple-intelligent-ui\";\n",
			wantLine:  1,
			wantMatch: "simple-intelligent-ui",
		},
		{
			name:      "code language word",
			rel:       "frontend/src/language.ts",
			content:   "export const lang = \"mermaid\";\n",
			wantLine:  1,
			wantMatch: "mermaid",
		},
		{
			name:      "code language word ignores case",
			rel:       "internal/sample/sample.go",
			content:   "package sample\n// MERMAID is a concrete code language\n",
			wantLine:  2,
			wantMatch: "MERMAID",
		},
		{
			name:      "lower-case tag literal",
			rel:       "frontend/src/render.tsx",
			content:   "export const markup = \"<card title=\\\"x\\\"></card>\";\n",
			wantLine:  1,
			wantMatch: "<card",
		},
		{
			name:      "skill package",
			rel:       "frontend/src/i18n/locales/en/plugins.json",
			content:   "{\n  \"hint\": \"agentre-visualize\"\n}\n",
			wantLine:  2,
			wantMatch: "agentre-visualize",
		},
		{
			name:      "quoted tag name",
			rel:       "frontend/src/claim.ts",
			content:   "export const claim = { placement: \"tag\", name: \"card\" };\n",
			wantLine:  1,
			wantMatch: "\"card\"",
		},
		{
			name:      "quoted tag lookup",
			rel:       "frontend/src/registry.ts",
			content:   "export const entry = registry.get(\"tag\", \"card\");\n",
			wantLine:  1,
			wantMatch: "\"card\"",
		},
		{
			name:      "quoted code language",
			rel:       "internal/sample/manifest.go",
			content:   "package sample\n\nvar claim = map[string]string{\"placement\": \"fence\", \"language\": \"card\"}\n",
			wantLine:  3,
			wantMatch: "\"card\"",
		},
		{
			name:      "branch on a tag name",
			rel:       "frontend/src/branch.ts",
			content:   "if (tag === \"card\") render();\n",
			wantLine:  1,
			wantMatch: "\"card\"",
		},
		{
			name:      "negated branch",
			rel:       "frontend/src/branch.ts",
			content:   "if (lang !== 'cards') skip();\n",
			wantLine:  1,
			wantMatch: "'cards'",
		},
		{
			name:      "Go branch on a tag name",
			rel:       "internal/sample/branch.go",
			content:   "package sample\nfunc f(name string) bool { return name == \"card\" }\n",
			wantLine:  2,
			wantMatch: "\"card\"",
		},
		{
			name:      "switch case",
			rel:       "internal/sample/switch.go",
			content:   "package sample\nfunc f(name string) {\n\tswitch name {\n\tcase \"note\", \"card\":\n\t}\n}\n",
			wantLine:  4,
			wantMatch: "\"card\"",
		},
		{
			name:      "plain script",
			rel:       "frontend/scripts/build.mjs",
			content:   "import \"mermaid\";\n",
			wantLine:  1,
			wantMatch: "mermaid",
		},
		{
			name:      "embedded skill text",
			rel:       "internal/pkg/sample/skills/draw/SKILL.md",
			content:   "---\nname: draw\n---\nUse <card> here.\n",
			wantLine:  4,
			wantMatch: "<card",
		},
		{
			name:      "quoted plugin key",
			rel:       "frontend/src/plugin.ts",
			content:   "export const pluginKey = \"cards\";\n",
			wantLine:  1,
			wantMatch: "\"cards\"",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writePluginGeneralityTree(t, map[string]string{tc.rel: tc.content})

			violations, err := scanPluginGenerality(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != 1 {
				t.Fatalf("violations = %v, want exactly one", violations)
			}
			got := violations[0]
			if got.File != tc.rel {
				t.Errorf("file = %q, want %q", got.File, tc.rel)
			}
			if got.Line != tc.wantLine {
				t.Errorf("line = %d, want %d", got.Line, tc.wantLine)
			}
			if got.Match != tc.wantMatch {
				t.Errorf("match = %q, want %q", got.Match, tc.wantMatch)
			}
			message := got.String()
			if !strings.Contains(message, tc.rel+":"+strconv.Itoa(tc.wantLine)) {
				t.Errorf("message %q does not name file and line", message)
			}
			if !strings.Contains(message, tc.wantMatch) {
				t.Errorf("message %q does not name matched text", message)
			}
			if !strings.Contains(got.Advice, "declare it in a plugin instead") {
				t.Errorf("advice %q does not say what to do", got.Advice)
			}
		})
	}
}

func TestPluginGenerality_GivenADependencyListContainingTheContentLibrary_ThenEachListIsReported(t *testing.T) {
	t.Parallel()

	cases := []struct {
		rel      string
		content  string
		wantLine int
	}{
		{
			rel:      "frontend/package.json",
			content:  "{\n  \"dependencies\": {\n    \"simple-intelligent-ui\": \"0.6.0\"\n  }\n}\n",
			wantLine: 3,
		},
		{
			rel:      "frontend/pnpm-lock.yaml",
			content:  "lockfileVersion: '9.0'\npackages:\n  simple-intelligent-ui@0.6.0:\n",
			wantLine: 3,
		},
		{
			rel:      "frontend/pnpm-workspace.yaml",
			content:  "packages:\n  - simple-intelligent-ui\n",
			wantLine: 2,
		},
		{
			rel:      "go.mod",
			content:  "module sample\n\nrequire example.com/simple-intelligent-ui v0.1.0\n",
			wantLine: 3,
		},
		{
			rel:      "e2e/package.json",
			content:  "{\n  \"dependencies\": { \"simple-intelligent-ui\": \"0.6.0\" }\n}\n",
			wantLine: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.rel, func(t *testing.T) {
			t.Parallel()
			root := writePluginGeneralityTree(t, map[string]string{tc.rel: tc.content})

			violations, err := scanPluginGenerality(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != 1 {
				t.Fatalf("violations = %v, want exactly one", violations)
			}
			got := violations[0]
			if got.File != tc.rel || got.Line != tc.wantLine || got.Match != "simple-intelligent-ui" {
				t.Errorf("violation = %+v, want file %q line %d match simple-intelligent-ui", got, tc.rel, tc.wantLine)
			}
			if !strings.Contains(got.Advice, "declare it in a plugin instead") {
				t.Errorf("advice %q does not say what to do", got.Advice)
			}
		})
	}
}

func TestPluginGenerality_GivenLookAlikesAndExcludedSources_ThenNoViolationIsReported(t *testing.T) {
	t.Parallel()

	root := writePluginGeneralityTree(t, map[string]string{
		"frontend/src/ui.ts": strings.Join([]string{
			`export const shape = "card";`,
			`export type Surface = "card" | "muted";`,
			`export const label = touch ? (pill ? "pill" : "card") : undefined;`,
			`export const discarded = "discard";`,
			`export const cardinality = "cardinality";`,
		}, "\n") + "\n",
		"frontend/src/view.tsx": "export const view = <Card title=\"x\" />;\n",
		"internal/sample/sample_test.go": "package sample\n" +
			"var s = \"<card> simple-intelligent-ui mermaid agentre-visualize\"\n",
		"frontend/src/sample.test.ts":                         "const s = '<card mermaid simple-intelligent-ui';\n",
		"frontend/src/__tests__/s.ts":                         "const s = '<card mermaid simple-intelligent-ui';\n",
		"e2e/tests/sample.ts":                                 "const s = '<card mermaid simple-intelligent-ui';\n",
		"docs/sample.go":                                      "package docs\nvar s = \"<card mermaid simple-intelligent-ui\"\n",
		"pkg/pluginspec/bundled/data/index.json":              "{\"key\": \"cards\", \"path\": \"ui/mermaid.min.js\"}\n",
		"pkg/pluginspec/bundled/data/ui/app.ts":               "export const lib = \"simple-intelligent-ui\"; export const s = \"<card mermaid\";\n",
		"pkg/pluginspec/bundled/data/locales/en/x.json":       "{\"x\": \"mermaid\"}\n",
		"pkg/wire/agentrewire/wire.pb.go":                     "// Code generated by protoc-gen-go. DO NOT EDIT.\npackage wire\nvar s = \"<card mermaid simple-intelligent-ui\"\n",
		"internal/repository/x/mock_x/mock_x.go":              "// Code generated by MockGen. DO NOT EDIT.\npackage mock_x\nvar s = \"<card mermaid simple-intelligent-ui\"\n",
		"frontend/packages/agentre-ui/src/event-kinds.gen.ts": "// generated\nexport const x = 'mermaid <card simple-intelligent-ui';\n",
		"frontend/wailsjs/go/main/App.d.ts":                   "export const s = 'mermaid <card simple-intelligent-ui';\n",
		"node_modules/mermaid/index.ts":                       "export const s = \"<card simple-intelligent-ui\";\n",
	})

	violations, err := scanPluginGenerality(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %v, want none", violations)
	}
}

func TestPluginGenerality_GivenThisRepository_ThenProductionCodeAndDependencyListsAreClean(t *testing.T) {
	violations, err := scanPluginGenerality(repositoryRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range violations {
		t.Errorf("%s", violation.String())
	}
}

type pluginGeneralityViolation struct {
	File   string
	Line   int
	Match  string
	Advice string
}

func (v pluginGeneralityViolation) String() string {
	return fmt.Sprintf("%s:%d: %s — %s", v.File, v.Line, v.Match, v.Advice)
}

const (
	pluginGeneralitySourceAdvice     = "Remove it from production code and declare it in a plugin instead."
	pluginGeneralityDependencyAdvice = "Remove it from the dependency list and declare it in a plugin instead."
)

var (
	pluginContentLibraryRe = regexp.MustCompile(`(?i)simple-intelligent-ui`)
	pluginCodeLanguageRe   = regexp.MustCompile(`(?i)\bmermaid\b`)
	pluginTagLiteralRe     = regexp.MustCompile(`<card`)
	pluginSkillPackageRe   = regexp.MustCompile(`(?i)agentre-visualize`)
	pluginQuotedNameRe     = regexp.MustCompile("[\"'`](card|cards)[\"'`]")
	pluginNamingFieldRe    = regexp.MustCompile(`(?i)(?:^|[^\w])(?:pluginKey|plugin_key|language|placement|claim|name|key|id|tag|lang|fence|plugin)["']?\s*(?:[:=]|[=!]==?)\s*$`)
	// 分支的条件写在上一行的 switch 里，这一行看不出比的是什么，所以 case 一律算。
	pluginCaseRe       = regexp.MustCompile(`^\s*case\b`)
	pluginLookupRe     = regexp.MustCompile(`(?i)\.?(?:get|has|lookup|find)\s*\(\s*["'](?:tag|fence)["']\s*,\s*$`)
	pluginObjectKeyRe  = regexp.MustCompile(`^\s*:`)
	pluginKeyContextRe = regexp.MustCompile(`(?i)\b(?:tags?|langs?|languages?|fences?|plugins?|claims?)\b`)
)

func scanPluginGenerality(root string) ([]pluginGeneralityViolation, error) {
	var violations []pluginGeneralityViolation
	err := walkRepositoryFilesMatching(root, isPluginGeneralityProductionSource, func(rel string, content []byte) error {
		if isPluginGeneralityGenerated(rel, content) {
			return nil
		}
		violations = append(violations, scanPluginGeneralitySource(rel, content)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = walkRepositoryFilesMatching(root, isPluginGeneralityDependencyList, func(rel string, content []byte) error {
		violations = append(violations, scanPluginGeneralityDependencyList(rel, content)...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return violations, nil
}

func isPluginGeneralityProductionSource(rel string) bool {
	if strings.HasPrefix(rel, "e2e/") || strings.HasPrefix(rel, "pkg/pluginspec/bundled/data/") {
		return false
	}
	if hasGuardPathSegment(rel, "docs") || hasGuardPathSegment(rel, "__tests__") {
		return false
	}
	base := path.Base(rel)
	if strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, ".test.ts") || strings.HasSuffix(base, ".test.mjs") || strings.HasSuffix(base, ".test.tsx") {
		return false
	}
	switch path.Ext(base) {
	case ".go", ".ts", ".tsx", ".js", ".mjs", ".cjs", ".html", ".css", ".proto", ".sh", ".bash", ".zsh":
		return true
	case ".md":
		// 随程序内嵌、交给 agent 读的技能，不是文档。
		return hasGuardPathSegment(rel, "skills")
	case ".json":
		return strings.Contains(rel, "/locales/") || strings.HasPrefix(rel, "locales/")
	}
	switch base {
	case "Makefile", "makefile", "GNUmakefile":
		return true
	}
	return false
}

func isPluginGeneralityGenerated(rel string, content []byte) bool {
	if hasGuardPathSegment(rel, "wailsjs") {
		return true
	}
	base := path.Base(rel)
	for _, suffix := range []string{".gen.ts", ".gen.tsx", ".gen.go", ".pb.go", "_pb.ts"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	head := string(content)
	if len(head) > 4096 {
		head = head[:4096]
	}
	return (strings.Contains(head, "Code generated") && strings.Contains(head, "DO NOT EDIT")) ||
		strings.Contains(head, "@generated")
}

func isPluginGeneralityDependencyList(rel string) bool {
	if strings.HasPrefix(rel, "pkg/pluginspec/bundled/data/") {
		return false
	}
	switch path.Base(rel) {
	case "package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "go.mod":
		return true
	}
	return false
}

func hasGuardPathSegment(rel, segment string) bool {
	for _, part := range strings.Split(rel, "/") {
		if part == segment {
			return true
		}
	}
	return false
}

func scanPluginGeneralitySource(rel string, content []byte) []pluginGeneralityViolation {
	var violations []pluginGeneralityViolation
	for i, line := range strings.Split(string(content), "\n") {
		lineNo := i + 1
		record := func(match string) {
			violations = append(violations, pluginGeneralityViolation{
				File: rel, Line: lineNo, Match: match, Advice: pluginGeneralitySourceAdvice,
			})
		}
		for _, loc := range pluginContentLibraryRe.FindAllStringIndex(line, -1) {
			record(line[loc[0]:loc[1]])
		}
		for _, loc := range pluginCodeLanguageRe.FindAllStringIndex(line, -1) {
			record(line[loc[0]:loc[1]])
		}
		for _, loc := range pluginSkillPackageRe.FindAllStringIndex(line, -1) {
			record(line[loc[0]:loc[1]])
		}
		for _, loc := range pluginTagLiteralRe.FindAllStringIndex(line, -1) {
			if loc[1] < len(line) {
				switch line[loc[1]] {
				case ' ', '\t', '\r', '/', '>':
				default:
					continue
				}
			}
			record("<card")
		}
		for _, loc := range pluginQuotedNameRe.FindAllStringIndex(line, -1) {
			prefix := line[:loc[0]]
			suffix := line[loc[1]:]
			if pluginNamingFieldRe.MatchString(prefix) || pluginLookupRe.MatchString(prefix) || pluginCaseRe.MatchString(prefix) ||
				(pluginObjectKeyRe.MatchString(suffix) && pluginKeyContextRe.MatchString(prefix)) {
				record(line[loc[0]:loc[1]])
			}
		}
	}
	return violations
}

func scanPluginGeneralityDependencyList(rel string, content []byte) []pluginGeneralityViolation {
	var violations []pluginGeneralityViolation
	for i, line := range strings.Split(string(content), "\n") {
		for _, loc := range pluginContentLibraryRe.FindAllStringIndex(line, -1) {
			violations = append(violations, pluginGeneralityViolation{
				File: rel, Line: i + 1, Match: line[loc[0]:loc[1]], Advice: pluginGeneralityDependencyAdvice,
			})
		}
	}
	return violations
}
