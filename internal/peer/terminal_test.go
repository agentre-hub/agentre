package peer

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/handlers"
	"github.com/agentre-hub/agentre/internal/daemon/relaytransport"
	"github.com/agentre-hub/agentre/internal/model/entity/app_setting_entity"
	"github.com/agentre-hub/agentre/internal/pkg/pty"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo"
	"github.com/agentre-hub/agentre/internal/repository/app_setting_repo/mock_app_setting_repo"
	"github.com/agentre-hub/agentre/internal/service/app_settings_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

// terminalHandle 是一个只记账的 PTY:Close 之后按真实后端的约定交出 "killed"。
type terminalHandle struct {
	data    chan []byte
	exit    chan pty.ExitInfo
	written chan []byte
	closed  chan struct{}
	once    sync.Once
}

func (h *terminalHandle) Write(p []byte) (int, error) {
	h.written <- append([]byte(nil), p...)
	return len(p), nil
}
func (h *terminalHandle) Resize(uint16, uint16) error { return nil }
func (h *terminalHandle) Close() error {
	h.once.Do(func() {
		close(h.closed)
		h.exit <- pty.ExitInfo{Code: -1, Reason: "killed"}
		close(h.exit)
		close(h.data)
	})
	return nil
}
func (h *terminalHandle) Data() <-chan []byte       { return h.data }
func (h *terminalHandle) Exit() <-chan pty.ExitInfo { return h.exit }

type terminalBackend struct {
	mu      sync.Mutex
	handles []*terminalHandle
	// opening 非 nil 时 Open 报到后等 release,用来卡在「已放行、还没开出来」那一刻。
	opening chan struct{}
	release chan struct{}
}

func (b *terminalBackend) Open(context.Context, pty.Spec) (handlers.PTYHandle, error) {
	if b.opening != nil {
		b.opening <- struct{}{}
		<-b.release
	}
	h := &terminalHandle{
		data: make(chan []byte, 1), exit: make(chan pty.ExitInfo, 1),
		written: make(chan []byte, 1), closed: make(chan struct{}),
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handles = append(b.handles, h)
	return h, nil
}

func (b *terminalBackend) opened() []*terminalHandle {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]*terminalHandle(nil), b.handles...)
}

// settingsStore 是设置表的内存替身,按键存取。
func settingsStore(t *testing.T, readErr error) {
	t.Helper()
	var mu sync.Mutex
	rows := map[string]*app_setting_entity.AppSetting{}
	repo := mock_app_setting_repo.NewMockAppSettingRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, key string) (*app_setting_entity.AppSetting, error) {
			mu.Lock()
			defer mu.Unlock()
			return rows[key], readErr
		})
	repo.EXPECT().Set(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(
		func(_ context.Context, row *app_setting_entity.AppSetting) error {
			mu.Lock()
			defer mu.Unlock()
			rows[row.Key] = row
			return nil
		})
	previous := app_setting_repo.AppSetting()
	app_setting_repo.RegisterAppSetting(repo)
	t.Cleanup(func() { app_setting_repo.RegisterAppSetting(previous) })
}

// allowConsoleTerminal 走设置页那条写入路径。
func allowConsoleTerminal(t *testing.T, allowed string) {
	t.Helper()
	_, err := app_settings_svc.AppSettings().Update(t.Context(), &app_settings_svc.UpdateRequest{
		Entries: []app_settings_svc.SettingEntry{{Key: app_setting_entity.KeyConsoleTerminalAllowed, Value: allowed}},
	})
	require.NoError(t, err)
}

type terminalPeer struct {
	conn          *protorpc.Conn
	server        *protorpc.Conn
	notifications chan *agentrewire.RpcNotification
}

// newTerminalInbound 用生产装配,只把开 PTY 的后端换成替身。
func newTerminalInbound(backend handlers.PTYBackend) *Inbound {
	inbound := NewInbound(relaytransport.NewHubLink(relaytransport.HubLinkOptions{
		ServerURL: "http://127.0.0.1:1", AccessToken: "terminal-test",
	}))
	inbound.terminals = backend
	return inbound
}

func dialTerminalPeer(t *testing.T, inbound *Inbound, state protorpc.AuthState) terminalPeer {
	t.Helper()
	clientTransport, serverTransport := peerProtoPipePair()
	server := protorpc.NewConn(serverTransport, inbound.protobufRegistry.Clone())
	inbound.bindProtobufConn(server)
	server.SetAuth(state)
	notifications := make(chan *agentrewire.RpcNotification, 8)
	registry := protorpc.NewRegistry()
	registry.RegisterNotification(func(_ context.Context, n *agentrewire.RpcNotification) { notifications <- n })
	client := protorpc.NewConn(clientTransport, registry)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = client.Close() })
	go client.Serve(ctx)
	go server.Serve(ctx)
	return terminalPeer{conn: client, server: server, notifications: notifications}
}

var consoleAuth = protorpc.AuthState{Authenticated: true, Kind: "relay_client", DeviceFingerprint: "sha256:browser"}

func (p terminalPeer) open(ctx context.Context, id string) error {
	_, err := wirecall.TerminalOpen(ctx, wirecall.On(p.conn), &agentrewire.TerminalOpenRequest{TerminalId: id, Cwd: "/tmp", Cols: 80, Rows: 24})
	return err
}

func (p terminalPeer) write(ctx context.Context, id string) error {
	_, err := wirecall.TerminalWrite(ctx, wirecall.On(p.conn), &agentrewire.TerminalWriteRequest{TerminalId: id, Data: []byte("ls\n")})
	return err
}

// calls 是整族四个方法,逐个都要过闸门。
func (p terminalPeer) calls(ctx context.Context, id string) map[string]error {
	_, resizeErr := wirecall.TerminalResize(ctx, wirecall.On(p.conn), &agentrewire.TerminalResizeRequest{TerminalId: id, Cols: 90, Rows: 30})
	_, closeErr := wirecall.TerminalClose(ctx, wirecall.On(p.conn), &agentrewire.TerminalCloseRequest{TerminalId: id})
	return map[string]error{"open": p.open(ctx, id), "write": p.write(ctx, id), "resize": resizeErr, "close": closeErr}
}

func requireTerminalCode(t *testing.T, err error, want int32) {
	t.Helper()
	var rpcErr *protorpc.Error
	require.ErrorAs(t, err, &rpcErr)
	require.Equal(t, want, rpcErr.Code, rpcErr.Message)
}

func TestDesktopTerminal_GivenTheSwitchIsOff_WhenTheConsoleCallsAnyTerminalMethod_ThenItIsRefusedWithItsOwnCode(t *testing.T) {
	for name, readErr := range map[string]error{"从没设置过": nil, "设置读不出来": errors.New("boom")} {
		t.Run(name, func(t *testing.T) {
			settingsStore(t, readErr)
			backend := &terminalBackend{}
			console := dialTerminalPeer(t, newTerminalInbound(backend), consoleAuth)
			for method, err := range console.calls(t.Context(), "t1") {
				t.Run(method, func(t *testing.T) { requireTerminalCode(t, err, rpcerror.CodeTerminalNotAllowed) })
			}
			require.Empty(t, backend.opened(), "开关关着却起了 shell")
		})
	}
}

func TestDesktopTerminal_GivenTheSwitchIsOn_WhenTheConsoleOpensOne_ThenItWorksAndEndsWithTheConnection(t *testing.T) {
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	backend := &terminalBackend{}
	console := dialTerminalPeer(t, newTerminalInbound(backend), consoleAuth)

	require.NoError(t, console.open(t.Context(), "t1"))
	require.NoError(t, console.write(t.Context(), "t1"))
	handle := backend.opened()[0]
	require.Equal(t, []byte("ls\n"), <-handle.written)
	handle.data <- []byte("out")
	require.Equal(t, []byte("out"), (<-console.notifications).GetTerminalData().GetData())

	require.NoError(t, console.server.Close())
	select {
	case <-handle.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("连接断开后终端还活着")
	}
}

// 终端开在哪条连接上就只有那条连接够得着,猜中终端号也没用。
func TestDesktopTerminal_GivenAnotherConnectionsTerminal_WhenTheConsoleReachesForIt_ThenItIsNotFound(t *testing.T) {
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	backend := &terminalBackend{}
	inbound := newTerminalInbound(backend)
	owner := dialTerminalPeer(t, inbound, consoleAuth)
	other := dialTerminalPeer(t, inbound, consoleAuth)
	require.NoError(t, owner.open(t.Context(), "t1"))

	require.Error(t, other.write(t.Context(), "t1"))
	_, err := wirecall.TerminalResize(t.Context(), wirecall.On(other.conn), &agentrewire.TerminalResizeRequest{TerminalId: "t1", Cols: 90, Rows: 30})
	require.Error(t, err)
	_, err = wirecall.TerminalClose(t.Context(), wirecall.On(other.conn), &agentrewire.TerminalCloseRequest{TerminalId: "t1"})
	require.Error(t, err)
	assert.Empty(t, backend.opened()[0].written)
	select {
	case <-backend.opened()[0].closed:
		t.Fatal("另一条连接关掉了这条终端")
	default:
	}
}

// 开关只管控制台:同账号的别的机器此前开不了这台电脑的终端,打开开关也不给它们。
func TestDesktopTerminal_GivenTheSwitchIsOn_WhenAnotherMachineCalls_ThenItIsStillRefused(t *testing.T) {
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	backend := &terminalBackend{}
	inbound := newTerminalInbound(backend)
	for _, kind := range []string{"desktop", "agentred", "server_mirror", ""} {
		t.Run("kind="+kind, func(t *testing.T) {
			peer := dialTerminalPeer(t, inbound, protorpc.AuthState{Authenticated: true, Kind: kind, DeviceFingerprint: "sha256:other"})
			for method, err := range peer.calls(t.Context(), "t1") {
				t.Run(method, func(t *testing.T) { requireTerminalCode(t, err, rpcerror.CodeScopeDenied) })
			}
		})
	}
	t.Run("没握手", func(t *testing.T) {
		peer := dialTerminalPeer(t, inbound, protorpc.AuthState{Kind: "relay_client"})
		requireTerminalCode(t, peer.open(t.Context(), "t1"), rpcerror.CodeUnauthorized)
	})
	require.Empty(t, backend.opened())
}

func TestDesktopTerminal_GivenAnOpenOne_WhenTheSwitchIsTurnedOff_ThenItEndsAndTheConsoleIsTold(t *testing.T) {
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	backend := &terminalBackend{}
	console := dialTerminalPeer(t, newTerminalInbound(backend), consoleAuth)
	require.NoError(t, console.open(t.Context(), "t1"))

	allowConsoleTerminal(t, "false")

	select {
	case <-backend.opened()[0].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("关掉开关后终端还活着")
	}
	select {
	case n := <-console.notifications:
		require.Equal(t, "t1", n.GetTerminalExit().GetTerminalId())
	case <-time.After(2 * time.Second):
		t.Fatal("控制台没收到终端结束")
	}
	requireTerminalCode(t, console.write(t.Context(), "t1"), rpcerror.CodeTerminalNotAllowed)

	allowConsoleTerminal(t, "true")
	require.NoError(t, console.open(t.Context(), "t2"), "重新打开开关后同一条连接应当能再开")
}

// 放行之后、开出来之前关掉开关:这条终端不能活下来。
func TestDesktopTerminal_GivenAnOpenInFlight_WhenTheSwitchIsTurnedOff_ThenTheTerminalDoesNotSurvive(t *testing.T) {
	settingsStore(t, nil)
	allowConsoleTerminal(t, "true")
	backend := &terminalBackend{opening: make(chan struct{}), release: make(chan struct{})}
	console := dialTerminalPeer(t, newTerminalInbound(backend), consoleAuth)
	result := make(chan error, 1)
	go func() { result <- console.open(context.Background(), "t1") }()
	select {
	case <-backend.opening:
	case err := <-result:
		t.Fatalf("open 没有走到后端: %v", err)
	}

	allowConsoleTerminal(t, "false")
	close(backend.release)

	requireTerminalCode(t, <-result, rpcerror.CodeTerminalNotAllowed)
	select {
	case <-backend.opened()[0].closed:
	case <-time.After(2 * time.Second):
		t.Fatal("关掉开关时正在开的终端活了下来")
	}
}
