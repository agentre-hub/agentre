package portforwardhost_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// endlessBody 是读不完的请求体,每次最多给 step 字节,并记下总共被读走多少。
type endlessBody struct {
	step int
	read atomic.Int64
}

func (b *endlessBody) Read(p []byte) (int, error) {
	n := min(len(p), b.step)
	b.read.Add(int64(n))
	return n, nil
}

func (b *endlessBody) Close() error { return nil }

func uploadPumps() int {
	stacks := make([]byte, 4<<20)
	return strings.Count(string(stacks[:runtime.Stack(stacks, true)]), "portforwardhost.(*Proxy).pumpUpload(")
}

// Given 设备收下上行却一直不确认,When 浏览器有源源不断的请求体,Then 宿主发满一个窗口
// (字节或条数任一)就停止读浏览器;此时连接断掉,这次请求结束,也不留下还在等窗口的
// goroutine。
//
// 不并行:它数的是整个进程里的 goroutine。
func TestUpload_GivenADeviceThatNeverAcks_WhenTheWindowFills_ThenReadingStopsAndALostConnectionEndsIt(t *testing.T) {
	const windowBytes, windowMessages = 1 << 20, 128
	require.EqualValues(t, windowBytes, wirelimits.PortForwardUploadWindowBytes)
	require.EqualValues(t, windowMessages, wirelimits.PortForwardUploadWindowMessages)

	for name, tc := range map[string]struct{ step, wantBytes, wantMessages int }{
		"大块": {step: 1 << 20, wantBytes: windowBytes, wantMessages: 32},
		"小块": {step: 1, wantBytes: windowMessages, wantMessages: windowMessages},
	} {
		t.Run(name, func(t *testing.T) {
			hostConn, deviceConn := connPair(t)
			device := scriptDevice(t, deviceConn)
			device.silent = true
			proxy := portforwardhost.NewProxy(hostConn, 5173, nil)
			t.Cleanup(proxy.Close)
			body := &endlessBody{step: tc.step}
			request := httptest.NewRequest(http.MethodPost, "/upload", nil)
			request.Body, request.ContentLength = body, -1

			served := make(chan struct{})
			go func() {
				defer close(served)
				proxy.ServeHTTP(httptest.NewRecorder(), request)
			}()
			require.Eventually(t, func() bool {
				sent, _ := device.uploaded()
				return sent == tc.wantBytes
			}, 5*time.Second, time.Millisecond)
			time.Sleep(100 * time.Millisecond)
			sent, messages := device.uploaded()
			assert.Equal(t, tc.wantBytes, sent, "在途量超过了窗口")
			assert.Equal(t, tc.wantMessages, messages)
			assert.LessOrEqual(t, body.read.Load(), int64(sent+32<<10), "窗口满了却还在读浏览器")

			require.NoError(t, hostConn.Close())
			select {
			case <-served:
			case <-time.After(5 * time.Second):
				t.Fatal("连接断了,这次请求却没有结束")
			}
			require.Eventually(t, func() bool { return uploadPumps() == 0 }, 5*time.Second, 5*time.Millisecond,
				"连接断了,还有 goroutine 在等窗口")
		})
	}
}

// Given 设备说这条流结束了(本机服务写不进去),When 宿主还有请求体没送完,Then 浏览器得到
// 失败答复,宿主不再往上送。
func TestUpload_GivenTheDeviceClosesTheStream_WhenDataIsInFlight_ThenTheHostStopsAndReportsTheFailure(t *testing.T) {
	hostConn, deviceConn := connPair(t)
	device := scriptDevice(t, deviceConn)
	device.silent = true
	proxy := portforwardhost.NewProxy(hostConn, 5173, nil)
	t.Cleanup(proxy.Close)
	request := httptest.NewRequest(http.MethodPost, "/upload", nil)
	request.Body, request.ContentLength = &endlessBody{step: 1 << 20}, -1

	recorder := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		proxy.ServeHTTP(recorder, request)
	}()
	require.Eventually(t, func() bool { sent, _ := device.uploaded(); return sent == 1<<20 }, 5*time.Second, time.Millisecond)
	opens, _, _, _ := device.snapshot()
	device.finish(opens[0].GetStreamId(), "upstream_error")

	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("流已经被设备收掉,请求却还挂着")
	}
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	body, _ := io.ReadAll(recorder.Body)
	assert.NotEmpty(t, bytes.TrimSpace(body))
	require.Eventually(t, func() bool { return uploadPumps() == 0 }, 5*time.Second, 5*time.Millisecond)
}

// Given 一条连接上挂着两条映射的代理、设备一直不确认,When 合计四十条流各自都有发不完的
// 请求体,Then 全连接的在途量停在 32 MiB;其中一条流结束后,让出的额度由别的流接着用。
func TestUpload_GivenManyStreamsOnOneConnection_ThenTheirTotalInFlightIsBounded(t *testing.T) {
	const limit = 32 << 20
	require.EqualValues(t, limit, wirelimits.PortForwardConnUploadWindowBytes)
	hostConn, deviceConn := connPair(t)
	device := scriptDevice(t, deviceConn)
	device.silent = true
	proxies := []*portforwardhost.Proxy{
		portforwardhost.NewProxy(hostConn, 1, nil), portforwardhost.NewProxy(hostConn, 2, nil),
	}
	var running sync.WaitGroup
	for i := range 40 {
		running.Go(func() {
			request := httptest.NewRequest(http.MethodPost, "/upload", nil)
			request.Body, request.ContentLength = &endlessBody{step: 1 << 20}, -1
			proxies[i%2].ServeHTTP(httptest.NewRecorder(), request)
		})
	}
	sent := func() int { bytes, _ := device.uploaded(); return bytes }
	require.Eventually(t, func() bool { return sent() >= limit }, 20*time.Second, 5*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, limit, sent(), "一条连接上的上行在途总量没有上限")

	// 额度满着时,一条已经发满自己窗口的流结束,它的 1 MiB 要还回来。
	opens, writes, _, _ := device.snapshot()
	require.Len(t, opens, 40)
	device.finish(writes[0].GetStreamId(), "upstream_error")
	freed := 0
	for _, part := range writes {
		if part.GetStreamId() == writes[0].GetStreamId() {
			freed += len(part.GetData())
		}
	}
	require.Eventually(t, func() bool { return sent() == limit+freed }, 10*time.Second, 5*time.Millisecond,
		"结束的流没有把额度还回来")

	for _, proxy := range proxies {
		proxy.Close()
	}
	running.Wait()
}

// Given 浏览器一次次发满一个窗口就走掉、设备一直不确认,When 次数超过连接级上限装得下的
// 窗口数,Then 后来的上传仍然发得满 —— 走掉的流占着的额度都还了回来。
func TestUpload_GivenBrowsersThatKeepGivingUp_ThenTheirShareOfTheConnectionIsReturned(t *testing.T) {
	hostConn, deviceConn := connPair(t)
	device := scriptDevice(t, deviceConn)
	device.silent = true
	proxy := portforwardhost.NewProxy(hostConn, 1, nil)
	t.Cleanup(proxy.Close)
	for round := range 34 {
		ctx, giveUp := context.WithCancel(context.Background())
		request := httptest.NewRequest(http.MethodPost, "/upload", nil).WithContext(ctx)
		request.Body, request.ContentLength = &endlessBody{step: 1 << 20}, -1
		served := make(chan struct{})
		go func() {
			defer close(served)
			proxy.ServeHTTP(httptest.NewRecorder(), request)
		}()
		require.Eventually(t, func() bool { sent, _ := device.uploaded(); return sent == (round+1)<<20 },
			5*time.Second, time.Millisecond, "第 %d 次上传发不满自己的窗口", round+1)
		giveUp()
		<-served
	}
}

// Given 一条连接上的代理都关掉了,Then 包里不再留着这条连接的额度记录。
func TestProxy_GivenAllProxiesOnAConnectionClosed_ThenItsSharedBudgetIsDropped(t *testing.T) {
	hostConn, _ := connPair(t)
	first := portforwardhost.NewProxy(hostConn, 1, nil)
	second := portforwardhost.NewProxy(hostConn, 2, nil)
	first.Close()
	assert.True(t, portforwardhost.TracksConn(hostConn), "还有代理在用这条连接")
	second.Close()
	second.Close()
	assert.False(t, portforwardhost.TracksConn(hostConn))
}
