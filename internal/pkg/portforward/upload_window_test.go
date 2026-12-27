package portforward_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
)

// 本文件钉的是**上行**:两端都是真的,中间是一条有往返时延的链路(delayPipe)。
//
// 判据尽量是「不等应答就能送出多少」而不是墙上时间 —— 前者把设备 → 宿主方向整条扣住,
// 机器再忙也不会翻案。

// uploadWindow 是规格给每条流定的在途上限。刻意写字面量:跟着实现里的常量走,就证不了
// 它是 1 MiB。
const uploadWindow = 1 << 20

// uploadLink 起一条往返时延为 rtt 的转发,返回监听地址与宿主那一端的链路。
func uploadLink(t *testing.T, rtt time.Duration, port int) (string, *delayPipe) {
	t.Helper()
	var hostSide *delayPipe
	devices, far := newDevicesOver(t, func() (protorpc.FrameConn, protorpc.FrameConn) {
		host, device := delayPipePair(rtt / 2)
		hostSide = host
		return host, device
	}, 7)
	return forwardThrough(t, devices, far[7], port), hostSide
}

func randomBytes(size int) []byte {
	out := make([]byte, size)
	_, _ = rand.New(rand.NewSource(20261225)).Read(out)
	return out
}

// rawTarget 起一个裸 TCP 服务,每条连接交给 serve。
func rawTarget(t *testing.T, serve func(conn net.Conn, reader *bufio.Reader)) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				reader := bufio.NewReader(conn)
				if _, readErr := http.ReadRequest(reader); readErr != nil {
					return
				}
				serve(conn, reader)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

const switching = "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"

// dialUpgraded 从浏览器那一侧把连接升级上去。
func dialUpgraded(t *testing.T, address string) (*net.TCPConn, *bufio.Reader) {
	t.Helper()
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", parsed.Host, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(60*time.Second)))
	_, err = fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", parsed.Host)
	require.NoError(t, err)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
	return conn.(*net.TCPConn), reader
}

// Given 宿主到设备往返 100 ms,When 浏览器上传 1 MiB,Then 上游收到的字节逐字相同,而且
// 用时远小于「每 32 KiB 等一个来回」的 32 个来回。
//
// 上界取那个数的一半:一块一等在物理上快不过 3.2 s,窗口式只要两三个来回。
func TestUpload_GivenA100msRoundTrip_WhenOneMiBGoesUp_ThenItIsNotPacedByOneChunkPerRoundTrip(t *testing.T) {
	const rtt = 100 * time.Millisecond
	want := randomBytes(1 << 20)
	received := make(chan []byte, 1)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ := io.ReadAll(r.Body)
		received <- got
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(target.Close)
	address, _ := uploadLink(t, rtt, targetPort(t, target))

	started := time.Now()
	response, err := http.Post(address+"/upload", "application/octet-stream", bytes.NewReader(want)) //nolint:noctx // 用例里的一次同步请求
	elapsed := time.Since(started)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()

	assert.Equal(t, http.StatusCreated, response.StatusCode)
	assert.True(t, bytes.Equal(want, <-received), "上游收到的请求体与浏览器发出的不是逐字相同")
	t.Logf("1 MiB @ 100 ms RTT: %v", elapsed)
	assert.Less(t, elapsed, 16*rtt, "上行仍然是送一块等一个来回")
}

// Given 设备 → 宿主方向整条被扣住(一条确认都回不来),When 浏览器上传远大于窗口的请求
// 体,Then 上游先收到恰好一个窗口的量就停在那里;放行之后其余字节一个不少地跟上来。
//
// 前半句证「不等应答」,后半句证「上限是 1 MiB」与「停下来不等于丢」。
func TestUpload_GivenNoAckComesBack_WhenABigBodyGoesUp_ThenExactlyOneWindowIsInFlight(t *testing.T) {
	want := randomBytes(3*uploadWindow + 12345)
	var count atomic.Int64
	received := make(chan []byte, 1)
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		_, _ = io.WriteString(conn, switching)
		got := make([]byte, 0, len(want))
		buf := make([]byte, 64<<10)
		for len(got) < len(want) {
			n, err := reader.Read(buf)
			got = append(got, buf[:n]...)
			count.Store(int64(len(got)))
			if err != nil {
				break
			}
		}
		received <- got
	})
	address, hostSide := uploadLink(t, 0, port)
	conn, _ := dialUpgraded(t, address)
	release := hostSide.hold()
	t.Cleanup(release)

	go func() { _, _ = conn.Write(want) }()

	// 一帧装不满窗口余下的那一点时,发送方会停在差一块之内。
	require.Eventually(t, func() bool { return count.Load() > uploadWindow-(32<<10) }, 15*time.Second, 5*time.Millisecond,
		"没有应答就不再往上送:上行仍然是一块一等")
	time.Sleep(200 * time.Millisecond)
	assert.LessOrEqual(t, count.Load(), int64(uploadWindow), "在途量超过了每条流 1 MiB 的上限")

	release()
	select {
	case got := <-received:
		assert.True(t, bytes.Equal(want, got), "停下来再放行之后,字节不是逐字相同")
	case <-time.After(30 * time.Second):
		t.Fatalf("放行之后上行没有继续:只到了 %d / %d 字节", count.Load(), len(want))
	}
}

// Given 一条已升级的流、一条确认都回不来,When 浏览器逐个发出一字节的小消息,Then 每一个
// 都立刻到达上游,不等前一个被应答(60 Hz 的鼠标移动因此只花一个来回,而不是两个)。
func TestUpload_GivenNoAckComesBack_WhenTinyMessagesAreSent_ThenEachArrivesWithoutWaiting(t *testing.T) {
	arrived := make(chan byte, 64)
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		_, _ = io.WriteString(conn, switching)
		for {
			b, err := reader.ReadByte()
			if err != nil {
				return
			}
			arrived <- b
		}
	})
	address, hostSide := uploadLink(t, 0, port)
	conn, _ := dialUpgraded(t, address)
	t.Cleanup(hostSide.hold())

	for i := range 60 {
		_, err := conn.Write([]byte{byte(i)})
		require.NoError(t, err)
		select {
		case got := <-arrived:
			require.Equal(t, byte(i), got)
		case <-time.After(10 * time.Second):
			t.Fatalf("第 %d 个小消息在等上一个的应答", i)
		}
	}
}

// Given 上游收到一半请求体就先回响应头,When 另一半此后才送出,Then 上游仍然收到完整的
// 请求体,浏览器也收到完整的响应。
//
// net/http 在写响应头时会自己去读掉还没读完的请求体;那些字节一旦被它读走,就再也到不了
// 设备。
func TestUpload_GivenTheResponseStartsEarly_WhenTheBodyIsStillGoingUp_ThenNoByteIsSwallowed(t *testing.T) {
	want := randomBytes(200 << 10)
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		got := make([]byte, len(want))
		_, _ = io.ReadFull(reader, got[:len(want)/2])
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: "+fmt.Sprint(len(want))+"\r\n\r\n")
		_, _ = io.ReadFull(reader, got[len(want)/2:])
		_, _ = conn.Write(got)
	})
	address, _ := uploadLink(t, 20*time.Millisecond, port)
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", parsed.Host, 5*time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(20*time.Second)))

	_, err = fmt.Fprintf(conn, "POST /echo HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", parsed.Host, len(want))
	require.NoError(t, err)
	// 前半截先走,响应头到了再送后半截:此刻宿主的响应已经开始,请求体却没完。
	_, err = conn.Write(want[:len(want)/2])
	require.NoError(t, err)
	// 等前半截送完:此刻宿主正停在「读请求体的下一块」上。
	time.Sleep(300 * time.Millisecond)
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	_, err = conn.Write(want[len(want)/2:])
	require.NoError(t, err)

	got, err := io.ReadAll(response.Body)
	require.NoError(t, err, "请求体有一截没到上游,上游因此等不齐也回不完")
	assert.True(t, bytes.Equal(want, got))
}

// Given 上游读了一点就把连接断掉,When 宿主手上还有一整个窗口在途,Then 浏览器得到一个
// 失败答复而不是一直等着。
func TestUpload_GivenTheLocalServiceDropsTheConnection_WhenDataIsInFlight_ThenTheBrowserIsToldItFailed(t *testing.T) {
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		_, _ = io.CopyN(io.Discard, reader, 64<<10)
		_ = conn.(*net.TCPConn).SetLinger(0)
	})
	address, _ := uploadLink(t, 20*time.Millisecond, port)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address+"/upload", bytes.NewReader(randomBytes(4*uploadWindow)))
	require.NoError(t, err)
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	assert.Equal(t, http.StatusBadGateway, response.StatusCode)
	assert.NotEmpty(t, body, "失败要说得出是怎么回事")
}

// Given 上传到一半,When 浏览器走掉,Then 设备到本机服务的那条连接跟着断开。
func TestUpload_GivenTheBrowserGoesAwayMidUpload_ThenTheLocalServiceSeesTheConnectionEnd(t *testing.T) {
	reading := make(chan struct{})
	ended := make(chan struct{})
	port := rawTarget(t, func(_ net.Conn, reader *bufio.Reader) {
		defer close(ended)
		_, _ = io.CopyN(io.Discard, reader, 64<<10)
		close(reading)
		_, _ = io.Copy(io.Discard, reader)
	})
	address, _ := uploadLink(t, 20*time.Millisecond, port)
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", parsed.Host, 5*time.Second)
	require.NoError(t, err)
	_, err = fmt.Fprintf(conn, "POST /upload HTTP/1.1\r\nHost: %s\r\nContent-Length: %d\r\n\r\n", parsed.Host, 8<<20)
	require.NoError(t, err)
	_, err = conn.Write(randomBytes(128 << 10))
	require.NoError(t, err)
	<-reading
	require.NoError(t, conn.Close())

	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("浏览器早就走了,本机服务却还在等剩下的请求体")
	}
}

// Given 一条已升级的流,When 两个方向同时各搬几兆,Then 两边都逐字到达。
func TestUpload_GivenAnUpgradedStream_WhenBothDirectionsAreBusy_ThenBothArriveVerbatim(t *testing.T) {
	up, down := randomBytes(3*uploadWindow+7), randomBytes(6<<20)
	received := make(chan []byte, 1)
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		_, _ = io.WriteString(conn, switching)
		var writing sync.WaitGroup
		writing.Go(func() { _, _ = conn.Write(down) })
		got := make([]byte, len(up))
		n, _ := io.ReadFull(reader, got)
		received <- got[:n]
		writing.Wait()
	})
	address, _ := uploadLink(t, 20*time.Millisecond, port)
	conn, reader := dialUpgraded(t, address)
	go func() { _, _ = conn.Write(up) }()

	got := make([]byte, len(down))
	_, err := io.ReadFull(reader, got)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(down, got), "下行与上游发出的不是逐字相同")
	assert.True(t, bytes.Equal(up, <-received), "上行与浏览器发出的不是逐字相同")
}

// Given 一条已升级的流,When 浏览器写完最后一批字节就关掉连接,Then 那一批仍然全部送到
// 上游 —— 收流不许抢在还在途的数据前面。
func TestUpload_GivenAnUpgradedStream_WhenTheBrowserWritesAndLeaves_ThenTheLastBytesStillArrive(t *testing.T) {
	want := randomBytes(12 << 20)
	received := make(chan []byte, 1)
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		_, _ = io.WriteString(conn, switching)
		// 读得慢,内核缓冲因此是满的,最后那一窗还排在设备上等着写。
		var got bytes.Buffer
		for {
			if _, err := io.CopyN(&got, reader, 128<<10); err != nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		received <- got.Bytes()
	})
	address, _ := uploadLink(t, 20*time.Millisecond, port)
	conn, _ := dialUpgraded(t, address)
	_, err := conn.Write(want)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	select {
	case got := <-received:
		assert.Len(t, got, len(want))
		assert.True(t, bytes.Equal(want, got))
	case <-time.After(20 * time.Second):
		t.Fatal("浏览器走了之后,到本机服务的连接一直没有断开")
	}
}

// Given 一条已升级、此刻没有别的数据在走的流,When 浏览器异常断开(没有正常结束上行),Then
// 到本机服务的连接马上跟着断开,而不是去等一条不会来的确认。
func TestUpload_GivenAnUpgradedStream_WhenTheBrowserConnectionIsReset_ThenTheLocalServiceIsReleasedAtOnce(t *testing.T) {
	arrived, ended := make(chan struct{}), make(chan struct{})
	port := rawTarget(t, func(conn net.Conn, reader *bufio.Reader) {
		defer close(ended)
		_, _ = io.WriteString(conn, switching)
		_, _ = reader.ReadByte()
		close(arrived)
		_, _ = io.Copy(io.Discard, reader)
	})
	address, _ := uploadLink(t, 0, port)
	conn, _ := dialUpgraded(t, address)
	_, err := conn.Write([]byte{1})
	require.NoError(t, err)
	<-arrived
	require.NoError(t, conn.SetLinger(0))
	require.NoError(t, conn.Close())

	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("浏览器已经异常断开,到本机服务的连接却还挂着")
	}
}

// Given 一个长度未知、实际为空的请求体,When 它经转发送上去,Then 上游读到的是一个完整的
// 空请求体。
func TestUpload_GivenAnEmptyChunkedBody_ThenTheUpstreamSeesACompleteEmptyBody(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, err := io.ReadAll(r.Body)
		_, _ = fmt.Fprintf(w, "%d %v", len(got), err)
	}))
	t.Cleanup(target.Close)
	address, _ := uploadLink(t, 0, targetPort(t, target))

	client := &http.Client{Timeout: 10 * time.Second}
	request, err := http.NewRequest(http.MethodPost, address+"/empty", struct{ io.Reader }{bytes.NewReader(nil)}) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	request.ContentLength = -1
	request.TransferEncoding = []string{"chunked"}
	response, err := client.Do(request)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, "0 <nil>", string(body))
}
