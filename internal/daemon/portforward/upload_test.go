package portforward

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/internal/pkg/relaypeer"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 本文件测上行:一条条带序号的通知进来,设备按序写进本机服务,写完才回累计确认。

// rawUpstream 起一个裸 TCP 服务:读完请求头之后把连接交给 serve。
func rawUpstream(t *testing.T, serve func(conn net.Conn, reader *bufio.Reader)) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		for {
			line, readErr := reader.ReadString('\n')
			if readErr != nil {
				return
			}
			if line == "\r\n" {
				break
			}
		}
		serve(conn, reader)
	}()
	return listenerPort(t, listener.Addr().String())
}

// collected 是上游收到的请求头之后的全部原始字节。
type collected struct {
	mu   sync.Mutex
	data bytes.Buffer
	done chan struct{}
}

func newCollected() *collected { return &collected{done: make(chan struct{})} }

func (c *collected) serve(_ net.Conn, reader *bufio.Reader) {
	defer close(c.done)
	buf := make([]byte, 32<<10)
	for {
		n, err := reader.Read(buf)
		c.mu.Lock()
		c.data.Write(buf[:n])
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (c *collected) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.data.String()
}

func (r *recorder) lastAck() *agentrewire.PortForwardUploadAckNotification {
	var last *agentrewire.PortForwardUploadAckNotification
	for _, event := range r.snapshot() {
		if event.kind == "acked" {
			last = event.acked
		}
	}
	return last
}

func openUpload(t *testing.T, streams *Streams, port int, headers map[string]*agentrewire.HeaderValues) {
	t.Helper()
	_, err := streams.Open(context.Background(), &agentrewire.PortForwardOpenRequest{
		StreamId: "up", MappingId: int64(port), Method: http.MethodPost, Path: "/upload", HasBody: true, Headers: headers,
	})
	require.NoError(t, err)
}

func contentLength(n int) map[string]*agentrewire.HeaderValues {
	return map[string]*agentrewire.HeaderValues{"Content-Length": {Values: []string{strconv.Itoa(n)}}}
}

func uploadPart(seq uint64, data string, eof bool) *agentrewire.PortForwardUploadNotification {
	return &agentrewire.PortForwardUploadNotification{StreamId: "up", Seq: seq, Data: []byte(data), Eof: eof}
}

// Given 一个长度未知的请求体,When 几块数据与 eof 一口气排进来,Then 结束块写在全部数据
// 之后,而且收到的确认覆盖全部上行(含 eof 那一条)。
func TestUpload_GivenBufferedData_WhenEofFollows_ThenTheBodyEndsAfterEveryByteAndEverythingIsAcked(t *testing.T) {
	upstream := newCollected()
	port := rawUpstream(t, upstream.serve)
	rec := newRecorder()
	streams := newStreams(t, rec.notify, DialTarget, port)
	openUpload(t, streams, port, nil)

	streams.Upload(uploadPart(1, "hello", false))
	streams.Upload(uploadPart(2, "wor", false))
	streams.Upload(uploadPart(3, "ld", true))

	const want = "5\r\nhello\r\n3\r\nwor\r\n2\r\nld\r\n0\r\n\r\n"
	require.Eventually(t, func() bool { return upstream.String() == want }, 5*time.Second, time.Millisecond,
		"上游收到的是 %q", upstream.String())
	require.Eventually(t, func() bool { return rec.lastAck().GetConsumedMessages() == 3 }, 5*time.Second, time.Millisecond)
	assert.EqualValues(t, 10, rec.lastAck().GetConsumedBytes(), "确认是累计字节数,不含分块封装")
	assert.Nil(t, rec.closedEvent(), "上行结束不等于这条流结束:响应还没回来")
}

// Given 对端跳号、重号、从 0 开始、发空消息、eof 之后还发,When 设备收到它,Then 这条流以
// protocol_error 关掉并说明原因,上游只收到出错之前的那一段。
func TestUpload_GivenABrokenSequence_ThenTheStreamClosesWithAReasonAndNothingElseIsWritten(t *testing.T) {
	ok := uploadPart(1, "good", false)
	for name, tc := range map[string][]*agentrewire.PortForwardUploadNotification{
		"跳号":       {ok, uploadPart(3, "BAD", false)},
		"重号":       {ok, uploadPart(1, "BAD", false)},
		"号为 0":     {ok, uploadPart(0, "BAD", false)},
		"没有内容":     {ok, uploadPart(2, "", false)},
		"eof 之后还发": {ok, uploadPart(2, "", true), uploadPart(3, "BAD", false)},
	} {
		t.Run(name, func(t *testing.T) {
			upstream := newCollected()
			port := rawUpstream(t, upstream.serve)
			rec := newRecorder()
			streams := newStreams(t, rec.notify, DialTarget, port)
			openUpload(t, streams, port, contentLength(1000))

			for _, part := range tc {
				streams.Upload(part)
			}
			// 出错之后再来一条「接得上」的,也不能再写进去。
			streams.Upload(uploadPart(2, "LATE", false))

			closed := rec.waitClosed(t)
			assert.Equal(t, "protocol_error", closed.GetReason())
			assert.NotEmpty(t, closed.GetMessage())
			select {
			case <-upstream.done:
			case <-time.After(5 * time.Second):
				t.Fatal("流关掉了,到本机服务的连接却还开着")
			}
			assert.True(t, strings.HasPrefix("good", upstream.String()), "上游收到了出错之后的字节:%q", upstream.String())
		})
	}
}

// Given 一个一点都不读的本机服务,When 对端发的量超过窗口(字节数或条数),Then 这条流
// 被关掉并说明原因,而不是在设备内存里无限堆积。
func TestUpload_GivenALocalServiceThatDoesNotRead_WhenThePeerExceedsTheWindow_ThenTheStreamCloses(t *testing.T) {
	for name, part := range map[string][]byte{
		"字节超限": bytes.Repeat([]byte{'x'}, 32<<10),
		"条数超限": {'x'},
	} {
		t.Run(name, func(t *testing.T) {
			// net.Pipe 没有内核缓冲:对面不读,一个字节都写不进去,在途量因此就是发出的量。
			near, far := net.Pipe()
			t.Cleanup(func() { _ = far.Close() })
			go func() {
				buf := make([]byte, 1)
				var tail []byte
				for !bytes.HasSuffix(tail, []byte("\r\n\r\n")) {
					if _, err := far.Read(buf); err != nil {
						return
					}
					tail = append(tail, buf...)
				}
			}()
			rec := newRecorder()
			streams := newStreams(t, rec.notify, func(context.Context, Target) (net.Conn, error) { return near, nil }, 1)
			openUpload(t, streams, 1, contentLength(99999999))

			within := min(int(wirelimits.PortForwardUploadWindowBytes)/len(part), int(wirelimits.PortForwardUploadWindowMessages))
			for seq := 1; seq <= within; seq++ {
				streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "up", Seq: uint64(seq), Data: part})
			}
			time.Sleep(50 * time.Millisecond)
			require.Nil(t, rec.closedEvent(), "窗口之内的量不该被拒")

			streams.Upload(&agentrewire.PortForwardUploadNotification{StreamId: "up", Seq: uint64(within + 1), Data: part})
			closed := rec.waitClosed(t)
			assert.Equal(t, "protocol_error", closed.GetReason())
			assert.NotEmpty(t, closed.GetMessage())
			assert.Nil(t, rec.lastAck(), "一个字节都没写进本机服务,不该有任何确认")
		})
	}
}

// Given 上游把连接断掉,When 手上还有数据没写完,Then 流以 upstream_error 收尾并带说明。
func TestUpload_GivenAFailingWrite_WhenDataIsStillQueued_ThenTheStreamClosesWithTheReason(t *testing.T) {
	near, far := net.Pipe()
	rec := newRecorder()
	streams := newStreams(t, rec.notify, func(context.Context, Target) (net.Conn, error) {
		return stuckReader{Conn: near}, nil
	}, 1)
	go func() { _, _ = http.ReadRequest(bufio.NewReader(far)) }()
	openUpload(t, streams, 1, contentLength(1000))
	require.NoError(t, far.Close())
	for seq := range uint64(8) {
		streams.Upload(uploadPart(seq+1, "data", false))
	}
	closed := rec.waitClosed(t)
	assert.Equal(t, "upstream_error", closed.GetReason())
	assert.Contains(t, closed.GetMessage(), "closed pipe")
}

// stuckReader 的读永远等到连接被关掉:收尾只能由写失败那一侧说出来。
type stuckReader struct{ net.Conn }

func (c stuckReader) Read([]byte) (int, error) {
	buf := make([]byte, 1)
	for {
		if _, err := c.Conn.Read(buf); err != nil && err != io.EOF {
			return 0, err
		}
		time.Sleep(time.Millisecond)
	}
}

// ---------- 连接这一层 ----------

// boundPair 起一条宿主 ↔ 设备的真连接,设备那一侧走生产装配 BindConn。
func boundPair(t *testing.T, gate *Handlers, auth func(context.Context) error) (*protorpc.Conn, *recorder) {
	t.Helper()
	near, far := relaypeer.Pipe()
	host := protorpc.NewConn(protorpc.NewPayloadFrameConn(near), protorpc.NewRegistry())
	device := protorpc.NewConn(protorpc.NewPayloadFrameConn(far), protorpc.NewRegistry())
	rec := newRecorder()
	host.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error { return rec.notify(n) })
	BindConn(device, gate, auth)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = host.Close() })
	go host.Serve(ctx)
	go device.Serve(ctx)
	return host, rec
}

func sendUpload(t *testing.T, conn *protorpc.Conn, part *agentrewire.PortForwardUploadNotification) {
	t.Helper()
	require.NoError(t, conn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardUpload{PortForwardUpload: part},
	}))
}

func openOver(t *testing.T, conn *protorpc.Conn, port int) {
	t.Helper()
	_, err := wirecall.PortForwardOpen(context.Background(), wirecall.On(conn), &agentrewire.PortForwardOpenRequest{
		StreamId: "up", MappingId: int64(port), Method: http.MethodPost, Path: "/upload", HasBody: true,
		Headers: contentLength(1000),
	})
	require.NoError(t, err)
}

func allow(context.Context) error { return nil }

// Given 一条已经开着的流,When 这条连接此后不再获授权却仍发来上行,Then 一个字节都不写进
// 本机服务,流关掉 —— 通知不经方法那条路,授权得在这里自己问。
func TestUploadOverConn_GivenTheConnectionIsNoLongerAuthorized_ThenNoByteReachesTheLocalService(t *testing.T) {
	upstream := newCollected()
	port := rawUpstream(t, upstream.serve)
	var revoked atomic.Bool
	host, rec := boundPair(t, NewHandlers(Options{Repo: declaredRepo(t, port), Dial: DialTarget}), func(context.Context) error {
		if revoked.Load() {
			return rpcerror.ErrUnauthorized
		}
		return nil
	})
	openOver(t, host, port)
	sendUpload(t, host, uploadPart(1, "good", false))
	require.Eventually(t, func() bool { return upstream.String() == "good" }, 5*time.Second, time.Millisecond)

	revoked.Store(true)
	sendUpload(t, host, uploadPart(2, "BAD", false))

	closed := rec.waitClosed(t)
	assert.Equal(t, "unauthorized", closed.GetReason())
	<-upstream.done
	assert.Equal(t, "good", upstream.String())
}

// Given 宿主没给授权闸门(整族不注册),When 对端照样发上行通知,Then 它到不了这份流表里
// 任何一条流。
func TestUploadOverConn_GivenNoAuthGate_ThenTheNotificationIsNotListenedTo(t *testing.T) {
	upstream := newCollected()
	port := rawUpstream(t, upstream.serve)
	near, far := relaypeer.Pipe()
	host := protorpc.NewConn(protorpc.NewPayloadFrameConn(near), protorpc.NewRegistry())
	device := protorpc.NewConn(protorpc.NewPayloadFrameConn(far), protorpc.NewRegistry())
	rec := newRecorder()
	streams := newStreams(t, rec.notify, DialTarget, port)
	openUpload(t, streams, port, contentLength(1000))
	RegisterStreamMethods(device.Registry(), streams, nil)
	// 与上行同一条读循环、排在它后面:它跑过了,就说明上行已经派发完。
	dispatched := make(chan struct{}, 1)
	device.Registry().SubscribeNotification(func(context.Context, *agentrewire.RpcNotification) error {
		dispatched <- struct{}{}
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go host.Serve(ctx)
	go device.Serve(ctx)

	sendUpload(t, host, uploadPart(1, "BAD", false))
	<-dispatched
	// 这条流本身还活着、还认第 1 号:刚才那一条根本没进来过。
	streams.Upload(uploadPart(1, "good", false))
	require.Eventually(t, func() bool { return upstream.String() == "good" }, 5*time.Second, time.Millisecond)
	assert.Nil(t, rec.closedEvent())
}

// Given 同一台设备上的两条连接,When 一条拿着另一条的流号发上行,Then 那条流不受影响。
func TestUploadOverConn_GivenAnotherConnectionsStreamID_ThenThatStreamIsUntouched(t *testing.T) {
	upstream := newCollected()
	port := rawUpstream(t, upstream.serve)
	gate := NewHandlers(Options{Repo: declaredRepo(t, port), Dial: DialTarget})
	owner, rec := boundPair(t, gate, allow)
	stranger, _ := boundPair(t, gate, allow)
	openOver(t, owner, port)

	sendUpload(t, stranger, uploadPart(1, "BAD", false))
	// 同一条连接上的一次往返:它回来时前面那条通知已经派发完。
	_, err := wirecall.PortForwardClose(context.Background(), wirecall.On(stranger), &agentrewire.PortForwardCloseRequest{StreamId: "up"})
	require.Error(t, err)

	sendUpload(t, owner, uploadPart(1, "good", false))
	require.Eventually(t, func() bool { return upstream.String() == "good" }, 5*time.Second, time.Millisecond)
	assert.Nil(t, rec.closedEvent())
}

// Given 一个一点都不读的本机服务与排满的上行,When 同一条连接上有别的调用,Then 它照常应答
// —— 写本机服务不在读循环里。
func TestUploadOverConn_GivenTheLocalServiceIsStuck_ThenOtherCallsOnTheConnectionStillAnswer(t *testing.T) {
	near, far := net.Pipe()
	t.Cleanup(func() { _ = far.Close() })
	go func() { _, _ = http.ReadRequest(bufio.NewReaderSize(far, 16)) }()
	host, _ := boundPair(t, NewHandlers(Options{
		Repo: declaredRepo(t, 1), Dial: func(context.Context, Target) (net.Conn, error) { return near, nil },
	}), allow)
	openOver(t, host, 1)
	for seq := range uint64(8) {
		sendUpload(t, host, uploadPart(seq+1, strings.Repeat("x", 4096), false))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := wirecall.PortForwardAck(ctx, wirecall.On(host), &agentrewire.PortForwardAckRequest{StreamId: "up"})
	require.NoError(t, err, "一个不读的本机服务把整条连接顶死了")
}
