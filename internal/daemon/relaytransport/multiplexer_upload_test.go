package relaytransport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/internal/daemon/portforward"
	"github.com/agentre-hub/agentre/internal/model/entity/port_forward_entity"
	"github.com/agentre-hub/agentre/internal/repository/port_forward_repo/mock_port_forward_repo"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 本文件测的是「中继上的一条虚拟通道装得下转发上行的合法在途量」。宿主与设备两端的转发、
// 两端的 Multiplexer 与 protorpc 都是真的;假的只有中间那条物理链路(linkedHub)。

// linkedHub 是一条不丢帧、不断开的物理链路的一端:发出去的帧进对面的收件口,满了就等。
type linkedHub struct {
	frames chan HubFrame
	peer   *linkedHub
	stop   chan struct{}
}

func linkedHubs(t *testing.T) (*linkedHub, *linkedHub) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	a := &linkedHub{frames: make(chan HubFrame, hubFrameBuffer), stop: stop}
	b := &linkedHub{frames: make(chan HubFrame, hubFrameBuffer), stop: stop, peer: a}
	a.peer = b
	return a, b
}

func (h *linkedHub) Send(messageType int, payload []byte) error {
	select {
	case h.peer.frames <- HubFrame{MessageType: messageType, Payload: append([]byte(nil), payload...)}:
		return nil
	case <-h.stop:
		return ErrHubUnavailable
	}
}
func (h *linkedHub) Receive() <-chan HubFrame                        { return h.frames }
func (h *linkedHub) AddLifecycleListener(func(), func(reason error)) {}
func (h *linkedHub) Connected() bool                                 { return true }

// slowReader 让设备的读循环每读一帧停一下:机器忙时它就是这样落在链路后面的。
type slowReader struct {
	protorpc.FrameConn
	pause time.Duration
}

func (r slowReader) ReadFrame() ([]byte, error) {
	time.Sleep(r.pause)
	return r.FrameConn.ReadFrame()
}

// relayedForward 接好整条路:浏览器 → 宿主代理 → 中继 → 设备 → 目标服务。
func relayedForward(t *testing.T, targetPort int, pause time.Duration) (address string, device *VirtualChannel) {
	t.Helper()
	hostHub, deviceHub := linkedHubs(t)
	hostMux, deviceMux := newMultiplexer(hostHub), newMultiplexer(deviceHub)
	t.Cleanup(hostMux.Close)
	t.Cleanup(deviceMux.Close)
	hostChannel, err := hostMux.Open()
	require.NoError(t, err)

	repo := mock_port_forward_repo.NewMockPortForwardRepo(gomock.NewController(t))
	repo.EXPECT().Get(gomock.Any(), int64(1)).Return(&port_forward_entity.PortForward{
		ID: 1, Target: fmt.Sprintf("http://127.0.0.1:%d", targetPort), Enabled: true,
	}, nil).AnyTimes()
	gate := portforward.NewHandlers(portforward.Options{Repo: repo, Dial: portforward.DialTarget})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	host := protorpc.NewConn(protorpc.NewPayloadFrameConn(hostChannel), protorpc.NewRegistry())
	go host.Serve(ctx)
	proxy := portforwardhost.NewProxy(host, 1, nil)
	t.Cleanup(proxy.Close)
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)

	accepted := make(chan *VirtualChannel, 1)
	go func() {
		channel := <-deviceMux.Accept()
		conn := protorpc.NewConn(slowReader{FrameConn: protorpc.NewPayloadFrameConn(channel), pause: pause}, protorpc.NewRegistry())
		portforward.BindConn(conn, gate, func(context.Context) error { return nil })
		accepted <- channel
		conn.Serve(ctx)
	}()
	// 通道由第一帧带出来:先发一个请求,拿到设备那一端的通道再往下走。
	response, err := http.Get(server.URL + "/hello") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	_ = response.Body.Close()
	return server.URL, <-accepted
}

// Given 设备的读循环落在链路后面,When 几条流同时满窗上传、另一条流密集发小消息,Then 这条
// 通道不断,每一条流的内容都完整有序。
func TestMultiplexer_GivenASlowReader_WhenUploadsAndTinyMessagesShareOneChannel_ThenTheChannelSurvivesAndNothingIsLost(t *testing.T) {
	const uploads, uploadBytes, tiny = 6, 2 << 20, 2000
	want := make([]byte, uploadBytes)
	_, _ = rand.New(rand.NewSource(29)).Read(want)
	tinyGot := make(chan []byte, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tiny" {
			got, _ := io.ReadAll(r.Body)
			if len(got) > 0 && !bytes.Equal(got, want) {
				w.WriteHeader(http.StatusConflict)
			}
			return
		}
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
		got := make([]byte, tiny*4)
		n, _ := io.ReadFull(buffered, got)
		tinyGot <- got[:n]
	}))
	t.Cleanup(target.Close)
	address, device := relayedForward(t, target.Listener.Addr().(*net.TCPAddr).Port, 500*time.Microsecond)

	parsed, err := url.Parse(address)
	require.NoError(t, err)
	browser, err := net.Dial("tcp", parsed.Host)
	require.NoError(t, err)
	t.Cleanup(func() { _ = browser.Close() })
	_, err = fmt.Fprintf(browser, "GET /tiny HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
	require.NoError(t, err)
	reply, err := http.ReadResponse(bufio.NewReader(browser), nil)
	require.NoError(t, err)
	_ = reply.Body.Close()
	require.Equal(t, http.StatusSwitchingProtocols, reply.StatusCode)

	var running sync.WaitGroup
	statuses := make([]int, uploads)
	for i := range uploads {
		running.Go(func() {
			response, postErr := http.Post(address+"/upload", "application/octet-stream", bytes.NewReader(want)) //nolint:noctx // 用例里的一次同步请求
			if postErr == nil {
				statuses[i] = response.StatusCode
				_ = response.Body.Close()
			}
		})
	}
	wantTiny := make([]byte, 0, tiny*4)
	for i := range tiny {
		message := binary.BigEndian.AppendUint32(nil, uint32(i))
		wantTiny = append(wantTiny, message...)
		_, _ = browser.Write(message)
	}
	running.Wait()

	select {
	case <-device.Done():
		t.Error("设备那一端的虚拟通道被关掉了:合法的在途量被当成了溢出")
	default:
	}
	for i, status := range statuses {
		assert.Equal(t, http.StatusOK, status, "第 %d 路上传没有完整到达", i)
	}
	select {
	case got := <-tinyGot:
		assert.True(t, bytes.Equal(wantTiny, got), "小消息不是逐字到达")
	case <-time.After(20 * time.Second):
		t.Error("小消息没有全部到达")
	}
}
