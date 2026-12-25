package relaytransport

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 本文件测收件口(frames)满了之后的链路:等消费者,而不是断开;等的时候叫得醒,也不会
// 永远等下去。中间是真的 WebSocket。

// connectedLink 拨通一条链路,relay 那一端的连接交给 serve。
func connectedLink(t *testing.T, ctx context.Context, heartbeat time.Duration, serve func(*websocket.Conn)) (*HubLink, <-chan error) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		serve(ws)
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	link := NewHubLink(HubLinkOptions{ServerURL: server.URL, AccessToken: "t", HeartbeatInterval: heartbeat,
		Logf: func(string, ...any) {}})
	done, err := link.Connect(ctx)
	require.NoError(t, err)
	return link, done
}

// burst 连发 count 帧,载荷是从 0 起的序号,都属于同一条虚拟通道。
func burst(ws *websocket.Conn, count int) {
	for i := range count {
		if ws.WriteMessage(websocket.BinaryMessage, testEnvelope("burst", binary.BigEndian.AppendUint32(nil, uint32(i)))) != nil {
			return
		}
	}
}

// waitUntilStalled 等到收件口满、读循环手上还压着一帧。
func waitUntilStalled(t *testing.T, link *HubLink) {
	t.Helper()
	require.Eventually(t, func() bool { return len(link.frames) == cap(link.frames) }, 10*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
}

func requireSequence(t *testing.T, mux *Multiplexer, count int) *VirtualChannel {
	t.Helper()
	var channel *VirtualChannel
	select {
	case channel = <-mux.Accept():
	case <-time.After(10 * time.Second):
		t.Fatal("那一批帧没有带出通道")
	}
	for i := range count {
		payload, err := channel.ReadPayload()
		require.NoError(t, err, "第 %d 帧之后通道断了", i)
		require.EqualValues(t, i, binary.BigEndian.Uint32(payload))
	}
	return channel
}

// Given 对端一口气连发 512 帧而消费者还没轮到运行,When 收件口装满,Then 链路不断,消费者
// 开始取之后每一帧都按序到达。
//
// 消费者故意晚起:生产上它晚的那一下来自调度(读循环从同一个缓冲里连读几十帧都不让出),
// 核数与负载一变就时有时无,靠运气复现的用例守不住。
func TestHubLink_GivenABurstLargerThanTheInbox_WhenTheConsumerRunsLate_ThenTheLinkStaysAndEveryFrameArrives(t *testing.T) {
	const count = 512
	link, done := connectedLink(t, t.Context(), 0, func(ws *websocket.Conn) { burst(ws, count) })
	waitUntilStalled(t, link)

	mux := NewMultiplexer(link)
	t.Cleanup(mux.Close)
	requireSequence(t, mux, count)
	select {
	case err := <-done:
		t.Fatalf("一次突发把整条中继断开了:%v", err)
	default:
	}
}

// Given 读循环因消费者慢而停了一阵,久到原来的读期限已经过去(期间收不到 pong),When 消费
// 者恢复,Then 链路没有被误判成掉线,后来的帧照常到达。
func TestHubLink_GivenAStallThatOutlivesTheReadDeadline_WhenTheConsumerRecovers_ThenTheLinkIsNotMistakenForDead(t *testing.T) {
	const heartbeat = time.Second // 读期限 2 秒;对端从不回 pong,所以它从拨通那一刻算起。
	more := make(chan struct{})
	started := time.Now()
	link, done := connectedLink(t, t.Context(), heartbeat, func(ws *websocket.Conn) {
		time.Sleep(heartbeat)
		burst(ws, 100)
		<-more
		_ = ws.WriteMessage(websocket.BinaryMessage, testEnvelope("burst", []byte("after")))
	})
	waitUntilStalled(t, link)
	time.Sleep(time.Until(started.Add(2*heartbeat + 400*time.Millisecond)))

	mux := NewMultiplexer(link)
	t.Cleanup(mux.Close)
	channel := requireSequence(t, mux, 100)
	close(more)
	payload, err := channel.ReadPayload()
	require.NoError(t, err, "短暂的停顿被当成了掉线")
	assert.Equal(t, "after", string(payload))
	select {
	case err := <-done:
		t.Fatalf("短暂的停顿被当成了掉线:%v", err)
	default:
	}
}

// Given 消费者再也不取了,When 停满一个读期限,Then 链路断开并说明原因,而不是永远挂着。
func TestHubLink_GivenAConsumerThatNeverDrains_ThenTheLinkEndsWithinTheReadDeadline(t *testing.T) {
	const heartbeat = 200 * time.Millisecond
	link, done := connectedLink(t, t.Context(), heartbeat, func(ws *websocket.Conn) { burst(ws, 100) })
	waitUntilStalled(t, link)
	select {
	case err := <-done:
		assert.ErrorContains(t, err, "not keeping up")
	case <-time.After(5 * time.Second):
		t.Fatal("消费者早就卡死了,链路却一直挂着")
	}
	assert.False(t, link.Connected())
}

// Given 读循环正停在收件口上,When 收工或连接断掉,Then 它立刻醒来退出,不等读期限
// (这里是默认的 30 秒)。
func TestHubLink_GivenAStalledReader_WhenItIsCanceledOrTheConnectionDrops_ThenItWakesAtOnce(t *testing.T) {
	for name, end := range map[string]func(cancel func(), link *HubLink, drop func()){
		"收工": func(cancel func(), _ *HubLink, _ func()) { cancel() },
		"断线": func(_ func(), link *HubLink, drop func()) {
			drop()
			// 对端没了是在写的时候发现的:停着的读循环自己看不见。
			for link.Send(websocket.BinaryMessage, []byte("x")) == nil {
				time.Sleep(time.Millisecond)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			conns := make(chan *websocket.Conn, 1)
			link, done := connectedLink(t, ctx, 0, func(ws *websocket.Conn) {
				burst(ws, 100)
				conns <- ws
			})
			waitUntilStalled(t, link)
			ws := <-conns
			end(cancel, link, func() {
				_ = ws.NetConn().(*net.TCPConn).SetLinger(0)
				_ = ws.Close()
			})
			select {
			case err := <-done:
				assert.Error(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("读循环还停在收件口上")
			}
			assert.False(t, link.Connected())
		})
	}
}

// stuckHub 的写永远不返回:对端不收、本端发送缓冲已满的样子。
type stuckHub struct {
	*multiplexerHubStub
	writing chan struct{}
	release chan struct{}
}

func (h *stuckHub) Send(int, []byte) error {
	select {
	case h.writing <- struct{}{}:
	default:
	}
	<-h.release
	return errors.New("stuck")
}

// Given 往中继的写全部卡住,When 收帧那条 goroutine 遇上它会关通道的每一种情形(通道溢出、
// 对端关通道、没人 Accept 新通道),Then 它都不停下,别的通道照常收到自己的帧。
//
// HubLink 满了就等消费者,前提就是这条 goroutine 从不阻塞:它一停,整条中继跟着停。
func TestMultiplexer_GivenEveryWriteIsStuck_WhenChannelsMustBeClosed_ThenReceivingNeverStops(t *testing.T) {
	stuckMux := func(t *testing.T) (*stuckHub, *Multiplexer) {
		t.Helper()
		hub := &stuckHub{multiplexerHubStub: newMultiplexerHubStub(), writing: make(chan struct{}, 1), release: make(chan struct{})}
		mux := newMultiplexer(hub)
		t.Cleanup(mux.Close)
		t.Cleanup(func() { close(hub.release) })
		hub.dial()
		return hub, mux
	}
	// busyChannel 开一条通道,并让它的一次写卡在半路。
	busyChannel := func(t *testing.T, hub *stuckHub, mux *Multiplexer) *VirtualChannel {
		t.Helper()
		channel, err := mux.Open()
		require.NoError(t, err)
		go func() { _ = channel.WritePayload([]byte("x")) }()
		<-hub.writing
		return channel
	}
	for name, provoke := range map[string]func(t *testing.T, hub *stuckHub, mux *Multiplexer){
		"通道溢出": func(t *testing.T, hub *stuckHub, mux *Multiplexer) {
			overflow(hub.multiplexerHubStub, busyChannel(t, hub, mux).ID(), 1<<20)
		},
		"对端关通道": func(t *testing.T, hub *stuckHub, mux *Multiplexer) {
			hub.frames <- HubFrame{MessageType: websocket.BinaryMessage, Payload: testEnvelope(busyChannel(t, hub, mux).ID(), nil)}
		},
		"没人接新通道": func(_ *testing.T, hub *stuckHub, _ *Multiplexer) {
			for i := range acceptBacklog + 8 {
				hub.frames <- HubFrame{MessageType: websocket.BinaryMessage,
					Payload: testEnvelope("new-"+string(rune('a'+i)), []byte("hi"))}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			hub, mux := stuckMux(t)
			healthy, err := mux.Open()
			require.NoError(t, err)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				provoke(t, hub, mux)
				hub.frames <- HubFrame{MessageType: websocket.BinaryMessage, Payload: testEnvelope(healthy.ID(), []byte("ok"))}
			}()
			got := make(chan []byte, 1)
			go func() {
				payload, _ := healthy.ReadPayload()
				got <- payload
			}()
			select {
			case payload := <-got:
				assert.Equal(t, "ok", string(payload))
				<-finished
			case <-time.After(10 * time.Second):
				t.Fatal("收帧的 goroutine 停在了一次写上")
			}
		})
	}
}
