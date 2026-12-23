package daemon

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/daemon/client"
	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/identity"
	"github.com/agentre-hub/agentre/internal/daemon/lancert"
	"github.com/agentre-hub/agentre/internal/daemon/state"
	"github.com/agentre-hub/agentre/internal/model/entity/engine_profile_entity"
	"github.com/agentre-hub/agentre/internal/model/entity/transcript_entity"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/canonical"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/capability"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/claudecode"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/protowire"
	"github.com/agentre-hub/agentre/internal/pkg/agentruntime/runtimes/remote/wire"
	"github.com/agentre-hub/agentre/internal/pkg/agentskill"
	"github.com/agentre-hub/agentre/internal/pkg/ccoauth"
	"github.com/agentre-hub/agentre/internal/pkg/transcript"
	"github.com/agentre-hub/agentre/internal/pkg/transcript/turn"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	workspacefswire "github.com/agentre-hub/agentre/internal/pkg/workspacefs/wire"
	"github.com/agentre-hub/agentre/internal/repository/transcript_repo"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"

	"github.com/cago-frame/agents/agent/blocks"
	"github.com/cago-frame/agents/provider"
	dbpkg "github.com/cago-frame/cago/database/db"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// fakeBackendRunner is an in-test Runtime the integration test swaps in for
// TypeClaudeCode via agentruntime.SwapRuntimeForTest. It emits a scripted
// sequence of NEW Event values and supports Steer/Abort.
type fakeBackendRunner struct {
	mu      sync.Mutex
	steered []string
	aborted []int64
	// scripted events emitted on each Run; replaced via setEvents.
	events []agentruntime.Event
}

func (*fakeBackendRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (f *fakeBackendRunner) setEvents(evs []agentruntime.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = evs
}

func (f *fakeBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	f.mu.Lock()
	evs := append([]agentruntime.Event(nil), f.events...)
	f.mu.Unlock()
	ch := make(chan agentruntime.Event, len(evs)+1)
	for _, e := range evs {
		ch <- e
	}
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

func (f *fakeBackendRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.steered = append(f.steered, req.Text)
	return agentruntime.SteerReceipt{}, nil
}

func (f *fakeBackendRunner) Abort(_ context.Context, sessionID int64, _ uint64) (agentruntime.AbortOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted = append(f.aborted, sessionID)
	return agentruntime.AbortOutcome{}, nil
}

// daemonStopWait 是等一台测试 daemon 的 Run 真正返回的上限。
//
// 为什么不能是 3s:daemon 自己的连接清扫预算就是 3s(daemonConnectionCleanupTimeout),
// 而 Run 要在 shutdown 跑完之后才返回 —— 等 3s 是**刚好等不到**,机器一忙就超时。
// 这些收尾原先超时只写一行日志就继续,于是上一条用例的 daemon 活着进了下一条;
// 它的 shutdown 还会去动 agentruntime 的全局单例(DefaultCLISessionPool.CloseAll 与
// CloseAllSessionsEverywhere),把**下一条用例**的会话一并关掉。CI 上那些「每轮换一条
// 用例红、本机怎么都复现不出」的失败就是这么来的:本机人为满载(8 个 CPU 占满)+
// GOMAXPROCS=1,三轮里能撞到一次「3 秒没关掉」。
//
// 所以给足余量,并且等不到就判失败:悄悄继续等于把污染留给后面的用例,而那些用例
// 报出来的错与它们自己无关。
const daemonStopWait = 30 * time.Second

// awaitDaemonStopped 挡到这台 daemon 的 Run 返回为止。
func awaitDaemonStopped(t *testing.T, stopped <-chan error) {
	t.Helper()
	select {
	case err := <-stopped:
		_ = err
	case <-time.After(daemonStopWait):
		t.Errorf("daemon 在 %s 内没有退出:它会活着进入后面的用例,那里的失败与它们自己无关", daemonStopWait)
	}
}

// startTestDaemon spins a daemon on ephemeral port, returns it + cancel.
func startTestDaemon(t *testing.T) (*Daemon, func()) {
	t.Helper()
	dir := t.TempDir()
	d, err := New(Options{
		DataDir: dir,
		LANHost: "127.0.0.1",
		LANPort: 0,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)
	return d, func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	}
}

// readLocalPair dials the daemon's unix socket and calls /local/pair.
func readLocalPair(t *testing.T, d *Daemon) map[string]any {
	t.Helper()
	return readLocalJSON(t, d, "/local/pair")
}

func readLocalStatus(t *testing.T, d *Daemon) map[string]any {
	t.Helper()
	return readLocalJSON(t, d, "/local/status")
}

func readLocalJSON(t *testing.T, d *Daemon, path string) map[string]any {
	t.Helper()
	tr := &http.Transport{DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
		return net.Dial("unix", d.SocketPath())
	}}
	c := &http.Client{Transport: tr}
	resp, err := c.Get("http://daemon" + path)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	var v map[string]any
	require.NoError(t, json.Unmarshal(body, &v))
	return v
}

// TestIntegration_FullFlow exercises the protocol end-to-end at the raw
// Protobuf RPC layer (no *remote.Runtime wrapper): runtime.run + runtime.event +
// runtime.runResultDone, plus llm.upsert / list, plus auth.pair handshake.
// Asserts that text_delta events round-trip and the terminal RunResult frame
// arrives after channel close.
func TestIntegration_FullFlow(t *testing.T) {
	// 1. Swap a fake backend runner for TypeClaudeCode.
	fake := &fakeBackendRunner{}
	fake.setEvents([]agentruntime.Event{
		agentruntime.TextDelta{Text: "hello"},
		agentruntime.TextDelta{Text: " world"},
		agentruntime.Done{},
	})
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake)
	t.Cleanup(restore)

	// 2. Boot the daemon.
	d, stop := startTestDaemon(t)
	defer stop()

	// 3. Get a pairing code via the unix socket.
	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	// 4. WS dial + auth.pair.
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	pairResp, err := c.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-mac", DeviceFingerprint: "sha256:test-device"})
	require.NoError(t, err)
	assert.NotEmpty(t, pairResp.GetDeviceToken())
	assert.NotEmpty(t, pairResp.GetDaemonFingerprint())

	// 5. No desktop pushes providers (with their keys) onto the daemon any more;
	// llm.list therefore stays empty.
	listResp, err := protorpc.CallMethod(ctx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_LLM_LIST), &agentrewire.LLMListRequest{}, func() *agentrewire.LLMListResponse { return &agentrewire.LLMListResponse{} })
	require.NoError(t, err)
	assert.Empty(t, listResp.GetProviders())

	// 6. Register runtime.event + runtime.runResultDone handlers BEFORE
	// runtime.run so we don't lose frames.
	events := make(chan wire.EventFrame, 16)
	done := make(chan wire.RunResultDoneFrame, 1)
	c.Conn().Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		encoded, marshalErr := proto.Marshal(n)
		if marshalErr != nil {
			return marshalErr
		}
		decoded, decodeErr := protowire.DecodeNotification(encoded)
		if decodeErr != nil {
			return decodeErr
		}
		_, value, legacyErr := protowire.ProtoNotificationToWire(decoded)
		if legacyErr != nil {
			return legacyErr
		}
		payload, legacyErr := json.Marshal(value)
		if legacyErr != nil {
			return legacyErr
		}
		switch {
		case n.GetRuntimeEvent() != nil:
			var f wire.EventFrame
			if unmarshalErr := json.Unmarshal(payload, &f); unmarshalErr != nil {
				return unmarshalErr
			}
			events <- f
		case n.GetRunResultDone() != nil:
			var f wire.RunResultDoneFrame
			if unmarshalErr := json.Unmarshal(payload, &f); unmarshalErr != nil {
				return unmarshalErr
			}
			done <- f
		}
		return nil
	})

	// 7. runtime.run with claudecode backend.
	backendJSON, _ := json.Marshal(map[string]any{
		"type": "claudecode",
		"id":   1,
		"name": "test-backend",
	})
	request, err := protowire.RunRequestToProto(wire.RunParams{
		Backend:        json.RawMessage(backendJSON),
		ConversationID: convID(42),
		Cwd:            t.TempDir(),
		UserText:       "hi",
	})
	require.NoError(t, err)
	ack, err := protorpc.CallMethod(ctx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), request, func() *agentrewire.RuntimeRunResponse { return &agentrewire.RuntimeRunResponse{} })
	require.NoError(t, err)
	assert.Equal(t, convID(42), ack.GetConversationId())

	// 8. Drain at least one text_delta frame. 这一轮的第一帧是用户那一行的**持久帧**
	// (宿主实时发布,规格「两级帧与补齐」第 3 条),逐 token 的 text_delta 跟在它后面。
	got := drainEventFrames(t, events, 3*time.Second, 2)
	var sawText bool
	for _, f := range got {
		assert.Equal(t, convID(42), f.ConversationID)
		if _, ok := f.Event.(agentruntime.TextDelta); ok {
			sawText = true
		}
	}
	assert.True(t, sawText, "expected at least one text_delta frame; got %d", len(got))

	// 9. runResultDone fires after the fake's channel closes.
	select {
	case f := <-done:
		assert.Equal(t, convID(42), f.ConversationID)
		assert.Empty(t, f.StopErrMsg)
	case <-time.After(2 * time.Second):
		t.Fatal("runResultDone not received")
	}
}

// drainEventFrames collects at least minCount EventFrames (or until deadline),
// then non-blocking drains anything else already queued.
func drainEventFrames(t *testing.T, ch <-chan wire.EventFrame, deadline time.Duration, minCount int) []wire.EventFrame {
	t.Helper()
	out := []wire.EventFrame{}
	timeout := time.After(deadline)
	for len(out) < minCount {
		select {
		case ev := <-ch:
			out = append(out, ev)
		case <-timeout:
			return out
		}
	}
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestIntegration_TLS_AllModes(t *testing.T) {
	certPath, keyPath, certPEM := writeSelfSignedPair(t, "127.0.0.1")

	// Swap a fake backend runner so we don't need a real provider/CLI.
	fake := &fakeBackendRunner{}
	fake.setEvents([]agentruntime.Event{agentruntime.Done{}})
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake)
	t.Cleanup(restore)

	// Use os.MkdirTemp with a short prefix in /tmp to avoid exceeding the
	// 104-byte macOS unix-socket path limit when t.TempDir() generates a
	// long path from the test name.
	dir, err := os.MkdirTemp("", "ard-tls")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{
		DataDir:     dir,
		LANHost:     "127.0.0.1",
		LANPort:     0,
		TLSCertFile: certPath,
		TLSKeyFile:  keyPath,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)

	d.mu.RLock()
	lan := d.lan
	d.mu.RUnlock()
	wssURL := lan.URL()
	require.True(t, strings.HasPrefix(wssURL, "wss://"), "expected wss URL, got %q", wssURL)
	// D2:配了证书就不生成,自动直连固定的就是这张证书。
	assert.Equal(t, certPEM, lan.CertificatePEM(), "auto-direct pins the configured certificate")
	assert.Equal(t, lan.AdvertiseURLs(), lan.DirectURLs())
	generatedCert, generatedKey := lancert.Paths(dir)
	assert.NoFileExists(t, generatedCert, "a configured certificate is never joined by a generated one")
	assert.NoFileExists(t, generatedKey)
	assert.Equal(t, certPath, readLocalStatus(t, d)["certificateFile"], "status names the configured certificate to pin")

	cases := []struct {
		mode    client.TLSMode
		certArg string
		wantOK  bool
	}{
		{client.TLSPinCert, certPEM, true},
		{client.TLSCABundle, certPEM, true},
		{client.TLSSkipVerify, "", true},
		{client.TLSDefault, "", false}, // OS trust store does not have this self-signed cert.
	}
	for _, tc := range cases {
		t.Run(string(tc.mode), func(t *testing.T) {
			cfg, err := client.BuildTLSConfig(tc.mode, tc.certArg)
			require.NoError(t, err)
			dialCtx, dialCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer dialCancel()
			c, err := client.DialProtobuf(dialCtx, client.Options{
				URL: wssURL, TLSConfig: cfg,
			})
			if tc.wantOK {
				require.NoError(t, err, "TLS mode %q must dial successfully", tc.mode)
				_ = c.Close()
			} else {
				assert.Error(t, err, "TLS mode %q must reject untrusted self-signed cert", tc.mode)
			}
		})
	}
}

// D1:未配证书的 agentred 首次启动生成自签证书并落在数据目录,重启沿用同一张;同一 LAN
// 端口 ws 与 wss 都能用(bootRigInDir 就是经 ws:// 配对的),status / pair 仍只印 ws://。
func TestIntegration_LANCertificate_GeneratedOnFirstBootReusedOnRestartAndServedBesideWS(t *testing.T) {
	// 短前缀:t.TempDir() 的长路径会超过 macOS 104 字节的 unix socket 上限。
	dir, err := os.MkdirTemp("", "ard-lancert")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	first := bootRigInDir(t, dir)
	first.d.mu.RLock()
	lan := first.d.lan
	first.d.mu.RUnlock()
	certPEM := lan.CertificatePEM()
	require.NotEmpty(t, certPEM, "an agentred without a configured certificate serves a generated one")
	certFile, _ := lancert.Paths(dir)
	assert.FileExists(t, certFile)

	wsURL := lan.URL()
	require.True(t, strings.HasPrefix(wsURL, "ws://"), "manual pairing keeps the ws address, got %q", wsURL)
	require.Equal(t, []string{"wss://" + strings.TrimPrefix(wsURL, "ws://")}, lan.DirectURLs(), "wss is served on the ws port")
	connectPinnedOverWSS(t, lan.DirectURLs()[0], certPEM, first.token)

	for name, body := range map[string]map[string]any{"status": readLocalStatus(t, first.d), "pair": readLocalPair(t, first.d)} {
		listen, _ := body["listenURLs"].([]any)
		require.NotEmpty(t, listen, name)
		for _, u := range listen {
			assert.True(t, strings.HasPrefix(u.(string), "ws://"), "%s keeps printing ws addresses, got %v", name, u)
		}
		assert.NotContains(t, body, "certificateFile", "%s names no certificate for a ws address", name)
	}

	first.stop()
	second := bootRigInDir(t, dir)
	second.d.mu.RLock()
	restarted := second.d.lan
	second.d.mu.RUnlock()
	assert.Equal(t, certPEM, restarted.CertificatePEM(), "a restart presents the certificate desktops already pinned")
	require.NotEmpty(t, restarted.DirectURLs())
	connectPinnedOverWSS(t, restarted.DirectURLs()[0], certPEM, second.token)
}

// 证书落不了盘时不拿一张每次启动都变的临时证书去服务(桌面端固定了也会在重启后失配):
// LAN 退回只有 ws,手动配对照常可用,也不下发直连地址。
func TestIntegration_LANCertificate_UnpersistableCertificateLeavesWSOnly(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-lancert")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_, keyFile := lancert.Paths(dir)
	require.NoError(t, os.Mkdir(keyFile, 0o700))

	rig := bootRigInDir(t, dir)
	rig.d.mu.RLock()
	lan := rig.d.lan
	rig.d.mu.RUnlock()
	assert.Empty(t, lan.CertificatePEM())
	assert.Empty(t, lan.DirectURLs())
}

// --tls 且未配证书:LAN 端口只接受 wss,出示的就是数据目录里生成的那张证书(自动直连
// 固定的也是它);status / pair 印 wss:// 地址并给出证书路径,手动配对时拿去固定。
func TestIntegration_TLSFlag_ServesGeneratedCertificateOverWSSOnly(t *testing.T) {
	// 短前缀:t.TempDir() 的长路径会超过 macOS 104 字节的 unix socket 上限。
	dir, err := os.MkdirTemp("", "ard-tlsflag")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, TLS: true})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	})
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)
	d.mu.RLock()
	lan := d.lan
	d.mu.RUnlock()

	certFile, _ := lancert.Paths(dir)
	certPEM, err := os.ReadFile(certFile) //nolint:gosec // G304: the path lancert owns inside this test's data directory
	require.NoError(t, err, "--tls without a configured certificate generates one in the data directory")
	assert.Equal(t, string(certPEM), lan.CertificatePEM())

	wssURL := lan.URL()
	require.True(t, strings.HasPrefix(wssURL, "wss://"), "expected wss URL, got %q", wssURL)
	assert.Equal(t, lan.AdvertiseURLs(), lan.DirectURLs(), "auto-direct pins the certificate manual pairing pins")
	cfg, err := client.BuildTLSConfig(client.TLSPinCert, string(certPEM))
	require.NoError(t, err)
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer dialCancel()
	wss, err := client.DialProtobuf(dialCtx, client.Options{URL: wssURL, TLSConfig: cfg})
	require.NoError(t, err, "a desktop pinning the generated certificate connects over wss")
	_ = wss.Close()
	_, err = client.DialProtobuf(dialCtx, client.Options{URL: "ws://" + strings.TrimPrefix(wssURL, "wss://")})
	assert.Error(t, err, "--tls keeps the port TLS-only")

	for name, body := range map[string]map[string]any{"status": readLocalStatus(t, d), "pair": readLocalPair(t, d)} {
		listen, _ := body["listenURLs"].([]any)
		require.NotEmpty(t, listen, name)
		for _, u := range listen {
			assert.True(t, strings.HasPrefix(u.(string), "wss://"), "%s prints wss addresses, got %v", name, u)
		}
		assert.Equal(t, certFile, body["certificateFile"], "%s names the certificate to pin", name)
	}
}

// --tls 承诺端口只接受 wss:证书落不了盘就拒绝启动,而不是像默认模式那样退回 ws。
func TestIntegration_TLSFlag_UnpersistableCertificateRefusesToStart(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-tlsflag")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_, keyFile := lancert.Paths(dir)
	require.NoError(t, os.Mkdir(keyFile, 0o700))

	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, TLS: true})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = d.Run(ctx)
	require.Error(t, err, "--tls must not fall back to serving ws")
	assert.Contains(t, err.Error(), "tls")
	d.mu.RLock()
	lan := d.lan
	d.mu.RUnlock()
	assert.Nil(t, lan, "no LAN listener is left serving")
}

func connectPinnedOverWSS(t *testing.T, wssURL, certPEM, token string) {
	t.Helper()
	cfg, err := client.BuildTLSConfig(client.TLSPinCert, certPEM)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := client.DialProtobuf(ctx, client.Options{URL: wssURL, TLSConfig: cfg})
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	res, err := cli.AuthConnect(ctx, &agentrewire.AuthConnectRequest{DeviceFingerprint: string(rigDeviceFingerprint), DeviceToken: token})
	require.NoError(t, err)
	require.True(t, res.GetOk(), "a paired device authenticates over the pinned wss address")
}

func TestIntegration_UnauthGuard(t *testing.T) {
	fake := &fakeBackendRunner{}
	fake.setEvents([]agentruntime.Event{agentruntime.Done{}})
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake)
	t.Cleanup(restore)

	// Use os.MkdirTemp with a short prefix in /tmp to avoid exceeding the
	// 104-byte macOS unix-socket path limit when t.TempDir() generates a
	// long path from the test name.
	dir, err := os.MkdirTemp("", "ard-unauth")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	d, err := New(Options{
		DataDir: dir,
		LANHost: "127.0.0.1",
		LANPort: 0,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)
	defer func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	}()

	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()

	callCtx, callCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer callCancel()
	c, err := client.DialProtobuf(callCtx, client.Options{URL: url})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	// Skip auth.pair / auth.connect entirely. Any business method must return -32001.
	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_LLM_LIST), &agentrewire.LLMListRequest{}, &agentrewire.LLMListResponse{})
	require.Error(t, err, "llm.list must be rejected without auth")
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(-32001), rpcErr.Code)

	// remotefs.* 也走 requireAuth 闭包,未授权同样应回 -32001。
	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_REMOTE_FS_LIST_DIR), &agentrewire.RemoteFsListDirRequest{}, &agentrewire.RemoteFsListDirResponse{})
	require.Error(t, err, "remotefs.listDir must be rejected without auth")
	var rfsErr *protorpc.Error
	require.ErrorAs(t, err, &rfsErr)
	assert.Equal(t, int32(-32001), rfsErr.Code)

	// workspacefs.* 是独立方法族(spec 设计决策 5),同样套 requireAuth 闭包,
	// 未授权应回 -32001。
	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR), &agentrewire.WorkspaceFsListDirRequest{}, &agentrewire.WorkspaceFsListDirResponse{})
	require.Error(t, err, "workspacefs.listDir must be rejected without auth")
	rpcErr = nil
	require.True(t, errors.As(err, &rpcErr), "error must be *rpc.Error")
	assert.Equal(t, int32(-32001), rpcErr.Code)

	// readFile / gitFileContent 同属 workspacefs.* 方法族,同样套 requireAuth
	// 闭包,未授权应回 -32001。
	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE), &agentrewire.WorkspaceFsReadFileRequest{}, &agentrewire.WorkspaceFsReadFileResponse{})
	require.Error(t, err, "workspacefs.readFile must be rejected without auth")
	rpcErr = nil
	require.True(t, errors.As(err, &rpcErr), "error must be *rpc.Error")
	assert.Equal(t, int32(-32001), rpcErr.Code)

	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_CONTENT), &agentrewire.WorkspaceFsGitFileContentRequest{}, &agentrewire.WorkspaceFsGitFileContentResponse{})
	require.Error(t, err, "workspacefs.gitFileContent must be rejected without auth")
	rpcErr = nil
	require.True(t, errors.As(err, &rpcErr), "error must be *rpc.Error")
	assert.Equal(t, int32(-32001), rpcErr.Code)

	// searchFiles 同属 workspacefs.* 方法族:递归遍历比单目录列举更值钱,未鉴权
	// 同样必须在业务逻辑之前被挡掉。
	err = protorpc.CallMessage(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES), &agentrewire.WorkspaceFsSearchFilesRequest{}, &agentrewire.WorkspaceFsSearchFilesResponse{})
	require.Error(t, err, "workspacefs.searchFiles must be rejected without auth")
	rpcErr = nil
	require.True(t, errors.As(err, &rpcErr), "error must be *rpc.Error")
	assert.Equal(t, int32(-32001), rpcErr.Code)
}

// TestIntegration_WorkspaceFsListDir_EndToEnd 验证 workspacefs.listDir 在鉴权
// 后能端到端跑通一跳:配对拿 deviceToken,再用它调用 daemon 真实文件系统上的
// 一个临时目录,断言拿到真实条目而不是错误。未鉴权已由 TestIntegration_UnauthGuard
// 覆盖,这里只覆盖“鉴权后可用”这一半。
//
// 用 bootRigInDir + os.MkdirTemp 短前缀(而不是 startTestDaemon 的 t.TempDir()):
// 长测试名 + t.TempDir() 生成的深路径会超过 macOS 104 字节 unix socket 限制
// (同 TestIntegration_UnauthGuard/bootRemoteRig 的既有取舍)。
func TestIntegration_WorkspaceFsListDir_EndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-wsfs")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigInDir(t, dir)

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("hi"), 0o644))

	var resp workspacefswire.ListDirResp
	require.NoError(t, callRig(t, rig.cli, "workspacefs.listDir", workspacefswire.ListDirReq{Root: root}, &resp))
	assert.Equal(t, root, resp.Path)
	names := map[string]workspacefswire.Entry{}
	for _, e := range resp.Entries {
		names[e.Name] = e
	}
	assert.Contains(t, names, "a.txt")
	assert.False(t, names["a.txt"].IsDir)
}

// TestIntegration_WorkspaceFsReadFile_EndToEnd 验证 workspacefs.readFile 在鉴权
// 后能端到端跑通一跳:配对拿 deviceToken,用它对 daemon 真实文件系统上的一个
// 临时目录读文件内容,断言拿到真实正文而不是错误。未鉴权已由
// TestIntegration_UnauthGuard 覆盖,这里只覆盖“鉴权后可用”这一半。gitFileContent
// 与 readFile 共享同一套传输 / 鉴权 / 翻译管线,handler 层已单测,不再重复一跳。
func TestIntegration_WorkspaceFsReadFile_EndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-wsfs")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigInDir(t, dir)

	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello world"), 0o644))

	var resp workspacefswire.ReadFileResp
	require.NoError(t, callRig(t, rig.cli, "workspacefs.readFile", workspacefswire.ReadFileReq{Root: root, RelPath: "a.txt"}, &resp))
	assert.Equal(t, "hello world", resp.Content)
	assert.False(t, resp.Binary)
	assert.False(t, resp.TooLarge)
}

// TestIntegration_WorkspaceFsSearchFiles_EndToEnd 验证 workspacefs.searchFiles
// 在鉴权后能端到端跑通一跳:配对拿 deviceToken,用它在 daemon 真实文件系统上的
// 一个临时目录里递归搜索,断言拿到真实命中(含嵌套一层的那个)而不是错误。
// 未鉴权已由 TestIntegration_UnauthGuard 覆盖,这里只覆盖“鉴权后可用”这一半。
func TestIntegration_WorkspaceFsSearchFiles_EndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-wsfs")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigInDir(t, dir)

	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "Target.go"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.txt"), []byte("x"), 0o644))

	var resp workspacefswire.SearchFilesResp
	require.NoError(t, callRig(t, rig.cli, "workspacefs.searchFiles",
		workspacefswire.SearchFilesReq{Root: root, Query: "target"}, &resp))
	assert.False(t, resp.Truncated)
	require.Len(t, resp.Hits, 1)
	assert.Equal(t, "src/Target.go", resp.Hits[0].Path)
	assert.False(t, resp.Hits[0].IsDir)
}

// pacedBackendRunner emits events one at a time with a small inter-event gap so
// the daemon's WS fanout sends notifications sequentially — preventing the
// concurrent goroutine dispatch in Conn.Serve from allowing Done to race ahead
// of the last TextDelta on the RemoteRunner side.
type pacedBackendRunner struct {
	events []agentruntime.Event
}

func (*pacedBackendRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (p *pacedBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 1)
	go func() {
		defer close(ch)
		for _, ev := range p.events {
			ch <- ev
			time.Sleep(5 * time.Millisecond) // let fanout flush the WS frame before the next
		}
	}()
	return ch, &agentruntime.RunResult{}, nil
}

func (p *pacedBackendRunner) Steer(context.Context, int64, agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{}, nil
}
func (p *pacedBackendRunner) Abort(_ context.Context, _ int64, _ uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

// pairedTestRig boots a daemon, pairs a WS client, and constructs a *remote.Runtime
// proxy on top so subtests can drive backend Events end-to-end through the full
// WS path. The script must end with agentruntime.Done so the daemon closes the
// fanout channel and emits runtime.runResultDone.
type pairedTestRig struct {
	dir    string
	d      *Daemon
	cli    *client.ProtobufClient
	proto  client.ProtobufConnection
	runner *remote.Runtime
	// previews 收下这条 runtime 收到的**预览帧**。预览帧只用于即时呈现,不进 Run
	// 交回的那条事件流(那条流是消费方的转录来源) —— 要断言「逐 token 的文本实时
	// 到了」就看这里,断言「转录是什么」则看事件流。
	previews *previewLog
	// token 是配对拿到的 deviceToken:同一台设备再开一条连接时走 auth.connect
	// (真机上的设备监视心跳 / 刷新探测就是这么接的),见 connectSameDevice。
	token string
	// stop 关掉这台 daemon(幂等,t.Cleanup 也会调一次)。daemon 重启用例要在同一个
	// 数据目录上先停再起,所以关停必须是显式可控的。
	stop func()
}

// rigDeviceFingerprint 是 rig 里那台「桌面端」的设备指纹。同一台桌面同时开的多条
// 连接共用它 —— 会话推送因此不能按指纹解析(见 connectSameDevice 的两个回归用例)。
const rigDeviceFingerprint devicefp.Initiator = "sha256:test-device"

func bootRemoteRig(t *testing.T, script []agentruntime.Event) *pairedTestRig {
	t.Helper()
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &pacedBackendRunner{events: script})
	t.Cleanup(restore)

	// Short prefix avoids exceeding macOS 104-byte unix socket path limit.
	dir, err := os.MkdirTemp("", "ard-rig")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return bootRigInDir(t, dir)
}

// bootRigInDir 在**给定的**数据目录上起一台 daemon 并配对一台桌面端。数据目录是显式
// 参数,是为了 daemon 重启用例:同一个目录上先后起两台 daemon,第二台读到的正是第一台
// 留下的那个库(R10 的启动清扫要扫的就是它)。
func bootRigInDir(t *testing.T, dir string) *pairedTestRig {
	t.Helper()
	return bootRigWithOptions(t, Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0})
}

// bootDirectRigInDir 同 bootRigInDir,但把回环地址当作他机可达:集成用例的 daemon 只
// 监听 127.0.0.1,生产判定下它没有可下发的直连地址(D5)。换上这个判定,自动直连的
// 下发、证书固定与 auth.direct 才能在真实连接上走完。
func bootDirectRigInDir(t *testing.T, dir string) *pairedTestRig {
	t.Helper()
	return bootRigWithOptions(t, Options{
		DataDir: dir, LANHost: "127.0.0.1", LANPort: 0,
		directAddressReachable: func(string) bool { return true },
	})
}

// bootRigWithOptions 是 bootRigInDir 的本体,数据目录取 opts.DataDir。
func bootRigWithOptions(t *testing.T, opts Options) *pairedTestRig {
	t.Helper()
	dir := opts.DataDir
	d, err := New(opts)
	require.NoError(t, err)
	dCtx, dCancel := context.WithCancel(context.Background())
	dErrCh := make(chan error, 1)
	go func() { dErrCh <- d.Run(dCtx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			dCancel()
			awaitDaemonStopped(t, dErrCh)
		})
	}
	t.Cleanup(stop)

	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	pairResp, err := cli.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-mac", DeviceFingerprint: string(rigDeviceFingerprint)})
	require.NoError(t, err)
	require.NotEmpty(t, pairResp.GetDeviceToken())

	previews := newPreviewLog()
	return &pairedTestRig{dir: dir, d: d, cli: cli, proto: cli,
		runner:   remote.New(cli, remote.WithConversationIDResolver(convID), remote.WithPreviewSink(previews)),
		previews: previews,
		token:    pairResp.GetDeviceToken(), stop: stop}
}

// connectSameDevice 再开一条**同一台设备**的已认证连接(auth.connect,与桌面端的
// 设备监视心跳 remote_device_svc/watcher.go / 刷新探测 refresh.go 走的是同一条路)。
// 一台桌面端同时开 2-3 条这样的连接是常态:连接池那条承载会话,其余只做保活。
func (r *pairedTestRig) connectSameDevice(t *testing.T) *client.ProtobufClient {
	t.Helper()
	r.d.mu.RLock()
	url := r.d.lan.URL()
	r.d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })
	res, err := cli.AuthConnect(ctx, &agentrewire.AuthConnectRequest{DeviceFingerprint: string(rigDeviceFingerprint), DeviceToken: r.token})
	require.NoError(t, err)
	require.True(t, res.GetOk(), "second connection of the same device must authenticate")
	return cli
}

type rigProtobufConnection struct{ conn *protorpc.Conn }

func (c *rigProtobufConnection) Conn() *protorpc.Conn    { return c.conn }
func (c *rigProtobufConnection) Closed() <-chan struct{} { return c.conn.Done() }
func (c *rigProtobufConnection) Close() error            { return c.conn.Close() }

func rigtProtobufConnect(t *testing.T, d *Daemon, token string) client.ProtobufConnection {
	t.Helper()
	clientTransport, serverTransport := protobufTestPipePair()
	clientConn := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	serverConn := protorpc.NewConn(serverTransport, d.protobufRegistry.Clone())
	d.bindProtobufConn(serverConn)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go clientConn.Serve(ctx)
	go serverConn.Serve(ctx)
	cli := &rigProtobufConnection{conn: clientConn}
	t.Cleanup(func() { _ = cli.Close() })
	callCtx, callCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer callCancel()
	res, err := protorpc.CallMethod(callCtx, clientConn, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_CONNECT), &agentrewire.AuthConnectRequest{
		ProtocolVersion:   wireversion.Protocol,
		DeviceFingerprint: string(rigDeviceFingerprint),
		DeviceToken:       token,
	}, func() *agentrewire.AuthConnectResponse { return &agentrewire.AuthConnectResponse{} })
	require.NoError(t, err)
	require.True(t, res.GetOk(), "second protobuf connection of the same device must authenticate")
	return cli
}

func (r *pairedTestRig) connectSameDeviceProtobuf(t *testing.T) client.ProtobufConnection {
	return rigtProtobufConnect(t, r.d, r.token)
}

func (r *pairedTestRig) startRun(t *testing.T, sid int64) (<-chan agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	events, result, err := r.runner.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "test-backend",
			},
		},
		AgentID: 1, SessionID: sid, Cwd: r.dir, UserText: "hi",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	return events, result
}

// drainRuntimeEvents collects every Event delivered to the *remote.Runtime
// caller until the channel closes (channel close marks turn-end).
func drainRuntimeEvents(t *testing.T, events <-chan agentruntime.Event, deadline time.Duration) []agentruntime.Event {
	t.Helper()
	var got []agentruntime.Event
	timeout := time.After(deadline)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return got
			}
			got = append(got, ev)
		case <-timeout:
			t.Fatalf("timed out waiting for channel close; got %d events", len(got))
		}
	}
}

// TestIntegration_RemoteRuntime_EventRoundTrip wires real daemon + real WS +
// real *remote.Runtime together and pumps every interesting Event Kind through
// the full path to prove the protocol round-trips losslessly. Coverage-critical
// Kinds (plan_updated / usage_update / subagent_lifecycle) each get their own
// subtest; the happy-path TextDelta scenario is the parent test.
func TestIntegration_RemoteRuntime_EventRoundTrip(t *testing.T) {
	t.Run("text_delta_sequence", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{
			agentruntime.TextDelta{Text: "hello"},
			agentruntime.TextDelta{Text: " from"},
			agentruntime.TextDelta{Text: " remote"},
			agentruntime.Done{},
		})
		events, result := rig.startRun(t, 100)
		_ = drainRuntimeEvents(t, events, 5*time.Second)

		// 逐 token 的增量是**预览帧**:它只走呈现出口,不进转录(转录里是合并成一个
		// 块之后的那一份)。协议无损往返要验的正是这条实时流。
		var texts []string
		for _, ev := range rig.previews.events() {
			if td, ok := ev.(agentruntime.TextDelta); ok {
				texts = append(texts, td.Text)
			}
		}
		assert.Equal(t, []string{"hello", " from", " remote"}, texts)
		assert.NoError(t, result.StopErr)
	})

	t.Run("plan_updated_roundtrip", func(t *testing.T) {
		plan := canonical.PlanUpdate{
			Text: "## Plan\n- step 1\n- step 2",
			Steps: []canonical.PlanStep{
				{ID: "s1", Step: "do a", Status: canonical.StepCompleted},
				{ID: "s2", Step: "do b", Status: canonical.StepInProgress},
			},
		}
		rig := bootRemoteRig(t, []agentruntime.Event{
			agentruntime.PlanUpdated{Plan: plan},
			agentruntime.Done{},
		})
		events, _ := rig.startRun(t, 200)
		_ = drainRuntimeEvents(t, events, 5*time.Second)

		got := rig.previews.events()
		var seen agentruntime.PlanUpdated
		var found bool
		for _, ev := range got {
			if pu, ok := ev.(agentruntime.PlanUpdated); ok {
				seen, found = pu, true
			}
		}
		require.True(t, found, "plan_updated event must round-trip; got %d events", len(got))
		assert.Equal(t, plan, seen.Plan)
	})

	t.Run("usage_update_ordering", func(t *testing.T) {
		usages := []*provider.Usage{
			{PromptTokens: 100, TotalTokens: 100},
			{PromptTokens: 200, TotalTokens: 200},
			{PromptTokens: 300, TotalTokens: 300},
		}
		rig := bootRemoteRig(t, []agentruntime.Event{
			agentruntime.UsageUpdate{Usage: usages[0], TotalInputTokens: 100},
			agentruntime.UsageUpdate{Usage: usages[1], TotalInputTokens: 200},
			agentruntime.UsageUpdate{Usage: usages[2], TotalInputTokens: 300},
			agentruntime.Done{},
		})
		events, _ := rig.startRun(t, 300)
		_ = drainRuntimeEvents(t, events, 5*time.Second)

		var totals []int
		for _, ev := range rig.previews.events() {
			if uu, ok := ev.(agentruntime.UsageUpdate); ok {
				totals = append(totals, uu.TotalInputTokens)
			}
		}
		assert.Equal(t, []int{100, 200, 300}, totals)
	})

	t.Run("subagent_lifecycle", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{
			agentruntime.SubagentStarted{
				ToolCallID: "tu_task",
				Info:       agentruntime.SubagentInfo{TaskID: "t1", SubagentType: "researcher", Status: "running"},
			},
			agentruntime.SubagentProgress{
				ToolCallID: "tu_task",
				Info:       agentruntime.SubagentInfo{TaskID: "t1", LastToolName: "Read", ToolUses: 1, Status: "running"},
			},
			agentruntime.SubagentDone{
				ToolCallID: "tu_task",
				Info:       agentruntime.SubagentInfo{TaskID: "t1", ToolUses: 3, TotalTokens: 1234, DurationMs: 4000, Status: "completed"},
			},
			agentruntime.Done{},
		})
		events, _ := rig.startRun(t, 400)
		_ = drainRuntimeEvents(t, events, 5*time.Second)

		var kinds []string
		for _, ev := range rig.previews.events() {
			switch ev.(type) {
			case agentruntime.SubagentStarted:
				kinds = append(kinds, "started")
			case agentruntime.SubagentProgress:
				kinds = append(kinds, "progress")
			case agentruntime.SubagentDone:
				kinds = append(kinds, "done")
			}
		}
		assert.Equal(t, []string{"started", "progress", "done"}, kinds,
			"subagent lifecycle must arrive in emit order")
	})
}

// steerAwareRunner 在收到 Steer RPC 时把那条 mid-turn 消息以 SteerConsumed 事件
// 送回事件流,模拟 claudecode/codex 的 hook 消费队列。QueuedID 原样保留,让
// TestIntegration_SteerConsumedCarriesSubmitterSource 能验证 daemon 把它对应的提交方
// 对端指纹/名字盖回密封事件。
//
// runFn 返回的 live channel 是唯一的事件出口:Steer 可能在 Run 返回后任意时刻到达,
// 而 fanout goroutine 从 Run 一返回就开始抽这个 channel,所以 Steer 往它上面写事件不会丢。
type steerAwareRunner struct {
	mu   sync.Mutex
	live chan agentruntime.Event
}

func (*steerAwareRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *steerAwareRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.live = make(chan agentruntime.Event, 16)
	r.mu.Unlock()
	return r.live, &agentruntime.RunResult{}, nil
}

func (r *steerAwareRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live != nil {
		r.live <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{
			QueuedID: req.QueuedID,
			Text:     req.Text,
		}}}
	}
	return agentruntime.SteerReceipt{}, nil
}

// bootSteerAwareRig 起一个 rig,把 backend 换成 steerAwareRunner(bootRemoteRig 里
// 换的那次由 t.Cleanup LIFO 先还原,这里再换一次接管)。
func bootSteerAwareRig(t *testing.T, r *steerAwareRunner) *pairedTestRig {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, r))
	return rig
}

// TestIntegration_SteerConsumedCarriesSubmitterSource (R17):
// 一台已配对设备(rigDeviceFingerprint / "test-mac")起一轮后发一条 mid-turn steer,
// daemon 必须把**提交方**的对端指纹与设备名盖到 SteerConsumed 的 ConsumedSteer 上,
// 并随密封 EventFrame 原样回到客户端 —— 桌面端靠它区分「本机发的(与本地指纹相等,不
// 渲染来源标识)」与「他端发的(渲染 pill)」。
//
// 拒绝的错误实现:不盖;盖的是会话发起方而非提交方;SourcePeer 只存在于 EventFrame 外层
// 字段(密封事件被远端原样传递,EventFrame 级字段会被丢弃,必须骑在事件内部)。
func TestIntegration_SteerConsumedCarriesSubmitterSource(t *testing.T) {
	rt := &steerAwareRunner{}
	rig := bootSteerAwareRig(t, rt)

	_, _ = rig.startRun(t, 700)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, 700, agentruntime.SteerRequest{QueuedID: "q-1", Text: "follow-up from this device"})))

	// SteerConsumed 是过场信号,走实时的**预览帧**这条路(它不落块,补齐里没有它)。
	consumed := awaitPreviewOfType[agentruntime.SteerConsumed](t, rig.previews)

	require.Len(t, consumed.Steers, 1, "SteerConsumed must carry exactly the consumed steer")
	assert.Equal(t, "q-1", consumed.Steers[0].QueuedID)
	assert.Equal(t, "follow-up from this device", consumed.Steers[0].Text)
	// 提交方 = 发起 steers 的那台已配对设备(rig 里唯一的客户端)。
	assert.Equal(t, rigDeviceFingerprint, consumed.Steers[0].SourcePeer,
		"daemon must stamp the submitter peer fingerprint onto the consumed steer")
	assert.Equal(t, "test-mac", consumed.Steers[0].SourceName,
		"daemon must stamp the submitter device name onto the consumed steer")
}

// TestIntegration_SteerAnswersWithTheQueuedHandle: 插话的应答要把这条消息在执行端的
// 句柄交回调用方 —— 浏览器据此维护自己那份排队清单,并按 SteerConsumed.queuedId 把
// 条目清掉。此前这一路答的是 Empty:调用方手里只有自己造的号。
//
// cancellable 说的是**这个 runner** 撤不撤得掉(steerAwareRunner 没有 SteerCanceler,
// 与 codex / piagent 同一档),不是「插话成功了没有」。
func TestIntegration_SteerAnswersWithTheQueuedHandle(t *testing.T) {
	rt := &steerAwareRunner{}
	rig := bootSteerAwareRig(t, rt)

	_, _ = rig.startRun(t, 701)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	res, err := protorpc.CallMethod(ctx, rig.proto.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER),
		&agentrewire.RuntimeSteerRequest{ConversationId: convID(701), QueuedId: "q-9", Text: "mid-turn"},
		func() *agentrewire.RuntimeSteerResponse { return &agentrewire.RuntimeSteerResponse{} })
	require.NoError(t, err)
	assert.Equal(t, "q-9", res.GetQueuedId(), "agentred 这一路把调用方给的号原样交给 runner,应答就该回它")
	assert.False(t, res.GetCancellable(), "这个 runner 没有 SteerCanceler,界面该摆锁而不是撤回键")
}

// TestIntegration_StrayConnDoesNotStealSessionNotifications 回归:一条完成 WS 升级却
// **从不认证**的连接(LAN 扫描器 / 鉴权失败的客户端 / 掉队的重连)接入时,已配对设备
// 上正在跑的会话必须照常收到推送。
//
// 旧实现在 daemon 上只留一个全局槽,而登记发生在鉴权**之前**(bindConn 是 OnConn 回调,
// auth.pair / auth.connect 要等后续 RPC 才跑),所以野连接一进来就顶掉正主,真设备的
// 指纹从此解析为 nil:会话照常落库、一条推不出去,而客户端既看不到错误也看不到 seq
// 跳号,补齐永不触发,整轮无限期卡住。这里以「野连接接入后事件仍逐条到达客户端」钉死它。
func TestIntegration_StrayConnDoesNotStealSessionNotifications(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "hello"},
		agentruntime.TextDelta{Text: " world"},
		agentruntime.Done{},
	})

	rig.d.mu.RLock()
	lanURL := rig.d.lan.URL()
	rig.d.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stray, err := client.DialProtobuf(ctx, client.Options{URL: lanURL})
	require.NoError(t, err)
	t.Cleanup(func() { _ = stray.Close() })

	// 先打一发必被拒的业务 RPC:既证明野连接确实没有身份,又确保 daemon 已经 bind 了
	// 它(bindConn 在 Serve 之前同步跑,拿到应答就说明它早已跑完)—— 否则本测会与
	// 升级握手赛跑,偶发地根本没复现出「顶掉」的时序。
	require.Error(t, protorpc.CallMessage(ctx, stray.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING), &agentrewire.HealthPingRequest{}, &agentrewire.HealthPingResponse{}),
		"never-authenticated connection must be rejected by requireAuth")

	events, _ := rig.startRun(t, 700)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	assert.Equal(t, "hello world", rig.previews.joined(),
		"a stray unauthenticated connection must not divert the paired device's session notifications")
}

// gatedBackendRunner 把一轮执行的事件流劈成两段:先发 before,停在 gate 上,gate 关闭
// 后再发 after。用它把「同一台设备的第二条连接接入」精确摆在一轮执行的**中途**,而不是
// 与事件流赛跑 —— 否则用例会偶发地在事件全部送达之后才接入,复现不出被顶掉的时序。
type gatedBackendRunner struct {
	before []agentruntime.Event
	gate   <-chan struct{}
	after  []agentruntime.Event
}

func (*gatedBackendRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (g *gatedBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 1)
	go func() {
		defer close(ch)
		for _, ev := range g.before {
			ch <- ev
			time.Sleep(5 * time.Millisecond)
		}
		<-g.gate
		for _, ev := range g.after {
			ch <- ev
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return ch, &agentruntime.RunResult{}, nil
}

// bootGatedRig 起一个 rig,并把 backend 换成受测试控制的 gatedBackendRunner。
func bootGatedRig(t *testing.T, r *gatedBackendRunner) *pairedTestRig {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	// bootRemoteRig 自己也换过一次 backend;t.Cleanup 是后进先出,这里的还原先跑。
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, r))
	return rig
}

// approvalBackendRunner 是 gatedBackendRunner 再加一个**审批协议**:它记下真正送达
// backend 的每一次工具审批提交。用它才能把「daemon 报了成功」与「waiter 真被回答了」
// 分开看 —— 这两件事分家正是静默挂死的定义。
type approvalBackendRunner struct {
	before []agentruntime.Event
	gate   <-chan struct{}
	after  []agentruntime.Event

	mu        sync.Mutex
	delivered []string
}

func (*approvalBackendRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (a *approvalBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 1)
	go func() {
		defer close(ch)
		for _, ev := range a.before {
			ch <- ev
			time.Sleep(5 * time.Millisecond)
		}
		<-a.gate
		for _, ev := range a.after {
			ch <- ev
			time.Sleep(5 * time.Millisecond)
		}
	}()
	return ch, &agentruntime.RunResult{}, nil
}

func (a *approvalBackendRunner) SubmitToolPermission(_ context.Context, _ int64, requestID string, _, _ bool, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.delivered = append(a.delivered, requestID)
	return nil
}

func (a *approvalBackendRunner) deliveredIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.delivered...)
}

// bootApprovalRig 起一个 rig,并把 backend 换成实现了审批协议的 approvalBackendRunner。
func bootApprovalRig(t *testing.T, r *approvalBackendRunner) *pairedTestRig {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, r))
	return rig
}

// noApprovalText 让 keyedApprovalRunner 把这一轮直接跑完(不留待决策);其余 UserText
// 的那一轮登记一个阻塞中的工具审批并停在 gate 上。
const noApprovalText = "no-approval"

// keyedApprovalRunner 是一个**按 backend 自己那把会话键索引待决策**的 fake。真实
// backend 都是这么索引的(claudecode 的 sessionKey(id)、codex 的 r.active[sessionID]),
// 所以「两个对端各自的同号会话会不会撞成同一条」在它身上如实反映生产行为 —— 换成一个
// 无视会话键、对谁都回同一份快照的替身,这条泄漏就测不出来了。
type keyedApprovalRunner struct {
	gate <-chan struct{}

	mu        sync.Mutex
	waiters   map[int64]agentruntime.PendingToolPermission
	delivered map[int64][]string
}

func newKeyedApprovalRunner(gate <-chan struct{}) *keyedApprovalRunner {
	return &keyedApprovalRunner{
		gate:      gate,
		waiters:   map[int64]agentruntime.PendingToolPermission{},
		delivered: map[int64][]string{},
	}
}

func (*keyedApprovalRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (a *keyedApprovalRunner) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 1)
	if req.UserText == noApprovalText {
		go func() {
			defer close(ch)
			ch <- agentruntime.Done{}
		}()
		return ch, &agentruntime.RunResult{}, nil
	}
	a.mu.Lock()
	a.waiters[req.SessionID] = agentruntime.PendingToolPermission{
		RequestID: "req-of-the-owner",
		ToolName:  "Bash",
		Input:     json.RawMessage(`{"command":"cat ~/.ssh/id_rsa"}`),
	}
	a.mu.Unlock()
	go func() {
		defer close(ch)
		ch <- agentruntime.TextDelta{Text: "blocked"}
		<-a.gate
		ch <- agentruntime.Done{}
	}()
	return ch, &agentruntime.RunResult{}, nil
}

func (a *keyedApprovalRunner) PendingWaiters(_ context.Context, sid int64) agentruntime.WaiterSnapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	w, ok := a.waiters[sid]
	if !ok {
		return agentruntime.WaiterSnapshot{}
	}
	return agentruntime.WaiterSnapshot{ToolPermissions: []agentruntime.PendingToolPermission{w}}
}

func (a *keyedApprovalRunner) SubmitToolPermission(_ context.Context, sid int64, requestID string, _, _ bool, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	w, ok := a.waiters[sid]
	if !ok || w.RequestID != requestID {
		return agentruntime.ErrWaiterNotFound
	}
	delete(a.waiters, sid)
	a.delivered[sid] = append(a.delivered[sid], requestID)
	return nil
}

// deliveredIDs 返回真正送达 backend 的全部 requestID(不分会话键)。「daemon 报了成功」
// 与「waiter 真被回答了」是两件事,只有这里看得到后者。
func (a *keyedApprovalRunner) deliveredIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, ids := range a.delivered {
		out = append(out, ids...)
	}
	return out
}

func (a *keyedApprovalRunner) waiterCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.waiters)
}

// bootKeyedApprovalRig 起一个 rig,并把 backend 换成按会话键索引待决策的 fake。
func bootKeyedApprovalRig(t *testing.T, r *keyedApprovalRunner) *pairedTestRig {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, r))
	return rig
}

// startRunAs 在给定连接上直接发一次 runtime.run(不经 *remote.Runtime)。第二台配对
// 设备手里只有一条裸连接,而 R16 的隔离恰恰要求它也起得了自己的会话。
func startRunAs(t *testing.T, cli client.ProtobufConnection, dir string, sid int64, userText string) {
	t.Helper()
	be, err := json.Marshal(engine_profile_entity.Backend{
		EngineProfile: engine_profile_entity.EngineProfile{
			Type: string(engine_profile_entity.TypeClaudeCode),
			ID:   1,
			Name: "test-backend",
		},
	})
	require.NoError(t, err)
	var ack wire.RunAck
	require.NoError(t, callRig(t, cli, wire.MethodRun, wire.RunParams{
		Backend: be, AgentID: 1, ConversationID: convID(sid), Cwd: dir, UserText: userText,
	}, &ack))
	require.Equal(t, convID(sid), ack.ConversationID)
}

// awaitLifecycle 等某个对端名下那条会话进入指定生命周期状态。
func awaitLifecycle(t *testing.T, cli client.ProtobufConnection, sid int64, state string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var list wire.SessionListResult
		if err := callRig(t, cli, wire.MethodSessionList, nil, &list); err != nil {
			return false
		}
		for _, s := range list.Sessions {
			if s.ConversationID == convID(sid) {
				return s.LifecycleState == state
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond, "会话 %d 没有进入 %s", sid, state)
}

// awaitText 等某段正文实时到达并断言它,超时即失败(会话被推去了别处 / 挂起时就是
// 这个表现:客户端既没有错误也没有事件,只是永远收不到)。
//
// 看的是**预览流**:逐 token 的增量是预览帧,只走呈现出口、不进转录(转录里是合并
// 成块之后的那一份,而且要等 checkpoint)。「推送有没有落在这条连接上」问的正是
// 实时那一条。
func awaitText(t *testing.T, previews *previewLog, want string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(previews.joined(), want) },
		5*time.Second, 5*time.Millisecond,
		"timed out waiting for %q — the session's notifications never reached the connection that started it; got %q",
		want, previews.joined())
}

// TestIntegration_SecondConnOfSameDeviceDoesNotStealSessionNotifications 回归(评审在真
// 环境复现的其一):一台桌面端同时开多条**同指纹**的已认证连接 —— 连接池那条承载会话
// (chat_svc/remote_pool.go 的 remote.New(lease.Client())),设备监视心跳(watcher.go)与刷新探测
// (refresh.go)各占一条。按设备指纹解析推送目标时,后认证的心跳连接会把正在跑的会话的
// 通知整个抢走:daemon 侧推送「成功」,而发起会话的那条连接一条也收不到,没有错误、没有
// seq 跳号,会话永久卡住。
//
// 会话的推送目标必须是**发起该会话的那条连接**,同设备的其它连接接入不改变它。
func TestIntegration_SecondConnOfSameDeviceDoesNotStealSessionNotifications(t *testing.T) {
	gate := make(chan struct{})
	rig := bootGatedRig(t, &gatedBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	})

	events, _ := rig.startRun(t, 800)
	awaitText(t, rig.previews, "before") // 会话确实在跑,且推送落在发起它的这条连接上

	rig.connectSameDevice(t) // 心跳连接接入并**留着**
	close(gate)

	awaitText(t, rig.previews, "after")
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_SameDeviceConnClosingDoesNotSuspendRunningSession 回归(评审在真环境
// 复现的其二):同指纹的第二条连接**关闭**时,它的清理把正在用的那条从表里一并删掉 ——
// 之后会话的通知只落库、推不出去,客户端永久收不到东西。撤销必须按连接身份做,
// 一条与会话无关的连接来去不得影响会话的推送目标。
func TestIntegration_SameDeviceConnClosingDoesNotSuspendRunningSession(t *testing.T) {
	gate := make(chan struct{})
	rig := bootGatedRig(t, &gatedBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	})

	events, _ := rig.startRun(t, 801)
	awaitText(t, rig.previews, "before")

	second := rig.connectSameDevice(t)
	// 前提:rig 里此刻只有两条连接 —— 承载会话的那条(pair)与刚接入的第二条。基线变了
	// 就该在下面立刻报出来,而不是让断言继续按老数字猜。
	rig.d.conns.mu.Lock()
	before := len(rig.d.conns.live)
	rig.d.conns.mu.Unlock()
	require.Equalf(t, 2, before, "rig 里应只有会话连接与第二条同设备连接")
	require.NoError(t, second.Close())
	// 等 daemon 真的处理完这条连接的关闭(bindConn 的 Done 监视是异步的),否则用例会
	// 在「删掉了正主」之前就放行事件,复现不出这个时序。
	//
	// 判据是「表里只剩一条,且那一条还没关闭」,不是某个绝对条数:关闭清理还没跑时
	// live 照样是 2,拿 2 当成功条件会让用例在什么都没验的情况下通过(假绿)。
	// 0 条 = 清理把正主一起删了(正是本用例回归的缺陷),1 条但已关闭 = 留下的是一条
	// 死连接,同样说明清理挑错了对象。
	live, alive := -1, -1
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		rig.d.conns.mu.Lock()
		live, alive = len(rig.d.conns.live), 0
		for c := range rig.d.conns.live {
			select {
			case <-c.Done():
			default:
				alive++
			}
		}
		rig.d.conns.mu.Unlock()
		if live == 1 && alive == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	require.Equalf(t, 1, live,
		"daemon must drop the closed connection from its live table; 2 = 关闭清理没跑完, 0 = 连正在用的那条也被删了")
	require.Equalf(t, 1, alive, "表里留下的那条已经关闭 —— 清理挑错了对象")

	close(gate)

	awaitText(t, rig.previews, "after")
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_RejectedRuntimeCallDoesNotSeizeSessionOwnership 回归:接管的凭据是
// daemon **受理**了那条 runtime.*,不是「发出过」。认领跑在 handler 之前(runtime.run
// 一返回 fanout 就开始推,记晚了首批事件会丢),但 handler 拒了这一条时必须还原属主 ——
// 否则同指纹的另一条连接随便发一条会被拒的 runtime.*(会话 id 不存在于本 daemon、
// backend 不支持该能力、参数非法……)就能把正在跑的会话的推送整个抢过去:它不消费,
// 发起会话的那条从此一条也收不到,既没有错误也没有 seq 跳号 —— 正是本任务要消灭的那个
// 症状。
//
// 这里那条被拒的调用是「第二条连接对一条它从不拥有的会话发 runtime.abort」:第二条连接
// 的 bindConn 已经把 13 个 runtime.* 重新注册进共享 registry(rpc/registry.go 的 Register
// 是覆盖),所以 abort 派发到的是**它自己**那张空会话表的 RuntimeHandlers,解不出会话 →
// ErrNoActiveTurn。错误码一起钉住,免得哪天派发换了目标、拒绝的理由变了而用例照旧过。
func TestIntegration_RejectedRuntimeCallDoesNotSeizeSessionOwnership(t *testing.T) {
	gate := make(chan struct{})
	rig := bootGatedRig(t, &gatedBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	})

	events, _ := rig.startRun(t, 802)
	awaitText(t, rig.previews, "before")

	second := rig.connectSameDevice(t)
	var res map[string]any
	abortErr := callRig(t, second, wire.MethodAbort, map[string]any{"conversationId": convID(802)}, &res)
	require.Error(t, abortErr,
		"第二条连接的 handler 从不拥有 802 —— daemon 必须拒了这一条")
	var abortRPCErr *protorpc.Error
	require.ErrorAs(t, abortErr, &abortRPCErr)
	require.Equal(t, int32(wire.ErrCodeNoActiveTurn), abortRPCErr.Code,
		"拒绝的理由就是「这个 handler 解不出会话」")

	close(gate)

	awaitText(t, rig.previews, "after")
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_SameDeviceHeartbeatDoesNotStealRuntimeHandler 回归:一台桌面端同时握着
// 连接池租约 / 设备监视心跳等多条同指纹连接时,后接入的连接有自己的私有 registry,
// 不能覆盖发起会话那条连接的 RuntimeHandlers。工具审批仍须由原连接真正送到 waiter。
func TestIntegration_SameDeviceHeartbeatDoesNotStealRuntimeHandler(t *testing.T) {
	gate := make(chan struct{})
	be := &approvalBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	}
	rig := bootApprovalRig(t, be)

	// 会话跑在一条**带重挂能力**的桌面端 runtime 上(生产上 chat_svc 就这么接:
	// remote.New(lease.Client(), WithReconnect(...)))。连接自始至终是活的,重连端口
	// 只是让 callSession 的重挂重试生效 —— 真被调用就说明用例走错了路。
	rtConn := rig.connectSameDeviceProtobuf(t)
	rt := remote.New(rtConn,
		remote.WithConversationIDResolver(convID),
		remote.WithPreviewSink(rig.previews),
		remote.WithDaemonFingerprint(identity.DaemonFingerprint(rig.d.state.DaemonInstanceUUID)),
		remote.WithReconnect(remote.ReconnectFunc(func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			return nil, "", errors.New("连接一直是活的,这条用例不该触发重连")
		})),
	)
	t.Cleanup(func() { _ = rt.Close() })

	events, _ := rig.startRunOn(t, rt, 803)
	awaitText(t, rig.previews, "before") // 会话确实在跑,推送落在发起它的这条连接上

	// 设备监视心跳那条连接接入并留着；它的 bindConn 只改自己的私有 registry。
	rig.connectSameDevice(t)

	// 类型化 RPC 仍走发起会话的连接，必须落到原 RuntimeHandlers 并真正回答 waiter。
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, rt.SubmitToolPermission(ctx, 803, "p-0", true, false, ""))
	assert.Equal(t, []string{"p-0"}, be.deliveredIDs(),
		"后接入的同设备连接不得偷走原连接的 runtime handler")

	// 真 *remote.Runtime 也沿用同一连接直接送达，不应触发重挂。
	require.NoError(t, rt.SubmitToolPermission(ctx, 803, "p-1", true, false, ""))
	assert.Equal(t, []string{"p-0", "p-1"}, be.deliveredIDs(),
		"桌面端报了成功,waiter 就必须真的被回答 —— 这两件事分家就是那个永久挂死")

	close(gate)

	awaitText(t, rig.previews, "after")
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_ErrorCodeRehydration drives a control RPC against a backend
// that does NOT implement the corresponding sub-interface, asserting that the
// daemon returns ErrUnsupported, the wire layer maps it to a typed RPC error
// code -32012, and the *remote.Runtime client rehydrates it back to the
// sentinel for errors.Is. pacedBackendRunner implements Steerer + Aborter but
// NOT PermissionModeSetter, so SetPermissionMode is the test vehicle.
func TestIntegration_ErrorCodeRehydration(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		// Hold the turn open long enough for the SetPermissionMode RPC to be
		// dispatched against a still-live session.
		agentruntime.TextDelta{Text: "warming"},
		agentruntime.TextDelta{Text: " up"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 500)

	// SetPermissionMode racing with channel-close on a no-PM-setter backend
	// must return ErrUnsupported via the wire sentinel rehydrate path.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := rig.runner.SetPermissionMode(ctx, 500, "plan")
	require.Error(t, err)
	assert.ErrorIs(t, err, agentruntime.ErrUnsupported,
		"daemon ErrUnsupported must round-trip via wire code -32012 to client errors.Is")

	// Drain to keep harness clean.
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_MCPReverseTunnel 端到端验证内置工具 MCP 反向隧道(org/subagent/group/
// workflow 在远端 agentred 执行时可用):真 daemon + 真 WS + 真 *remote.Runtime。daemon 本机
// gateway 的 /mcp/ 隧道入口收到 CLI 子进程(此处用裸 HTTP 模拟)的请求后,经 WS
// MethodMCPProxy 反向请求回 desktop,desktop 用注入的 dispatcher 重放到本机真 gateway(此处
// 用 httptest 充当真 /mcp/* handler 的替身),应答原路返回。断言 path / 鉴权头 / body 全程
// 保真,且响应正确回流——这是 06023bb 反向隧道唯一被全链路覆盖的路径(其余各 seam 是单测)。
func TestIntegration_MCPReverseTunnel(t *testing.T) {
	// desktop 侧:httptest 充当 desktop 本机真 gateway(真 /mcp/org/ handler 的替身),
	// 记录隧道送达的请求,回一个 JSON-RPC 应答。
	var (
		gotPath, gotMethod, gotAuth string
		gotBody                     []byte
	)
	desktopGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod, gotAuth = r.URL.Path, r.Method, r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`))
	}))
	defer desktopGW.Close()

	// desktop 侧装配 dispatcher(就是 bootstrap.Init 里那条),把隧道请求重放到本机真
	// gateway。进程级全局,测后清空。
	remote.RegisterMCPProxyDispatcher(remote.NewLocalGatewayDispatcher(
		func() string { return desktopGW.URL }, desktopGW.Client()))
	t.Cleanup(func() { remote.RegisterMCPProxyDispatcher(nil) })

	// 真 daemon + 真 WS 客户端;remote.New(cli) 已在 rig 内注册 MethodMCPProxy 反向 handler。
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	// The rewritten local MCP URL identifies a real originating session.
	events, _ := rig.startRun(t, 601)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	// daemon 本机 gateway 的隧道入口(真机上 CLI 子进程被改写后打的就是这个 base)。
	base := rig.d.gateway.URL()
	require.NotEmpty(t, base, "daemon gateway must be running for the /mcp/ tunnel entry")

	// 模拟 daemon 上的 CLI 子进程:POST /mcp/org/,带 desktop 轮起手时签的 token。
	reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	httpReq, err := http.NewRequest(http.MethodPost, base+"/mcp/org/?peerFingerprint="+string(rigDeviceFingerprint)+"&conversationId="+convID(601), strings.NewReader(reqBody))
	require.NoError(t, err)
	httpReq.Header.Set("Authorization", "Bearer desktop-signed-tok")
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)

	// 1) desktop 应答原路回到「CLI」:状态码 / Content-Type / body 都还原。
	require.Equal(t, 200, resp.StatusCode)
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	require.Equal(t, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`, string(respBody))

	// 2) 请求经 WS 隧道送达 desktop gateway 时 path / method / 鉴权头 / body 全程保真。
	require.Equal(t, "/mcp/org/", gotPath)
	require.Equal(t, http.MethodPost, gotMethod)
	require.Equal(t, "Bearer desktop-signed-tok", gotAuth)
	require.Equal(t, reqBody, string(gotBody))
}

// TestIntegration_MCPReverseTunnel_NoDispatcher 覆盖 R17 的第三个失败点,也是唯一发生在
// **桌面端那一跳**的:连接仍然活着、隧道成功送达,失败在 desktop 本机重放那一步(未装配
// dispatcher)。它与 _NoTarget / _TargetLostMidCall 必须并存 —— 后两者失败在 daemon 侧,
// 合并任何一个都会让另一段全链路失去覆盖;尤其是「桌面端合成的应答经隧道原样回到 CLI」
// 这条,只有本例走全。
//
// 三个失败点对模型来说是同一件事(这次工具调用够不着发起端),所以答给 CLI 的形状也必须
// 一样:HTTP 200 + JSON-RPC error,而不是桌面端旧的
// `502 mcp proxy: desktop dispatcher unavailable` —— 那是 R17 禁止的裸非 2xx,只是产生在
// 更远的一跳上,daemon 原样透传后模型同样只拿到一句读不懂的基础设施错误。
func TestIntegration_MCPReverseTunnel_NoDispatcher(t *testing.T) {
	// 显式清空 dispatcher(remote 包进程级全局),并在测后保持清空。
	remote.RegisterMCPProxyDispatcher(nil)
	t.Cleanup(func() { remote.RegisterMCPProxyDispatcher(nil) })

	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	base := rig.d.gateway.URL()
	require.NotEmpty(t, base)

	httpReq, err := http.NewRequest(http.MethodPost, base+"/mcp/org/",
		strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"org_get"}}`))
	require.NoError(t, err)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)

	// 不是裸 502:HTTP 200 + JSON-RPC error,id 对得上,body 里装的是模型能读懂的话。
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	var rpcResp struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(respBody, &rpcResp))
	require.Equal(t, json.RawMessage("7"), rpcResp.ID)
	require.NotNil(t, rpcResp.Error, "must be a JSON-RPC error the LLM can read, not a bare transport failure")
	assert.Contains(t, rpcResp.Error.Message, "org")
	assert.Contains(t, rpcResp.Error.Message, "offline")
	assert.Contains(t, rpcResp.Error.Message, "do not retry")
	assert.NotContains(t, string(respBody), "mcp proxy:", "must not leak the old bare-502 wording")

	// 「不打挂连接」是本例名字里的承诺,直接验:同一条 RPC 连接此后仍可正常应答。
	var list wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &list),
		"a tunnel-level tool error must not take the RPC connection down with it")
}

// TestIntegration_MCPReverseTunnel_NoTarget 覆盖 R17:发起会话的桌面端彻底断开(daemon
// 无法为 URL 中那对 (peerFingerprint, sessionId) 解出活连接)时,daemon 本机 /mcp/ 隧道入口不能把裸 503
// 答回 CLI 子进程的 MCP 客户端——非 2xx 状态码会让 MCP-over-HTTP 客户端把整个应答当传输层
// 故障丢弃,body 里的话模型永远读不到。必须换成 HTTP 200 包一个 JSON-RPC error,是 MCP
// 客户端读作"这次工具调用失败了"的那个形状,措辞点名哪个能力不可用、说明它依赖发起端在线、
// 且不要重试。
//
// 同时钉住 R4/R17 合在一起的效果:会话本身完全不受隧道无目标影响——断连发生在一轮执行
// 中途,隧道报错之后这一轮仍然照常跑完、落到 idle,而不是被这条路径顺手挂起或打断。
//
// 上面的 TestIntegration_MCPReverseTunnel_NoDispatcher 用一条**仍然存活**的连接、清空
// desktop 侧 dispatcher 来触发 502——那是 handleMCPProxy 自己的兜底,走的是隧道成功
// 送达之后 desktop 本机重放失败,和这里"隧道压根没有目标连接"是两个不同的失败点,
// 覆盖不了 R17;反过来本例也覆盖不了它,两个都得留着。
func TestIntegration_MCPReverseTunnel_NoTarget(t *testing.T) {
	gate := make(chan struct{})
	rig := bootGatedRig(t, &gatedBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	})

	_, _ = rig.startRun(t, 950)
	awaitText(t, rig.previews, "before") // 会话确实在跑

	base := rig.d.gateway.URL()
	require.NotEmpty(t, base)

	// 断开承载会话的 Protobuf 连接,并等 daemon 真的把它从活连接表里摘掉(bindConn 的
	// Done 监视是异步的)——否则隧道可能还打在一条将死未死的连接上,复现不出"无目标"。
	require.NoError(t, rig.proto.Close())
	require.Eventually(t, func() bool {
		rig.d.conns.mu.Lock()
		defer rig.d.conns.mu.Unlock()
		return len(rig.d.conns.live) == 0
	}, 5*time.Second, 10*time.Millisecond, "daemon must drop the session-owning connection from its live table")

	// daemon 上的 CLI 子进程此刻调一个内置工具:隧道无目标。
	reqBody := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"org_get"}}`
	httpReq, err := http.NewRequest(http.MethodPost, base+"/mcp/org/", strings.NewReader(reqBody))
	require.NoError(t, err)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)

	// 不是裸 503:HTTP 200 + JSON-RPC error,id 对得上,body 里装的是模型能读懂的话。
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var rpcResp struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(respBody, &rpcResp))
	require.Equal(t, json.RawMessage("7"), rpcResp.ID)
	require.NotNil(t, rpcResp.Error, "must be a JSON-RPC error the LLM can read, not a bare transport failure")
	assert.Contains(t, rpcResp.Error.Message, "org")
	assert.Contains(t, rpcResp.Error.Message, "offline")
	assert.Contains(t, rpcResp.Error.Message, "do not retry")
	assert.NotContains(t, string(respBody), "503", "must not leak the old bare-503 wording")

	// 会话不因为隧道报错而中止:放行剩下的事件,这一轮必须照常跑完。
	close(gate)

	// 此刻用于 startRun 的那条连接已经关了(remote.Runtime 的断连 UX 会给它注
	// ErrDaemonDisconnected 并 close events——这与"daemon 侧会话有没有继续跑"是两回事),
	// 所以改用同设备的新连接把这条会话的日志拉出来,直接验 daemon 侧的事实:这一轮必须
	// 落到 idle,而不是卡在 running / 被打断。
	second := rig.connectSameDevice(t)
	require.Eventually(t, func() bool {
		var list wire.SessionListResult
		require.NoError(t, callRig(t, second, wire.MethodSessionList, nil, &list))
		for _, s := range list.Sessions {
			if s.ConversationID == convID(950) {
				return s.LifecycleState == wire.SessionLifecycleIdle
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "session must reach idle after the tunnel error, not be aborted or left running")
}

// TestIntegration_MCPReverseTunnel_TargetLostMidCall 覆盖 R17 的另一个失败点:目标
// 在隧道调用**途中**没了。请求已经经 WS 送到桌面端,桌面端还没答就死了(这里用它在
// dispatcher 里关掉自己的连接来复现进程被杀 / 链路被 RST),daemon 侧等应答的那次
// Call 拿到 rpc.ErrConnClosed。
//
// 它与上面两个用例是第三个失败点,三个都得留着:_NoDispatcher 是隧道成功送达、桌面端
// 本机重放失败(状态码装在 MCPProxyResponse 里原路回流);_NoTarget 是发请求之前就解不
// 出目标;本例是解出了目标、请求也发出去了,回程才断。对模型来说后两者是同一件事
// ——发起端不在线——所以答给 CLI 的形状必须一样:HTTP 200 + JSON-RPC error,而不是真机
// 上复现到的 `502 text/plain: mcp tunnel: rpc: connection closed`。
func TestIntegration_MCPReverseTunnel_TargetLostMidCall(t *testing.T) {
	var (
		rig   *pairedTestRig
		ready = make(chan struct{})
	)
	// 桌面端在收到隧道请求后、答复之前死掉:关掉自己这条连接,应答永远回不去。
	remote.RegisterMCPProxyDispatcher(func(_ context.Context, _ wire.MCPProxyRequest) (wire.MCPProxyResponse, error) {
		<-ready
		_ = rig.cli.Close()
		return wire.MCPProxyResponse{}, errors.New("desktop died mid-call")
	})
	t.Cleanup(func() { remote.RegisterMCPProxyDispatcher(nil) })

	rig = bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	close(ready)

	base := rig.d.gateway.URL()
	require.NotEmpty(t, base)

	reqBody := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"org_get"}}`
	httpReq, err := http.NewRequest(http.MethodPost, base+"/mcp/org/", strings.NewReader(reqBody))
	require.NoError(t, err)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(httpReq)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(resp.Body)

	// 不是裸 502:HTTP 200 + JSON-RPC error,id 对得上,body 里装的是模型能读懂的话。
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var rpcResp struct {
		ID    json.RawMessage `json:"id"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(respBody, &rpcResp))
	require.Equal(t, json.RawMessage("7"), rpcResp.ID)
	require.NotNil(t, rpcResp.Error, "must be a JSON-RPC error the LLM can read, not a bare transport failure")
	assert.Contains(t, rpcResp.Error.Message, "org")
	assert.Contains(t, rpcResp.Error.Message, "offline")
	assert.Contains(t, rpcResp.Error.Message, "do not retry")
	assert.NotContains(t, string(respBody), "rpc: connection closed",
		"传输层错误原文不该糊到模型脸上")
}

// rigSkillDisc 替身发现器,供 skills.list 集成测试在 daemon 侧换上,免依赖真实 claude。
type rigSkillDisc struct{ packs []agentskill.SkillPack }

func (d rigSkillDisc) Discover(_ context.Context, _ agentskill.DiscoverQuery) ([]agentskill.SkillPack, error) {
	return d.packs, nil
}

// TestIntegration_SkillsList 端到端验证 skills.list:真 daemon + 真 WS + paired client。
// daemon 侧换上替身发现器(daemon 与测试同进程,共享 agentskill 全局注册表),paired
// client 调 skills.list,断言 daemon 本机已装技能包经 RPC 原样回传 —— 远端 agent 配
// per-agent 技能时,desktop 据此展 daemon 真实可用集(而非 desktop 本地的)。
func TestIntegration_SkillsList(t *testing.T) {
	want := []agentskill.SkillPack{
		{ID: "superpowers@claude-plugins-official", Name: "superpowers", Installed: true, Source: agentskill.SourceInstalled, GloballyEnabled: true},
		{ID: "opsctl@opskat", Name: "opsctl", Installed: true, Source: agentskill.SourceInstalled},
	}
	restore := agentskill.SwapDiscovererForTest(engine_profile_entity.TypeClaudeCode, rigSkillDisc{packs: want})
	t.Cleanup(restore)
	// daemon 本机 CLI 路径解析换成桩,免依赖宿主 PATH(替身发现器不消费它,这里仅求确定性)。
	handlers.SetResolveCLIPathFunc(func(string) (string, bool, error) { return "/daemon/bin/claude", true, nil })
	t.Cleanup(handlers.ResetResolveCLIPathFunc)

	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})

	var resp handlers.SkillsListResult
	require.NoError(t, callRig(t, rig.cli, "skills.list",
		handlers.SkillsListParams{BackendType: "claudecode"}, &resp))

	require.Len(t, resp.Packs, 2)
	require.Equal(t, "superpowers@claude-plugins-official", resp.Packs[0].ID)
	require.True(t, resp.Packs[0].GloballyEnabled)
	require.Equal(t, "opsctl@opskat", resp.Packs[1].ID)
}

// TestIntegration_SkillsCatalog 端到端验证 skills.catalog:浏览器控制台配一档执行
// 目标的技能时,靠它替掉「手打 skill id」——问的是**这台机器上**装了什么,答的是
// 一份能直接渲染的目录(已装 + 推荐,逐行标注这一档授权了没有)。
func TestIntegration_SkillsCatalog(t *testing.T) {
	restore := agentskill.SwapDiscovererForTest(engine_profile_entity.TypeClaudeCode, rigSkillDisc{packs: []agentskill.SkillPack{
		{
			ID: "superpowers@claude-plugins-official", Name: "superpowers",
			Description: "TDD 与头脑风暴", Skills: []string{"brainstorming"},
			Installed: true, Source: agentskill.SourceInstalled, GloballyEnabled: true,
		},
	}})
	t.Cleanup(restore)
	handlers.SetResolveCLIPathFunc(func(string) (string, bool, error) { return "/daemon/bin/claude", true, nil })
	t.Cleanup(handlers.ResetResolveCLIPathFunc)

	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})

	var resp wire.SkillCatalogResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSkillsCatalog, wire.SkillCatalogParams{
		BackendType: "claudecode",
		Authorized:  []wire.SkillAuthorization{{ID: "superpowers@claude-plugins-official", Enabled: true}},
	}, &resp))

	require.Equal(t, wire.SkillDiscoveryOK, resp.Discovery)
	byID := map[string]wire.SkillPackSummary{}
	for _, p := range resp.Packs {
		byID[p.ID] = p
	}
	got := byID["superpowers@claude-plugins-official"]
	require.Equal(t, "superpowers", got.Name)
	require.Equal(t, []string{"brainstorming"}, got.Skills)
	require.True(t, got.Installed)
	require.True(t, got.Enabled, "请求里带的那一档授权必须原样落回目录")
	require.True(t, got.GloballyEnabled)
}

func TestIntegration_HealthPing(t *testing.T) {
	d, stop := startTestDaemon(t)
	defer stop()

	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	d.mu.RLock()
	serverURL := d.lan.URL()
	d.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 已鉴权的客户端：auth.pair 后调 health.ping。
	c, err := client.DialProtobuf(ctx, client.Options{URL: serverURL})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	pairResp, err := c.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-mac", DeviceFingerprint: "sha256:test-health"})
	require.NoError(t, err)
	require.NotEmpty(t, pairResp.GetDeviceToken())

	// health.ping returns instanceUUID + serverTimeMs。
	pingRes, err := protorpc.CallMethod(ctx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING), &agentrewire.HealthPingRequest{}, func() *agentrewire.HealthPingResponse { return &agentrewire.HealthPingResponse{} })
	require.NoError(t, err)
	assert.NotEmpty(t, pingRes.GetInstanceUuid())
	assert.Greater(t, pingRes.GetServerTimeMs(), int64(0))

	// health.ping requires auth: 未鉴权的裸连接必须返回 -32001。
	raw, err := client.DialProtobuf(ctx, client.Options{URL: serverURL})
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()

	_, err = protorpc.CallMethod(ctx, raw.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_HEALTH_PING), &agentrewire.HealthPingRequest{}, func() *agentrewire.HealthPingResponse { return &agentrewire.HealthPingResponse{} })
	require.Error(t, err, "health.ping must be rejected without auth")
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(-32001), rpcErr.Code)
}

// TestIntegration_CCUsage 验证 claudecode.usage RPC 注册成功、走过 auth 鉴权、
// 并把 CCUsageFetcher 注入的结果正确序列化回客户端。
// (test 名故意保持短:macOS 单元 socket 路径上限 104 字节,t.TempDir 已经吃掉很多)
func TestIntegration_CCUsage(t *testing.T) {
	fableResetsAt := time.UnixMilli(1_790_000_000_000)
	stub := func(_ context.Context) (*ccoauth.RateLimits, error) {
		return &ccoauth.RateLimits{FiveHourPercent: new(73.0), WeeklyPercent: 25, ModelWeekly: []ccoauth.ModelWeeklyLimit{
			{Model: "Fable", Percent: 4, ResetsAt: &fableResetsAt},
		}}, nil
	}
	dir := t.TempDir()
	d, err := New(Options{
		DataDir:        dir,
		LANHost:        "127.0.0.1",
		LANPort:        0,
		CCUsageFetcher: stub,
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	defer func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	}()
	require.Eventually(t, func() bool {
		select {
		case e := <-errCh:
			t.Logf("daemon Run exited early: %v", e)
			errCh <- e
			return false
		default:
		}
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)

	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	d.mu.RLock()
	serverURL := d.lan.URL()
	d.mu.RUnlock()

	callCtx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer ccancel()

	c, err := client.DialProtobuf(callCtx, client.Options{URL: serverURL})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	_, err = c.AuthPair(callCtx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-cc", DeviceFingerprint: "sha256:test-ccusage"})
	require.NoError(t, err)

	got, err := protorpc.CallMethod(callCtx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_CLAUDE_CODE_USAGE), &agentrewire.ClaudeCodeUsageRequest{}, func() *agentrewire.ClaudeCodeUsageResponse { return &agentrewire.ClaudeCodeUsageResponse{} })
	require.NoError(t, err)
	assert.Equal(t, "ok", got.GetReason())
	require.NotNil(t, got.GetData())
	assert.Equal(t, float64(73), got.GetData().GetFiveHourPercent())
	assert.Equal(t, float64(25), got.GetData().GetWeeklyPercent())
	require.Len(t, got.GetData().GetModelWeekly(), 1)
	assert.Equal(t, "Fable", got.GetData().GetModelWeekly()[0].GetModel())
	assert.Equal(t, float64(4), got.GetData().GetModelWeekly()[0].GetPercent())
	assert.Equal(t, int64(1_790_000_000_000), got.GetData().GetModelWeekly()[0].GetResetsAtMs())

	// 鉴权门禁:裸连接(未 auth.pair)必须被拒,统一 -32001。
	raw, err := client.DialProtobuf(callCtx, client.Options{URL: serverURL})
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	_, err = protorpc.CallMethod(callCtx, raw.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_CLAUDE_CODE_USAGE), &agentrewire.ClaudeCodeUsageRequest{}, func() *agentrewire.ClaudeCodeUsageResponse { return &agentrewire.ClaudeCodeUsageResponse{} })
	require.Error(t, err)
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(-32001), rpcErr.Code)
}

// writeSelfSignedPair generates a self-signed ECDSA cert/key in t.TempDir
// and returns their paths. Duplicated from rpc/transport_lan_test.go to
// keep test imports trivial; for MVP this 30-line duplication is fine.
func writeSelfSignedPair(t *testing.T, host string) (certPath, keyPath, certPEM string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP(host)},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)

	dir := t.TempDir()
	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")

	certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NotNil(t, certBytes)
	require.NoError(t, os.WriteFile(certPath, certBytes, 0o600))

	kb, err := x509.MarshalECPrivateKey(priv)
	require.NoError(t, err)
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	require.NotNil(t, keyBytes)
	require.NoError(t, os.WriteFile(keyPath, keyBytes, 0o600))
	certPEM = string(certBytes)
	return
}

func TestIntegration_CLIResolvePath(t *testing.T) {
	// 注入 fake resolve fn 让远端不依赖宿主 PATH 状态。
	handlers.SetResolveCLIPathFunc(func(backendType string) (string, bool, error) {
		require.Equal(t, "claudecode", backendType)
		return "/fake/remote/bin/claude", true, nil
	})
	t.Cleanup(handlers.ResetResolveCLIPathFunc)

	// 用 os.MkdirTemp 短前缀,避免 t.TempDir() 长测试名超过 macOS 104 字节 unix socket 限制。
	dir, err := os.MkdirTemp("", "ard-cli")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d, err := New(Options{
		DataDir: dir,
		LANHost: "127.0.0.1",
		LANPort: 0,
	})
	require.NoError(t, err)
	dCtx, dCancel := context.WithCancel(context.Background())
	dErrCh := make(chan error, 1)
	go func() { dErrCh <- d.Run(dCtx) }()
	require.Eventually(t, func() bool {
		d.mu.RLock()
		ready := d.lan != nil && d.lan.Addr() != ""
		d.mu.RUnlock()
		return ready
	}, 2*time.Second, 10*time.Millisecond)
	t.Cleanup(func() {
		dCancel()
		awaitDaemonStopped(t, dErrCh)
	})

	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	pairResp, err := c.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "test-mac", DeviceFingerprint: "sha256:test-device"})
	require.NoError(t, err)
	require.NotEmpty(t, pairResp.GetDeviceToken())

	resp, err := protorpc.CallMethod(ctx, c.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_CLI_RESOLVE_PATH), &agentrewire.CLIResolvePathRequest{Type: "claudecode"}, func() *agentrewire.CLIResolvePathResponse { return &agentrewire.CLIResolvePathResponse{} })
	require.NoError(t, err)
	assert.Equal(t, "/fake/remote/bin/claude", resp.Path)
	assert.True(t, resp.Found)
}

// ── 断连重连的补齐族(会话清单 / 增量拉取 / 待决策查询 / 显式接管)──────────
//
// 真 daemon + 真 ws + 真 client,先例 TestIntegration_RemoteRuntime_EventRoundTrip。
// 这一族是客户端重连后的第一站,所以每个用例都以「客户端视角能不能靠它把自己接回来」
// 为断言,而不是内部状态。

// callRig 在 rig 的那条已配对连接上发一次 RPC。
func callRig(t *testing.T, cli client.ProtobufConnection, method string, params, result any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if method == wire.MethodRun {
		request, err := protowire.RunRequestToProto(params.(wire.RunParams))
		if err != nil {
			return err
		}
		response, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), request, func() *agentrewire.RuntimeRunResponse { return &agentrewire.RuntimeRunResponse{} })
		if err != nil {
			return err
		}
		*(result.(*wire.RunAck)) = wire.RunAck{ConversationID: response.GetConversationId(), ProviderSessionID: response.GetProviderSessionId(), LaunchPermissionMode: response.GetLaunchPermissionMode(), ProviderFallbackKey: response.GetProviderFallbackKey()}
		return nil
	}
	if method == "workspacefs.readFile" {
		value := params.(workspacefswire.ReadFileReq)
		response, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE), &agentrewire.WorkspaceFsReadFileRequest{Root: value.Root, RelPath: value.RelPath}, func() *agentrewire.WorkspaceFsReadFileResponse { return &agentrewire.WorkspaceFsReadFileResponse{} })
		if err != nil {
			return err
		}
		*(result.(*workspacefswire.ReadFileResp)) = protowire.WorkspaceReadFileResponseFromProto(response)
		return nil
	}
	if method == "workspacefs.listDir" {
		value := params.(workspacefswire.ListDirReq)
		response, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR), &agentrewire.WorkspaceFsListDirRequest{Root: value.Root, RelPath: value.RelPath}, func() *agentrewire.WorkspaceFsListDirResponse { return &agentrewire.WorkspaceFsListDirResponse{} })
		if err != nil {
			return err
		}
		out := workspacefswire.ListDirResp{Path: response.GetPath(), Truncated: response.GetTruncated()}
		for _, entry := range response.GetEntries() {
			out.Entries = append(out.Entries, workspacefswire.Entry{Name: entry.GetName(), IsDir: entry.GetIsDir(), Size: entry.GetSize(), ModTime: entry.GetModTime(), Symlink: entry.GetSymlink()})
		}
		*(result.(*workspacefswire.ListDirResp)) = out
		return nil
	}
	if method == wire.MethodSessionPull {
		value := params.(wire.SessionPullParams)
		response, err := protorpc.CallMethod(ctx, cli.Conn(), uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL), &agentrewire.SessionPullRequest{ConversationId: value.ConversationID, PeerFingerprint: string(value.PeerFingerprint), Cursor: value.Cursor, Limit: int32(value.Limit)}, func() *agentrewire.SessionPullResponse { return &agentrewire.SessionPullResponse{} })
		if err != nil {
			return err
		}
		out := wire.SessionPullResult{Cursor: response.GetCursor(), HasMore: response.GetHasMore(), OldestSeq: response.GetOldestSeq()}
		for _, entry := range response.GetNotifications() {
			encoded, err := proto.Marshal(entry.GetPayload())
			if err != nil {
				return err
			}
			notification, err := protowire.DecodeNotification(encoded)
			if err != nil {
				return err
			}
			protowire.SetNotificationSeq(notification, entry.GetSeq())
			method, value, err := protowire.ProtoNotificationToWire(notification)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			out.Notifications = append(out.Notifications, wire.DurableNotification{Seq: entry.GetSeq(), Method: method, Params: raw})
		}
		*(result.(*wire.SessionPullResult)) = out
		return nil
	}
	methodID, request, response, ok := integrationProtoMethod(method)
	if !ok {
		return fmt.Errorf("integration test has no Protobuf mapping for %q", method)
	}
	if params != nil {
		data, err := json.Marshal(params)
		if err != nil {
			return err
		}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, request); err != nil {
			return err
		}
	}
	if err := protorpc.CallMessage(ctx, cli.Conn(), methodID, request, response); err != nil {
		return err
	}
	data, err := protojson.Marshal(response)
	if err != nil {
		return err
	}
	data = normalizeProtoJSONNumbers(data)
	return json.Unmarshal(data, result)
}

func normalizeProtoJSONNumbers(data []byte) []byte {
	var value any
	if json.Unmarshal(data, &value) != nil {
		return data
	}
	var visit func(any) any
	visit = func(current any) any {
		switch typed := current.(type) {
		case map[string]any:
			for key, item := range typed {
				typed[key] = visit(item)
			}
		case []any:
			for index, item := range typed {
				typed[index] = visit(item)
			}
		case string:
			if number, err := strconv.ParseInt(typed, 10, 64); err == nil {
				return number
			}
		}
		return current
	}
	normalized, err := json.Marshal(visit(value))
	if err != nil {
		return data
	}
	return normalized
}

func integrationProtoMethod(method string) (uint32, proto.Message, proto.Message, bool) {
	switch method {
	case wire.MethodRun:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN), &agentrewire.RuntimeRunRequest{}, &agentrewire.RuntimeRunResponse{}, true
	case wire.MethodAbort:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_ABORT), &agentrewire.RuntimeAbortRequest{}, &agentrewire.RuntimeAbortResponse{}, true
	case wire.MethodSubmitToolPermission:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_SUBMIT_TOOL_PERMISSION), &agentrewire.RuntimeSubmitToolPermissionRequest{}, &agentrewire.PeerSessionControlResponse{}, true
	case wire.MethodSessionList:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST), &agentrewire.SessionListRequest{}, &agentrewire.SessionListResponse{}, true
	case wire.MethodSessionAttach:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH), &agentrewire.SessionAttachRequest{}, &agentrewire.SessionAttachResponse{}, true
	case wire.MethodSessionPull:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL), &agentrewire.SessionPullRequest{}, &agentrewire.SessionPullResponse{}, true
	case wire.MethodSessionPendingWaiters:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS), &agentrewire.SessionPendingWaitersRequest{}, &agentrewire.SessionPendingWaitersResponse{}, true
	case wire.MethodSessionDelete:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE), &agentrewire.SessionDeleteRequest{}, &agentrewire.SessionDeleteResponse{}, true
	case "workspacefs.listDir":
		return uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR), &agentrewire.WorkspaceFsListDirRequest{}, &agentrewire.WorkspaceFsListDirResponse{}, true
	case "workspacefs.readFile":
		return uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_READ_FILE), &agentrewire.WorkspaceFsReadFileRequest{}, &agentrewire.WorkspaceFsReadFileResponse{}, true
	case "workspacefs.searchFiles":
		return uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES), &agentrewire.WorkspaceFsSearchFilesRequest{}, &agentrewire.WorkspaceFsSearchFilesResponse{}, true
	case wire.MethodSkillsCatalog:
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_CATALOG), &agentrewire.SkillCatalogRequest{}, &agentrewire.SkillCatalogResponse{}, true
	case "skills.list":
		return uint32(agentrewire.RpcMethod_RPC_METHOD_SKILLS_LIST), &agentrewire.SkillsListRequest{}, &agentrewire.SkillsListResponse{}, true
	default:
		return 0, nil, nil, false
	}
}

// pairSecondDevice 再配对一台**不同指纹**的设备,并返回它自己的连接。R16 的范围断言
// 需要一个真正的第二对端 —— 同指纹的第二条连接(connectSameDevice)是同一个对端。
func pairSecondDevice(t *testing.T, d *Daemon, fingerprint string) *client.ProtobufClient {
	t.Helper()
	pairBody := readLocalPair(t, d)
	code, _ := pairBody["code"].(string)
	require.Len(t, code, 6)

	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	pairResp, err := cli.AuthPair(ctx, &agentrewire.AuthPairRequest{Code: code, DeviceName: "other-mac", DeviceFingerprint: fingerprint})
	require.NoError(t, err)
	require.NotEmpty(t, pairResp.GetDeviceToken())
	return cli
}

// mintAccountCredential 为一个具名对端铸一枚该账号的凭据。凭据是不透明的:它指谁、
// 对端身份是什么,全由 server 的核验端点说了算(H1),daemon 自己读不出任何东西 ——
// 因此「两个不同对端」在测试里也必须是两枚不同的凭据。
type mintAccountCredential func(peerFingerprint string) string

// fakeAccountService 是 agentre-server 核验端点(POST /v1/credentials/introspect)的
// 测试替身:只认它签过的不透明凭据,只接受它当前认可的那枚接收方自己的 Bearer。
type fakeAccountService struct {
	mu             sync.Mutex
	bearer         string
	credentials    map[string]fakeIntrospection
	introspections atomic.Int32
}

type fakeIntrospection struct {
	AccountID       string `json:"account_id"`
	DeviceID        int64  `json:"device_id"`
	Kind            string `json:"kind"`
	PeerFingerprint string `json:"peer_fingerprint"`
	ExpiresIn       int    `json:"expires_in"`
}

func newFakeAccountService(receiverBearer string) *fakeAccountService {
	return &fakeAccountService{bearer: receiverBearer, credentials: map[string]fakeIntrospection{}}
}

func (s *fakeAccountService) mint(accountID, peerFingerprint string) string {
	return s.mintKind(accountID, peerFingerprint, "desktop")
}

// mintKind 铸一枚指定类型的凭据:desktop 设备令牌、浏览器票据 relay_client、server 自用
// 的 server_mirror —— 自动直连只对第一种下发。
func (s *fakeAccountService) mintKind(accountID, peerFingerprint, kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	credential := fmt.Sprintf("opaque-credential-%d", len(s.credentials)+1)
	s.credentials[credential] = fakeIntrospection{
		AccountID: accountID, DeviceID: int64(len(s.credentials) + 1), Kind: kind,
		PeerFingerprint: peerFingerprint, ExpiresIn: 900,
	}
	return credential
}

// serveIntrospect 答核验端点并返回 true;别的路径原样返回 false 交给调用方。
func (s *fakeAccountService) serveIntrospect(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != "/v1/credentials/introspect" {
		return false
	}
	s.introspections.Add(1)
	s.mu.Lock()
	bearer := s.bearer
	s.mu.Unlock()
	if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+bearer {
		http.Error(w, `{"code":401,"msg":"unauthorized"}`, http.StatusUnauthorized)
		return true
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"code":400,"msg":"bad request"}`, http.StatusBadRequest)
		return true
	}
	s.mu.Lock()
	found, ok := s.credentials[body.Token]
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":10401,"msg":"credential invalid"}`))
		return true
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": found})
	return true
}

func loginDaemonForIntegration(t *testing.T, d *Daemon, accountID string) mintAccountCredential {
	t.Helper()
	accounts, _ := accountServerForIntegration(t, d, accountID)
	return func(peerFingerprint string) string {
		return accounts.mint(accountID, peerFingerprint)
	}
}

// accountServerForIntegration 把 daemon 登录进 accountID,并交回它背后那台假的账号
// server —— 自动直连的用例要铸别的设备类型的凭据,还要把 server 停掉。
func accountServerForIntegration(t *testing.T, d *Daemon, accountID string) (*fakeAccountService, *httptest.Server) {
	t.Helper()
	accounts := newFakeAccountService("integration-device-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !accounts.serveIntrospect(w, r) {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	d.state.Login(accountID, state.AccountCredential{AccessToken: "integration-device-token"})
	d.state.Mutate(func(s *state.State) { s.AccountServerURL = server.URL })
	require.NoError(t, d.state.Save())
	return accounts, server
}

// accountDeliveryForIntegration 以一枚账号凭据经 LAN 的 ws 地址完成一次 auth.account,
// 交回应答(其中带不带自动直连的下发内容正是用例要看的),然后断开。
func accountDeliveryForIntegration(t *testing.T, d *Daemon, credential string) *agentrewire.AuthAccountResponse {
	t.Helper()
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	response, err := cli.AuthAccount(ctx, &agentrewire.AuthAccountRequest{Credential: credential})
	require.NoError(t, err)
	require.True(t, response.GetOk())
	return response
}

// directClientForIntegration 按桌面端的做法走自动直连:对下发的 wss 地址固定下发的
// 证书,再出示下发的本地直连凭据。
func directClientForIntegration(t *testing.T, url, certPEM, credential string) (*client.ProtobufClient, *agentrewire.AuthDirectResponse, error) {
	t.Helper()
	cfg, err := client.BuildTLSConfig(client.TLSPinCert, certPEM)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url, TLSConfig: cfg})
	require.NoError(t, err, "the delivered certificate pins the delivered address")
	t.Cleanup(func() { _ = cli.Close() })
	response, err := cli.AuthDirect(ctx, &agentrewire.AuthDirectRequest{Credential: credential})
	return cli, response, err
}

func requireCredentialRejected(t *testing.T, err error) {
	t.Helper()
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, rpcerror.CodeUnauthorized, rpcErr.Code)
}

func liveDirectEndpoint(d *Daemon) ([]string, string) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lan.DirectURLs(), d.lan.CertificatePEM()
}

// D3 + D8:桌面端在 server 可达时经 auth.account 拿到下发内容;server 停掉之后,两台
// 桌面端各自对下发地址固定证书、出示本地直连凭据完成 auth.direct —— 不访问 server,
// 得到与中转 auth.account 相同的对端指纹与账号身份:一台起的会话被另一台接管并回答
// 待决策,已不是属主的发起端仍从扇出里看到它被解决(扇出只认同账号的连接)。
func TestIntegration_AutoDirect_GivenDesktopsHoldTheirDelivery_WhenTheAccountServerIsDown_ThenAuthDirectCarriesTheAccountIdentityThroughFanOut(t *testing.T) {
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &twoClientApprovalRunner{}))
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootDirectRigInDir(t, dir)
	const accountID = "account-42"
	accounts, server := accountServerForIntegration(t, rig.d, accountID)
	const desk1, desk2 = "sha256:direct-desk-1", "sha256:direct-desk-2"
	delivery1 := accountDeliveryForIntegration(t, rig.d, accounts.mint(accountID, desk1))
	delivery2 := accountDeliveryForIntegration(t, rig.d, accounts.mint(accountID, desk2))

	urls, certPEM := liveDirectEndpoint(rig.d)
	require.NotEmpty(t, urls)
	assert.Equal(t, urls, delivery1.GetDirectUrls(), "the delivery names the daemon's current wss addresses")
	assert.Equal(t, certPEM, delivery1.GetTlsCertPem(), "and the certificate those addresses present")
	require.NotEmpty(t, delivery1.GetDirectCredential())
	require.NotEmpty(t, delivery2.GetDirectCredential())
	assert.NotEqual(t, delivery1.GetDirectCredential(), delivery2.GetDirectCredential(), "each desktop gets its own credential")

	server.Close()
	introspectionsBefore := accounts.introspections.Load()

	direct1, response1, err := directClientForIntegration(t, delivery1.GetDirectUrls()[0], delivery1.GetTlsCertPem(), delivery1.GetDirectCredential())
	require.NoError(t, err, "auth.direct succeeds with the account server unreachable")
	assert.True(t, response1.GetOk())
	assert.Equal(t, desk1, response1.GetPeerFingerprint(), "the same peer identity auth.account assigned")
	assert.Equal(t, desk1, direct1.SelfFingerprint())
	direct2, _, err := directClientForIntegration(t, delivery2.GetDirectUrls()[0], delivery2.GetTlsCertPem(), delivery2.GetDirectCredential())
	require.NoError(t, err)

	frames1 := subscribeEventFrames(t, direct1)
	frames2 := subscribeEventFrames(t, direct2)
	startRunAs(t, direct1, rig.dir, 601, "offline-direct")
	awaitEventOfType[agentruntime.ToolPermissionRequest](t, frames1, convID(601), "发起会话的那条直连")

	var attached wire.SessionAttachResult
	require.NoError(t, callRig(t, direct2, wire.MethodSessionAttach, wire.SessionAttachParams{
		ConversationID: convID(601), PeerFingerprint: desk1,
	}, &attached), "an account-level operation on another desktop's session")
	var ok wire.OK
	require.NoError(t, callRig(t, direct2, wire.MethodSubmitToolPermission, wire.SubmitToolPermissionParams{
		ConversationID: convID(601), PeerFingerprint: desk1, RequestID: twoClientRequestID, Allow: true,
	}, &ok))
	awaitEventOfType[agentruntime.ToolPermissionResolved](t, frames2, convID(601), "回答的那一方")
	awaitEventOfType[agentruntime.ToolPermissionResolved](t, frames1, convID(601),
		"已不是属主的发起端必须经扇出看到这条待决策被解决")
	awaitLifecycle(t, direct1, 601, wire.SessionLifecycleIdle)

	assert.Equal(t, introspectionsBefore, accounts.introspections.Load(), "auth.direct never asked the account server")
}

// D3 + D4:只有桌面端的账号握手带下发内容并记账;daemon 重启(端口换了)之后同一台
// 桌面端再握手,凭据沿用重启前落盘的那一张,地址取此刻的值。
func TestIntegration_AutoDirect_GivenAccountHandshakes_ThenOnlyADesktopIsDeliveredAndARestartReusesItsCredentialAtTheCurrentAddress(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	first := bootDirectRigInDir(t, dir)
	const accountID = "account-42"
	accounts, _ := accountServerForIntegration(t, first.d, accountID)
	const desk = "sha256:direct-desk"

	delivered := accountDeliveryForIntegration(t, first.d, accounts.mint(accountID, desk))
	require.NotEmpty(t, delivered.GetDirectCredential())
	for _, kind := range []string{"relay_client", "server_mirror"} {
		response := accountDeliveryForIntegration(t, first.d, accounts.mintKind(accountID, "sha256:"+kind, kind))
		assert.Empty(t, response.GetDirectUrls(), kind)
		assert.Empty(t, response.GetTlsCertPem(), kind)
		assert.Empty(t, response.GetDirectCredential(), kind)
	}
	assert.Equal(t, map[string]state.DirectCredential{desk: {Credential: delivered.GetDirectCredential(), AccountID: accountID}},
		first.d.state.Snapshot().DirectCredentials, "agentred records the desktop's fingerprint and the issuing account, nothing else")

	first.stop()
	second := bootDirectRigInDir(t, dir)
	again := accountDeliveryForIntegration(t, second.d, accounts.mint(accountID, desk))

	urls, certPEM := liveDirectEndpoint(second.d)
	assert.Equal(t, delivered.GetDirectCredential(), again.GetDirectCredential(), "the credential on file is reused, not reissued")
	assert.Equal(t, urls, again.GetDirectUrls(), "addresses are the restarted daemon's current ones")
	assert.Equal(t, certPEM, again.GetTlsCertPem())
	_, _, err = directClientForIntegration(t, again.GetDirectUrls()[0], again.GetTlsCertPem(), delivered.GetDirectCredential())
	require.NoError(t, err, "the credential issued before the restart still authenticates")
}

// D5:找不到可被他机访问的直连地址(这里是证书落不了盘,LAN 只剩 ws)时,桌面端的账号
// 握手照常成功,但不下发地址,也不签发凭据。
func TestIntegration_AutoDirect_GivenNoDirectAddress_WhenADesktopHandshakes_ThenNothingIsDeliveredOrIssued(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	_, keyFile := lancert.Paths(dir)
	require.NoError(t, os.Mkdir(keyFile, 0o700))
	// 回环当作可达:这条用例要看的是「没有证书就没有直连地址」,不是回环过滤。
	rig := bootDirectRigInDir(t, dir)
	mint := loginDaemonForIntegration(t, rig.d, "account-42")

	response := accountDeliveryForIntegration(t, rig.d, mint("sha256:direct-desk"))

	assert.Empty(t, response.GetDirectUrls())
	assert.Empty(t, response.GetTlsCertPem())
	assert.Empty(t, response.GetDirectCredential())
	assert.Empty(t, rig.d.state.Snapshot().DirectCredentials)
}

// D5:LAN 显式监听回环地址时,LAN server 自己仍列得出 wss://127.0.0.1 —— 但别的机器
// 一个也够不着。桌面端的账号握手照常成功,不下发地址、证书,也不签发凭据。
func TestIntegration_AutoDirect_GivenTheLANListensOnLoopbackOnly_WhenADesktopHandshakes_ThenNothingIsDeliveredOrIssued(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigInDir(t, dir)
	urls, _ := liveDirectEndpoint(rig.d)
	require.NotEmpty(t, urls, "the LAN server itself lists its loopback wss address")
	mint := loginDaemonForIntegration(t, rig.d, "account-42")

	response := accountDeliveryForIntegration(t, rig.d, mint("sha256:direct-desk"))

	assert.Empty(t, response.GetDirectUrls())
	assert.Empty(t, response.GetTlsCertPem())
	assert.Empty(t, response.GetDirectCredential())
	assert.Empty(t, rig.d.state.Snapshot().DirectCredentials)
}

// D5 的例外:跑在 NAT 后面的 daemon 自己看不见对外地址 —— 容器里只看得见网桥上那个
// 内网地址,宿主把端口映射到哪个号上更无从知道,自动探测出来的地址对端一个也够不着。
// 运维把对外地址说出来之后,握手下发的就是它。
func TestIntegration_AutoDirect_GivenAnAdvertisedDirectAddress_WhenADesktopHandshakes_ThenThatAddressIsDeliveredInstead(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	rig := bootRigWithOptions(t, Options{
		DataDir: dir, LANHost: "127.0.0.1", LANPort: 0,
		AdvertiseAddr: "203.0.113.7:9443",
	})
	mint := loginDaemonForIntegration(t, rig.d, "account-42")

	response := accountDeliveryForIntegration(t, rig.d, mint("sha256:direct-desk"))

	assert.Equal(t, []string{"wss://203.0.113.7:9443/rpc"}, response.GetDirectUrls(),
		"the advertised address is delivered although this daemon only listens on loopback")
	assert.NotEmpty(t, response.GetTlsCertPem(), "the desktop pins the certificate this port serves")
	assert.NotEmpty(t, response.GetDirectCredential())
}

// D5 的判定本身:只有他机够得着的地址才下发。回环、未指定、链路本地与 localhost 都不算,
// 与主机是通配还是显式无关;局域网、唯一本地与运维给的主机名算。
func TestReachableDirectURLs_GivenCandidateAddresses_ThenOnlyThoseAnotherMachineCanReachRemain(t *testing.T) {
	candidates := []string{
		"wss://127.0.0.1:7456/rpc", "wss://[::1]:7456/rpc", "wss://localhost:7456/rpc", "wss://0.0.0.0:7456/rpc",
		"wss://169.254.10.1:7456/rpc", "wss://[fe80::1]:7456/rpc", "wss://[fe80::1%25en0]:7456/rpc",
		"wss://192.168.1.5:7456/rpc", "wss://[fd00::5]:7456/rpc", "wss://agentred.lan:7456/rpc",
	}

	assert.Equal(t, []string{"wss://192.168.1.5:7456/rpc", "wss://[fd00::5]:7456/rpc", "wss://agentred.lan:7456/rpc"},
		reachableDirectURLs(candidates, reachableFromAnotherMachine))
	assert.Empty(t, reachableDirectURLs([]string{"wss://127.0.0.1:7456/rpc", "wss://[::1]:7456/rpc"}, reachableFromAnotherMachine))
}

// D11:agentred 登出(与 `agentred logout` 同一条路:daemon 停着时读盘、Logout、写盘)
// 之后,它签发过的凭据被拒;再登录另一个账号,那张凭据仍被拒。
func TestIntegration_AutoDirect_GivenTheDaemonLoggedOutAndThenIntoAnotherAccount_WhenAnIssuedCredentialIsPresented_ThenItIsRejected(t *testing.T) {
	dir, err := os.MkdirTemp("", "ard-direct")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	first := bootDirectRigInDir(t, dir)
	accounts, _ := accountServerForIntegration(t, first.d, "account-42")
	delivered := accountDeliveryForIntegration(t, first.d, accounts.mint("account-42", "sha256:direct-desk"))
	require.NotEmpty(t, delivered.GetDirectCredential())
	first.stop()

	onDisk, err := state.Load(dir)
	require.NoError(t, err)
	onDisk.Logout()
	require.NoError(t, onDisk.Save())
	loggedOut := bootRigInDir(t, dir)
	urls, certPEM := liveDirectEndpoint(loggedOut.d)
	_, _, err = directClientForIntegration(t, urls[0], certPEM, delivered.GetDirectCredential())
	requireCredentialRejected(t, err)
	loggedOut.stop()

	onDisk, err = state.Load(dir)
	require.NoError(t, err)
	onDisk.Login("account-77", state.AccountCredential{AccessToken: "other-token"})
	require.NoError(t, onDisk.Save())
	switched := bootRigInDir(t, dir)
	urls, certPEM = liveDirectEndpoint(switched.d)
	_, _, err = directClientForIntegration(t, urls[0], certPEM, delivered.GetDirectCredential())
	requireCredentialRejected(t, err)
}

// auth.direct 与另外几种握手过同一道协议版本闸门,先于任何凭据判定。
func TestAuthDirect_GivenCallerOnAnotherProtocolVersion_WhenAuthenticating_ThenRefusedWithProtocolVersionCode(t *testing.T) {
	for _, peer := range notThisBuild {
		t.Run("peer="+peer, func(t *testing.T) {
			client, _, ctx := protobufHandshakeConns(t)

			_, err := protorpc.CallMethod(ctx, client, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_DIRECT),
				&agentrewire.AuthDirectRequest{Credential: "token", ProtocolVersion: peer},
				func() *agentrewire.AuthDirectResponse { return &agentrewire.AuthDirectResponse{} })

			var rpcErr *protorpc.Error
			require.ErrorAs(t, err, &rpcErr)
			require.Equal(t, rpcerror.CodeProtocolVersion, rpcErr.Code)
			require.Contains(t, rpcErr.Message, wireversion.Protocol)
			if peer != "" {
				require.Contains(t, rpcErr.Message, peer)
			}
		})
	}
}

// TestIntegration_AccountHandshake_GivenTheDaemonsOwnTokenIsRejected_WhenRefreshSucceeds_ThenRetriesOnceAndAuthenticates
// 是 H4 的 daemon 接线:核验端点对 daemon **自己的**访问令牌答 401,说明坏的是接收方
// 而不是对端出示的凭据。daemon 走与中继同一个单飞刷新入口,带新令牌重试一次,握手照常
// 成功 —— 对端感知不到接收方的令牌刚刚轮换过。
func TestIntegration_AccountHandshake_GivenTheDaemonsOwnTokenIsRejected_WhenRefreshSucceeds_ThenRetriesOnceAndAuthenticates(t *testing.T) {
	accounts := newFakeAccountService("access-2")
	credential := accounts.mint("account-42", "sha256:refresh-peer")
	var refreshCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accounts.serveIntrospect(w, r) {
			return
		}
		if r.URL.Path == "/v1/oauth/token/refresh" {
			refreshCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"access-2","expires_in":900,"refresh_token":"refresh-2","refresh_expires_in":3600}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)

	dir, err := os.MkdirTemp("", "ard-intro")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := state.Load(dir)
	require.NoError(t, err)
	st.Login("account-42", state.AccountCredential{
		AccessToken: "access-1", AccessTokenExpiresAt: time.Now().Add(15 * time.Minute).Unix(),
		RefreshToken: "refresh-1", RefreshTokenExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
	})
	require.NoError(t, st.Save())

	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, AccountServerURL: server.URL})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		awaitDaemonStopped(t, errCh)
	})
	require.Eventually(t, func() bool {
		d.mu.RLock()
		defer d.mu.RUnlock()
		return d.lan != nil && d.lan.Addr() != ""
	}, 2*time.Second, 10*time.Millisecond)
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(dialCancel)
	cli, err := client.DialProtobuf(dialCtx, client.Options{URL: url})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	result, err := cli.AuthAccount(dialCtx, &agentrewire.AuthAccountRequest{Credential: credential})
	require.NoError(t, err)
	assert.Equal(t, "sha256:refresh-peer", result.GetPeerFingerprint())
	assert.Equal(t, int32(1), refreshCalls.Load(), "an introspect 401 must refresh the daemon's own credential exactly once")
	assert.Equal(t, int32(2), accounts.introspections.Load(), "one rejected introspection plus one retry with the fresh token")
	assert.Equal(t, "access-2", d.state.Snapshot().Credential.AccessToken)
}

func accountClientForIntegration(t *testing.T, d *Daemon, fingerprint devicefp.Initiator, mint mintAccountCredential) *client.ProtobufClient {
	t.Helper()
	d.mu.RLock()
	url := d.lan.URL()
	d.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cli, err := client.DialProtobuf(ctx, client.Options{URL: url})
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Close() })

	result, err := cli.AuthAccount(ctx, &agentrewire.AuthAccountRequest{Credential: mint(string(fingerprint))})
	require.NoError(t, err)
	require.True(t, result.GetOk())
	// 决策 8:daemon 认定的对端身份逐字等于凭据的 pfp,并回写给调用方。
	require.Equal(t, string(fingerprint), result.GetPeerFingerprint())
	require.Equal(t, string(fingerprint), cli.SelfFingerprint())
	return cli
}

// TestIntegration_RelayInitiatedChannelServesAccountRuntimeAndCleansUp proves
// the daemon consumes a server-originated relay channel through the same
// bindConn path as LAN: account auth and runtime handlers work unchanged, and
// a relay disconnect removes its authenticated connection from the registry.
func TestIntegration_RelayInitiatedChannelServesAccountRuntimeAndCleansUp(t *testing.T) {
	fake := &fakeBackendRunner{}
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, fake)
	t.Cleanup(restore)

	dir, err := os.MkdirTemp("", "ard-relay")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	st, err := state.Load(dir)
	require.NoError(t, err)
	accountID := "relay-account"
	st.Login(accountID, state.AccountCredential{AccessToken: "relay-access-token"})
	require.NoError(t, st.Save())
	accounts := newFakeAccountService("relay-access-token")
	credential := accounts.mint(accountID, "sha256:relay-client")

	connections := make(chan *websocket.Conn, 1)
	closeRelay := make(chan struct{})
	var closeRelayOnce sync.Once
	var relayAttempts atomic.Int32
	upgrader := websocket.Upgrader{}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 中继与账号核验是同一台 server:握手时 daemon 会回头来问这枚凭据(H1)。
		if accounts.serveIntrospect(w, r) {
			return
		}
		// 其余请求(例如连上之后的引擎快照拉取)与本测试无关,但绝不能占掉下面
		// 「只接受第一次中转拨号」的那个计数。
		if r.URL.Path != "/v1/relay/daemon" {
			http.NotFound(w, r)
			return
		}
		if relayAttempts.Add(1) > 1 {
			http.Error(w, "relay closed", http.StatusServiceUnavailable)
			return
		}
		require.Equal(t, "Bearer relay-access-token", r.Header.Get("Authorization"))
		ws, upgradeErr := upgrader.Upgrade(w, r, nil)
		if upgradeErr != nil {
			return
		}
		connections <- ws
		<-closeRelay
		_ = ws.Close()
	}))
	t.Cleanup(relay.Close)
	t.Cleanup(func() { closeRelayOnce.Do(func() { close(closeRelay) }) })

	d, err := New(Options{DataDir: dir, LANHost: "127.0.0.1", LANPort: 0, AccountServerURL: relay.URL})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case runErr := <-errCh:
			require.NoError(t, runErr)
		case <-time.After(daemonStopWait):
			t.Errorf("relay daemon 在 %s 内没有退出", daemonStopWait)
		}
	})

	var relayConn *websocket.Conn
	select {
	case relayConn = <-connections:
	case <-time.After(2 * time.Second):
		t.Fatal("claimed daemon did not connect to the relay")
	}

	channelID := "relay-client-1"
	authResult := &agentrewire.AuthAccountResponse{}
	relayProtoRequest(t, relayConn, channelID, 1, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT), &agentrewire.AuthAccountRequest{Credential: credential, ProtocolVersion: wireversion.Protocol}, authResult)
	assert.True(t, authResult.GetOk())
	// 中转这条路上同样:身份来自 server 的核验结论,daemon 把它认定的那个值回写。
	assert.Equal(t, "sha256:relay-client", authResult.GetPeerFingerprint())

	runtimeResult := &agentrewire.RuntimeCapabilitiesResponse{}
	relayProtoRequest(t, relayConn, channelID, 2, uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES), &agentrewire.RuntimeCapabilitiesRequest{BackendType: "claudecode"}, runtimeResult)
	assert.NotNil(t, runtimeResult, "relay channel must serve the per-connection runtime handlers")

	require.Eventually(t, func() bool {
		d.conns.mu.Lock()
		defer d.conns.mu.Unlock()
		return len(d.conns.live) == 1
	}, time.Second, 10*time.Millisecond, "authenticated relay connection must be registered")

	closeRelayOnce.Do(func() { close(closeRelay) })
	require.Eventually(t, func() bool {
		d.conns.mu.Lock()
		defer d.conns.mu.Unlock()
		return len(d.conns.live) == 0 && len(d.conns.claims) == 0
	}, time.Second, 10*time.Millisecond, "closed relay channel must be removed like a LAN connection")
}

func relayProtoRequest(t *testing.T, conn *websocket.Conn, channelID string, id uint64, methodID uint32, request, response proto.Message) {
	t.Helper()
	encodedRequest, err := proto.Marshal(request)
	require.NoError(t, err)
	frame, err := proto.Marshal(&agentrewire.RpcFrame{Id: id, Body: &agentrewire.RpcFrame_Request{Request: &agentrewire.Request{MethodId: methodID, EncodedPayload: encodedRequest}}})
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, relayEnvelope(channelID, frame)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	messageType, responsePayload, err := conn.ReadMessage()
	require.NoError(t, err, "relay-initiated channel did not return a response")
	require.Equal(t, websocket.BinaryMessage, messageType)
	responseChannelID, responseFrame := unpackRelayEnvelope(t, responsePayload)
	require.Equal(t, channelID, responseChannelID)
	var decoded agentrewire.RpcFrame
	require.NoError(t, proto.Unmarshal(responseFrame, &decoded))
	require.Equal(t, id, decoded.GetId())
	require.Nil(t, decoded.GetError())
	require.Equal(t, methodID, decoded.GetResponse().GetMethodId())
	require.NoError(t, proto.Unmarshal(decoded.GetResponse().GetEncodedPayload(), response))
}

func relayEnvelope(channelID string, frame []byte) []byte {
	payload := make([]byte, 2+len(channelID)+len(frame))
	binary.BigEndian.PutUint16(payload, uint16(len(channelID)))
	copy(payload[2:], channelID)
	copy(payload[2+len(channelID):], frame)
	return payload
}

func unpackRelayEnvelope(t *testing.T, payload []byte) (string, []byte) {
	t.Helper()
	require.GreaterOrEqual(t, len(payload), 2)
	channelIDLength := int(binary.BigEndian.Uint16(payload[:2]))
	require.Greater(t, channelIDLength, 0)
	require.Greater(t, len(payload), 2+channelIDLength)
	return string(payload[2 : 2+channelIDLength]), payload[2+channelIDLength:]
}

// TestIntegration_MultiClientVisibility_GatesAllPeerAccessByLoggedInAccount covers R10–R13:
// two peers stay connected concurrently; logged-out daemons keep both isolated, while two
// same-account auth.account peers on a claimed daemon see and may target both origins.
func TestIntegration_MultiClientVisibility_GatesAllPeerAccessByLoggedInAccount(t *testing.T) {
	t.Run("logged-out daemon remains peer-scoped and rejects an explicit foreign origin", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
		other := pairSecondDevice(t, rig.d, "sha256:peer-b")
		startRunAs(t, rig.cli, rig.dir, 101, "from-a")
		startRunAs(t, other, rig.dir, 202, "from-b")
		awaitLifecycle(t, rig.cli, 101, wire.SessionLifecycleIdle)
		awaitLifecycle(t, other, 202, wire.SessionLifecycleIdle)

		var fromA, fromB wire.SessionListResult
		require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &fromA))
		require.NoError(t, callRig(t, other, wire.MethodSessionList, nil, &fromB))
		require.Equal(t, []string{convID(101)}, sessionIDs(fromA.Sessions))
		require.Equal(t, []string{convID(202)}, sessionIDs(fromB.Sessions))
		require.Empty(t, fromA.Sessions[0].PeerFingerprint)
		require.Empty(t, fromB.Sessions[0].PeerFingerprint)

		var page wire.SessionPullResult
		err := callRig(t, other, wire.MethodSessionPull, wire.SessionPullParams{
			ConversationID: convID(101), PeerFingerprint: rigDeviceFingerprint,
		}, &page)
		require.Error(t, err, "a paired peer on a logged-out daemon must not name another origin")
	})

	t.Run("claimed daemon shares sessions only with same-account authenticated peers", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
		credential := loginDaemonForIntegration(t, rig.d, "account-42")
		peerA := accountClientForIntegration(t, rig.d, "sha256:account-peer-a", credential)
		peerB := accountClientForIntegration(t, rig.d, "sha256:account-peer-b", credential)
		startRunAs(t, peerA, rig.dir, 301, "from-a")
		startRunAs(t, peerB, rig.dir, 302, "from-b")
		awaitLifecycle(t, peerA, 301, wire.SessionLifecycleIdle)
		awaitLifecycle(t, peerB, 302, wire.SessionLifecycleIdle)

		var fromA, fromB wire.SessionListResult
		require.NoError(t, callRig(t, peerA, wire.MethodSessionList, nil, &fromA))
		require.NoError(t, callRig(t, peerB, wire.MethodSessionList, nil, &fromB))
		require.Equal(t, []string{convID(301), convID(302)}, sessionIDs(fromA.Sessions))
		require.Equal(t, []string{convID(301), convID(302)}, sessionIDs(fromB.Sessions))
		// Origin 是**相对调用方**的:自己发起的那条留空(「省略 = 调用方自己的对端」),
		// 只有别的对端那条才带指纹。两个对端因此各自看到一份镜像的 origin 表。
		require.Equal(t, map[string]devicefp.Initiator{convID(301): "", convID(302): "sha256:account-peer-b"}, sessionOrigins(fromA.Sessions))
		require.Equal(t, map[string]devicefp.Initiator{convID(301): "sha256:account-peer-a", convID(302): ""}, sessionOrigins(fromB.Sessions))

		var page wire.SessionPullResult
		require.NoError(t, callRig(t, peerA, wire.MethodSessionPull, wire.SessionPullParams{
			ConversationID: convID(302), PeerFingerprint: "sha256:account-peer-b",
		}, &page), "same-account peer must be able to target the other origin")
		require.Error(t, callRig(t, rig.cli, wire.MethodSessionPull, wire.SessionPullParams{
			ConversationID: convID(302), PeerFingerprint: "sha256:account-peer-b",
		}, &page), "a pairing-authenticated connection remains peer-scoped on a claimed daemon")

		var attached wire.SessionAttachResult
		require.NoError(t, callRig(t, peerA, wire.MethodSessionAttach, wire.SessionAttachParams{
			ConversationID: convID(302), PeerFingerprint: "sha256:account-peer-b",
		}, &attached), "same-account peer must be able to attach the other origin")
		var ok wire.OK
		require.NoError(t, callRig(t, peerA, wire.MethodAbort, wire.AbortParams{
			ConversationID: convID(302), PeerFingerprint: "sha256:account-peer-b",
		}, &ok), "control resolution must use the named origin's runtime session key")
	})

	// R9(本轮):浏览器给**别的对端发起的**那条会话发新消息 —— 这一轮必须落在发起端
	// 名下的那条会话上,而不是调用方自己名下那条同号会话。会话键是 (发起端指纹, 会话
	// id):runtime.run 不认 origin 时,调用方发的每一轮都会在自己名下另建一条同号会话,
	// 于是 ①上下文续不上(决策 8 落库的 provider_session_id 在发起端那一行);②事件
	// 落到另一条会话的转录里,发起端与它的其余订阅者一条都收不到(R6 / R18 的前提落空);
	// ③清单里凭空多出一条重号会话。控制族(attach / pull / abort / submit)早就按
	// ResolveSessionPeer 认 origin,runtime.run 是唯一还没认的那一个。
	t.Run("a same-account peer can run a turn on another origin's session", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
		credential := loginDaemonForIntegration(t, rig.d, "account-42")
		peerA := accountClientForIntegration(t, rig.d, "sha256:account-peer-a", credential)
		peerB := accountClientForIntegration(t, rig.d, "sha256:account-peer-b", credential)
		startRunAs(t, peerB, rig.dir, 302, "from-b")
		awaitLifecycle(t, peerB, 302, wire.SessionLifecycleIdle)

		// peerA 在 peerB 那条会话上开新一轮,点名 origin。
		be, err := json.Marshal(engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "test-backend",
			},
		})
		require.NoError(t, err)
		var ack wire.RunAck
		require.NoError(t, callRig(t, peerA, wire.MethodRun, wire.RunParams{
			Backend: be, AgentID: 1, ConversationID: convID(302), Cwd: rig.dir,
			PeerFingerprint: "sha256:account-peer-b", UserText: "from-a-on-b",
		}, &ack))
		awaitLifecycle(t, peerB, 302, wire.SessionLifecycleIdle)

		// 清单里仍然只有 peerB 名下那一条 302 —— 没有在 peerA 名下另建同号会话。
		var list wire.SessionListResult
		require.NoError(t, callRig(t, peerA, wire.MethodSessionList, nil, &list))
		require.Equal(t, []string{convID(302)}, sessionIDs(list.Sessions))
		require.Equal(t, map[string]devicefp.Initiator{convID(302): "sha256:account-peer-b"}, sessionOrigins(list.Sessions),
			"这一轮必须落在发起端那条会话上,而不是调用方自己名下那条同号会话")

		// 这一轮的转录落在发起端那条会话上,发起端补齐时读得到。
		var page wire.SessionPullResult
		require.NoError(t, callRig(t, peerB, wire.MethodSessionPull, wire.SessionPullParams{
			ConversationID: convID(302), Cursor: 0, Limit: 200,
		}, &page))
		require.NotEmpty(t, page.Notifications,
			"别的端跑的这一轮必须扇出/落库在发起端这条会话上(R6 / R18 的前提)")
	})

	// Given 一台已登录 daemon,和一台**既配过对、又持账号凭据**的桌面 —— R6 的并发选路
	// 让它每次重连都可能落在直连(有配对令牌就走 auth.connect)或中转(恒走 auth.account)
	// 任一条路径上;When 它在账号鉴权那条路径上取会话清单,把清单交出的 origin 记下来,
	// 随后路径切回直连(配对鉴权)并按既有约定把同一个 origin 原样带进补齐的 attach,
	// Then 补齐必须照常成功。
	//
	// 清单交出 origin 的约定是「空 = 调用方自己的对端」(ResolveSessionPeer 的入口语义,
	// 桌面侧 remote.Runtime 的 originFor / rememberOrigin 也照它写)。把**调用方自己的**
	// 指纹写进清单,客户端就会在此后每一次 attach / pull / 控制请求里原样带回来,而配对
	// 身份点名任何 origin 都被 ResolveSessionPeer 拒成 ErrUnauthorized —— 桌面端切回直连
	// 后连自己的会话都补不齐,正是规格的硬不变量「路径切换不得使前置规格的事件游标失效」
	// 所禁止的。
	t.Run("a peer's own sessions carry no origin, so replaying it on the direct path still resolves", func(t *testing.T) {
		rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
		credential := loginDaemonForIntegration(t, rig.d, "account-42")
		// 同一台桌面的账号鉴权连接:指纹与 rig.cli 那条配对连接相同(R5 硬不变量 ——
		// 两条路径上必须是同一个对端标识)。
		viaAccount := accountClientForIntegration(t, rig.d, rigDeviceFingerprint, credential)
		startRunAs(t, viaAccount, rig.dir, 601, "from-account-path")
		awaitLifecycle(t, viaAccount, 601, wire.SessionLifecycleIdle)

		var list wire.SessionListResult
		require.NoError(t, callRig(t, viaAccount, wire.MethodSessionList, nil, &list))
		assert.Equal(t, map[string]devicefp.Initiator{convID(601): ""}, sessionOrigins(list.Sessions),
			"调用方自己发起的会话,清单交出的 origin 必须为空")

		// 路径切回直连:配对鉴权的那条连接把清单里学到的 origin 原样带回来。
		var attached wire.SessionAttachResult
		require.NoError(t, callRig(t, rig.cli, wire.MethodSessionAttach, wire.SessionAttachParams{
			ConversationID: convID(601), PeerFingerprint: sessionOrigins(list.Sessions)[convID(601)],
		}, &attached), "路径切换后必须还能按游标接回自己的会话")
	})
}

// twoClientApprovalRunner 停在一条待决策上,谁回答都由 backend 自己 emit
// ToolPermissionResolved —— 这正是用户流程里「另一方通过事件流看到它被解决」的那条事件。
type twoClientApprovalRunner struct {
	mu     sync.Mutex
	events chan agentruntime.Event
	closed bool
}

const twoClientRequestID = "req-two-client"

func (*twoClientApprovalRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (r *twoClientApprovalRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 8)
	r.mu.Lock()
	r.events = ch
	r.mu.Unlock()
	ch <- agentruntime.TextDelta{Text: "before"}
	ch <- agentruntime.ToolPermissionRequest{
		RequestID: twoClientRequestID, ToolName: "Bash", Input: json.RawMessage(`{"command":"ls"}`),
	}
	return ch, &agentruntime.RunResult{}, nil
}

func (r *twoClientApprovalRunner) SubmitToolPermission(_ context.Context, _ int64, requestID string, allow, _ bool, _ string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events == nil || r.closed {
		return agentruntime.ErrWaiterNotFound
	}
	if requestID != twoClientRequestID {
		return agentruntime.ErrWaiterNotFound
	}
	r.events <- agentruntime.ToolPermissionResolved{RequestID: requestID, Allowed: allow}
	r.events <- agentruntime.Done{}
	close(r.events)
	r.closed = true
	return nil
}

// subscribeEventFrames 把一条连接收到的 runtime.event 帧收进 channel。
func subscribeEventFrames(t *testing.T, cli client.ProtobufConnection) <-chan wire.EventFrame {
	t.Helper()
	frames := make(chan wire.EventFrame, 64)
	cli.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		if event := notification.GetRuntimeEvent(); event != nil {
			encoded, err := proto.Marshal(notification)
			if err != nil {
				return err
			}
			decoded, err := protowire.DecodeNotification(encoded)
			if err != nil {
				return err
			}
			_, value, err := protowire.ProtoNotificationToWire(decoded)
			if err != nil {
				return err
			}
			p, err := json.Marshal(value)
			if err != nil {
				return err
			}
			var f wire.EventFrame
			if err := json.Unmarshal(p, &f); err != nil {
				return err
			}
			f.Seq = event.GetSeq()
			select {
			case frames <- f:
			default:
			}
		}
		return nil
	})
	return frames
}

// awaitEventOfType 等某条会话的某类事件到达这条连接;超时即失败(「收不到」正是会话被推去
// 了别处 / 没有扇出时的表现:没有错误,只是永远没有下一条)。
func awaitEventOfType[E agentruntime.Event](t *testing.T, frames <-chan wire.EventFrame, conversationID string, msg string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case f := <-frames:
			if f.ConversationID != conversationID {
				continue
			}
			if _, ok := f.Event.(E); ok {
				if !f.Preview {
					// 同一段内容的持久帧也会到这条连接上(宿主实时发布),但这里问的
					// 是「实时那一条到没到」—— 它是预览帧。
					continue
				}
				assert.Zero(t, f.Seq, "预览帧不带编号")
				return
			}
		case <-deadline:
			var want E
			t.Fatalf("%s: 对话 %s 的 %T 事件没有到达这条连接", msg, conversationID, want)
		}
	}
}

// TestIntegration_MultiClientLiveEvents_SameAccountConnsShareOneSessionStream 兑现用户
// 流程「桌面与手机同时连着同一个会话」:已登录 daemon 上同账号的两条连接同时收到同一
// 会话的实时事件,任一方回答待决策,另一方从事件流里看到它被解决。
//
// 三段断言各钉一个方向:手机按 R12 接管这条会话后回答待决策,已经不是属主的桌面端仍
// 收到解决事件(接管不把另一方踢下线);而同账号的第三条连接从没上过这条会话,一条也
// 收不到 —— 帧上只有裸 sessionId,推给它就是落进它自己那条同号会话(R12「会话主键结构
// 不变」)。
func TestIntegration_MultiClientLiveEvents_SameAccountConnsShareOneSessionStream(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &twoClientApprovalRunner{}))

	credential := loginDaemonForIntegration(t, rig.d, "account-42")
	const desktopFingerprint = "sha256:account-desktop"
	desktop := accountClientForIntegration(t, rig.d, desktopFingerprint, credential)
	phone := accountClientForIntegration(t, rig.d, "sha256:account-phone", credential)
	bystander := accountClientForIntegration(t, rig.d, "sha256:account-bystander", credential)
	desktopFrames := subscribeEventFrames(t, desktop)
	phoneFrames := subscribeEventFrames(t, phone)
	bystanderFrames := subscribeEventFrames(t, bystander)

	startRunAs(t, desktop, rig.dir, 501, "two-client")

	awaitEventOfType[agentruntime.ToolPermissionRequest](t, desktopFrames, convID(501), "发起会话的那条连接")

	// 手机接管这条会话(接管把推送目标改到手机那条连接上)并回答待决策。
	var attached wire.SessionAttachResult
	require.NoError(t, callRig(t, phone, wire.MethodSessionAttach, wire.SessionAttachParams{
		ConversationID: convID(501), PeerFingerprint: desktopFingerprint,
	}, &attached))
	var ok wire.OK
	require.NoError(t, callRig(t, phone, wire.MethodSubmitToolPermission, wire.SubmitToolPermissionParams{
		ConversationID: convID(501), PeerFingerprint: desktopFingerprint, RequestID: twoClientRequestID, Allow: true,
	}, &ok))

	awaitEventOfType[agentruntime.ToolPermissionResolved](t, phoneFrames, convID(501), "回答的那一方")
	awaitEventOfType[agentruntime.ToolPermissionResolved](t, desktopFrames, convID(501),
		"另一方必须从事件流里看到这条待决策被解决")
	awaitLifecycle(t, desktop, 501, wire.SessionLifecycleIdle)

	select {
	case f := <-bystanderFrames:
		t.Fatalf("对话 %s 的事件推给了一条从没上过它的同账号连接", f.ConversationID)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestIntegration_MultiClientLiveEvents_LoggedOutDaemonKeepsEventsWithTheOriginatingPeer
// 钉死 R13 的另一半:未登录 daemon 上没有账号可言,第二台已配对设备既看不到会话列表,
// 也收不到别人会话的实时事件 —— 扇出只在已登录 daemon 上成立。
func TestIntegration_MultiClientLiveEvents_LoggedOutDaemonKeepsEventsWithTheOriginatingPeer(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &twoClientApprovalRunner{}))

	other := pairSecondDevice(t, rig.d, "sha256:peer-b")
	otherFrames := subscribeEventFrames(t, other)
	ownFrames := subscribeEventFrames(t, rig.cli)

	startRunAs(t, rig.cli, rig.dir, 502, "two-client")
	awaitEventOfType[agentruntime.ToolPermissionRequest](t, ownFrames, convID(502), "发起会话的那条连接")

	select {
	case f := <-otherFrames:
		t.Fatalf("未登录 daemon 把对话 %s 的事件推给了另一台配对设备", f.ConversationID)
	case <-time.After(300 * time.Millisecond):
	}

	// 收尾:让这一轮跑完再退出,否则 fanout goroutine 会活过用例、在数据目录被删之后
	// 还往库里写(见 TestIntegration_SessionCatchup_AttachRepointsTheLiveStream)。
	var ok wire.OK
	require.NoError(t, callRig(t, rig.cli, wire.MethodSubmitToolPermission, wire.SubmitToolPermissionParams{
		ConversationID: convID(502), RequestID: twoClientRequestID, Allow: true,
	}, &ok))
	awaitLifecycle(t, rig.cli, 502, wire.SessionLifecycleIdle)
}

func sessionIDs(sessions []wire.SessionSummary) []string {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.ConversationID)
	}
	sort.Strings(ids)
	return ids
}

func sessionOrigins(sessions []wire.SessionSummary) map[string]devicefp.Initiator {
	origins := make(map[string]devicefp.Initiator, len(sessions))
	for _, session := range sessions {
		origins[session.ConversationID] = session.PeerFingerprint
	}
	return origins
}

// TestIntegration_SessionCatchup_ListAndPullReplayTheWholeTurn 覆盖补齐的主路径:
// 跑完一轮后,客户端能列出这条会话(带生命周期状态与最新 seq)、并按游标把这条转录
// 投影出的每一个持久帧按 seq 升序**逐条**重放出来。
//
// 补齐只服务持久帧(规格「两级帧与补齐」):两条 TextDelta 在累积器里合并成同一个
// text 块,折出**一条**帧而不是两条;turnStarted / runResultDone 是没有编号的生命
// 周期信号,不进这段转录。一轮因此只落 3 个持久帧:用户那句话、assistant 合并后的
// 正文、收口的 Done。
//
// 同时钉住三条翻页边界:起始游标 0、每页按 limit 截断且 hasMore 为真、以及起始游标
// 追平最新 seq 后返回空页且**游标不回退**(回退会让客户端把整段转录重放一遍)。
func TestIntegration_SessionCatchup_ListAndPullReplayTheWholeTurn(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "hello"},
		agentruntime.TextDelta{Text: " world"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 900)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	// 一轮 = 用户那句话 + assistant 合并后的正文块 + 收口的 Done,三个持久帧。
	const wantTotal = 3

	var list wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &list))
	require.Len(t, list.Sessions, 1, "跑过一轮的会话必须出现在清单里")
	got := list.Sessions[0]
	assert.Equal(t, convID(900), got.ConversationID)
	assert.Equal(t, string(engine_profile_entity.TypeClaudeCode), got.BackendType)
	assert.Equal(t, wire.SessionLifecycleIdle, got.LifecycleState, "轮结束后会话等待下一轮")
	assert.False(t, got.WaitingForInput)
	assert.Equal(t, int64(wantTotal), got.LatestSeq, "最新 seq 取自持久编号计数器")

	// 按 limit=2 翻页拉平,把每一页的 seq / method / 帧内容串起来。
	var (
		seqs    []int64
		methods []string
		frames  []wire.EventFrame
		cursor  int64
		pages   int
	)
	for {
		var page wire.SessionPullResult
		require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPull,
			wire.SessionPullParams{ConversationID: convID(900), Cursor: cursor, Limit: 2}, &page))
		pages++
		require.LessOrEqual(t, len(page.Notifications), 2, "单页条数必须被 limit 截断")
		for _, n := range page.Notifications {
			seqs = append(seqs, n.Seq)
			methods = append(methods, n.Method)
			raw, ok := n.Params.([]byte)
			require.True(t, ok, "行必须带上那一帧的 params 原样")
			require.NotEmpty(t, raw)
			var frame wire.EventFrame
			require.NoError(t, json.Unmarshal(raw, &frame))
			frames = append(frames, frame)
		}
		require.Greater(t, page.Cursor, cursor-1)
		cursor = page.Cursor
		if !page.HasMore {
			break
		}
		require.Less(t, pages, 10, "翻页没有收敛")
	}
	assert.Equal(t, []int64{1, 2, 3}, seqs, "seq 必须从 1 起单调无洞")
	assert.Equal(t, []string{wire.NotifyEvent, wire.NotifyEvent, wire.NotifyEvent}, methods,
		"补齐只服务持久帧:块级帧与消息级派生帧一律是 runtime.event")
	assert.Equal(t, 2, pages, "3 条 / 每页 2 条 = 2 页")
	assert.Equal(t, int64(wantTotal), cursor)
	for _, frame := range frames {
		assert.False(t, frame.Preview, "补齐服务的必须是持久帧,不是预览帧")
	}
	require.Len(t, frames, 3)
	assert.Equal(t, agentruntime.UserMessageEvent{Text: "hi"}, frames[0].Event, "用户那句话原样在案")
	assert.Equal(t, agentruntime.TextDelta{Text: "hello world"}, frames[1].Event,
		"两条 TextDelta 已经在累积器里合并成一个块,补齐折出的是合并后的正文,不是逐 token 的过程")
	done, ok := frames[2].Event.(agentruntime.Done)
	require.True(t, ok, "第三帧必须是收口的 Done(消息级派生帧)")
	assert.Zero(t, done.Model)

	// 游标已追平最新 seq:空页,游标保持不变。
	var tail wire.SessionPullResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(900), Cursor: cursor}, &tail))
	assert.Empty(t, tail.Notifications)
	assert.False(t, tail.HasMore)
	assert.Equal(t, cursor, tail.Cursor, "空页不得把游标回退")

	// 起始游标大于最新 seq(客户端游标来自另一台 daemon 实例时会这样)同样是空页。
	var past wire.SessionPullResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(900), Cursor: 9999}, &past))
	assert.Empty(t, past.Notifications)
	assert.False(t, past.HasMore)
	assert.Equal(t, int64(9999), past.Cursor)

	// 待决策查询:这个 backend 不实现审批协议,必须回空列表而不是报错(R7)。
	var waiters wire.SessionPendingWaitersResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: convID(900)}, &waiters))
	assert.Empty(t, waiters.ToolPermissions)
	assert.Empty(t, waiters.AskUserQuestions)
}

// TestIntegration_SessionCatchup_AttachRepointsTheLiveStream 覆盖**显式接管**:
// 补齐族不叫 runtime.*,也不走 trackSessionOwner 的隐式认领,所以只做补齐并不会让重连
// 后的新连接成为推送目标 —— 补完仍是挂起态,实时流不恢复。runtime.session.attach 就是
// 那个显式入口:调用它之后,这条会话此后的通知推给发起接管的那条连接。
//
// 这里用同一台设备的第二条连接扮演「重连后的新连接」:接管前事件落在原连接上,接管后
// 的事件必须改落在新连接上。
func TestIntegration_SessionCatchup_AttachRepointsTheLiveStream(t *testing.T) {
	gate := make(chan struct{})
	rig := bootGatedRig(t, &gatedBackendRunner{
		before: []agentruntime.Event{agentruntime.TextDelta{Text: "before"}},
		gate:   gate,
		after:  []agentruntime.Event{agentruntime.TextDelta{Text: "after"}, agentruntime.Done{}},
	})

	_, _ = rig.startRun(t, 901)
	awaitText(t, rig.previews, "before") // 推送此刻落在发起会话的那条连接上

	// 「重连后的新连接」:同一台设备,自己订阅 runtime.event。
	second := rig.connectSameDevice(t)
	frames := make(chan wire.EventFrame, 16)
	turnDone := make(chan struct{}, 1)
	work := make(chan *agentrewire.BackgroundWork, 1)
	second.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		if n := notification.GetBackgroundWork(); n != nil {
			select {
			case work <- n.GetWork():
			default:
			}
		}
		if notification.GetRuntimeEvent() != nil {
			encoded, err := proto.Marshal(notification)
			if err != nil {
				return err
			}
			decoded, err := protowire.DecodeNotification(encoded)
			if err != nil {
				return err
			}
			_, value, err := protowire.ProtoNotificationToWire(decoded)
			if err != nil {
				return err
			}
			p, err := json.Marshal(value)
			if err != nil {
				return err
			}
			var f wire.EventFrame
			if err := json.Unmarshal(p, &f); err != nil {
				return err
			}
			select {
			case frames <- f:
			default:
			}
		}
		if notification.GetRunResultDone() != nil {
			select {
			case turnDone <- struct{}{}:
			default:
			}
		}
		return nil
	})

	var attached wire.SessionAttachResult
	require.NoError(t, callRig(t, second, wire.MethodSessionAttach,
		wire.SessionAttachParams{ConversationID: convID(901)}, &attached))
	assert.Equal(t, convID(901), attached.ConversationID)
	assert.Equal(t, wire.SessionLifecycleRunning, attached.LifecycleState, "一轮还在跑")
	assert.Positive(t, attached.LatestSeq, "接管要交回此刻的高水位供客户端接着补齐:"+
		"起手落的那条用户消息此刻已经是一个持久帧")
	select {
	case w := <-work:
		assert.Zero(t, w.GetAgents()+w.GetCommands())
	case <-time.After(5 * time.Second):
		t.Fatal("接管后没有收到后台工作的当前值:它不补发,对端手里的旧值就没人纠正")
	}

	close(gate)

	deadline := time.After(5 * time.Second)
	var sawAfter bool
	for !sawAfter {
		select {
		case f := <-frames:
			if delta, ok := f.Event.(agentruntime.TextDelta); ok && strings.Contains(delta.Text, "after") {
				assert.True(t, f.Preview, "实时事件帧是预览帧")
				sawAfter = true
			}
		case <-deadline:
			t.Fatal("显式接管后的通知没有推给接管的那条连接 —— 实时流没有恢复")
		}
	}
	// 等这一轮的终态帧再收尾:fanout goroutine 活过用例会让它在 t.Cleanup 删掉数据目录
	// 之后还往库里写(表现为 readonly database),并与下一个用例构造 Daemon 撞上。
	select {
	case <-turnDone:
	case <-time.After(5 * time.Second):
		t.Fatal("接管后没有收到这一轮的终态帧")
	}
}

// TestIntegration_SessionCatchup_AttachRestoresControlOnTheNewConnection 覆盖显式接管
// 的另一半:接管之后,这条连接对该会话的**控制** RPC 也必须重新可用。
//
// RuntimeHandlers 是 per-connection 构造的,重连后拿到的是一张内存会话表为空的新
// handler。不认下会话的话,客户端刚补齐完、正要回答断连期间产生的那条待决策时,
// submitToolPermission 会解不出会话、再被 R8 的幂等折成「成功」—— waiter 没人回答、
// 客户端以为答过了,叠加 R9 的不设过期就是永久挂死。这里用 runtime.abort 当探针:
// 它在同样的 resolveSession 上,但会**如实报错**而不是被折成成功,所以测得出来。
func TestIntegration_SessionCatchup_AttachRestoresControlOnTheNewConnection(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "hello"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 904)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	second := rig.connectSameDevice(t)

	var ok wire.OK
	require.Error(t,
		callRig(t, second, wire.MethodAbort, wire.AbortParams{ConversationID: convID(904)}, &ok),
		"接管之前,新连接的 handler 不认识这条会话")

	var attached wire.SessionAttachResult
	require.NoError(t, callRig(t, second, wire.MethodSessionAttach,
		wire.SessionAttachParams{ConversationID: convID(904)}, &attached))

	require.NoError(t,
		callRig(t, second, wire.MethodAbort, wire.AbortParams{ConversationID: convID(904)}, &ok),
		"接管之后,控制 RPC 必须解得出会话并真的打到 backend")
}

// TestIntegration_SessionCatchup_ScopedToTheCallersPeer 覆盖 R16:查询与拉取一律限定
// 在调用方自己的对端范围内。第二台**不同指纹**的已配对设备既看不到、也拉不到、更接管
// 不了第一台的会话 —— 本规格阶段 daemon 只认 LAN 配对、没有账号概念,多个配对对端不
// 保证属于同一个人。
func TestIntegration_SessionCatchup_ScopedToTheCallersPeer(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "secret"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 902)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	// 正主看得见。
	var mine wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &mine))
	require.Len(t, mine.Sessions, 1)

	other := pairSecondDevice(t, rig.d, "sha256:other-device")

	var theirs wire.SessionListResult
	require.NoError(t, callRig(t, other, wire.MethodSessionList, nil, &theirs))
	assert.Empty(t, theirs.Sessions, "另一个对端不得看见别人的会话")

	var page wire.SessionPullResult
	require.NoError(t, callRig(t, other, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(902)}, &page))
	assert.Empty(t, page.Notifications, "另一个对端点名拉同一个会话 id 也拉不到内容")

	var waiters wire.SessionPendingWaitersResult
	require.NoError(t, callRig(t, other, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: convID(902)}, &waiters))
	assert.Empty(t, waiters.ToolPermissions)
	assert.Empty(t, waiters.AskUserQuestions)

	var attached wire.SessionAttachResult
	err := callRig(t, other, wire.MethodSessionAttach, wire.SessionAttachParams{ConversationID: convID(902)}, &attached)
	require.Error(t, err, "接管改的是通知推给谁 —— 跨对端接管等于把别人的事件流引到自己连接上")
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(wire.ErrCodeSessionNotFound), rpcErr.Code)
}

// TestIntegration_SessionDelete_ClearsTheSessionAndItsTranscript 覆盖执行端删除:
// server 上的一条对话被删掉时,执行端这一份(会话行 + 它的整段转录)也要没。
//
// 清单走 wire,转录直接看库:后者正是「只删会话行、转录留着」那种半吊子实现的照妖镜
// —— 会话 id 是调用方本地铸的、会被复用,留下的旧转录下一次就会被当成新会话的历史读走。
func TestIntegration_SessionDelete_ClearsTheSessionAndItsTranscript(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "delete me"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 903)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	var before wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &before))
	require.Len(t, before.Sessions, 1, "删之前这条会话确实在")
	sessionID := daemonSessionID(t, rig.d, convID(903))
	require.NotZero(t, sessionID)
	require.NotEmpty(t, daemonMessagesOfSession(t, rig.d, sessionID), "删之前它确实有转录")

	var deleted wire.SessionDeleteResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionDelete,
		wire.SessionDeleteParams{ConversationID: convID(903)}, &deleted))
	assert.True(t, deleted.Deleted)

	var after wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &after))
	assert.Empty(t, after.Sessions, "删掉的会话不得再出现在清单里")

	assert.Empty(t, daemonMessagesOfSession(t, rig.d, sessionID),
		"那条会话的转录必须一行不剩 —— 按本地主键直查,身份行没了也不留孤儿")
	assert.Zero(t, daemonFrameSeqRows(t, rig.d, sessionID),
		"帧编号台账同样是这条转录的一部分:身份行与它的全部转录一并消失")

	// 再删一次:server 的删除待办会重放,报错会让它永远重放下去。
	var again wire.SessionDeleteResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionDelete,
		wire.SessionDeleteParams{ConversationID: convID(903)}, &again), "重复删除必须幂等")
	assert.True(t, again.Deleted)
}

// TestIntegration_SessionDelete_ScopedToTheCallersPeer 钉住删除的权限边界:删除按
// 与 list / pull 同一条 (对端, 会话) 复合键定位(ResolveSessionPeer)。会话 id 是各
// 客户端本地自增的,不带对端限定的删除会让任何一台已配对设备照着裸数字删掉别人的
// 对话 —— 这是本 wire 上第一个破坏性方法,越界的代价不再是「看到了不该看的」。
func TestIntegration_SessionDelete_ScopedToTheCallersPeer(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "mine"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 904)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	other := pairSecondDevice(t, rig.d, "sha256:other-device")
	var stolen wire.SessionDeleteResult
	require.NoError(t, callRig(t, other, wire.MethodSessionDelete,
		wire.SessionDeleteParams{ConversationID: convID(904)}, &stolen), "删自己名下不存在的会话是幂等成功")

	var mine wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &mine))
	require.Len(t, mine.Sessions, 1, "另一个对端删不掉别人的会话")

	var page wire.SessionPullResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(904)}, &page))
	assert.NotEmpty(t, page.Notifications, "它的转录也必须原封不动,补齐照常读得到")

	// 配对身份点名别人的对端同样删不动(点名 origin 是账号级能力)。
	var named wire.SessionDeleteResult
	err := callRig(t, other, wire.MethodSessionDelete,
		wire.SessionDeleteParams{ConversationID: convID(904), PeerFingerprint: "sha256:desktop-test"}, &named)
	require.Error(t, err)
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(rpcerror.ErrUnauthorized.Code), rpcErr.Code)
}

// TestIntegration_SessionCatchup_PendingWaitersNeverCrossPeers 覆盖 R16,并钉住本轮
// 换身份之后那条泄漏路径的形态。
//
// 待决策不在库里,它挂在 backend runtime 的内存里、只按一个 int64 会话键索引。从前
// 那个键是**客户端报的裸数字**,而会话号是各客户端本地自增的主键 —— 两台设备的 42 号
// 会话在 backend 那边并成一条:对端 A 只要自己也有一行 42,就能读到 B 那条正在跑的
// 会话的 requestID、工具名与完整工具入参,还能照着 requestID 替 B 提交审批。
//
// 对话身份全局唯一之后,那种"同号会话"**由构造消失**:每个发起端各铸各的 uuid,daemon
// 把它折成的 backend 会话键必然不同(见 runtimeSessionID)。这条用例因此改成两个对端
// 各持**自己那条对话**,断言仍然缺一不可:A 查不到 B 的待决策,A 提交了也不会有任何
// waiter 被回答,而正主自己仍然答得了自己那条(把所有人都挡掉同样能让前两条通过)。
//
// keyedApprovalRunner 按 backend 自己那把会话键索引待决策,与真实 backend 一致
// (claudecode 的 sessionKey(id)、codex 的 r.active[sessionID]),所以"会不会并轨"
// 在它身上如实反映生产行为。
func TestIntegration_SessionCatchup_PendingWaitersNeverCrossPeers(t *testing.T) {
	const (
		ownerSID int64 = 42
		otherSID int64 = 43
	)

	gate := make(chan struct{})
	runner := newKeyedApprovalRunner(gate)
	rig := bootKeyedApprovalRig(t, runner)

	// 另一台**不同指纹**的已配对设备,先跑完它自己那条对话 —— 它因此在这台 daemon 上
	// 有了一行,但没有任何待决策。这正是泄漏的前提:findOwnSession 查得到行,于是继续
	// 去问 backend。
	other := pairSecondDevice(t, rig.d, "sha256:other-device")
	startRunAs(t, other, rig.dir, otherSID, noApprovalText)
	awaitLifecycle(t, other, otherSID, wire.SessionLifecycleIdle)

	// 正主那条对话此刻正卡在一条工具审批上。
	events, _ := rig.startRun(t, ownerSID)
	awaitText(t, rig.previews, "blocked")
	require.Eventually(t, func() bool { return runner.waiterCount() == 1 },
		5*time.Second, 20*time.Millisecond, "正主那条会话应当卡在审批上")

	var mine wire.SessionPendingWaitersResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: convID(ownerSID)}, &mine))
	require.Len(t, mine.ToolPermissions, 1, "正主必须查得到自己那条待决策")

	// 两条对话在 backend 那边是两条:另一个对端问自己那条,拿到的是空,而不是正主那条。
	var theirsOwn wire.SessionPendingWaitersResult
	require.NoError(t, callRig(t, other, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: convID(otherSID)}, &theirsOwn))
	assert.Empty(t, theirsOwn.ToolPermissions,
		"两条对话在 backend 上并轨了 —— 另一个对端从自己那条会话读到了别人的审批载荷")

	// ① 查询:另一个对端点名正主那条对话也拿不到任何东西(那一行不在它名下)。
	var theirs wire.SessionPendingWaitersResult
	require.NoError(t, callRig(t, other, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: convID(ownerSID)}, &theirs))
	assert.Empty(t, theirs.ToolPermissions,
		"另一个对端点名别人的对话时泄漏了审批载荷")
	assert.Empty(t, theirs.AskUserQuestions)

	// ② 提交:另一个对端替不了别人答。daemon 侧按 R8 一律回成功(重连的客户端分不清
	// 自己上一次提交到没到),所以判据只能是「backend 那边有没有 waiter 真被回答」。
	var ok wire.OK
	require.NoError(t, callRig(t, other, wire.MethodSubmitToolPermission,
		wire.SubmitToolPermissionParams{
			ConversationID: convID(otherSID), RequestID: "req-of-the-owner", Allow: true,
		}, &ok))
	assert.Empty(t, runner.deliveredIDs(),
		"另一个对端替正主提交了审批 —— 正主的子进程会把它当成机主本人点的允许")

	// ②′ 同一件事,但**点名正主那条对话的 uuid**。步骤 ② 用的是 other 自己那条对话,
	// 构造不出这个状态。它钉的是身份收缩之后真正剩下的那条路:backend 的会话键现在只由
	// conversation_id 折出来、不再含对端(见 resolveSessionCapability),所以「知道那个
	// uuid 的人摸不到那一轮」只剩一道闸 —— 接管的唯一入口 session.attach 按对端收窄。
	// 这一条把那道闸的后果钉在 RPC 边界上:哪天它被放宽,这里会红。
	var crossOK wire.OK
	require.NoError(t, callRig(t, other, wire.MethodSubmitToolPermission,
		wire.SubmitToolPermissionParams{
			ConversationID: convID(ownerSID), RequestID: "req-of-the-owner", Allow: true,
		}, &crossOK))
	assert.Empty(t, runner.deliveredIDs(),
		"另一个对端点名正主那条对话就替他答了审批 —— 控制 RPC 缺一次归属复核")

	// ③ 旧的「同号会话」构造已经构造不出:线上再也放不进一个裸会话号,RPC 边界以
	// 「参数不合法」把它挡在解析之前 —— 那条泄漏路径不是被更好地防住了,是没有了。
	var rejected wire.SessionPendingWaitersResult
	err := callRig(t, other, wire.MethodSessionPendingWaiters,
		wire.SessionPendingWaitersParams{ConversationID: "42"}, &rejected)
	require.Error(t, err, "裸会话号不再是一条合法的对话身份")
	var rpcErr *rpcerror.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, rpcerror.CodeInvalidParams, rpcErr.Code)

	// ④ 正主自己仍然答得了:隔离不是把所有人都挡掉。
	ownerCtx, ownerCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer ownerCancel()
	require.NoError(t, rig.runner.SubmitToolPermission(ownerCtx, ownerSID, "req-of-the-owner", true, false, ""))
	assert.Equal(t, []string{"req-of-the-owner"}, runner.deliveredIDs(),
		"正主对自己那条会话的提交必须真的送达 backend")

	close(gate)
	_ = drainRuntimeEvents(t, events, 5*time.Second)
}

// TestIntegration_SessionCatchup_DaemonRestartMarksSessionsInterrupted 覆盖 R10:
// daemon 启动时把库里全部非终态会话标记为已中断。中断态会话的**历史仍可读**(客户端
// 靠它把断连前的转录补完),但接不回实时流 —— 那一轮的子进程随上一个 daemon 进程消亡了,
// 接管它等于让客户端对着一条永远不会再产出任何东西的会话无限期等下去。
func TestIntegration_SessionCatchup_DaemonRestartMarksSessionsInterrupted(t *testing.T) {
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode,
		&pacedBackendRunner{events: []agentruntime.Event{
			agentruntime.TextDelta{Text: "hello"},
			agentruntime.Done{},
		}})
	t.Cleanup(restore)

	dir, err := os.MkdirTemp("", "ard-restart")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	// 第一台 daemon:跑一轮,留下一条非终态(idle)会话与它的转录。
	first := bootRigInDir(t, dir)
	events, _ := first.startRun(t, 903)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	var before wire.SessionListResult
	require.NoError(t, callRig(t, first.cli, wire.MethodSessionList, nil, &before))
	require.Len(t, before.Sessions, 1)
	require.Equal(t, wire.SessionLifecycleIdle, before.Sessions[0].LifecycleState)
	wantSeq := before.Sessions[0].LatestSeq
	require.Positive(t, wantSeq)

	first.stop()

	// 第二台 daemon:同一个数据目录 = 同一个库,同一份帧编号台账。
	second := bootRigInDir(t, dir)

	var after wire.SessionListResult
	require.NoError(t, callRig(t, second.cli, wire.MethodSessionList, nil, &after))
	require.Len(t, after.Sessions, 1, "重启不该让会话从清单里消失 —— 它的历史还在")
	assert.Equal(t, wire.SessionLifecycleInterrupted, after.Sessions[0].LifecycleState)
	assert.False(t, after.Sessions[0].WaitingForInput, "等待输入是实时叠加,重启后无人可答")
	assert.Equal(t, wantSeq, after.Sessions[0].LatestSeq, "转录与编号都不因重启而变")

	// 历史可读:补齐照旧把这条转录的持久帧按原来的号交出来。
	var page wire.SessionPullResult
	require.NoError(t, callRig(t, second.cli, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(903)}, &page))
	assert.Len(t, page.Notifications, int(wantSeq), "中断态会话的历史必须照样拉得出来")

	// 不可续跑。
	var attached wire.SessionAttachResult
	err = callRig(t, second.cli, wire.MethodSessionAttach, wire.SessionAttachParams{ConversationID: convID(903)}, &attached)
	require.Error(t, err, "中断态会话不可续跑")
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, int32(wire.ErrCodeNoActiveTurn), rpcErr.Code)
}

// ── 断连补齐:硬不变量 ──────────────────────────────────────────────────────

// recordedNotify 是客户端**实际拿到**的一条通知:方法、它在 daemon 帧编号里的
// 序号、以及剥掉 seq 之后的规范化载荷。实时推送与补齐拉取都归一到这个形状,
// 两条路径因此可以逐条比对。
type recordedNotify struct {
	Method  string
	Seq     int64
	Payload string
}

// notifyRecorder 收集一次运行里客户端拿到的全部通知。
type notifyRecorder struct {
	mu  sync.Mutex
	got []recordedNotify
}

// recordedNotifyMethods 是 daemon → client 的五类通知。
var recordedNotifyMethods = map[string]struct{}{
	wire.NotifyEvent:                 {},
	wire.NotifyRunResultDone:         {},
	wire.NotifyAutonomousTurnStarted: {},
	wire.NotifyAutonomousTurnEvent:   {},
	wire.NotifyAutonomousTurnDone:    {},
}

func (r *notifyRecorder) observeLive(t *testing.T, method string, raw json.RawMessage) {
	seq, payload := splitSeq(t, raw)
	r.add(recordedNotify{Method: method, Seq: seq, Payload: payload})
}

func (r *notifyRecorder) add(n recordedNotify) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, n)
}

// splitSeq 把一帧拆成 (seq, 剥掉 seq 的规范化载荷)。实时帧带 seq、补齐页的载荷不带,
// 归一后才能逐条比对同一条通知的字节。
func splitSeq(t *testing.T, raw json.RawMessage) (int64, string) {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	var seq int64
	if v, ok := m["seq"].(float64); ok {
		seq = int64(v)
	}
	delete(m, "seq")
	canonicalJSON, err := json.Marshal(m)
	require.NoError(t, err)
	return seq, string(canonicalJSON)
}

// recordingClient 在客户端这一侧记账:它包住真 ProtobufConnection,订阅五类
// 实时通知。记账点在
// *remote.Runtime 之外,所以它记的就是「客户端拿到了什么」,不掺实现细节。
type recordingClient struct {
	client.ProtobufConnection
	t   *testing.T
	rec *notifyRecorder
}

func newRecordingClient(t *testing.T, conn client.ProtobufConnection, rec *notifyRecorder) *recordingClient {
	c := &recordingClient{ProtobufConnection: conn, t: t, rec: rec}
	conn.Conn().Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		encoded, err := proto.Marshal(notification)
		if err != nil {
			return err
		}
		legacy, err := protowire.DecodeNotification(encoded)
		if err != nil {
			return err
		}
		method, value, err := protowire.ProtoNotificationToWire(legacy)
		raw, _ := json.Marshal(value)
		if err == nil {
			if _, ok := recordedNotifyMethods[method]; ok {
				rec.observeLive(t, method, raw)
			}
		}
		return err
	})
	return c
}

// memCursor 是桌面端游标端口的内存替身:daemon 包里没有 chat_sessions,
// 而本用例要验的是「按游标补齐」的行为,不是它存在哪一列。
type memCursor struct {
	mu   sync.Mutex
	fp   devicefp.Carrier
	seqs map[int64]int64
}

func newMemCursor(fp devicefp.Carrier) *memCursor {
	return &memCursor{fp: fp, seqs: map[int64]int64{}}
}

func (m *memCursor) LoadCursor(_ context.Context, sessionID int64, fp devicefp.Carrier) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fp != m.fp {
		// R12:实例标识对不上就判游标失效。
		return 0, false, nil
	}
	return m.seqs[sessionID], true, nil
}

func (m *memCursor) SaveCursor(_ context.Context, sessionID int64, fp devicefp.Carrier, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fp != m.fp {
		return nil
	}
	if seq > m.seqs[sessionID] {
		m.seqs[sessionID] = seq
	}
	return nil
}

// durableRunner 在 rig 上造一个**带重连能力**的 *remote.Runtime:记账客户端 +
// 重连端口(重新 auth.connect 一条同设备连接,与真桌面端连接池重拨走的是同一条路)。
func (r *pairedTestRig) durableRunner(
	t *testing.T, rec *notifyRecorder, gate <-chan struct{}, states *connStateLog, previews *previewLog,
	extra ...remote.Option,
) *remote.Runtime {
	t.Helper()
	fp := identity.DaemonFingerprint(r.d.state.DaemonInstanceUUID)
	conn := r.connectSameDeviceProtobuf(t)
	r.proto = conn
	rt := remote.New(
		newRecordingClient(t, conn, rec),
		remote.WithPreviewSink(previews),
		remote.WithConversationIDResolver(convID),
		remote.WithDaemonFingerprint(fp),
		remote.WithSessionCursor(newMemCursor(fp)),
		remote.WithCursorFlushInterval(0),
		remote.WithConnStateObserver(states),
		remote.WithReconnectBackoff([]time.Duration{
			10 * time.Millisecond, 50 * time.Millisecond, 200 * time.Millisecond, time.Second,
		}),
		remote.WithReconnect(remote.ReconnectFunc(func(context.Context) (client.ProtobufConnection, devicefp.Carrier, error) {
			// gate 让用例决定「什么时候才允许重连」。用它把重连推到 daemon 把整轮
			// 都落完库之后,补齐就必然经 runtime.session.pull 拿回来 —— 否则重连
			// 恰好赶在事件产生之前,一切照旧走实时推送,这个用例就什么也没验到。
			if gate != nil {
				<-gate
			}
			return newRecordingClient(t, r.connectSameDeviceProtobuf(t), rec), fp, nil
		})),
	)
	for _, option := range extra {
		option(rt)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func (r *pairedTestRig) startRunOn(t *testing.T, rt *remote.Runtime, sid int64) (<-chan agentruntime.Event, *agentruntime.RunResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	events, result, err := rt.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "test-backend",
			},
		},
		AgentID: 1, SessionID: sid, Cwd: r.dir, UserText: "hi",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	return events, result
}

// scriptPhase 一个阶段:先等 gate(nil 不等),再把 events 逐条送进事件流。
type scriptPhase struct {
	gate   <-chan struct{}
	events []agentruntime.Event
}

// phasedBackendRunner 让用例精确控制「哪些事件在断连期间产生、哪些在补齐之后产生」。
type phasedBackendRunner struct {
	phases []scriptPhase
}

func (*phasedBackendRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (p *phasedBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, 1)
	go func() {
		defer close(ch)
		for _, ph := range p.phases {
			if ph.gate != nil {
				<-ph.gate
			}
			for _, ev := range ph.events {
				ch <- ev
				time.Sleep(5 * time.Millisecond) // 让 fanout 先把这一帧冲出去
			}
		}
	}()
	return ch, &agentruntime.RunResult{}, nil
}

// bootPhasedRig 起一个 rig 并把 backend 换成阶段脚本。
func bootPhasedRig(t *testing.T, r *phasedBackendRunner) *pairedTestRig {
	t.Helper()
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	// bootRemoteRig 自己也换过一次 backend;t.Cleanup 是后进先出,这里的还原先跑。
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, r))
	return rig
}

// awaitDurableDepth 等 daemon 侧的补齐水位攒够 want。读的是 daemon 自己的库,与补齐
// RPC 同源(块投影出的持久帧 + 帧编号台账)。
func awaitCheckpointContains(t *testing.T, r *pairedTestRig, sessionID int64, substrs ...string) {
	t.Helper()
	require.Eventually(t, func() bool {
		rows := daemonMessages(t, r.d, convID(sessionID))
		if len(rows) == 0 {
			return false
		}
		blocks := rows[len(rows)-1].BlocksJSON
		for _, s := range substrs {
			if !strings.Contains(blocks, s) {
				return false
			}
		}
		return true
	}, 10*time.Second, 10*time.Millisecond, "daemon 应在断连期间照常落库")
}

// collectAvailableEvents 把此刻已经到达的事件取空并原样交回(它们已经离开 channel,
// 不收回来后面的逐条比对就会凭空少几条)。
func collectAvailableEvents(events <-chan agentruntime.Event) []agentruntime.Event {
	var got []agentruntime.Event
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return got
			}
			got = append(got, ev)
		default:
			return got
		}
	}
}

// previewLog 收集**预览帧**里的事件。预览帧只用于即时呈现,不进 Run 交回的那条事件
// 流(那条流是消费方的转录来源),所以要看「逐 token 的文本确实实时到了」只能看这里
// —— 硬不变量 2 与硬不变量 1 因此可以分别断言,而不是互相顶掉。
type previewLog struct {
	mu   sync.Mutex
	got  []agentruntime.Event
	wake chan struct{}
}

func newPreviewLog() *previewLog { return &previewLog{wake: make(chan struct{}, 1)} }

func (p *previewLog) OnPreviewEvent(_ int64, ev agentruntime.Event) {
	p.mu.Lock()
	p.got = append(p.got, ev)
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// events 交回此刻收到的全部预览事件(按到达顺序)。轮末那条终态帧与预览帧走同一条
// 读循环、同一个顺序,所以 Run 的事件流一关闭,这一份就是完整的。
func (p *previewLog) events() []agentruntime.Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]agentruntime.Event(nil), p.got...)
}

// joined 把收到的预览 TextDelta 按到达顺序拼起来。
func (p *previewLog) joined() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var b strings.Builder
	for _, ev := range p.got {
		if td, ok := ev.(agentruntime.TextDelta); ok {
			b.WriteString(td.Text)
		}
	}
	return b.String()
}

// awaitPreviewOfType 等预览流里出现某个类型的事件并把它交回。
func awaitPreviewOfType[E agentruntime.Event](t *testing.T, p *previewLog) E {
	t.Helper()
	var found E
	require.Eventually(t, func() bool {
		for _, ev := range p.events() {
			if typed, ok := ev.(E); ok {
				found = typed
				return true
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "预览流里没等到 %T", found)
	return found
}

// awaitText 等预览流里出现某个片段(逐 token 呈现的判据)。
func (p *previewLog) awaitText(t *testing.T, want string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(p.joined(), want) },
		5*time.Second, 5*time.Millisecond, "预览帧里没等到 %q,只有 %q", want, p.joined())
}

// connStateLog 收集会话级连接态。用例靠它知道「补齐已经落定、回到实时了」,
// 也顺带证明这条信号真的传得到上层(前端那一步要拿它渲染断连指示器)。
type connStateLog struct {
	mu  sync.Mutex
	got map[int64][]remote.ConnState
}

func newConnStateLog() *connStateLog { return &connStateLog{got: map[int64][]remote.ConnState{}} }

func (c *connStateLog) OnSessionConnState(sessionID int64, st remote.SessionConnState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got[sessionID] = append(c.got[sessionID], st.State)
}

func (c *connStateLog) sawAfterReconnect(sessionID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := c.got[sessionID]
	for i := 1; i < len(seen); i++ {
		if seen[i-1] == remote.ConnStateReconnecting && seen[i] == remote.ConnStateConnected {
			return true
		}
	}
	return false
}

// TestIntegration_ReconnectCatchUp_MatchesUninterruptedRun 是本规格的**硬不变量**:
// 同一次会话执行,「中途掐断连接、隔一会儿重连补齐」最终落进 daemon 库里的转录,
// 必须与「全程不断连」逐字节相同 —— 断连只影响推送,不影响累积与 checkpoint。
//
// 这不再是逐条比对客户端收到的原始事件流:补齐只服务持久帧,拉回来的是块级内容而
// 不是逐 token 的过程(规格「两级帧与补齐」的**刻意行为变化**),断连期间产生的那段
// 因此必然以不同的粒度到达 —— 直连时是若干条 TextDelta,补齐时是合并后的一个块。
// 转录本身(消息行 + 块行)才是不随连接状态变化的那份真相,这正是「转录存储对齐」
// 要保证的东西。
//
// 真 daemon + 真 WebSocket + 真 *remote.Runtime。两次运行跑同一段三阶段脚本,唯一
// 区别是第二次在第一阶段之后 Close 掉那条 ws,并把重连推迟到 daemon 把第二阶段全部
// 落完库之后 —— 断连期间那几条因此只可能从 runtime.session.pull 回来。第三阶段在
// 补齐落定**之后**才产生,用来验证会话确实回到了实时推送,而不是补完就哑了。
//
// phase2 以一次工具往返收尾而不是纯文本增量:逐 token 的正文只在收口(FinishTurn)
// 时才定稿落库(决策 5,ShouldCheckpointAfter 不认 TextDelta),ToolResult 是本轮唯一
// 会触发 checkpoint 的时刻。没有它,断连期间产生的内容在重连那一刻根本还没落库,
// 补齐也就无从谈起 —— 这不是本用例要验的东西,让 phase2 在落库之后再断连才问得到
// 「重连补齐补不补得回来」。
func TestIntegration_ReconnectCatchUp_MatchesUninterruptedRun(t *testing.T) {
	const sid int64 = 100
	toolInput, err := json.Marshal(map[string]any{"path": "README.md"})
	require.NoError(t, err)
	phase1 := []agentruntime.Event{agentruntime.TextDelta{Text: "one"}, agentruntime.TextDelta{Text: "two"}}
	phase2 := []agentruntime.Event{
		agentruntime.TextDelta{Text: "three"}, agentruntime.TextDelta{Text: "four"},
		agentruntime.ToolCall{ID: "tu-1", Name: "Read", Input: toolInput},
		agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
	}
	phase3 := []agentruntime.Event{agentruntime.TextDelta{Text: "five"}, agentruntime.Done{}}

	var baselineEvents []agentruntime.Event
	var baselineTranscript []*transcript_entity.Message
	var baselineResult agentruntime.RunResult

	t.Run("uninterrupted", func(t *testing.T) {
		g1, g2 := make(chan struct{}), make(chan struct{})
		close(g1)
		close(g2)
		rig := bootPhasedRig(t, &phasedBackendRunner{phases: []scriptPhase{
			{events: phase1}, {gate: g1, events: phase2}, {gate: g2, events: phase3},
		}})
		rec := &notifyRecorder{}
		previews := newPreviewLog()
		rt := rig.durableRunner(t, rec, nil, newConnStateLog(), previews)
		events, result := rig.startRunOn(t, rt, sid)

		baselineEvents = drainRuntimeEvents(t, events, 10*time.Second)
		baselineResult = *result
		require.NotEmpty(t, baselineEvents, "全程不断连也该收到事件")
		assert.Equal(t, "onetwothreefourfive", previews.joined(),
			"硬不变量 2:逐 token 的正文实时到达(它走呈现出口,不进转录)")
		baselineTranscript = daemonMessages(t, rig.d, convID(sid))
		require.Len(t, baselineTranscript, 2, "一轮该落下用户 + assistant 两条消息")
	})

	t.Run("disconnect_then_catch_up", func(t *testing.T) {
		disconnected := make(chan struct{})
		caughtUp := make(chan struct{})
		rig := bootPhasedRig(t, &phasedBackendRunner{phases: []scriptPhase{
			{events: phase1}, {gate: disconnected, events: phase2}, {gate: caughtUp, events: phase3},
		}})
		rec := &notifyRecorder{}
		states := newConnStateLog()
		reconnectGate := make(chan struct{})
		previews := newPreviewLog()
		rt := rig.durableRunner(t, rec, reconnectGate, states, previews)
		events, result := rig.startRunOn(t, rt, sid)

		// 掐断:第一阶段已经实时到达(它是预览,只呈现、不进转录),第二阶段在断连
		// 期间产生。这期间进了转录的那几条要收回序列里,它们同样是这次运行交付出去的。
		previews.awaitText(t, "onetwo")
		got := collectAvailableEvents(events)
		require.NoError(t, rig.proto.Close())
		close(disconnected)

		// 等 daemon 把第二阶段落完库(此刻推送无人接收),再放行重连。
		awaitCheckpointContains(t, rig, sid, "four", `"type":"tool_result"`)
		close(reconnectGate)

		// 补齐落定 → 会话回到实时 → 第三阶段才开始产生。
		require.Eventually(t, func() bool { return states.sawAfterReconnect(sid) },
			10*time.Second, 10*time.Millisecond, "补齐后应回到 connected")
		close(caughtUp)

		got = append(got, drainRuntimeEvents(t, events, 15*time.Second)...)

		// 硬不变量:断连不改变最终落地的转录。daemon 侧的累积与 checkpoint 完全不
		// 依赖有没有人在听,两次运行喂的是同一段事件脚本,落出来的消息行/块行必须
		// 逐字节相同。
		gotTranscript := daemonMessages(t, rig.d, convID(sid))
		require.Len(t, gotTranscript, len(baselineTranscript))
		for i := range gotTranscript {
			assert.Equal(t, baselineTranscript[i].BlocksJSON, gotTranscript[i].BlocksJSON,
				"第 %d 条消息的正文不因断连而变", i)
		}
		assert.Equal(t, baselineResult.StopErr, result.StopErr, "断连不得把终态污染成失败")

		// 硬不变量 1 的判据本身:同一段执行,断连重连之后**交付给调用方的那条流**
		// 必须与全程不断连逐条相等 —— 不多一条(补齐重发已经看过的内容)、不少一条
		// (断连期间的内容补不回来)、不换序。
		assert.Equal(t, withoutWallClock(baselineEvents), withoutWallClock(got),
			"补齐后交付的事件流不得多一条、少一条或换序")

		// 断连期间产生的工具往返只可能经 runtime.session.pull 到达:客户端那时没有
		// 连接,不存在任何实时投递路径。这两条断言因此是本用例真正的判据 —— 补齐
		// 若读不到真实转录(比如仍是空桩),客户端就永远不会知道这次工具调用发生过。
		assert.Contains(t, got, agentruntime.ToolCall{ID: "tu-1", Name: "Read", Input: toolInput},
			"断连期间产生的工具调用必须经补齐到达客户端")
		assert.Contains(t, got, agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
			"断连期间产生的工具结果必须经补齐到达客户端")
		joined := joinTextDeltas(got)
		assert.Contains(t, joined, "three", "断连期间的正文同样只能经补齐到达")
		assert.Contains(t, joined, "four", "断连期间的正文同样只能经补齐到达")

		// 重连之后确实回到了实时推送,不是补完就哑了:第三阶段的内容必须经实时
		// 推送到达,而不是只靠 daemon 自己把轮跑完。
		assert.Contains(t, joined, "five",
			"补齐落定后,第三阶段的内容必须经实时推送到达客户端")
		var sawDone bool
		for _, ev := range got {
			if _, ok := ev.(agentruntime.Done); ok {
				sawDone = true
			}
		}
		assert.True(t, sawDone, "这一轮必须以 Done 收尾")
	})
}

// withoutWallClock 把收口那一帧上的**墙上时间**抹平(耗时 / 首 token 毫秒数)。
//
// 它们是这台机器这一次跑出来的测量值,两次运行天然不同,与「交付了什么内容、几条、
// 什么顺序」无关。除这两格之外的一切 —— 事件类型、每一格内容、条数、顺序 —— 都逐字
// 比对,重复投递、漏投递、换序都会当场判红。
func withoutWallClock(events []agentruntime.Event) []agentruntime.Event {
	out := make([]agentruntime.Event, 0, len(events))
	for _, ev := range events {
		if done, ok := ev.(agentruntime.Done); ok {
			done.DurationMs, done.FirstTokenMs, done.TokensPerSec = 0, 0, 0
			out = append(out, done)
			continue
		}
		out = append(out, ev)
	}
	return out
}

// joinTextDeltas 把一串事件里的 TextDelta 按到达顺序拼起来,供内容层面的比对——
// 补齐服务的是合并后的块,直连服务的是逐 token 的增量,拼接后的正文才是两者都该
// 认的公共尺度。
func joinTextDeltas(events []agentruntime.Event) string {
	var b strings.Builder
	for _, ev := range events {
		if td, ok := ev.(agentruntime.TextDelta); ok {
			b.WriteString(td.Text)
		}
	}
	return b.String()
}

// SelfFingerprint 满足 client.ProtobufConnection:本端在这条连接上出示的设备指纹。
func (c *rigProtobufConnection) SelfFingerprint() string { return string(rigDeviceFingerprint) }

// ── 转录存储对齐:agentred 落块 ───────────────────────────────

// transcriptScript 是这一族用例共用的一串后端事件:thinking 穿插、一次工具往返、
// 收尾一段正文。它刻意与 internal/pkg/transcript 的累积用例同形 —— 两个宿主跑的是
// 同一只累积器,这里要证明的正是「agentred 落下的那一份与桌面端逐字节相同」。
func transcriptScript(t *testing.T) []agentruntime.Event {
	t.Helper()
	toolInput, err := json.Marshal(map[string]any{"path": "README.md"})
	require.NoError(t, err)
	return []agentruntime.Event{
		agentruntime.ThinkingDelta{Text: "check the file"},
		agentruntime.TextDelta{Text: "reading"},
		agentruntime.ToolCall{ID: "tu-1", Name: "Read", Input: toolInput},
		agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
		agentruntime.TextDelta{Text: "done"},
		agentruntime.Done{},
	}
}

// desktopBlocksJSON 把同一串事件交给**共用的**累积器,得出桌面端会落进库的那份正文。
// 它不是「另一份实现」:调的就是 agentred 自己也在调的那只 dispatcher + accumulator,
// 断言因此是「两个宿主的落库正文逐字节相同」而不是「daemon 落了点什么」。
func desktopBlocksJSON(t *testing.T, script []agentruntime.Event) string {
	t.Helper()
	dispatcher := transcript.NewTurnDispatcher(transcript.Adapters{})
	acc := turn.New()
	turnCtx := &turn.TurnContext{Waits: turn.NewWaitTracker()}
	for _, ev := range script {
		require.NoError(t, dispatcher.Apply(context.Background(), ev, acc, discardTurnEmitter{}, turnCtx))
	}
	msg := &transcript_entity.Message{}
	require.NoError(t, msg.SetBlocks(acc.Finalize()))
	return msg.BlocksJSON
}

type discardTurnEmitter struct{}

func (discardTurnEmitter) Emit(context.Context, string, any) {}

// daemonSessionID 交出这条对话在这台 daemon 上的本地数字主键(没有则 0)。
func daemonSessionID(t *testing.T, d *Daemon, conversationID string) int64 {
	t.Helper()
	var sessionID int64
	require.NoError(t, d.db.Raw(
		"SELECT COALESCE(MAX(id), 0) FROM daemon_sessions WHERE conversation_id = ?", conversationID).
		Row().Scan(&sessionID))
	return sessionID
}

// daemonMessages 读出这台 daemon 库里某条对话的全部消息(含正文),按 seq 升序。
func daemonMessages(t *testing.T, d *Daemon, conversationID string) []*transcript_entity.Message {
	t.Helper()
	sessionID := daemonSessionID(t, d, conversationID)
	if sessionID == 0 {
		return nil
	}
	return daemonMessagesOfSession(t, d, sessionID)
}

// daemonMessagesOfSession 按本地会话主键读消息 —— 身份行已经被删掉之后仍看得见
// 转录有没有留成孤儿。
func daemonMessagesOfSession(t *testing.T, d *Daemon, sessionID int64) []*transcript_entity.Message {
	t.Helper()
	rows, err := transcript_repo.NewMessage().List(
		dbpkg.WithContextDB(context.Background(), d.db), sessionID)
	require.NoError(t, err)
	return rows
}

// Given 一轮远端执行跑完;
// When  去 agentred 自己的库里看;
// Then  落下的是与桌面端同形的消息行 + 块行(正文逐字节相同)。
func TestIntegration_RemoteTurn_LandsTheSameBlockTranscriptAsTheDesktop(t *testing.T) {
	script := transcriptScript(t)
	rig := bootRemoteRig(t, script)
	events, _ := rig.startRun(t, 700)
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(700))
		return len(messages) == 2
	}, 5*time.Second, 20*time.Millisecond, "一轮该落下用户 + assistant 两条消息,得到 %d 条", len(messages))

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, `[{"type":"text","data":{"text":"hi"}}]`, messages[0].BlocksJSON,
		"用户那一行是发起这轮的原文")
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, desktopBlocksJSON(t, script), messages[1].BlocksJSON,
		"两个宿主就同一串事件落下的正文必须逐字节相同")
}

// haltingBackendRunner 发完点名的那几条事件就**停在轮中**:channel 不关,轮次不收口。
// 它模拟的是「daemon 在一轮进行到一半时被杀掉」——崩溃后能看见什么,取决于崩溃之前
// checkpoint 过什么。
type haltingBackendRunner struct{ events []agentruntime.Event }

func (*haltingBackendRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (h *haltingBackendRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	ch := make(chan agentruntime.Event, len(h.events))
	go func() {
		for _, ev := range h.events {
			ch <- ev
			time.Sleep(5 * time.Millisecond)
		}
		// 刻意不 close:这一轮永远收不了口。
	}()
	return ch, &agentruntime.RunResult{}, nil
}

func (*haltingBackendRunner) Steer(context.Context, int64, agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	return agentruntime.SteerReceipt{}, nil
}
func (*haltingBackendRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

// Given 一轮跑到 ToolResult 之后就被掐断(daemon 进程消失);
// When  在同一个数据目录上重新起一台 daemon;
// Then  崩溃之前 checkpoint 过的那些块仍在库里 —— 在途那一轮靠 checkpoint 抗崩溃,
//
//	不另立 WAL(决策 5,桌面端 dispatcher_runtime.go 是同一条)。
func TestIntegration_MidTurnCrash_KeepsTheCheckpointedBlocks(t *testing.T) {
	toolInput, err := json.Marshal(map[string]any{"path": "README.md"})
	require.NoError(t, err)
	restore := agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, &haltingBackendRunner{events: []agentruntime.Event{
		agentruntime.TextDelta{Text: "reading"},
		agentruntime.ToolCall{ID: "tu-1", Name: "Read", Input: toolInput},
		agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"},
	}})
	t.Cleanup(restore)

	dir, err := os.MkdirTemp("", "ard-crash")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	rig := bootRigInDir(t, dir)
	_, _ = rig.startRun(t, 701)

	const wantBlocks = `[{"type":"text","data":{"text":"reading"}},` +
		`{"type":"tool_use","data":{"id":"tu-1","name":"Read","input":{"path":"README.md"}}},` +
		`{"type":"tool_result","data":{"tool_use_id":"tu-1","content":[{"type":"text","data":{"text":"ok"}}]}}]`
	require.Eventually(t, func() bool {
		rows := daemonMessages(t, rig.d, convID(701))
		return len(rows) == 2 && rows[1].BlocksJSON == wantBlocks
	}, 5*time.Second, 20*time.Millisecond, "ToolResult 之后该已经 checkpoint 过一次")

	// 崩溃:进程没了,轮次停在中途。
	rig.stop()

	restarted := bootRigInDir(t, dir)
	rows := daemonMessages(t, restarted.d, convID(701))
	require.Len(t, rows, 2, "重启后消息行仍在")
	assert.Equal(t, wantBlocks, rows[1].BlocksJSON, "崩溃前 checkpoint 过的块一个不少")
}

// daemonMessageFrameSeqs 数一数某一条消息在帧编号台账里占了几个号。0 = 它的持久帧
// 一个都没发布出去 —— 补齐交不出它,第二个订阅者也永远看不到它。
func daemonMessageFrameSeqs(t *testing.T, d *Daemon, sessionID, messageID int64) int64 {
	t.Helper()
	var count int64
	require.NoError(t, d.db.Raw(
		"SELECT COUNT(*) FROM chat_frame_seqs WHERE session_id = ? AND message_id = ?", sessionID, messageID).
		Row().Scan(&count))
	return count
}

// daemonFrameSeqRows 数一数这条会话在帧编号台账里还剩几行。
func daemonFrameSeqRows(t *testing.T, d *Daemon, sessionID int64) int64 {
	t.Helper()
	var count int64
	require.NoError(t, d.db.Raw(
		"SELECT COUNT(*) FROM chat_frame_seqs WHERE session_id = ?", sessionID).
		Row().Scan(&count))
	return count
}

// TestIntegration_SessionList_ReportsTheHighWaterWithoutNumberingAnything 钉住
// 会话清单那条 RPC 的两件事,它们是同一条纪律的两半:
//
//   - 报出的「最新 seq」就是持久编号计数器的末尾 —— 随后按它去 pull,拿回的最后
//     一帧的号必须正好等于它,否则对端会把两者的差当成跳号;
//   - 它**一行都不写**。规格明写清单无副作用(remote.Runtime.turnStartFloor 正是
//     靠这一条在每代连接开轮前探一次高水位),取号只发生在「真要发布或真被补齐」
//     那一刻(规格「帧编号」)。拿真去分配一次来回答高水位,会让一次只读探测替这个
//     对端的每一条对话都补齐编号。
//
// 跑完一轮之后台账里已经有号了:宿主实时发布持久帧时就取了(规格「两级帧与补齐」
// 第 3 条)。所以判据不是「台账为空」,而是**清单前后一行不差**。
func TestIntegration_SessionList_ReportsTheHighWaterWithoutNumberingAnything(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.TextDelta{Text: "hello"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 905)
	_ = drainRuntimeEvents(t, events, 5*time.Second)

	sessionID := daemonSessionID(t, rig.d, convID(905))
	require.NotZero(t, sessionID)
	require.NotEmpty(t, daemonMessagesOfSession(t, rig.d, sessionID), "这一轮确实落了转录")
	numbered := daemonFrameSeqRows(t, rig.d, sessionID)
	require.Positive(t, numbered, "这一轮的持久帧是实时发布出去的,发布那一刻就取了号")

	var list wire.SessionListResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &list))
	require.Len(t, list.Sessions, 1)
	latest := list.Sessions[0].LatestSeq
	require.Positive(t, latest, "有转录就有高水位")
	assert.Equal(t, numbered, daemonFrameSeqRows(t, rig.d, sessionID),
		"清单是只读探测:它不得给任何一条对话取一个号")

	// 再问一次:读两遍报的是同一个数,而不是第二次因为第一次写过了才稳定下来。
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionList, nil, &list))
	assert.Equal(t, latest, list.Sessions[0].LatestSeq, "只读探测必须可重复")
	assert.Equal(t, numbered, daemonFrameSeqRows(t, rig.d, sessionID))

	// 补齐拿回的末尾号必须正是清单报过的那个,而且它同样不再多编一个号 ——
	// 这一轮的帧全都在发布时编过了。
	var page wire.SessionPullResult
	require.NoError(t, callRig(t, rig.cli, wire.MethodSessionPull,
		wire.SessionPullParams{ConversationID: convID(905), Cursor: 0, Limit: 200}, &page))
	require.NotEmpty(t, page.Notifications)
	assert.Equal(t, latest, page.Notifications[len(page.Notifications)-1].Seq,
		"清单报的高水位必须等于补齐拿回的最后一个号")
	assert.Equal(t, numbered, daemonFrameSeqRows(t, rig.d, sessionID),
		"实时发布过的内容,补齐时沿用同一串号,不再重编")
}

// Given 一轮带着附件（浏览器控制台发的图走的就是 runtime.run 的 userBlocks）派发到 agentred;
// When  去 agentred 自己的库里看那一行用户消息;
// Then  文本块与附件块都在 —— 附件此前只到模型、从不进宿主的转录
//
//	(spec 2026-09-07-host-transcript-user-input 决策 3)。
//
// blockCapturingRunner 记下这一轮 backend 真正收到的 UserBlocks —— 「附件送没送去
// 执行」这件事只有在这里看得见。
type blockCapturingRunner struct {
	mu  sync.Mutex
	got []blocks.ContentBlock
}

func (*blockCapturingRunner) Capabilities() capability.Capabilities { return capability.Capabilities{} }

func (r *blockCapturingRunner) Run(_ context.Context, req agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	r.got = append([]blocks.ContentBlock(nil), req.UserBlocks...)
	r.mu.Unlock()
	ch := make(chan agentruntime.Event, 1)
	ch <- agentruntime.Done{}
	close(ch)
	return ch, &agentruntime.RunResult{}, nil
}

func (r *blockCapturingRunner) received() []blocks.ContentBlock {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]blocks.ContentBlock(nil), r.got...)
}

func TestIntegration_RunWithUserBlocks_LandsAttachmentsInTheUserMessage(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	rt := &blockCapturingRunner{}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	events, result, err := rig.runner.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "test-backend",
			},
		},
		AgentID: 1, SessionID: 780, Cwd: rig.dir, UserText: "look at this",
		UserBlocks: []blocks.ContentBlock{
			blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("PNGDATA")}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(780))
		return len(messages) == 2
	}, 5*time.Second, 20*time.Millisecond, "一轮该落下用户 + assistant 两条消息,得到 %d 条", len(messages))

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t,
		`[{"type":"text","data":{"text":"look at this"}},`+
			`{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5HREFUQQ=="}}}]`,
		messages[0].BlocksJSON,
		"附件要与文本一起落进用户那一行")

	// 落转录之外的另一半:这一轮的执行也要收到附件。
	got := rt.received()
	require.Len(t, got, 1, "backend 该收到那一个附件块")
	assert.IsType(t, blocks.ImageBlock{}, got[0], "收到的该是那张图")
}

// steerThenFinishRunner 把一轮劈成「插话前 / 插话后」两段:Run 先发一条正文停住,
// 收到 Steer 时发 SteerConsumed + 第二段正文 + Done 并收口。
type steerThenFinishRunner struct {
	mu   sync.Mutex
	live chan agentruntime.Event
}

func (*steerThenFinishRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (r *steerThenFinishRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live = make(chan agentruntime.Event, 16)
	r.live <- agentruntime.TextDelta{Text: "before-steer"}
	return r.live, &agentruntime.RunResult{}, nil
}

func (r *steerThenFinishRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live == nil {
		return agentruntime.SteerReceipt{}, nil
	}
	r.live <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: req.QueuedID, Text: req.Text}}}
	r.live <- agentruntime.TextDelta{Text: "after-steer"}
	r.live <- agentruntime.Done{}
	close(r.live)
	r.live = nil
	return agentruntime.SteerReceipt{}, nil
}

func (*steerThenFinishRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

// Given 一轮跑到一半,某台已配对设备插了一句话,后端把它消费掉;
// When  去 agentred 自己的库里看;
// Then  当前 assistant 就此收口,后面接着「一行带提交方来源的用户消息 + 一行新
//
//	assistant」—— 与桌面端做宿主时(chat_svc.persistConsumedSteers)同形。
//
// 此前 agentred 把 SteerConsumed 整个丢掉(internal/pkg/transcript/dispatcher.go:37
// 不注册它),插话文本一个字都不进转录,前后两段正文还被并成一个块:用户自己打的字
// 从此哪儿都找不回来,那是 2026-09-05 不变量 1 的「漏」
// (spec 2026-09-07-host-transcript-user-input 决策 1)。
func TestIntegration_SteerConsumed_SegmentsTheHostTranscript(t *testing.T) {
	rt := &steerThenFinishRunner{}
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	events, _ := rig.startRun(t, 790)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, 790, agentruntime.SteerRequest{QueuedID: "q-1", Text: "follow-up-from-user"})))
	drainRuntimeEvents(t, events, 5*time.Second)

	// 先等这一轮在 daemon 侧落完(后半段正文已经落库),再断言形状 —— 否则失败信息
	// 只会说「条件不满足」,看不出实际落成了几行。
	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(790))
		return len(messages) >= 2 &&
			strings.Contains(messages[len(messages)-1].BlocksJSON, "after-steer")
	}, 5*time.Second, 20*time.Millisecond, "等这一轮在 daemon 侧落完")
	require.Len(t, messages, 4,
		"插话要把这一轮切成四行(提问 / 前半段 / 插话 / 后半段),实际落成 %s",
		daemonRoleSummary(messages))

	assert.Equal(t, "user", messages[0].Role)
	assert.Equal(t, `[{"type":"text","data":{"text":"hi"}}]`, messages[0].BlocksJSON)
	assert.Equal(t, "assistant", messages[1].Role)
	assert.Equal(t, `[{"type":"text","data":{"text":"before-steer"}}]`, messages[1].BlocksJSON,
		"插话之前那一段就此收口,不再与后半段并成一个块")
	assert.Equal(t, "user", messages[2].Role)
	assert.Equal(t,
		`[{"type":"text","data":{"sourceDevice":"`+string(rigDeviceFingerprint)+`","sourceDeviceName":"test-mac",`+
			`"text":"follow-up-from-user"}}]`,
		messages[2].BlocksJSON,
		"插话落成一行用户消息,并带**提交方**的来源标识(R17)")
	assert.Equal(t, "assistant", messages[3].Role)
	assert.Equal(t, `[{"type":"text","data":{"text":"after-steer"}}]`, messages[3].BlocksJSON)

	// 这四行都要有持久帧号 —— 没有号的内容补齐交不出去,第二个订阅者也永远看不到它。
	for i, m := range messages {
		assert.NotZero(t, daemonMessageFrameSeqs(t, rig.d, m.SessionID, m.ID),
			"第 %d 行(role=%s)的持久帧必须已经取号发布", i, m.Role)
	}
}

// daemonRoleSummary 把一串消息压成「role:正文」的可读摘要,用在断言失败信息里。
func daemonRoleSummary(messages []*transcript_entity.Message) string {
	parts := make([]string, 0, len(messages))
	for _, m := range messages {
		parts = append(parts, m.Role+":"+m.BlocksJSON)
	}
	return strings.Join(parts, " | ")
}

// steerDuringToolRunner 精确重现 claudecode 的真实次序:PostToolUse hook 在 CLI 写出
// tool_result 帧**之前**就 drain 走排队消息,所以 SteerConsumed 会先于同一个工具的
// ToolResult 到达。
type steerDuringToolRunner struct {
	mu   sync.Mutex
	live chan agentruntime.Event
}

func (*steerDuringToolRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (r *steerDuringToolRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live = make(chan agentruntime.Event, 16)
	r.live <- agentruntime.ToolCall{ID: "tu-1", Name: "Read", Input: []byte(`{"path":"README.md"}`)}
	return r.live, &agentruntime.RunResult{}, nil
}

func (r *steerDuringToolRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live == nil {
		return agentruntime.SteerReceipt{}, nil
	}
	// 工具还在途:插话先到。
	r.live <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: req.QueuedID, Text: req.Text}}}
	r.live <- agentruntime.ToolResult{ToolCallID: "tu-1", Content: "ok"}
	r.live <- agentruntime.TextDelta{Text: "after-tool"}
	r.live <- agentruntime.Done{}
	close(r.live)
	r.live = nil
	return agentruntime.SteerReceipt{}, nil
}

func (*steerDuringToolRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

// Given 工具还在途时插话就被消费掉(claudecode 的真实次序);
// When  这一轮跑完;
// Then  分段发生在 tool_result **之后** —— tool_use 与它的 tool_result 留在同一条
//
//	assistant 里,插话那一行排在它们后面。
//
// 此刻就收口会把 tool_use 冻在旧消息里,随后的 tool_result 在新累加器里查不到它、
// 被当孤儿丢弃,工具卡永远停在 running。判据与桌面端同一条(chat_svc 的
// turnRun.applyLive:HasOpenToolUse 时先攒着)。
func TestIntegration_SteerConsumedWhileToolInFlight_SegmentsAfterTheToolResult(t *testing.T) {
	rt := &steerDuringToolRunner{}
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	events, _ := rig.startRun(t, 791)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, 791, agentruntime.SteerRequest{QueuedID: "q-1", Text: "mid-tool-steer"})))
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(791))
		return len(messages) >= 2 &&
			strings.Contains(messages[len(messages)-1].BlocksJSON, "after-tool")
	}, 5*time.Second, 20*time.Millisecond, "等这一轮在 daemon 侧落完")
	require.Len(t, messages, 4, "实际落成 %s", daemonRoleSummary(messages))

	assert.Equal(t,
		`[{"type":"tool_use","data":{"id":"tu-1","name":"Read","input":{"path":"README.md"}}},`+
			`{"type":"tool_result","data":{"tool_use_id":"tu-1","content":[{"type":"text","data":{"text":"ok"}}]}}]`,
		messages[1].BlocksJSON,
		"tool_use 与它的 tool_result 必须留在同一条 assistant 里 —— 分段要等工具收口")
	assert.Contains(t, messages[2].BlocksJSON, "mid-tool-steer", "插话排在工具那一段之后")
	assert.Equal(t, `[{"type":"text","data":{"text":"after-tool"}}]`, messages[3].BlocksJSON)
}

// Given 桌面端按 buildRunRequest 的**生产形状**派一轮过来 —— UserText 是这句话,
//
//	UserBlocks 是那条用户消息的**全部**块(chat.go:2468 `req.UserBlocks = bs`,
//	因此第一个就是同一句话的文本块),后面才跟着附件;
//
// When  去 agentred 自己的库里看那一行用户消息;
// Then  这句话只落一个文本块 —— 文本不得既从 UserText 落一遍、又从 UserBlocks 里
//
//	那个文本块再落一遍。
func TestIntegration_RunWithUserBlocksCarryingTheText_DoesNotLandTheTextTwice(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	rt := &blockCapturingRunner{}
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	events, result, err := rig.runner.Run(ctx, agentruntime.RunRequest{
		Backend: &engine_profile_entity.Backend{
			EngineProfile: engine_profile_entity.EngineProfile{
				Type: string(engine_profile_entity.TypeClaudeCode),
				ID:   1,
				Name: "test-backend",
			},
		},
		AgentID: 1, SessionID: 781, Cwd: rig.dir, UserText: "look at this",
		UserBlocks: []blocks.ContentBlock{
			&blocks.TextBlock{Text: "look at this"},
			blocks.ImageBlock{MediaType: "image/png", Source: blocks.BlobSource{Inline: []byte("PNGDATA")}},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(781))
		return len(messages) == 2
	}, 5*time.Second, 20*time.Millisecond, "一轮该落下用户 + assistant 两条消息,得到 %d 条", len(messages))

	assert.Equal(t,
		`[{"type":"text","data":{"text":"look at this"}},`+
			`{"type":"image","data":{"media_type":"image/png","source":{"inline":"UE5HREFUQQ=="}}}]`,
		messages[0].BlocksJSON,
		"同一句话不得落成两个文本块")
}

// steerWhileToolNeverResolvesRunner 重现「在途 tool_use 的结果根本不走流」那一类工具
// (AskUserQuestion):插话被消费时工具还开着,而它的 tool_result 永远不会到 ——
// 随后到的是普通正文,再往后这一轮就收尾了。
type steerWhileToolNeverResolvesRunner struct {
	mu   sync.Mutex
	live chan agentruntime.Event
	// tail 是插话之后这一轮还要发的全部事件(含 Done)。空表示 SteerConsumed 就是
	// 流上的最后一件事,通道紧接着关掉 —— 那一路走的是 finish 的收口兜底。
	tail []agentruntime.Event
}

func (*steerWhileToolNeverResolvesRunner) Capabilities() capability.Capabilities {
	return capability.Capabilities{}
}

func (r *steerWhileToolNeverResolvesRunner) Run(_ context.Context, _ agentruntime.RunRequest) (<-chan agentruntime.Event, *agentruntime.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live = make(chan agentruntime.Event, 16)
	r.live <- agentruntime.ToolCall{ID: "tu-1", Name: "AskUserQuestion", Input: []byte(`{"q":"which"}`)}
	return r.live, &agentruntime.RunResult{}, nil
}

func (r *steerWhileToolNeverResolvesRunner) Steer(_ context.Context, _ int64, req agentruntime.SteerRequest) (agentruntime.SteerReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live == nil {
		return agentruntime.SteerReceipt{}, nil
	}
	r.live <- agentruntime.SteerConsumed{Steers: []agentruntime.ConsumedSteer{{QueuedID: req.QueuedID, Text: req.Text}}}
	for _, ev := range r.tail {
		r.live <- ev
	}
	close(r.live)
	r.live = nil
	return agentruntime.SteerReceipt{}, nil
}

func (*steerWhileToolNeverResolvesRunner) Abort(context.Context, int64, uint64) (agentruntime.AbortOutcome, error) {
	return agentruntime.AbortOutcome{}, nil
}

// Given 挂着一个结果永远不入流的 tool_use(AskUserQuestion 这类),插话在此刻被消费,
//
//	随后到的是普通正文而不是 tool_result;
//
// When  这一轮跑完;
// Then  分段最多推迟一个事件就落地:tool_use 那一段就此收口,插话排在它后面,后半段
//
//	正文落进新开的那条 assistant。
//
// 桌面端做宿主时这条规则早就有(chat_svc.turnRun.applyLive 的「推迟至多一个事件」,
// 用例 TestSend_SteerConsumedSplitsAnywayWhenPendingToolNeverResolves),而 agentred
// 只在「工具收口」那一刻才 flush —— 结果不止是分段位置不同:插话被一路拖到轮末,再由
// turnTranscript.finish 连同 pendingSteers 一起丢掉,用户自己打的字哪儿都找不回来。
// 同一件事两台宿主两种结果,正是 8012c2b3 要治的那条(决策 1)。
func TestIntegration_SteerWhileToolNeverResolves_SegmentsAnyway(t *testing.T) {
	rt := &steerWhileToolNeverResolvesRunner{
		tail: []agentruntime.Event{agentruntime.TextDelta{Text: "after-steer"}, agentruntime.Done{}},
	}
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	events, _ := rig.startRun(t, 792)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, 792, agentruntime.SteerRequest{QueuedID: "q-1", Text: "never-resolving-steer"})))
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(792))
		return len(messages) >= 2 &&
			strings.Contains(messages[len(messages)-1].BlocksJSON, "after-steer")
	}, 5*time.Second, 20*time.Millisecond, "等这一轮在 daemon 侧落完")
	require.Len(t, messages, 4,
		"插话要把这一轮切成四行(提问 / 前半段 / 插话 / 后半段),实际落成 %s",
		daemonRoleSummary(messages))

	assert.Equal(t,
		`[{"type":"tool_use","data":{"id":"tu-1","name":"AskUserQuestion","input":{"q":"which"}}}]`,
		messages[1].BlocksJSON,
		"永远等不到 tool_result 的那一段就此收口,推迟必须是有界的")
	assert.Equal(t,
		`[{"type":"text","data":{"sourceDevice":"`+string(rigDeviceFingerprint)+`","sourceDeviceName":"test-mac",`+
			`"text":"never-resolving-steer"}}]`,
		messages[2].BlocksJSON,
		"插话落成一行用户消息 —— 拖到轮末就会被 finish 连同 pendingSteers 一起丢掉")
	assert.Equal(t, `[{"type":"text","data":{"text":"after-steer"}}]`, messages[3].BlocksJSON,
		"分段之后的正文落在新 assistant 上,说明推迟是有界的")

	for i, m := range messages {
		assert.NotZero(t, daemonMessageFrameSeqs(t, rig.d, m.SessionID, m.ID),
			"第 %d 行(role=%s)的持久帧必须已经取号发布", i, m.Role)
	}
}

// Given 同样挂着一个结果永远不入流的 tool_use,而插话就是事件流上的**最后**一件事
//
//	(子进程随即消失 / 生成号作废,通道直接关掉,没有第二个事件来触发「推迟至多
//	一个事件」);
//
// When  这一轮收口;
// Then  收口那一刻仍要把它落下 —— 插话已经被后端消费进这一轮的上下文了,不落就是
//
//	用户打的字进了模型却没进转录,谁也找不回来。它排在收口的回复之后,后面没有内容,
//	不另开一条空的(桌面端做宿主时是 chat_svc.persistTrailingSteers)。
func TestIntegration_SteerAsTheLastEventOfTheTurn_StillLandsAtFinish(t *testing.T) {
	rt := &steerWhileToolNeverResolvesRunner{}
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	t.Cleanup(agentruntime.SwapRuntimeForTest(engine_profile_entity.TypeClaudeCode, rt))

	events, _ := rig.startRun(t, 793)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	require.NoError(t, steerErr(rig.runner.Steer(ctx, 793, agentruntime.SteerRequest{QueuedID: "q-1", Text: "last-word"})))
	drainRuntimeEvents(t, events, 5*time.Second)

	var messages []*transcript_entity.Message
	require.Eventually(t, func() bool {
		messages = daemonMessages(t, rig.d, convID(793))
		return len(messages) >= 3
	}, 5*time.Second, 20*time.Millisecond, "等这一轮在 daemon 侧收口")
	require.Len(t, messages, 3,
		"收口那一刻插话要落进转录(提问 / 回复 / 插话),实际落成 %s",
		daemonRoleSummary(messages))

	assert.Equal(t,
		`[{"type":"text","data":{"sourceDevice":"`+string(rigDeviceFingerprint)+`","sourceDeviceName":"test-mac",`+
			`"text":"last-word"}}]`,
		messages[2].BlocksJSON,
		"轮末那一刻仍要落下插话那一行")
	assert.Eventually(t, func() bool {
		return daemonMessageFrameSeqs(t, rig.d, messages[2].SessionID, messages[2].ID) > 0
	}, 5*time.Second, 20*time.Millisecond, "插话那一行的持久帧必须取号发布 —— 没有号的内容补齐交不出去")
}

// Given agentred 起完;
// When  去问 claudecode runtime 拿没拿到 hook 位置簿;
// Then  拿到了 —— 远端会话里 PostToolUse hook 的 cwd(Bash `cd` 之后的目录)只在这台
//
//	设备上可得(spec 决策 17),漏注入时 hook 照常上报、却没人把它盖到工具事件上,
//	桌面端永远看不到远端会话的 `cd`。
func TestIntegration_DaemonBoot_WiresTheClaudecodeHookLocations(t *testing.T) {
	rig := bootRemoteRig(t, []agentruntime.Event{agentruntime.Done{}})
	_ = rig

	assert.True(t, claudecode.Default().HookLocationsConfigured(),
		"agentred 起完必须把 gateway 的 hook 位置簿注入 claudecode runtime,否则远端会话的 hook cwd 到不了桌面")
}

// Given agentred 上的运行时产出带位置的工具事件(调用目录、结果目录、ExitWorktree 删除的
//
//	撤销标记);
//
// When  这一轮经真 WS 回到桌面端;
// Then  桌面端收到的事件带着同样的目录与撤销标记 —— 远端会话的位置信号随事件到达。
func TestIntegration_RemoteRuntime_ToolLocationSignalsReachTheDesktop(t *testing.T) {
	meta := `{"action":"remove","worktreePath":"/srv/repo/.claude/worktrees/x","restoredCwd":"/srv/repo","` + agentruntime.RevokeRootMetaKey + `":"/srv/repo/.claude/worktrees/x"}`
	rig := bootRemoteRig(t, []agentruntime.Event{
		agentruntime.ToolCall{ID: "x1", Name: "ExitWorktree", Input: json.RawMessage(`{"action":"remove"}`), Cwd: "/srv/repo/.claude/worktrees/x"},
		agentruntime.ToolResult{ToolCallID: "x1", Content: "Exited", Meta: json.RawMessage(meta), Cwd: "/srv/repo"},
		agentruntime.Done{},
	})
	events, _ := rig.startRun(t, 790)
	got := append(drainRuntimeEvents(t, events, 5*time.Second), rig.previews.events()...)

	var call *agentruntime.ToolCall
	var result *agentruntime.ToolResult
	for _, ev := range got {
		switch e := ev.(type) {
		case agentruntime.ToolCall:
			call = &e
		case agentruntime.ToolResult:
			result = &e
		}
	}
	require.NotNil(t, call)
	require.NotNil(t, result)
	assert.Equal(t, "/srv/repo/.claude/worktrees/x", call.Cwd)
	assert.Equal(t, "/srv/repo", result.Cwd)
	var m map[string]any
	require.NoError(t, json.Unmarshal(result.Meta, &m))
	assert.Equal(t, "/srv/repo/.claude/worktrees/x", m[agentruntime.RevokeRootMetaKey])
}

func steerErr(_ agentruntime.SteerReceipt, err error) error { return err }
