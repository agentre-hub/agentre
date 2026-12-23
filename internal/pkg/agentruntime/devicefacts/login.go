package devicefacts

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/agentre-hub/agentre/internal/pkg/ccoauth"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// LoginProbe 判 Claude Code 与 Codex 的原生登录态:登录态只看 CLI 自己的凭据**在不在**,
// 不取钥匙串条目的值。读正文的只有 Codex 的 auth.json(分登录方式)与 Claude Code 的
// settings.json(密钥登录的没有凭据文件):解码器只记那几个键有没有值,值从不留在任何变量里、
// 不记日志、不上报(codexAuthPresence、claudeKeyPresence)。判断不了时答「未知」—— 派发把未知当可用,一个猜错的
// 「未登录」会把会话从一台本来跑得了的设备上挪走。
type LoginProbe struct {
	// Home 是当前用户的主目录;空 = 判断不了。
	Home   string
	Getenv func(string) string
	// Exists 判一个文件在不在;只有这一处会碰凭据文件,它也只 stat。
	Exists func(path string) (bool, error)
	// ReadFile 读 Codex 的 config.toml(看凭据存在哪),以及 auth.json 与 Claude Code 的
	// settings.json(只经 codexAuthPresence / claudeKeyPresence 看键在不在)。
	ReadFile func(path string) ([]byte, error)
	// Keychain 问系统钥匙串里有没有这个服务名的条目(不取值)。nil = 这个平台上
	// CLI 不用钥匙串存凭据。
	Keychain func(service string) (bool, error)
}

// NativeLogin 是一种运行时的原生登录态与方式。
type NativeLogin struct {
	// State 是 syncwire.NativeLogin* 之一。
	State string
	// Method 是 syncwire.NativeLoginMethod* 之一;只在已登录且分得清时有值。
	Method string
}

func loggedIn(method string) NativeLogin {
	return NativeLogin{State: syncwire.NativeLoginLoggedIn, Method: method}
}

var (
	loginUnknown   = NativeLogin{State: syncwire.NativeLoginUnknown}
	loginLoggedOut = NativeLogin{State: syncwire.NativeLoginLoggedOut}
)

// LoginFor 把 LoginProbe 接成 RuntimeProbe.Login:只有 Claude Code 与 Codex 有原生登录。
func LoginFor(p LoginProbe) func(runtime string) NativeLogin {
	return func(runtime string) NativeLogin {
		switch runtime {
		case engineruntime.ClaudeCode:
			return p.ClaudeCode()
		case engineruntime.Codex:
			return p.Codex()
		}
		return NativeLogin{}
	}
}

// DefaultLoginProbe 是这台机器上的真实探测。
func DefaultLoginProbe() LoginProbe {
	home, _ := os.UserHomeDir()
	p := LoginProbe{
		Home:     home,
		Getenv:   os.Getenv,
		Exists:   fileExists,
		ReadFile: os.ReadFile,
	}
	if runtime.GOOS == "darwin" {
		p.Keychain = macKeychainHas
	}
	return p
}

// ClaudeCode 判 Claude Code:配置目录($CLAUDE_CONFIG_DIR,缺省 ~/.claude)下的
// .credentials.json 在 → 已登录;否则看有没有用密钥或令牌登录;再否则(macOS)看 CLI 自己的
// 钥匙串服务名。凭据文件与钥匙串里存的都是 Claude 账号(claude.ai)的 OAuth 凭据。
func (p LoginProbe) ClaudeCode() NativeLogin {
	envDir := p.getenv("CLAUDE_CONFIG_DIR")
	dir := envDir
	if dir == "" {
		if p.Home == "" {
			return loginUnknown
		}
		dir = filepath.Join(p.Home, ".claude")
	}
	present, err := p.Exists(filepath.Join(dir, ".credentials.json"))
	if err != nil {
		return loginUnknown
	}
	if present {
		return loggedIn(syncwire.NativeLoginMethodClaudeAccount)
	}
	if method := p.claudeKeyMethod(filepath.Join(dir, "settings.json")); method != "" {
		return loggedIn(method)
	}
	if p.Keychain == nil {
		return loginLoggedOut
	}
	found, err := p.Keychain(ccoauth.KeychainServiceName(envDir))
	switch {
	case err != nil:
		return loginUnknown
	case found:
		return loggedIn(syncwire.NativeLoginMethodClaudeAccount)
	default:
		return loginLoggedOut
	}
}

// claudeKeyMethod 看 Claude Code 是不是用密钥登录:设置里取密钥的脚本,或设置与环境变量里的
// 密钥 / 令牌。都没有、或设置读不懂时交回空。
func (p LoginProbe) claudeKeyMethod(settingsPath string) string {
	var settings claudeKeyPresence
	if p.ReadFile != nil {
		if body, err := p.ReadFile(settingsPath); err == nil {
			if json.Unmarshal(body, &settings) != nil {
				settings = claudeKeyPresence{}
			}
			clear(body)
		}
	}
	has := func(key string) bool { return bool(settings.Env[key]) || p.getenv(key) != "" }
	switch {
	case bool(settings.Helper), has("ANTHROPIC_API_KEY"), has("ANTHROPIC_AUTH_TOKEN"):
		return syncwire.NativeLoginMethodAPIKey
	case has("CLAUDE_CODE_OAUTH_TOKEN"):
		return syncwire.NativeLoginMethodClaudeAccount
	}
	return ""
}

// claudeKeyPresence 是 settings.json 的「哪些键有值」视图,同 codexAuthPresence 装不下值。
type claudeKeyPresence struct {
	Helper hasValue            `json:"apiKeyHelper"`
	Env    map[string]hasValue `json:"env"`
}

// codexKeyringStore 认出 config.toml 把凭据放到了系统钥匙串(keyring / auto)——
// 那时没有 auth.json 也说明不了没登录。
var codexCredentialStore = regexp.MustCompile(`(?m)^\s*cli_auth_credentials_store\s*=\s*"([^"]*)"`)

// Codex 判 Codex:主目录($CODEX_HOME,缺省 ~/.codex)下的 auth.json 在 → 已登录(方式
// 见 codexMethod);不在且 config.toml 没把凭据放进钥匙串 → 未登录;放进了钥匙串 → 未知。
func (p LoginProbe) Codex() NativeLogin {
	dir := p.getenv("CODEX_HOME")
	if dir == "" {
		if p.Home == "" {
			return loginUnknown
		}
		dir = filepath.Join(p.Home, ".codex")
	}
	authPath := filepath.Join(dir, "auth.json")
	present, err := p.Exists(authPath)
	if err != nil {
		return loginUnknown
	}
	if present {
		return loggedIn(p.codexMethod(authPath))
	}
	if p.ReadFile != nil {
		if body, err := p.ReadFile(filepath.Join(dir, "config.toml")); err == nil {
			if m := codexCredentialStore.FindSubmatch(body); m != nil && string(m[1]) != "file" {
				return loginUnknown
			}
		}
	}
	return loginLoggedOut
}

// codexMethod 从 auth.json 分登录方式:有 ChatGPT 的 tokens → ChatGPT(CLI 两样都有时
// 用 tokens);只有 OPENAI_API_KEY → API key;读不出、不是 JSON 或两样都没值 → 空(只说
// 已登录)。出错细节一概不往外带。
func (p LoginProbe) codexMethod(authPath string) string {
	if p.ReadFile == nil {
		return ""
	}
	body, err := p.ReadFile(authPath)
	if err != nil {
		return ""
	}
	var auth codexAuthPresence
	err = json.Unmarshal(body, &auth)
	clear(body) // 正文用完即抹,不让 token 在这份缓冲里多活
	if err != nil {
		return ""
	}
	switch {
	case bool(auth.Tokens):
		return syncwire.NativeLoginMethodChatGPT
	case bool(auth.APIKey):
		return syncwire.NativeLoginMethodAPIKey
	}
	return ""
}

// codexAuthPresence 是 auth.json 的「哪些键有值」视图:每个字段只是一个布尔,解码时
// 就把值丢掉 —— 这个结构里不可能装下 token 或 key。
type codexAuthPresence struct {
	APIKey hasValue `json:"OPENAI_API_KEY"`
	Tokens hasValue `json:"tokens"`
}

// hasValue 解码时只记「这个键有非空值」:null 与空串都算没有。
type hasValue bool

func (h *hasValue) UnmarshalJSON(b []byte) error {
	v := string(b)
	*h = hasValue(v != "null" && v != `""`)
	return nil
}

func (p LoginProbe) getenv(key string) string {
	if p.Getenv == nil {
		return ""
	}
	return p.Getenv(key)
}

func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// securityItemNotFound 是 /usr/bin/security 找不到条目时的退出码。
const securityItemNotFound = 44

// macKeychainHas 问登录钥匙串里有没有这个服务名的通用密码条目。不带 -w / -g:
// security 只打印条目属性,不取密码,因此也不会弹出钥匙串授权框。
func macKeychainHas(service string) (bool, error) {
	//nolint:gosec // G204: 固定的系统工具与只读子命令;service 是 Claude Code 自己的钥匙串服务名(ccoauth.KeychainServiceName),不是外部输入
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", service)
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == securityItemNotFound {
		return false, nil
	}
	return false, err
}
