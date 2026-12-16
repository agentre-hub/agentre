package supervise

import (
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/clienv"
)

// allowedEnvExact 是跨平台放行给子进程的宿主环境变量白名单。
// 插件与应用属于第三方代码,绝不把宿主完整环境(AGENTRE_CTL_TOKEN、各类 API Key 等)
// 原样继承下去。
var allowedEnvExact = map[string]struct{}{
	"HOME":          {},
	"USER":          {},
	"LOGNAME":       {},
	"SHELL":         {},
	"LANG":          {},
	"TZ":            {},
	"TMPDIR":        {},
	"HTTP_PROXY":    {},
	"HTTPS_PROXY":   {},
	"NO_PROXY":      {},
	"ALL_PROXY":     {},
	"http_proxy":    {},
	"https_proxy":   {},
	"no_proxy":      {},
	"all_proxy":     {},
	"SSL_CERT_FILE": {},
	"SSL_CERT_DIR":  {},
}

// allowedWindowsEnvUpper 是 Windows 上额外放行的系统变量(按大写比对,适配不区分大小写)。
var allowedWindowsEnvUpper = map[string]struct{}{
	"SYSTEMROOT":   {},
	"WINDIR":       {},
	"COMSPEC":      {},
	"PATHEXT":      {},
	"APPDATA":      {},
	"LOCALAPPDATA": {},
	"USERPROFILE":  {},
	"HOMEDRIVE":    {},
	"HOMEPATH":     {},
	"TEMP":         {},
	"TMP":          {},
	"PROGRAMDATA":  {},
}

// buildChildEnv 只从宿主环境里挑白名单变量,通过 clienv 补齐 PATH,再把 specEnv 叠在最上层。
func buildChildEnv(hostEnviron, specEnv []string, binary string, isWindows bool) []string {
	env := make(map[string]string, len(specEnv)+16)
	var hostPath string
	var hasHostPath bool

	for _, item := range hostEnviron {
		k, v, ok := strings.Cut(item, "=")
		if !ok || k == "" {
			continue
		}
		if isPathEnvKey(k, isWindows) {
			if !hasHostPath || k == "PATH" {
				hostPath = v
				hasHostPath = true
			}
			continue
		}
		if isAllowedHostEnv(k, isWindows) {
			setEnvKey(env, k, v, isWindows)
		}
	}

	var specPath string
	var hasSpecPath bool
	for _, item := range specEnv {
		k, v, ok := strings.Cut(item, "=")
		if !ok || k == "" {
			continue
		}
		if isPathEnvKey(k, isWindows) {
			specPath = v
			hasSpecPath = true
			continue
		}
		setEnvKey(env, k, v, isWindows)
	}

	basePath := hostPath
	if hasSpecPath {
		basePath = specPath
	}
	env["PATH"] = clienv.SearchPathFrom(basePath, binary)

	if !hasEnvKey(env, "HOME", isWindows) {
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

func isAllowedHostEnv(key string, isWindows bool) bool {
	if _, ok := allowedEnvExact[key]; ok {
		return true
	}
	if strings.HasPrefix(key, "LC_") || strings.HasPrefix(key, "XDG_") {
		return true
	}
	if !isWindows {
		return false
	}
	upper := strings.ToUpper(key)
	if _, ok := allowedEnvExact[upper]; ok {
		return true
	}
	if _, ok := allowedWindowsEnvUpper[upper]; ok {
		return true
	}
	return strings.HasPrefix(upper, "LC_") ||
		strings.HasPrefix(upper, "XDG_") ||
		strings.HasPrefix(upper, "PROGRAMFILES")
}

func isPathEnvKey(key string, isWindows bool) bool {
	return key == "PATH" || (isWindows && strings.EqualFold(key, "PATH"))
}

func setEnvKey(env map[string]string, key, value string, isWindows bool) {
	if isWindows {
		for existing := range env {
			if strings.EqualFold(existing, key) {
				delete(env, existing)
			}
		}
	}
	env[key] = value
}

func hasEnvKey(env map[string]string, key string, isWindows bool) bool {
	if _, ok := env[key]; ok {
		return true
	}
	if isWindows {
		for existing := range env {
			if strings.EqualFold(existing, key) {
				return true
			}
		}
	}
	return false
}

var isWindowsOS = runtime.GOOS == "windows"
