package server_svc_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/model/entity/server_state_entity"
	"github.com/agentre-hub/agentre/internal/pkg/keychain"
	"github.com/agentre-hub/agentre/internal/pkg/portforward"
	"github.com/agentre-hub/agentre/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo"
	"github.com/agentre-hub/agentre/internal/repository/server_state_repo/mock_server_state_repo"
	"github.com/agentre-hub/agentre/internal/service/server_svc"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/devicefp"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 本文件测桌面端经中继打开一条端口转发的整条路:常驻中继连接、一条虚拟通道、本机监听都是
// 真的,中继与设备是一份剧本。中继投不出数据时有两种收场——只收掉那一条流,或关掉整条通道
// ——浏览器都要看到失败,之后还能再打开。

// forwardRelay 是假中继:每条虚拟通道的另一端就是一台设备,收到 open 就回响应头与半截正文。
type forwardRelay struct {
	t        *testing.T
	server   *httptest.Server
	upgrades atomic.Int32

	mu       sync.Mutex
	channels []*forwardChannel
	// whole 为真时正文一次送完并以 eof 收尾。
	whole bool
}

type forwardChannel struct {
	id      string
	write   func(payload []byte) error
	conn    *protorpc.Conn
	in      chan []byte
	done    chan struct{}
	once    sync.Once
	streams chan string
}

func (c *forwardChannel) ReadFrame() ([]byte, error) {
	select {
	case frame := <-c.in:
		return frame, nil
	case <-c.done:
		return nil, io.EOF
	}
}
func (c *forwardChannel) WriteFrame(frame []byte) error { return c.write(frame) }
func (c *forwardChannel) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *forwardChannel) Done() <-chan struct{} { return c.done }

func (c *forwardChannel) notify(notification *agentrewire.RpcNotification) {
	_ = c.conn.Notify(notification)
}

func (c *forwardChannel) end(stream, reason string) {
	c.notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
		PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: stream, Reason: reason},
	}})
}

func newForwardRelay(t *testing.T) *forwardRelay {
	t.Helper()
	relay := &forwardRelay{t: t}
	relay.server = httptest.NewServer(http.HandlerFunc(relay.serve))
	t.Cleanup(relay.server.Close)
	return relay
}

func (r *forwardRelay) serve(w http.ResponseWriter, request *http.Request) {
	upgrader := &websocket.Upgrader{Subprotocols: []string{protorpc.Subprotocol}}
	ws, err := upgrader.Upgrade(w, request, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	r.upgrades.Add(1)
	var writing sync.Mutex
	open := map[string]*forwardChannel{}
	for {
		_, envelope, err := ws.ReadMessage()
		if err != nil {
			return
		}
		id, payload := unwrapRelayEnvelope(r.t, envelope)
		if channel := open[id]; channel != nil {
			if len(payload) == 0 {
				_ = channel.Close()
				delete(open, id)
				continue
			}
			channel.in <- append([]byte(nil), payload...)
			continue
		}
		if len(payload) == 0 {
			continue
		}
		// 新通道的第一帧是目标声明,不是协议帧。
		channel := &forwardChannel{
			id: id, in: make(chan []byte, 256), done: make(chan struct{}), streams: make(chan string, 8),
			write: func(frame []byte) error {
				writing.Lock()
				defer writing.Unlock()
				return ws.WriteMessage(websocket.BinaryMessage, wrapRelayEnvelope(id, frame))
			},
		}
		open[id] = channel
		r.answer(channel)
		r.mu.Lock()
		r.channels = append(r.channels, channel)
		r.mu.Unlock()
	}
}

func (r *forwardRelay) answer(channel *forwardChannel) {
	registry := protorpc.NewRegistry()
	channel.conn = protorpc.NewConn(channel, registry)
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{
				Ok: true, InstanceUuid: "uuid-1", ProtocolVersion: wireversion.Protocol, PeerFingerprint: "sha256:desktop",
			}, nil
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, open *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			id := open.GetStreamId()
			r.mu.Lock()
			whole := r.whole
			r.mu.Unlock()
			go func() {
				channel.notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
					PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: id, Status: http.StatusOK},
				}})
				channel.notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
					PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: []byte("body")},
				}})
				if whole {
					channel.end(id, "eof")
				}
				channel.streams <- id
			}()
			return &agentrewire.PortForwardOpenResponse{StreamId: id}, nil
		})
	go channel.conn.Serve(context.Background())
}

func (r *forwardRelay) sendWhole() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.whole = true
}

func (r *forwardRelay) opened() []*forwardChannel {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*forwardChannel(nil), r.channels...)
}

// relayDevices 是生产上「经账号中继借一条设备连接」那一步:每次借都在常驻连接上开一条新通道。
type relayDevices struct {
	service server_svc.ServerSvc
	// events 收会话那一侧的通知:它与转发共用同一条连接。
	events chan int64
}

type relayDeviceConn struct {
	conn interface {
		Conn() *protorpc.Conn
		Closed() <-chan struct{}
		Close() error
	}
}

func (c relayDeviceConn) Conn() *protorpc.Conn    { return c.conn.Conn() }
func (c relayDeviceConn) Closed() <-chan struct{} { return c.conn.Closed() }
func (c relayDeviceConn) Release()                { _ = c.conn.Close() }

func (d *relayDevices) Borrow(ctx context.Context, _ int64) (portforward.DeviceConn, error) {
	conn, err := d.service.DialDaemonRelay(ctx, devicefp.Carrier("sha256:machine-a"), devicefp.Initiator("sha256:desktop"))
	if err != nil {
		return nil, err
	}
	conn.Conn().Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if event := n.GetRuntimeEvent(); event != nil {
			d.events <- event.GetSeq()
		}
		return nil
	})
	return relayDeviceConn{conn: conn}, nil
}

func newRelayForward(t *testing.T) (*forwardRelay, *portforward.Listeners, *relayDevices) {
	t.Helper()
	relay := newForwardRelay(t)
	repo := mock_server_state_repo.NewMockServerStateRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any()).Return(&server_state_entity.ServerState{
		ID: 1, ServerURL: relay.server.URL, DeviceID: 1, ServerUserID: 1,
		KeychainAccount: "agentre.server.refresh_token",
	}, nil).AnyTimes()
	server_state_repo.RegisterServerState(repo)
	keychain.SetDefault(keychain.NewMemory())
	devices := &relayDevices{
		service: server_svc.New(server_svc.NewHTTPClient(relay.server.URL, "tok-9"), nil),
		events:  make(chan int64, 8),
	}
	listeners := portforward.NewListeners(devices)
	t.Cleanup(listeners.CloseAll)
	return relay, listeners, devices
}

func openForward(t *testing.T, listeners *portforward.Listeners) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	address, err := listeners.Open(ctx, portforward.Target{DeviceID: 1, MappingID: "5"})
	require.NoError(t, err)
	return address
}

// startDownload 收到响应头就返回,交出还没读完的正文。
func startDownload(t *testing.T, address string) io.Reader {
	t.Helper()
	response, err := (&http.Client{Timeout: 10 * time.Second}).Get(address) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	return response.Body
}

func requireWholeDownload(t *testing.T, address string) {
	t.Helper()
	body, err := io.ReadAll(startDownload(t, address))
	require.NoError(t, err)
	assert.Equal(t, "body", string(body))
}

// Given 一次下载正在进行、同一条通道上还有会话,When 中继只收掉这条流(积压放不下时它就这样
// 做),Then 浏览器看到失败,会话照收,本机监听与通道都还在,再下载一次就成功。
func TestRelayForward_GivenTheRelayInterruptsOneStream_ThenTheSessionAndTheListenerSurvive(t *testing.T) {
	relay, listeners, devices := newRelayForward(t)
	address := openForward(t, listeners)
	download := startDownload(t, address)
	channel := relay.opened()[0]
	channel.end(<-channel.streams, "relay_interrupted")

	_, err := io.ReadAll(download)
	require.Error(t, err, "正文没送完,浏览器却当成下载完成")

	channel.notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{
		RuntimeEvent: &agentrewire.RuntimeEventNotification{ConversationId: "conversation-1", Seq: 41},
	}})
	select {
	case seq := <-devices.events:
		assert.Equal(t, int64(41), seq)
	case <-time.After(5 * time.Second):
		t.Fatal("收掉一条转发流之后,同一条通道上的会话收不到通知了")
	}

	relay.sendWhole()
	requireWholeDownload(t, address)
	assert.Len(t, relay.opened(), 1, "通道不该重开")
}

// Given 一次下载正在进行,When 中继关掉整条通道(机器的链路断了、转发不过去),Then 浏览器看到
// 失败,本机监听随之关掉;再打开一次就在同一条常驻连接上开出新通道,下载成功。
func TestRelayForward_GivenTheRelayClosesTheChannel_ThenTheListenerClosesAndReopeningWorks(t *testing.T) {
	relay, listeners, _ := newRelayForward(t)
	address := openForward(t, listeners)
	download := startDownload(t, address)
	channel := relay.opened()[0]
	<-channel.streams
	require.NoError(t, channel.write(nil)) // 空载荷 = 这条通道关了

	_, err := io.ReadAll(download)
	require.Error(t, err, "正文没送完,浏览器却当成下载完成")
	require.Eventually(t, func() bool {
		probe, probeErr := (&http.Client{Timeout: time.Second}).Get(address) //nolint:noctx // 用例里的一次同步请求
		if probeErr == nil {
			_ = probe.Body.Close()
		}
		return probeErr != nil
	}, 5*time.Second, 10*time.Millisecond, "通道没了,本机监听还开着")

	relay.sendWhole()
	reopened := openForward(t, listeners)
	assert.NotEqual(t, address, reopened)
	requireWholeDownload(t, reopened)
	assert.Len(t, relay.opened(), 2)
	assert.Equal(t, int32(1), relay.upgrades.Load(), "关一条通道不该动常驻的物理连接")
}
