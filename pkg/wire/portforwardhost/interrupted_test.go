package portforwardhost_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
)

// 本文件钉的是「响应正文送到一半就没了下文」:浏览器必须看到失败,不能把一份缺了后半截的
// 文件当成下载完成。

// wrappedWriter 是控制台那一侧的样子:外面套一层框架的 ResponseWriter,写过正文之后它自己
// 拒绝 Hijack,只有 Unwrap 到最里层才拿得到连接(gin 就是这样)。
type wrappedWriter struct{ http.ResponseWriter }

func (w wrappedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w wrappedWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("response body already written")
}

// halfSent 起一条转发,设备回响应头与 "half" 之后停在那里。
type halfSent struct {
	address string
	device  *scriptedDevice
	proxy   *portforwardhost.Proxy
	streams chan string
}

func openHalfSent(t *testing.T, header map[string][]string, wrap bool) *halfSent {
	t.Helper()
	hostConn, deviceConn := connPair(t)
	fixture := &halfSent{device: scriptDevice(t, deviceConn), streams: make(chan string, 4)}
	fixture.proxy = portforwardhost.NewProxy(hostConn, 5173, nil)
	t.Cleanup(fixture.proxy.Close)
	fixture.device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), http.StatusOK, header, false)
			d.data(req.GetStreamId(), []byte("half"))
			fixture.streams <- req.GetStreamId()
		}()
		return nil
	}
	handler := http.Handler(fixture.proxy)
	if wrap {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fixture.proxy.ServeHTTP(wrappedWriter{w}, r)
		})
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	fixture.address = server.URL
	return fixture
}

func TestForward_GivenAHalfSentResponse_WhenItEndsForAnyReasonButEOF_ThenTheBrowserSeesAFailure(t *testing.T) {
	t.Parallel()
	closedWith := func(reason string) func(*halfSent, string) {
		return func(f *halfSent, id string) { f.device.finish(id, reason) }
	}
	for name, end := range map[string]func(f *halfSent, id string){
		"本机服务出错":   closedWith("upstream_error"),
		"设备以为宿主没了": closedWith("host_gone"),
		"设备的连接在收尾": closedWith("connection_closed"),
		"设备收掉了这条流": closedWith("closed"),
		"映射被停用":    closedWith("mapping_disabled"),
		"没有给原因":    closedWith(""),
		"承载连接断了":   func(f *halfSent, _ string) { _ = f.device.conn.Close() },
		"宿主收掉转发":   func(f *halfSent, _ string) { f.proxy.Close() },
	} {
		for host, wrap := range map[string]bool{"桌面端": false, "控制台": true} {
			t.Run(name+"/"+host, func(t *testing.T) {
				fixture := openHalfSent(t, nil, wrap)
				resp, err := http.Get(fixture.address) //nolint:noctx // 用例里的一次同步请求
				require.NoError(t, err)
				defer func() { _ = resp.Body.Close() }()
				end(fixture, <-fixture.streams)
				body, err := io.ReadAll(resp.Body)
				require.Error(t, err, "正文没送完,浏览器却当成下载完成")
				assert.Equal(t, "half", string(body), "断开之前送到的字节要原样")
			})
		}
	}
}

// 正常结束之后浏览器那条连接要能接着用:它不是一次中断。
func TestForward_GivenAResponseEndsWithEOF_ThenTheBrowserKeepsItsConnection(t *testing.T) {
	t.Parallel()
	fixture := openHalfSent(t, nil, true)
	dials := 0
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dials++
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
	}}
	defer client.CloseIdleConnections()
	for range 3 {
		resp, err := client.Get(fixture.address) //nolint:noctx // 用例里的一次同步请求
		require.NoError(t, err)
		fixture.device.finish(<-fixture.streams, "eof")
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, "half", string(body))
	}
	assert.Equal(t, 1, dials, "正常结束的响应不该断开浏览器的连接")
}

// Given 请求体还在往上送,When 响应中断,Then 浏览器看到失败,那次上传也停下来。
func TestForward_GivenAnUploadIsStillRunning_WhenTheResponseIsInterrupted_ThenBothEnd(t *testing.T) {
	t.Parallel()
	fixture := openHalfSent(t, nil, true)
	reader, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	uploadEnded := make(chan struct{})
	go func() {
		defer close(uploadEnded)
		for {
			if _, err := writer.Write([]byte(strings.Repeat("u", 1<<10))); err != nil {
				return
			}
		}
	}()
	resp, err := http.Post(fixture.address, "application/octet-stream", reader) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	fixture.device.finish(<-fixture.streams, "upstream_error")
	_, err = io.ReadAll(resp.Body)
	require.Error(t, err)
	_ = resp.Body.Close()
	select {
	case <-uploadEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("响应已经断了,浏览器还在往上传")
	}
}

// 拿不到底层连接的 ResponseWriter(HTTP/2)用标准库约定的方式中断。
func TestForward_GivenAWriterThatCannotBeHijacked_WhenTheResponseIsInterrupted_ThenTheHandlerAborts(t *testing.T) {
	t.Parallel()
	fixture := openHalfSent(t, nil, false)
	go func() { fixture.device.finish(<-fixture.streams, "upstream_error") }()
	assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
		fixture.proxy.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	})
}

// gatedWriter 让第一次写正文停住,等用例放行。
type gatedWriter struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	resume  chan struct{}
	stopped bool
}

func (w *gatedWriter) Write(data []byte) (int, error) {
	if !w.stopped {
		w.stopped = true
		close(w.writing)
		<-w.resume
	}
	return w.ResponseRecorder.Write(data)
}

// Given 浏览器收得慢,正文与 eof 都已经到了宿主手上,When 承载连接随后断开,Then 这份响应是
// 完整的,不算中断。多跑几遍:判错只会在两个信号同时就绪时随机出现。
func TestForward_GivenEOFAlreadyArrived_WhenTheCarryingConnectionThenDrops_ThenTheResponseIsComplete(t *testing.T) {
	t.Parallel()
	for range 30 {
		hostConn, deviceConn := connPair(t)
		device := scriptDevice(t, deviceConn)
		proxy := portforwardhost.NewProxy(hostConn, 5173, nil)
		received := make(chan struct{})
		hostConn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
			if n.GetPortForwardClosed() != nil {
				close(received)
			}
			return nil
		})
		writer := &gatedWriter{
			ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), resume: make(chan struct{}),
		}
		device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
			go func() {
				d.head(req.GetStreamId(), http.StatusOK, nil, false)
				d.data(req.GetStreamId(), []byte("half"))
				<-writer.writing
				d.data(req.GetStreamId(), []byte("+rest"))
				d.finish(req.GetStreamId(), "eof")
				<-received
				_ = hostConn.Close()
				<-hostConn.Done()
				close(writer.resume)
			}()
			return nil
		}
		require.NotPanics(t, func() {
			proxy.ServeHTTP(writer, httptest.NewRequest(http.MethodGet, "/", nil))
		})
		assert.Equal(t, "half+rest", writer.Body.String())
		proxy.Close()
	}
}
