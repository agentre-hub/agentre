// Package ctlclient is agrctl's lightweight HTTP client for its executors: a
// running Agentre desktop's loopback control API (ctl_svc, mounted on the
// httpgateway under /ctl/) or an Agentre session's injected endpoint
// (client.go), and the account server (account.go: Device Flow login, token
// refresh and revocation, /v1/ctl/*). It is shared by agrctl's control verbs
// and `agrctl acp`.
//
// It depends only on net/http, the on-disk handshake file and agrctlcred, so it
// stays importable from the slim agrctl binary (no services, no DB, no Wails).
package ctlclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/internal/pkg/ctlendpoint"
	"github.com/agentre-hub/agentre/internal/pkg/paths"
)

// Endpoint 已解析的控制端点:base URL + bearer token。
type Endpoint struct {
	Base  string
	Token string
	// TokenFromEnv 为 true 表示 token 来自环境变量 AGENTRE_CTL_TOKEN —— 那是 Agentre
	// 注入给会话的会话级 token;为 false 表示来自 flag 或本机握手文件。
	TokenFromEnv bool
	// baseFromHandshake 为 true 表示 Base 取自本机桌面握手文件（不是 flag 或会话注入的
	// AGENTRE_CTL_ENDPOINT）：只有这种端点拨不通时，agentred 主机上才回落到「没有会话」
	// 那句提示（dialFailure）。
	baseFromHandshake bool
	// codexSandbox 为 true 表示运行在断网的 Codex 沙箱里（环境里有
	// CODEX_SANDBOX_NETWORK_DISABLED，codex 给每个断网的沙箱都注入，含 Linux）：它挡住
	// 回环拨号，拨号失败时要说明这一点。不看 CODEX_SANDBOX=seatbelt：spec 决策 21 下
	// workspace-write 沙箱的网络是开的，macOS 上它照样在，那时拨不通与沙箱无关。在 Resolve
	// 里取一次，dialFailure 不再读环境。
	codexSandbox bool
	// forcedDesktop 为 true 表示这是显式 --desktop 选中的本机桌面（ResolveDesktop）：拨不通
	// 就是桌面端没在运行，报 ErrDesktopNotRunning。
	forcedDesktop bool
}

// ErrDesktopNotRunning 是显式 --desktop 时本机桌面不可用（没有握手文件，或握手文件陈旧拨不通）。
var ErrDesktopNotRunning = errors.New("the Agentre desktop is not running on this machine (--desktop)")

// ResolveDesktop 只按本机桌面的握手文件解析端点（显式 --desktop），不看会话注入的环境变量。
func ResolveDesktop() (Endpoint, error) {
	dir, err := paths.AppDataDir()
	if err != nil {
		return Endpoint{}, err
	}
	fe, err := ctlendpoint.Read(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Endpoint{}, ErrDesktopNotRunning
	case err != nil:
		return Endpoint{}, fmt.Errorf("read control endpoint: %w", err)
	case fe.URL == "" || fe.Token == "":
		return Endpoint{}, ErrDesktopNotRunning
	}
	return Endpoint{Base: strings.TrimRight(fe.URL, "/"), Token: fe.Token, baseFromHandshake: true, forcedDesktop: true}, nil
}

// codexSandboxHint 是 Codex 沙箱挡住本机网关时追加到拨号失败报错后的说明。
const codexSandboxHint = "the Codex sandbox blocks the local Agentre gateway"

// codexSandboxEngineProfileAdvice 是会话 token 由 Agentre 注入时（TokenFromEnv）跟在提示后的出口：
// 按 spec 决策 21，带会话凭证、引擎配置的沙箱为 workspace-write 时 Agentre 会为 Codex 打开沙箱网络。
// 没有会话 token 的 Codex 不是 Agentre 带凭证启动的，这条出口对它不成立。
const codexSandboxEngineProfileAdvice = ": set the sandbox of this Agentre engine profile to workspace-write"

// ctlHTTPClient 是本机/会话控制请求共用的 HTTP client，不设固定超时，
// 以允许应用首次授权弹窗（最长 10 分钟）、审批挂起与 --wait，取消一律经 context 控制。
var ctlHTTPClient = &http.Client{Timeout: 0}

// ServerError 是控制 API 回的非 2xx 响应;Message 是执行者给出的原始错误消息，
// Code 是可选的稳定机器可读错误码（如 not_bound / busy / not_granted / agent_not_allowed）。
type ServerError struct {
	Status  int
	Code    string
	Message string
}

func (e *ServerError) Error() string {
	return fmt.Sprintf("control error (%d): %s", e.Status, e.Message)
}

// errAgentredHostNoSession 是 agentred 主机上给的统一提示：唯一的解释就是「这台机器上没有
// Agentre 派发的会话」——不管是压根没有桌面握手文件，还是握手文件是桌面端早先跑过、后来
// 停掉后留下的陈旧记录（cago.go 只写不删），本机连不上一个能回应的桌面端控制端点，结论都
// 一样。Resolve 与实际拨号失败（roundTrip/OpenStream）共用同一句话，别各写一遍。
var errAgentredHostNoSession = errors.New(
	"this is an agentred host — only Agentre-dispatched sessions can use agrctl here (no session token found)")

// Resolve 按优先级解析控制端点：flag > 环境变量 > AppDataDir 握手文件。
func Resolve(flagURL, flagToken string, lookupEnv func(string) (string, bool)) (Endpoint, error) {
	ep := Endpoint{Base: strings.TrimRight(flagURL, "/"), Token: flagToken}
	_, ep.codexSandbox = lookupEnv("CODEX_SANDBOX_NETWORK_DISABLED")
	if ep.Base == "" {
		if v, ok := lookupEnv("AGENTRE_CTL_ENDPOINT"); ok {
			ep.Base = strings.TrimRight(v, "/")
		}
	}
	if ep.Token == "" {
		if v, ok := lookupEnv("AGENTRE_CTL_TOKEN"); ok && v != "" {
			ep.Token = v
			ep.TokenFromEnv = true
		}
	}
	if ep.Base == "" || ep.Token == "" {
		if dir, derr := paths.AppDataDir(); derr == nil {
			fe, rerr := ctlendpoint.Read(dir)
			switch {
			case rerr == nil:
				if ep.Base == "" {
					ep.Base = strings.TrimRight(fe.URL, "/")
					ep.baseFromHandshake = true
				}
				if ep.Token == "" {
					ep.Token = fe.Token
				}
			case errors.Is(rerr, os.ErrNotExist):
				if isAgentredHost() {
					return Endpoint{}, errAgentredHostNoSession
				}
				return Endpoint{}, errors.New("agentre desktop control endpoint not found — is the desktop app running?")
			default:
				return Endpoint{}, fmt.Errorf("read control endpoint: %w", rerr)
			}
		}
	}
	if ep.Base == "" || ep.Token == "" {
		return Endpoint{}, errors.New("control endpoint not configured — is the desktop app running?")
	}
	return ep, nil
}

// isAgentredHost 判断本机是不是一台 agentred 主机 —— 检查 agentred 落盘留下的
// state.json(internal/daemon/state.Load 在它第一次启动时就地写出,此后一直留着,不依赖
// 当前是否在跑)。只做一次 os.Stat,轻量、无副作用,不会反过来让 agentred 写握手文件。
func isAgentredHost() bool {
	dir, err := paths.AgentredDataDir()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "state.json"))
	return err == nil
}

// dialFailure 把一次失败的拨号（http.Client.Do 本身出错，不是非 2xx 响应）翻成给用户看的
// 错误。端点取自桌面握手文件、而本机是 agentred 主机时，拨不通只说明那是桌面端停掉后留下的
// 陈旧握手文件——回落到与压根没有握手文件时同一句提示。端点来自 flag 或会话注入的环境变量
// 时（agentred 上的 Agentre 派发会话）那句「没有会话 token」是假的，保留原始拨号错误。
// 只认真正的拨号失败（net.OpError 的 dial）：连上之后被取消、超时或断开说明那头的桌面
// 是活的，握手文件并不陈旧。在 Codex 沙箱里（codexSandbox）拨号失败时，再追加一行说明是
// 沙箱挡住了本机网关。
func (e Endpoint) dialFailure(err error) error {
	var opErr *net.OpError
	couldNotDial := errors.As(err, &opErr) && opErr.Op == "dial" &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
	failure := fmt.Errorf("connect to desktop: %w", err)
	if e.forcedDesktop && couldNotDial {
		return ErrDesktopNotRunning
	}
	if e.baseFromHandshake && couldNotDial && isAgentredHost() {
		failure = errAgentredHostNoSession
	}
	if e.codexSandbox && couldNotDial {
		hint := codexSandboxHint
		if e.TokenFromEnv {
			hint += codexSandboxEngineProfileAdvice
		}
		return fmt.Errorf("%w\n%s", failure, hint)
	}
	return failure
}

// Get 发一个 GET 并把 JSON 响应解码进 out(out 可为 nil)。
func (e Endpoint) Get(path string, out any) error {
	return e.do(context.Background(), http.MethodGet, path, nil, out)
}

// Post 发一个 JSON POST 并把 JSON 响应解码进 out(out 可为 nil)。
func (e Endpoint) Post(path string, body any, out any) error {
	return e.do(context.Background(), http.MethodPost, path, body, out)
}

// PostContext 同 Post,但请求随 ctx 结束而取消。
func (e Endpoint) PostContext(ctx context.Context, path string, body, out any) error {
	return e.do(ctx, http.MethodPost, path, body, out)
}

// PostRaw 发一个 POST,请求体是已编码好的 JSON(例如 protojson),返回原始响应体。
func (e Endpoint) PostRaw(ctx context.Context, path string, body []byte) ([]byte, error) {
	return e.roundTrip(ctx, http.MethodPost, path, body)
}

func (e Endpoint) do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = b
	}
	raw, err := e.roundTrip(ctx, method, path, payload)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// roundTrip 发请求并读完响应体;body 为 nil 时不带请求体。非 2xx 返回 *ServerError。
func (e Endpoint) roundTrip(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, e.Base+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := ctlHTTPClient.Do(req)
	if err != nil {
		return nil, e.dialFailure(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		errCode, errMsg := parseServerErr(raw)
		return nil, &ServerError{Status: resp.StatusCode, Code: errCode, Message: errMsg}
	}
	return raw, nil
}

// OpenStream 发起一个长连接 GET(通常是 SSE),返回响应体供调用方逐行读取。
// 连接随 ctx 结束而关闭。非 2xx 直接读干响应体并返回错误 —— 绝不把错误响应当流读。
func (e Endpoint) OpenStream(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.Base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+e.Token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := ctlHTTPClient.Do(req)
	if err != nil {
		return nil, e.dialFailure(err)
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		errCode, errMsg := parseServerErr(raw)
		return nil, &ServerError{Status: resp.StatusCode, Code: errCode, Message: errMsg}
	}
	return resp.Body, nil
}

// parseServerErr 从 {"error": "...", "code": "..."} 里取错误码与消息，取不到就回原始文本。
func parseServerErr(raw []byte) (string, string) {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(raw, &e) == nil && (e.Error != "" || e.Code != "") {
		return strings.TrimSpace(e.Code), strings.TrimSpace(e.Error)
	}
	return "", strings.TrimSpace(string(raw))
}
