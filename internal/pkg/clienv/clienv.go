// Package clienv builds a desktop-app-safe environment for local CLI tools.
package clienv

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// BuildEnv returns os.Environ merged with caller-provided variables, then
// augments PATH so GUI-launched app bundles can still run Homebrew/npm CLIs.
func BuildEnv(extra map[string]string, binary string) []string {
	return BuildEnvWithout(extra, nil, binary)
}

// BuildEnvWithout is BuildEnv with the unset keys first removed from the
// inherited os.Environ. Only the parent's copies go: an unset key that is also
// in extra is still written (callers clear an inherited credential, then
// supply their own).
func BuildEnvWithout(extra map[string]string, unset []string, binary string) []string {
	return buildEnv(withoutKeys(os.Environ(), unset, envFoldCase), extra, binary, envFoldCase)
}

// withoutKeys drops every "K=V" item of environ whose key is in keys (any
// spelling when foldCase, matching how the child resolves names on Windows).
func withoutKeys(environ, keys []string, foldCase bool) []string {
	if len(keys) == 0 {
		return environ
	}
	out := make([]string, 0, len(environ))
	for _, item := range environ {
		k, _, _ := strings.Cut(item, "=")
		if !matchesAnyKey(k, keys, foldCase) {
			out = append(out, item)
		}
	}
	return out
}

func matchesAnyKey(k string, keys []string, foldCase bool) bool {
	for _, key := range keys {
		if k == key || foldCase && strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// envFoldCase: Windows env names are case-insensitive (the system spells it
// "Path"), and exec keeps only the last of several spellings — after sorting,
// an inherited "Path" would land after, and silently replace, our "PATH".
var envFoldCase = runtime.GOOS == "windows"

// PathValue returns env's PATH as the child process would see it: on Windows
// any spelling counts (an exact "PATH" wins).
func PathValue(env map[string]string) (string, bool) {
	return pathValue(env, envFoldCase)
}

func pathValue(env map[string]string, foldCase bool) (string, bool) {
	if v, ok := env["PATH"]; ok {
		return v, true
	}
	if foldCase {
		for k, v := range env {
			if strings.EqualFold(k, "PATH") {
				return v, true
			}
		}
	}
	return "", false
}

func isPathKey(k string, foldCase bool) bool {
	return k == "PATH" || foldCase && strings.EqualFold(k, "PATH")
}

func buildEnv(environ []string, extra map[string]string, binary string, foldCase bool) []string {
	env := environMap(environ)
	path, ok := pathValue(extra, foldCase)
	if !ok {
		path, _ = pathValue(env, foldCase)
	}
	for k := range env {
		if isPathKey(k, foldCase) {
			delete(env, k)
		}
	}
	for k, v := range extra {
		if !isPathKey(k, foldCase) {
			env[k] = v
		}
	}
	env["PATH"] = SearchPathFrom(path, binary)
	if _, ok := env["HOME"]; !ok {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			env["HOME"] = home
		}
	}

	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// ResolveBinary resolves a CLI binary through Agentre's augmented search path.
// Explicit paths are returned unchanged and left for exec.Start to validate.
func ResolveBinary(binary string) (string, bool) {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return "", false
	}
	if strings.ContainsAny(binary, `/\`) {
		return binary, true
	}
	return ResolveBinaryInPath(binary, SearchPathFrom(os.Getenv("PATH"), binary))
}

// ResolveBinaryForEnv resolves binary using the PATH contained in env.
func ResolveBinaryForEnv(binary string, env []string) (string, bool) {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return "", false
	}
	if strings.ContainsAny(binary, `/\`) {
		return binary, true
	}
	path, _ := Lookup(env, "PATH")
	return ResolveBinaryInPath(binary, path)
}

// Lookup returns the last value for key in an exec-style env list.
func Lookup(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(env[i], "=")
		if ok && k == key {
			return v, true
		}
	}
	return "", false
}

// ResolveBinaryInPath walks searchPath and returns the first executable file
// whose own path is not inside a macOS .app bundle (GUI apps such as cmux put
// their bundled shim dir on PATH). Symlink targets are deliberately not checked:
// Claude Code's native install links ~/.local/bin/claude to the real CLI inside
// a claude.app.
func ResolveBinaryInPath(binary, searchPath string) (string, bool) {
	binary = strings.TrimSpace(binary)
	if binary == "" {
		return "", false
	}
	if strings.ContainsAny(binary, `/\`) {
		return binary, true
	}
	names := []string{binary}
	if runtime.GOOS == "windows" {
		names = windowsExecutableNames(binary, os.Getenv("PATHEXT"))
	}
	return resolveInPath(names, searchPath)
}

// resolveInPath tries every name in one directory before moving to the next.
func resolveInPath(names []string, searchPath string) (string, bool) {
	for _, dir := range filepath.SplitList(searchPath) {
		if dir == "" {
			dir = "."
		}
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			if IsExecutableFile(candidate) && !ContainsAppBundle(candidate) && !isStoreStub(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

// windowsExecutableNames lists the file names a bare command can have on
// Windows, where the extension is what makes a file executable. The bare name
// itself is not one of them: npm puts an extensionless shell script for Git
// Bash next to the .cmd that can actually be started.
func windowsExecutableNames(binary, pathext string) []string {
	if strings.TrimSpace(pathext) == "" {
		pathext = ".com;.exe;.bat;.cmd"
	}
	var names []string
	for ext := range strings.SplitSeq(pathext, ";") {
		ext = strings.TrimSpace(ext)
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if strings.EqualFold(filepath.Ext(binary), ext) {
			return []string{binary}
		}
		names = append(names, binary+strings.ToLower(ext))
	}
	return names
}

// SearchPathFrom returns basePath plus CLI locations that GUI-launched macOS
// apps usually miss: Homebrew, npm/node managers, local user bins, and the
// directory containing an explicit binary path.
func SearchPathFrom(basePath, binary string) string {
	seen := map[string]struct{}{}
	entries := make([]string, 0, 32)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		if _, ok := seen[dir]; ok {
			return
		}
		seen[dir] = struct{}{}
		entries = append(entries, dir)
	}
	addPath := func(p string) {
		for _, dir := range filepath.SplitList(p) {
			if dir == "" {
				dir = "."
			}
			add(dir)
		}
	}

	add(binaryDir(binary))
	addPath(basePath)
	addPath(loginShell.get())
	for _, dir := range commonPathDirs() {
		add(dir)
	}
	for _, dir := range userToolDirs() {
		add(dir)
	}
	return strings.Join(entries, string(filepath.ListSeparator))
}

// IsExecutableFile matches the standard Unix lookup contract: regular file
// with any execute bit. Windows has no mode-bit equivalent here.
func IsExecutableFile(p string) bool {
	//nolint:gosec // Intentional PATH probing; candidates are only stat'ed.
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

// ContainsAppBundle reports whether p contains a "<name>.app/Contents/" segment.
func ContainsAppBundle(p string) bool {
	marker := ".app" + string(filepath.Separator) + "Contents" + string(filepath.Separator)
	return strings.Contains(p, marker)
}

func environMap(items []string) map[string]string {
	out := make(map[string]string, len(items))
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		out[k] = v
	}
	return out
}

func binaryDir(binary string) string {
	binary = strings.TrimSpace(binary)
	if binary == "" || !strings.ContainsAny(binary, `/\`) {
		return ""
	}
	dir := filepath.Dir(binary)
	if dir == "." {
		return ""
	}
	return dir
}

func commonPathDirs() []string {
	return []string{
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/usr/local/sbin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	}
}

func userToolDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return nil
	}

	out := []string{
		filepath.Join(home, ".volta", "bin"),
		filepath.Join(home, ".asdf", "shims"),
		filepath.Join(home, ".local", "share", "mise", "shims"),
		filepath.Join(home, ".mise", "shims"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".npm-global", "bin"),
		filepath.Join(home, "Library", "pnpm"),
		filepath.Join(home, ".local", "share", "pnpm"),
	}
	for _, pattern := range []string{
		filepath.Join(home, ".nvm", "versions", "node", "*", "bin"),
		filepath.Join(home, ".fnm", "node-versions", "*", "installation", "bin"),
		filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin"),
	} {
		matches, _ := filepath.Glob(pattern)
		slices.SortFunc(matches, func(a, b string) int {
			return slices.Compare(nodeVersion(b), nodeVersion(a)) // newest first
		})
		out = append(out, matches...)
	}
	return out
}

var nodeVersionPattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)`)

// nodeVersion reads the version from the path element a node version manager
// names after it; nil (sorts as oldest) when there is none.
func nodeVersion(dir string) []int {
	for element := range strings.SplitSeq(filepath.ToSlash(dir), "/") {
		m := nodeVersionPattern.FindStringSubmatch(element)
		if m == nil {
			continue
		}
		version := make([]int, 0, 3)
		for _, part := range m[1:] {
			n, _ := strconv.Atoi(part)
			version = append(version, n)
		}
		return version
	}
	return nil
}
