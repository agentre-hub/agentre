package devicefacts_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/logger"
	. "github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/devicefacts"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/engineruntime"
)

// fakeFS 回答「这个文件在不在」与文件正文。Claude Code 的凭据只看在不在;Codex 的
// auth.json 只读「哪些键有值」(见 TestLoginProbe_CodexMethod),从不留下值。
type fakeFS struct {
	files   map[string]string
	statErr error
	read    []string
}

func (f *fakeFS) exists(path string) (bool, error) {
	if f.statErr != nil {
		return false, f.statErr
	}
	_, ok := f.files[path]
	return ok, nil
}

func (f *fakeFS) readFile(path string) ([]byte, error) {
	f.read = append(f.read, path)
	body, ok := f.files[path]
	if !ok {
		return nil, errors.New("not found")
	}
	return []byte(body), nil
}

func loginProbe(fs *fakeFS, env map[string]string, keychain func(string) (bool, error)) devicefacts.LoginProbe {
	return devicefacts.LoginProbe{
		Home:     "/home/u",
		Getenv:   func(k string) string { return env[k] },
		Exists:   fs.exists,
		ReadFile: fs.readFile,
		Keychain: keychain,
	}
}

func TestLoginProbe_ClaudeCode(t *testing.T) {
	Convey("Claude Code 原生登录态", t, func() {
		Convey("Given ~/.claude/.credentials.json 在, Then 已登录", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.claude/.credentials.json": "{}"}}
			So(loginProbe(fs, nil, nil).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginLoggedIn)
			So(fs.read, ShouldBeEmpty) // 只看在不在,不读正文
		})
		Convey("Given CLAUDE_CONFIG_DIR 指向别处, Then 看那个目录", func() {
			fs := &fakeFS{files: map[string]string{"/cfg/.credentials.json": "{}"}}
			So(loginProbe(fs, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg"}, nil).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginLoggedIn)
		})
		Convey("Given 没有凭据文件且平台没有钥匙串, Then 未登录", func() {
			So(loginProbe(&fakeFS{}, nil, nil).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginLoggedOut)
		})
		Convey("Given 没有凭据文件但钥匙串里有 CLI 的条目, Then 已登录,问的是 CLI 自己的服务名", func() {
			var asked string
			kc := func(service string) (bool, error) { asked = service; return true, nil }
			So(loginProbe(&fakeFS{}, nil, kc).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginLoggedIn)
			So(asked, ShouldEqual, "Claude Code-credentials")
		})
		Convey("Given 钥匙串里没有条目, Then 未登录", func() {
			kc := func(string) (bool, error) { return false, nil }
			So(loginProbe(&fakeFS{}, nil, kc).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginLoggedOut)
		})
		Convey("Given 钥匙串问不了(锁着 / 无会话), Then 未知", func() {
			kc := func(string) (bool, error) { return false, errors.New("interaction not allowed") }
			So(loginProbe(&fakeFS{}, nil, kc).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginUnknown)
		})
		Convey("Given 已登录(凭据文件或钥匙串), Then 方式是 Claude 账号,且没有多读任何文件", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.claude/.credentials.json": "{}"}}
			So(loginProbe(fs, nil, nil).ClaudeCode(), ShouldResemble, devicefacts.NativeLogin{
				State: syncwire.NativeLoginLoggedIn, Method: syncwire.NativeLoginMethodClaudeAccount,
			})
			So(fs.read, ShouldBeEmpty)
			kc := func(string) (bool, error) { return true, nil }
			So(loginProbe(&fakeFS{}, nil, kc).ClaudeCode().Method, ShouldEqual, syncwire.NativeLoginMethodClaudeAccount)
		})
		Convey("Given 未登录或未知, Then 没有方式", func() {
			So(loginProbe(&fakeFS{}, nil, nil).ClaudeCode().Method, ShouldBeEmpty)
			So(loginProbe(&fakeFS{statErr: errors.New("io")}, nil, nil).ClaudeCode().Method, ShouldBeEmpty)
		})
		Convey("Given 文件系统查不了, Then 未知", func() {
			So(loginProbe(&fakeFS{statErr: errors.New("permission denied")}, nil, nil).ClaudeCode().State, ShouldEqual, syncwire.NativeLoginUnknown)
		})
		Convey("Given 找不到主目录, Then 未知", func() {
			p := loginProbe(&fakeFS{}, nil, nil)
			p.Home = ""
			So(p.ClaudeCode().State, ShouldEqual, syncwire.NativeLoginUnknown)
		})
	})
}

// 用密钥而不是 Claude 账号登录的:CLI 没有凭据文件,密钥(或取密钥的脚本)写在设置或环境变量里。
func TestLoginProbe_ClaudeCodeWithAKey(t *testing.T) {
	withKey := devicefacts.NativeLogin{State: syncwire.NativeLoginLoggedIn, Method: syncwire.NativeLoginMethodAPIKey}
	settings := func(body string) *fakeFS {
		return &fakeFS{files: map[string]string{"/home/u/.claude/settings.json": body}}
	}
	for name, body := range map[string]string{
		"取密钥的脚本":   `{"apiKeyHelper":"/opt/key.sh"}`,
		"设置里的密钥":   `{"env":{"ANTHROPIC_API_KEY":"sk-1"}}`,
		"设置里的中转令牌": `{"env":{"ANTHROPIC_AUTH_TOKEN":"t"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			asked := false
			kc := func(string) (bool, error) { asked = true; return false, nil }
			assert.Equal(t, withKey, loginProbe(settings(body), nil, kc).ClaudeCode())
			assert.False(t, asked, "已经有答案,不再去问钥匙串")
		})
	}
	t.Run("环境变量里的令牌", func(t *testing.T) {
		assert.Equal(t, withKey, loginProbe(&fakeFS{}, map[string]string{"ANTHROPIC_API_KEY": "sk"}, nil).ClaudeCode())
		assert.Equal(t, devicefacts.NativeLogin{State: syncwire.NativeLoginLoggedIn, Method: syncwire.NativeLoginMethodClaudeAccount},
			loginProbe(&fakeFS{}, map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "t"}, nil).ClaudeCode(), "`claude setup-token` 给的是账号的令牌")
	})
	t.Run("设置里没有、留空或读不懂:照旧看钥匙串", func(t *testing.T) {
		for _, body := range []string{`{"model":"opus"}`, `{"apiKeyHelper":"","env":{"ANTHROPIC_API_KEY":""}}`, `{oops`} {
			assert.Equal(t, syncwire.NativeLoginLoggedOut, loginProbe(settings(body), nil, nil).ClaudeCode().State, body)
		}
	})
}

func TestLoginProbe_Codex(t *testing.T) {
	Convey("Codex 原生登录态", t, func() {
		Convey("Given ~/.codex/auth.json 在, Then 已登录(它的正文只用来分登录方式,只看键在不在、从不取值)", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.codex/auth.json": "{}"}}
			So(loginProbe(fs, nil, nil).Codex().State, ShouldEqual, syncwire.NativeLoginLoggedIn)
		})
		Convey("Given CODEX_HOME 指向别处, Then 看那个目录", func() {
			fs := &fakeFS{files: map[string]string{"/ch/auth.json": "{}"}}
			So(loginProbe(fs, map[string]string{"CODEX_HOME": "/ch"}, nil).Codex().State, ShouldEqual, syncwire.NativeLoginLoggedIn)
		})
		Convey("Given 没有 auth.json 也没把凭据放进系统钥匙串, Then 未登录", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.codex/config.toml": "model = \"gpt-5\"\n"}}
			So(loginProbe(fs, nil, nil).Codex().State, ShouldEqual, syncwire.NativeLoginLoggedOut)
		})
		Convey("Given config.toml 把凭据放进系统钥匙串, Then 没有 auth.json 也只能说未知", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.codex/config.toml": "cli_auth_credentials_store = \"keyring\"\n"}}
			So(loginProbe(fs, nil, nil).Codex().State, ShouldEqual, syncwire.NativeLoginUnknown)
		})
		Convey("Given config.toml 明说存文件, Then 没有 auth.json 就是未登录", func() {
			fs := &fakeFS{files: map[string]string{"/home/u/.codex/config.toml": "cli_auth_credentials_store = \"file\"\n"}}
			So(loginProbe(fs, nil, nil).Codex().State, ShouldEqual, syncwire.NativeLoginLoggedOut)
		})
		Convey("Given 文件系统查不了, Then 未知", func() {
			So(loginProbe(&fakeFS{statErr: errors.New("io")}, nil, nil).Codex().State, ShouldEqual, syncwire.NativeLoginUnknown)
		})
	})
}

func TestLoginProbe_CodexMethod(t *testing.T) {
	Convey("Codex 的登录方式:只看 auth.json 里哪些键有值,从不取值", t, func() {
		const auth = "/home/u/.codex/auth.json"
		method := func(body string) devicefacts.NativeLogin {
			return loginProbe(&fakeFS{files: map[string]string{auth: body}}, nil, nil).Codex()
		}
		Convey("Given 有 ChatGPT 登录的 tokens, Then 方式是 ChatGPT(同时存着 key 也一样,CLI 优先用 tokens)", func() {
			So(method(`{"OPENAI_API_KEY":null,"tokens":{"id_token":"x","access_token":"y"},"last_refresh":"2026-01-01T00:00:00Z"}`), ShouldResemble,
				devicefacts.NativeLogin{State: syncwire.NativeLoginLoggedIn, Method: syncwire.NativeLoginMethodChatGPT})
			So(method(`{"OPENAI_API_KEY":"sk-x","tokens":{"access_token":"y"}}`).Method, ShouldEqual, syncwire.NativeLoginMethodChatGPT)
		})
		Convey("Given 只有 OPENAI_API_KEY, Then 方式是 API key", func() {
			So(method(`{"OPENAI_API_KEY":"sk-x","tokens":null}`).Method, ShouldEqual, syncwire.NativeLoginMethodAPIKey)
		})
		Convey("Given 两样都没有值(空串或 null), Then 仍是已登录,只是分不清方式", func() {
			got := method(`{"OPENAI_API_KEY":"","tokens":null}`)
			So(got.State, ShouldEqual, syncwire.NativeLoginLoggedIn)
			So(got.Method, ShouldBeEmpty)
		})
		Convey("Given auth.json 读不出或不是 JSON, Then 仍是已登录,方式为空", func() {
			So(method(`{not json`), ShouldResemble, devicefacts.NativeLogin{State: syncwire.NativeLoginLoggedIn})
			fs := &fakeFS{files: map[string]string{auth: "{}"}}
			p := loginProbe(fs, nil, nil)
			p.ReadFile = func(string) ([]byte, error) { return nil, errors.New("permission denied") }
			So(p.Codex(), ShouldResemble, devicefacts.NativeLogin{State: syncwire.NativeLoginLoggedIn})
		})
		Convey("Given 没登录, Then 不去读 auth.json,也没有方式", func() {
			fs := &fakeFS{files: map[string]string{}}
			got := loginProbe(fs, nil, nil).Codex()
			So(got.Method, ShouldBeEmpty)
			So(fs.read, ShouldNotContain, auth)
		})
	})
}

// Given auth.json 与钥匙串里装着真的 token 与 key,When 采集整份情况并编成上报 JSON,
// Then 上报与日志里都找不到任何一个值 —— 只有「用哪种账号登录」这个词离开设备。
func TestLoginProbe_GivenRealSecrets_ThenNoValueReachesTheReportOrTheLogs(t *testing.T) {
	const (
		apiKey      = "sk-proj-LEAKCANARY0123456789"        //nolint:gosec // G101: leak-canary fixture the test searches for, not a credential.
		accessToken = "eyJhbGciOiJSUzI1NiJ9.LEAKCANARY.sig" //nolint:gosec // G101: leak-canary fixture the test searches for, not a credential.
	)
	core, logs := observer.New(zapcore.DebugLevel)
	old := logger.Default()
	logger.SetLogger(zap.New(core))
	t.Cleanup(func() { logger.SetLogger(old) })

	fs := &fakeFS{files: map[string]string{
		"/home/u/.codex/auth.json":          `{"OPENAI_API_KEY":"` + apiKey + `","tokens":{"access_token":"` + accessToken + `","refresh_token":"` + accessToken + `"}}`,
		"/home/u/.claude/.credentials.json": `{"claudeAiOauth":{"accessToken":"` + accessToken + `"}}`,
	}}
	login := loginProbe(fs, nil, nil)
	probe := devicefacts.RuntimeProbe{
		Resolve: func(runtime string) (string, bool) { return "/bin/" + runtime, true },
		Version: func(context.Context, string) (string, error) { return "1.0.0", nil },
		Login:   devicefacts.LoginFor(login),
	}
	report, err := devicefacts.Collect(context.Background(), devicefacts.Sources{
		Runtimes: probe.Probe,
		Engines:  func(context.Context) ([]devicefacts.Engine, error) { return nil, nil },
	})
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, secret := range []string{apiKey, accessToken, "LEAKCANARY"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("report carries a secret value: %s", raw)
		}
		for _, e := range logs.All() {
			if strings.Contains(e.Message, secret) || strings.Contains(fmt.Sprint(e.ContextMap()), secret) {
				t.Fatalf("log entry carries a secret value: %+v", e)
			}
		}
	}
	if !strings.Contains(string(raw), `"native_login_method":"chatgpt"`) || !strings.Contains(string(raw), `"native_login_method":"claudeAccount"`) {
		t.Fatalf("expected both login methods in the report, got %s", raw)
	}
}

// 清单标了 NativeLogin 的运行时必须真有登录探测，反之不该有：漏写分支会一直报空登录态。
func TestLoginFor_CoversExactlyTheNativeLoginRuntimes(t *testing.T) {
	login := devicefacts.LoginFor(devicefacts.LoginProbe{})
	for _, r := range engineruntime.All() {
		if got := login(r.ID).State != ""; got != r.CLI.NativeLogin {
			t.Errorf("%s: has login probe = %v, catalog says %v", r.ID, got, r.CLI.NativeLogin)
		}
	}
}
