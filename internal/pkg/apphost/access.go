package apphost

import (
	"crypto/rand"
	"encoding/base64"
	"net"
	"strconv"
	"time"

	"github.com/agentre-hub/agentre/internal/pkg/supervise"
)

const (
	// accessKeyEnvName 是把访问凭据交给应用进程的环境变量。
	accessKeyEnvName = "AGENTRE_APP_ACCESS_KEY"
	accessKeyBytes   = 32
	// accessKeyLogChunk 是日志里单独遮盖的凭据片段长度：应用把凭据折行或分几段打印时，
	// 整串匹配不上，留下的也只有几个字符。
	accessKeyLogChunk = 8
	portProbeTimeout  = 500 * time.Millisecond
)

// AccessKey 是应用一次启动的访问凭据。值藏在指针后面，打印、记日志或序列化包含它的结构
// 都带不出来；两个 AccessKey 相等即同一次启动。
type AccessKey struct{ value *string }

// NewAccessKey 包住一份凭据原文；每次调用得到的都不相等，即使原文相同。
func NewAccessKey(value string) AccessKey { return AccessKey{value: &value} }

// Reveal 交出凭据原文，只用来写进发给应用的请求头。零值返回空串。
func (k AccessKey) Reveal() string {
	if k.value == nil {
		return ""
	}
	return *k.value
}

// RunningApp 是此刻正在对外服务的那个应用进程。
type RunningApp struct {
	Port int
	Key  AccessKey
	// Sharing 答这个应用此刻能不能分享；缺席按不能算。它不是进程的一部分：值变了，两次取到的
	// RunningApp 仍然相等。
	Sharing Sharing
}

// Sharing 每次都按应用此刻的清单回答。实现必须可以用 == 比较。
type Sharing interface{ Shareable() bool }

// Shareable 见 Sharing。
func (a RunningApp) Shareable() bool { return a.Sharing != nil && a.Sharing.Shareable() }

// Running 返回应用此刻的进程；没有就绪、崩溃后等待重启、正在停止都返回 false。同一个应用
// 换了进程后两次返回值不相等。
//
// 端口属于这个进程的依据是：启动它之前端口上没有人监听，而它现在还活着。启动前端口就被
// 占着的那一次启动，直到换进程都返回 false。
func (m *Manager) Running(appID string) (RunningApp, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.apps[appID]
	if !ok || entry.state != StateRunning || entry.attempt == nil || entry.port <= 0 {
		return RunningApp{}, false
	}
	key := entry.attempt.accessKey.Load()
	if key == nil || !entry.attempt.proc.Alive() {
		return RunningApp{}, false
	}
	return RunningApp{Port: entry.port, Key: AccessKey{value: key}, Sharing: appSharing{manager: m, appID: appID}}, true
}

// appSharing 与设备情况里报出去的 shareable 同一个来源：清单读不出来、应用已经移除都是不能。
type appSharing struct {
	manager *Manager
	appID   string
}

func (s appSharing) Shareable() bool {
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	entry, ok := s.manager.apps[s.appID]
	return ok && entry.shareable()
}

// perStart 为每一次启动（包括崩溃后的自动拉起）换一份新凭据。
func (m *Manager) perStart(attempt *runAttempt) (supervise.StartVars, error) {
	attempt.accessKey.Store(nil)
	key, err := m.newAccessKey()
	if err != nil {
		return supervise.StartVars{}, err
	}
	if !portInUse(attempt.port) {
		attempt.accessKey.Store(&key)
	}
	return supervise.StartVars{
		Env:     []string{accessKeyEnvName + "=" + key},
		Secrets: accessKeyLogSecrets(key),
	}, nil
}

func generateAccessKey() (string, error) {
	raw := make([]byte, accessKeyBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func accessKeyLogSecrets(key string) []string {
	out := []string{key}
	for i := 0; i+accessKeyLogChunk <= len(key); i += accessKeyLogChunk {
		out = append(out, key[i:i+accessKeyLogChunk])
	}
	return out
}

// portInUse 用连接来判断，与转发时拨的是同一个地址：监听在通配地址上的程序也算占用，
// 而 macOS 上去绑定 127.0.0.1 却仍会成功。
func portInUse(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), portProbeTimeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
