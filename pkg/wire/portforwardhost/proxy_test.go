package portforwardhost_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 本文件钉的是这个 Handler **转发了什么**:请求怎么变成一次 open、三条通知怎么变回
// 一个 HTTP 响应、ack 回的是不是累计量、101 之后还解不解释内容。
//
// 判据全部落在真的一条 protorpc 连接上,而不是打桩的 open/notify —— 方法号配错、
// oneof 撞了、通知没被分流,打桩的用例照样绿。设备那一侧是剧本,所以本文件与宿主
// 无关;两端都是真的那一族用例(带请求体的 Expect: 100-continue、大响应不许截断)
// 需要真的设备侧实现,住在桌面仓的 internal/pkg/portforward 里。

// scriptedDevice 是设备那一侧:记下宿主发过来的每一次调用,并按用例的剧本回通知。
type scriptedDevice struct {
	conn *protorpc.Conn

	mu     sync.Mutex
	opens  []*agentrewire.PortForwardOpenRequest
	writes []*agentrewire.PortForwardUploadNotification
	acks   []uint64
	closes []string

	// bodyEOF 在请求体的那条 eof 到达时鸣一次,让剧本能等「上游把请求体读完了」
	// 再回响应 —— 真的 HTTP 服务就是这个次序。
	bodyEOF chan struct{}

	onOpen func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error
	// onAck 让剧本决定这一次 ack 怎么答。返回非 nil 就是设备回了个错 —— 生产上最常见
	// 的那一个是流已经收尾之后的 -32073。
	onAck func(d *scriptedDevice, req *agentrewire.PortForwardAckRequest) error
	// silent 让设备收下上行却不回确认:本机服务一点都不读的样子。
	silent bool
}

// ackUploads 回一条覆盖到目前为止全部上行的累计确认。
func (d *scriptedDevice) ackUploads(streamID string) {
	bytes, messages := d.uploaded()
	_ = d.conn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardUploadAck{
			PortForwardUploadAck: &agentrewire.PortForwardUploadAckNotification{
				StreamId: streamID, ConsumedBytes: uint64(bytes), ConsumedMessages: uint64(messages),
			},
		},
	})
}

func (d *scriptedDevice) uploaded() (bytes, messages int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, part := range d.writes {
		bytes += len(part.GetData())
	}
	return bytes, len(d.writes)
}

func scriptDevice(t *testing.T, conn *protorpc.Conn) *scriptedDevice {
	t.Helper()
	device := &scriptedDevice{conn: conn, bodyEOF: make(chan struct{}, 1)}
	registry := conn.Registry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, req *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			device.mu.Lock()
			device.opens = append(device.opens, req)
			hook := device.onOpen
			device.mu.Unlock()
			if hook != nil {
				if err := hook(device, req); err != nil {
					return nil, err
				}
			}
			return &agentrewire.PortForwardOpenResponse{StreamId: req.GetStreamId()}, nil
		})
	registry.SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		upload := n.GetPortForwardUpload()
		if upload == nil {
			return nil
		}
		device.mu.Lock()
		device.writes = append(device.writes, upload)
		silent := device.silent
		device.mu.Unlock()
		if !silent {
			device.ackUploads(upload.GetStreamId())
		}
		if upload.GetEof() {
			select {
			case device.bodyEOF <- struct{}{}:
			default:
			}
		}
		return nil
	})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK),
		func() *agentrewire.PortForwardAckRequest { return &agentrewire.PortForwardAckRequest{} },
		func(_ context.Context, req *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
			device.mu.Lock()
			device.acks = append(device.acks, req.GetConsumedBytes())
			hook := device.onAck
			device.mu.Unlock()
			if hook != nil {
				if err := hook(device, req); err != nil {
					return nil, err
				}
			}
			return &agentrewire.Empty{}, nil
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE),
		func() *agentrewire.PortForwardCloseRequest { return &agentrewire.PortForwardCloseRequest{} },
		func(_ context.Context, req *agentrewire.PortForwardCloseRequest) (*agentrewire.Empty, error) {
			device.mu.Lock()
			device.closes = append(device.closes, req.GetStreamId())
			device.mu.Unlock()
			return &agentrewire.Empty{}, nil
		})
	return device
}

func (d *scriptedDevice) head(streamID string, status int32, header map[string][]string, upgraded bool) {
	headers := map[string]*agentrewire.HeaderValues{}
	for name, values := range header {
		headers[name] = &agentrewire.HeaderValues{Values: values}
	}
	_ = d.conn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardResponse{
			PortForwardResponse: &agentrewire.PortForwardResponseNotification{
				StreamId: streamID, Status: status, Headers: headers, Upgraded: upgraded,
			},
		},
	})
}

func (d *scriptedDevice) data(streamID string, payload []byte) {
	_ = d.conn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardData{
			PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: streamID, Data: payload},
		},
	})
}

func (d *scriptedDevice) finish(streamID, reason string) {
	_ = d.conn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardClosed{
			PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: streamID, Reason: reason},
		},
	})
}

func (d *scriptedDevice) snapshot() (opens []*agentrewire.PortForwardOpenRequest, writes []*agentrewire.PortForwardUploadNotification, acks []uint64, closes []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*agentrewire.PortForwardOpenRequest(nil), d.opens...),
		append([]*agentrewire.PortForwardUploadNotification(nil), d.writes...),
		append([]uint64(nil), d.acks...),
		append([]string(nil), d.closes...)
}

// openForward 起一台假设备 + 一条把请求交给 Proxy 的 HTTP 服务,返回它的地址与设备
// 那一侧的剧本。
//
// 宿主怎么把请求送到这个 Handler 上(桌面端绑一条 127.0.0.1 的专属监听,控制台开一条
// /fw/<设备>/<端口> 的路由)不在本包的判定范围内,所以这里用最朴素的一个 httptest 服务。
func openForward(t *testing.T, mappingID int64) (string, *scriptedDevice) {
	t.Helper()
	hostConn, deviceConn := connPair(t)
	device := scriptDevice(t, deviceConn)
	proxy := portforwardhost.NewProxy(hostConn, mappingID, nil)
	t.Cleanup(proxy.Close)
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)
	return server.URL, device
}

// Given 浏览器打到这条专属监听上的一个 GET, When 设备按序回响应头与两块正文,
// Then 浏览器拿到同一个状态码、同一批响应头与逐字拼起来的正文;而设备收到的 open
// 里带着**原样的**路径(含查询串、不剥前缀)与这条映射的 id —— open 按 id 定位,
// 设备只拨那条声明里存着的目标。
//
// 「不剥前缀」是桌面端与控制台的分水岭(规格决策 3):控制台要剥 /fw/<设备>/<端口>,
// 桌面端这条路根本没有前缀,多剥一层会把 /assets/x.js 变成 /x.js。
func TestForward_GivenABrowserGET_WhenTheDeviceStreamsBack_ThenTheHeadAndEveryChunkArriveVerbatim(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 201, map[string][]string{"Content-Type": {"text/html"}, "X-Twice": {"a", "b"}}, false)
			d.data(req.GetStreamId(), []byte("<!doctype html>"))
			d.data(req.GetStreamId(), []byte("hello"))
			d.finish(req.GetStreamId(), "eof")
		}()
		return nil
	}

	resp, err := http.Get(address + "/assets/x.js?v=2&q=a%20b") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	assert.Equal(t, 201, resp.StatusCode)
	assert.Equal(t, "text/html", resp.Header.Get("Content-Type"))
	assert.Equal(t, []string{"a", "b"}, resp.Header.Values("X-Twice"))
	assert.Equal(t, "<!doctype html>hello", string(body))

	opens, _, _, _ := device.snapshot()
	require.Len(t, opens, 1)
	assert.Equal(t, "GET", opens[0].GetMethod())
	assert.Equal(t, "/assets/x.js?v=2&q=a%20b", opens[0].GetPath(), "路径与查询串必须原样送到设备")
	assert.EqualValues(t, 5173, opens[0].GetMappingId(), "open 按映射 id 定位")
	assert.False(t, opens[0].GetHasBody())
	assert.NotEmpty(t, opens[0].GetStreamId())
	assert.LessOrEqual(t, len(opens[0].GetStreamId()), 128)
}

// Given 一个比信用窗口还大的响应, When 宿主边收边写给浏览器, Then 它回的 ack 是
// **累计**已消费字节数:严格递增,末一条覆盖到接近全长。
//
// 回增量的话设备侧会把窗口当成一直没被消费,在窗口处停读,大文件下载卡死在 4 MiB。
func TestForward_GivenAResponseLargerThanTheWindow_ThenTheHostAcksCumulativeConsumedBytes(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)

	const chunk = 64 << 10
	total := int(wirelimits.PortForwardWindowBytes) / 2 * 3 // 1.5 个窗口
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 200, nil, false)
			for sent := 0; sent < total; sent += chunk {
				d.data(req.GetStreamId(), bytes.Repeat([]byte{'x'}, chunk))
			}
			d.finish(req.GetStreamId(), "eof")
		}()
		return nil
	}

	resp, err := http.Get(address + "/big.bin") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	written, err := io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	assert.EqualValues(t, total, written)

	_, _, acks, _ := device.snapshot()
	require.NotEmpty(t, acks, "整个窗口都消费完了却一条 ack 都没回:设备侧会在窗口处停读")
	for i := 1; i < len(acks); i++ {
		assert.Greater(t, acks[i], acks[i-1], "ack 回的是增量而不是累计已消费字节数")
	}
	assert.GreaterOrEqual(t, acks[len(acks)-1], uint64(wirelimits.PortForwardWindowBytes),
		"末一条 ack 还没盖过一个窗口,设备侧此刻仍然在停读")
}

// Given 一次 ack 被设备以「这条流已经不在了」(-32073)回绝,而宿主手上还压着没写给
// 浏览器的正文, When 这条流照常收尾, Then 浏览器仍然收到**全部**正文。
//
// 这不是个假想的次序,它是正常收尾的必经之路:设备侧**先把流从表里摘掉,再发 closed**
// (internal/daemon/portforward/stream.go 的 pump,那个次序本身是对的 —— 宿主收到 closed
// 之后再拿这个流号来调什么,该得的就是 StreamNotFound)。于是流一结束,还飞在路上的
// ack 一律得 -32073;而真链路上收尾通知排在好几兆已发未达的数据帧后面,宿主此刻手上
// 必然还压着一大段没写出去。
//
// ack 只是流控,不是数据通路 —— 它失败了不代表这些字节不该写给浏览器。把它当致命错误
// 就地收摊,用户拿到的是一个状态码 200、Content-Length 也对、正文却短了几百 KB 的响应
// (curl 报 exit 18 / CURLE_PARTIAL_FILE)。
func TestForward_GivenAnAckRejectedBecauseTheStreamAlreadyEnded_ThenTheClientStillGetsEveryByte(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)

	const chunk = 64 << 10
	// 头一段要盖过一个 ack 周期(窗口的四分之一),否则第一次 ack 根本不会发出来。
	const firstHalf = int(wirelimits.PortForwardWindowBytes) / 2
	const secondHalf = int(wirelimits.PortForwardWindowBytes) / 4

	// 有 pattern 的填充:只断长度的话,一个补零凑数的实现照样过。
	fill := func(offset, size int) []byte {
		out := make([]byte, size)
		for i := range out {
			out[i] = byte((offset + i) * 7 % 251)
		}
		return out
	}
	want := fill(0, firstHalf+secondHalf)

	// 前半段发完才轮到后半段:一条真的流上,正文与收尾通知是**同一个** goroutine 顺着
	// 发出来的。两段各发各的就会串到一起,收尾通知插到前半段中间去 —— 那是剧本自己的
	// 错,不是被测代码的。
	firstDone := make(chan struct{})
	var rest sync.Once
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			defer close(firstDone)
			d.head(req.GetStreamId(), 200, map[string][]string{
				"Content-Length": {strconv.Itoa(len(want))},
			}, false)
			for sent := 0; sent < firstHalf; sent += chunk {
				d.data(req.GetStreamId(), want[sent:sent+chunk])
			}
		}()
		return nil
	}
	device.onAck = func(d *scriptedDevice, req *agentrewire.PortForwardAckRequest) error {
		// 第一次 ack 落地的这一刻,把剩下的正文与收尾通知都发出去 —— 它们走的是同一条
		// 连接,排在这次 ack 的错误应答前面,所以宿主收到错误时,那些字节**已经在**它
		// 自己的队列里了。丢不丢,全看它拿这个错误怎么办。
		rest.Do(func() {
			<-firstDone
			for sent := firstHalf; sent < len(want); sent += chunk {
				d.data(req.GetStreamId(), want[sent:min(sent+chunk, len(want))])
			}
			d.finish(req.GetStreamId(), "eof")
		})
		return &protorpc.Error{
			Code:    rpcerror.CodePortForwardStreamNotFound,
			Message: "port forward: no such stream",
		}
	}

	resp, err := http.Get(address + "/big.bin") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	var got bytes.Buffer
	n, copyErr := io.Copy(&got, resp.Body)
	require.NoError(t, copyErr,
		"正文在第 %d 字节处断了(一共 %d 字节):一次被回绝的 ack 把还没写出去的正文丢掉了", n, len(want))
	require.EqualValues(t, len(want), n, "客户端收到的字节数与设备发出的对不上")
	assert.True(t, bytes.Equal(want, got.Bytes()), "客户端收到的正文与设备发出的不是逐字相同")
}

// Given 设备拒绝这次 open, When 三种拒绝各来一次, Then 浏览器上是三个各不相同的
// 答复。
//
// 三件事的出路完全不同:把端口填对 / 把这条映射启用回来 / 去那台机器上把服务起起来。
// 折成同一句「转发失败」用户就不知道该做哪件事。分支按**码**走,不按 message 文本 ——
// 文案一改就静默失灵。
func TestForward_GivenTheDeviceRefusesTheOpen_ThenEachRefusalBecomesItsOwnAnswer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		code   int32
		status int
	}{
		{name: "端口没声明", code: rpcerror.CodePortForwardNotDeclared, status: http.StatusNotFound},
		{name: "映射已停用", code: rpcerror.CodePortForwardDisabled, status: http.StatusForbidden},
		{name: "目标拒绝连接", code: rpcerror.CodePortForwardNoListener, status: http.StatusBadGateway},
		{name: "目标主机名解析不出来", code: rpcerror.CodePortForwardNameResolution, status: http.StatusBadGateway},
		{name: "目标证书没通过校验", code: rpcerror.CodePortForwardTLSVerification, status: http.StatusBadGateway},
	}
	bodies := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			address, device := openForward(t, 5173)
			device.onOpen = func(_ *scriptedDevice, _ *agentrewire.PortForwardOpenRequest) error {
				return &protorpc.Error{Code: tc.code, Message: "port forward: refused"}
			}
			resp, err := http.Get(address + "/") //nolint:noctx // 用例里的一次同步请求
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			assert.Equal(t, tc.status, resp.StatusCode)
			assert.NotContains(t, string(body), "port forward: refused",
				"把设备那句英文原话贴给用户了 —— 码要翻成一句说得清下一步的话")
			assert.NotEmpty(t, strings.TrimSpace(string(body)))
			bodies[tc.name] = strings.TrimSpace(string(body))
		})
	}
	assert.Len(t, uniqueValues(bodies), len(cases), "几种拒绝说的是同一句话,用户分不出该做哪件事")
}

func uniqueValues(m map[string]string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, v := range m {
		out[v] = struct{}{}
	}
	return out
}

// Given 一个带请求体的 POST, When 宿主把它送上去, Then 设备按序收到那些字节,末尾
// 是一条 eof,序号从 1 起连续。
func TestForward_GivenARequestBody_ThenItGoesUpInOrderAndEndsWithEof(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			// 先把请求体读完再回响应 —— 上游服务的真实次序。响应先回来的话宿主本来
			// 就该停止上传(浏览器那一侧的取消),那是另一件事。
			<-d.bodyEOF
			d.head(req.GetStreamId(), 201, map[string][]string{"X-Answered": {"yes"}}, false)
			d.data(req.GetStreamId(), []byte("upstream-answer"))
			d.finish(req.GetStreamId(), "eof")
		}()
		return nil
	}

	payload := strings.Repeat("upload-", 20000)
	resp, err := http.Post(address+"/upload", "text/plain", strings.NewReader(payload)) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	answer, rerr := io.ReadAll(resp.Body)
	require.NoError(t, rerr)

	// 上行读完**不是**这条流的收尾:上游正是在把请求体读完之后才答复的,所以响应头、
	// 响应体、状态码都还得原样到浏览器手上。少了这三条断言,「上行一到头就把整条流
	// cancel 掉」这个缺陷会让每一个带请求体的 POST 拿到空的 200,而用例照样绿。
	assert.Equal(t, 201, resp.StatusCode, "带请求体的请求丢了上游的状态码")
	assert.Equal(t, "yes", resp.Header.Get("X-Answered"), "带请求体的请求丢了上游的响应头")
	assert.Equal(t, "upstream-answer", string(answer), "带请求体的请求丢了上游的响应体")

	require.Eventually(t, func() bool {
		_, writes, _, _ := device.snapshot()
		return len(writes) > 0 && writes[len(writes)-1].GetEof()
	}, 5*time.Second, 10*time.Millisecond, "请求体没有以一条 eof 收尾:设备那一侧的上游写方向永远半关不掉")

	opens, writes, _, _ := device.snapshot()
	require.Len(t, opens, 1)
	assert.True(t, opens[0].GetHasBody(), "有请求体却没把 has_body 置上:设备会立刻半关上游写方向")
	var uploaded bytes.Buffer
	for i, w := range writes {
		assert.EqualValues(t, i+1, w.GetSeq(), "上行序号必须从 1 起连续,eof 那一条也占一个")
		uploaded.Write(w.GetData())
	}
	assert.Equal(t, payload, uploaded.String())
}

// Given 被转发的服务回 101, When 设备把 upgraded 位置上, Then 宿主把这条连接交出去,
// 此后两个方向都只搬字节。
//
// upgraded 独立于 status:消费者据它切换的是**自己这一侧**的行为,而不是复述一个数字。
func TestForward_GivenAProtocolUpgrade_ThenBothDirectionsCarryRawBytes(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)
	streamIDs := make(chan string, 1)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 101, map[string][]string{
				"Upgrade": {"websocket"}, "Connection": {"Upgrade"},
			}, true)
			streamIDs <- req.GetStreamId()
		}()
		return nil
	}

	parsed, err := url.Parse(address)
	require.NoError(t, err)
	conn, err := net.DialTimeout("tcp", parsed.Host, 3*time.Second)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	_, err = conn.Write([]byte("GET /ws HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
	require.NoError(t, err)

	reader := bufio.NewReader(conn)
	statusLine, err := reader.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, statusLine, "101")
	for {
		line, rerr := reader.ReadString('\n')
		require.NoError(t, rerr)
		if strings.TrimSpace(line) == "" {
			break
		}
	}

	streamID := <-streamIDs
	// 设备 → 浏览器:升级之后的字节不再被解释成 HTTP。
	device.data(streamID, []byte{0x81, 0x03, 'h', 'e', 'y'})
	frame := make([]byte, 5)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = io.ReadFull(reader, frame)
	require.NoError(t, err)
	assert.Equal(t, []byte{0x81, 0x03, 'h', 'e', 'y'}, frame)

	// 浏览器 → 设备。
	_, err = conn.Write([]byte{0x88, 0x02, 0x03, 0xe8})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, writes, _, _ := device.snapshot()
		var up bytes.Buffer
		for _, w := range writes {
			up.Write(w.GetData())
		}
		return bytes.Equal(up.Bytes(), []byte{0x88, 0x02, 0x03, 0xe8})
	}, 5*time.Second, 10*time.Millisecond, "升级之后浏览器发上来的字节没有原样交给设备")
}

// pipeWriter 把升级后的连接交给一条内存管道:没有缓冲,测试不读,写的那一侧就停在那里。
type pipeWriter struct {
	header http.Header
	conn   net.Conn
}

func (w *pipeWriter) Header() http.Header       { return w.header }
func (w *pipeWriter) Write([]byte) (int, error) { return 0, http.ErrHijacked }
func (w *pipeWriter) WriteHeader(int)           {}
func (w *pipeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

// Given 升级后的连接上浏览器一直在往上送、也读得慢, When 设备送来最后一段并收流,
// Then 最后一段仍然送到:上行因收流而停,不能把还没写出去的下行一起带走。
func TestForward_GivenAnUpgradedStream_WhenTheDeviceEndsItDuringAnUpload_ThenTheLastBytesStillArrive(t *testing.T) {
	t.Parallel()
	hostConn, deviceConn := connPair(t)
	device := scriptDevice(t, deviceConn)
	proxy := portforwardhost.NewProxy(hostConn, 5173, nil)
	t.Cleanup(proxy.Close)
	streamIDs := make(chan string, 1)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 101, nil, true)
			streamIDs <- req.GetStreamId()
		}()
		return nil
	}

	// 选中哪个出口是随机的,跑多次才碰得到。
	for range 20 {
		browser, server := net.Pipe()
		request := httptest.NewRequest(http.MethodGet, "/ws", nil)
		request.Header.Set("Upgrade", "websocket")
		request.Header.Set("Connection", "Upgrade")
		served := make(chan struct{})
		go func() {
			defer close(served)
			proxy.ServeHTTP(&pipeWriter{header: http.Header{}, conn: server}, request)
		}()
		go func() {
			for {
				if _, err := browser.Write([]byte("up")); err != nil {
					return
				}
			}
		}()
		require.NoError(t, browser.SetReadDeadline(time.Now().Add(5*time.Second)))
		reader := bufio.NewReader(browser)
		for {
			line, err := reader.ReadString('\n')
			require.NoError(t, err)
			if strings.TrimSpace(line) == "" {
				break
			}
		}

		streamID := <-streamIDs
		device.data(streamID, []byte("first,"))
		time.Sleep(5 * time.Millisecond)
		device.data(streamID, []byte("last"))
		device.finish(streamID, "eof")
		time.Sleep(5 * time.Millisecond)

		got, err := io.ReadAll(reader)
		require.NoError(t, err)
		require.Equal(t, "first,last", string(got))
		_ = browser.Close()
		<-served
	}
}

// Given 浏览器中途断开(关标签 / 取消下载), When 宿主发觉, Then 它给设备发一条
// close —— 否则设备那一侧到本机服务的连接就悬在那里。
func TestForward_GivenTheBrowserGoesAway_ThenTheHostClosesTheStreamOnTheDevice(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)
	started := make(chan struct{}, 1)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 200, nil, false)
			d.data(req.GetStreamId(), []byte("first"))
			started <- struct{}{}
			// 之后什么都不发:这条流对设备来说还开着。
		}()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/slow", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	<-started
	buf := make([]byte, 5)
	_, _ = io.ReadFull(resp.Body, buf)
	assert.Equal(t, "first", string(buf))
	cancel()
	_ = resp.Body.Close()

	require.Eventually(t, func() bool {
		_, _, _, closes := device.snapshot()
		return len(closes) == 1
	}, 5*time.Second, 10*time.Millisecond, "浏览器断了却没给设备发 close:设备侧那条本机连接悬着")
}

// Given 同一条连接上挂着这台设备两条映射的代理, When 设备宣布其中一条被撤销, Then 只有
// 那条映射(按 id 认)的代理把撤销交给宿主,另一条不动。
//
// 撤销按映射 id 认人:端口不再是一条映射的身份(两条映射可以是不同主机的同一个端口),
// 按端口认会把用户别的映射一起关掉。
func TestProxy_GivenARevocation_WhenItNamesAnotherMapping_ThenOnlyTheNamedMappingHearsIt(t *testing.T) {
	t.Parallel()
	hostConn, deviceConn := connPair(t)
	heard := make(chan string, 4)
	mine := portforwardhost.NewProxy(hostConn, 11, func(reason string) { heard <- "11:" + reason })
	t.Cleanup(mine.Close)
	other := portforwardhost.NewProxy(hostConn, 12, func(reason string) { heard <- "12:" + reason })
	t.Cleanup(other.Close)

	require.NoError(t, deviceConn.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardRevoked{
			PortForwardRevoked: &agentrewire.PortForwardRevokedNotification{MappingId: 11, Reason: "mapping_disabled"},
		},
	}))

	select {
	case got := <-heard:
		assert.Equal(t, "11:mapping_disabled", got)
	case <-time.After(5 * time.Second):
		t.Fatal("被撤销那条映射的代理没有把撤销交给宿主")
	}
	select {
	case got := <-heard:
		t.Fatalf("别的映射也听到了撤销:%s", got)
	case <-time.After(200 * time.Millisecond):
	}
}

// Given 浏览器通过某个公开入口域名访问转发代理, When 代理向设备发 open, Then open 请求里
// 的 public_host 携带的就是 r.Host,供设备侧识别同源的 Origin / Referer 并改写成目标地址。
func TestForward_GivenBrowserHost_ThenOpenRequestCarriesPublicHost(t *testing.T) {
	t.Parallel()
	address, device := openForward(t, 5173)
	device.onOpen = func(d *scriptedDevice, req *agentrewire.PortForwardOpenRequest) error {
		go func() {
			d.head(req.GetStreamId(), 200, nil, false)
			d.finish(req.GetStreamId(), "eof")
		}()
		return nil
	}

	req, err := http.NewRequest(http.MethodPost, address+"/api/check", nil)
	require.NoError(t, err)
	req.Host = "console.example.com:8443"
	req.Header.Set("Origin", "https://console.example.com:8443")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	opens, _, _, _ := device.snapshot()
	require.Len(t, opens, 1)
	assert.Equal(t, "console.example.com:8443", opens[0].GetPublicHost(),
		"代理必须把浏览器使用的 r.Host 填进 public_host")
}
