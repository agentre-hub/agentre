package relaytransport

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// acceptBacklog 是还没被 Accept() 取走的新通道最多攒几条。
const acceptBacklog = 64

// virtualChannelBufferBytes 是一条通道上「收到了、读者还没取走」的上限,按字节算。
//
// 它要装得下守规矩的对端在途的全部:一半给转发上行(连接级上限,见 wirelimits),另一半
// 给其余的 RPC 载荷与帧自己的开销。按帧数封顶两头都不对:一批一字节的小消息就能占满,
// 而每一帧最大可以到 wirelimits.MaxPayloadBytes,内存并没有因此封住。
const virtualChannelBufferBytes = 2 * int(wirelimits.PortForwardConnUploadWindowBytes)

// bufferedFrameOverhead 是排着的每一帧在载荷之外按多少字节计数,免得小帧不算钱。
const bufferedFrameOverhead = 64

// retiredChannelTTL 是「这条通道已经关了」这个记号的保鲜期。
//
// 记号挡的是两件事:一条**迟到的帧**凭空造出幽灵通道(见 dispatch),以及 Open()
// 把同一个 id 再发出去。两件事需要的都只是覆盖「关掉那一刻还在网上飞的帧」的
// 那个窗口 —— 一个 RTT,秒级。留得比这更久没有任何额外作用。
//
// 不设期限的话记号只增不减,只有整条中继断开才清空。而每一次一次性调用
// (技能面板 / 引擎设置 / 目录选择)都是一条新通道,一条稳定跑几周的链路上这个 map
// 只会一直长。channels 是删的,retired 也得删。
const retiredChannelTTL = 30 * time.Second

// retiredSweepThreshold 是顺带清理过期记号的门槛。只靠「用到时才发现过期」清不掉
// 那些再也不会被问到的 —— 与服务端路由缓存的 clientRouteSweepThreshold 同一形状。
const retiredSweepThreshold = 256

// MaxEnvelopeBytes 是一条中继帧里信封头最多占多少,取自信封格式自己的定义。
//
// 它是**读上限**的一部分,不是载荷预算的一部分:中继这条线上收到的每一帧都是
// 「服务端套过信封的载荷」,所以链路的读上限 = 载荷预算 + 这个数。服务端取的是
// 同一个常量。
const MaxEnvelopeBytes = relayenvelope.MaxEnvelopeBytes

var ErrClosed = errors.New("relaytransport: channel closed")

type PayloadChannel interface {
	ReadPayload() ([]byte, error)
	WritePayload([]byte) error
	Close() error
	Done() <-chan struct{}
}

type relayHub interface {
	Send(int, []byte) error
	Receive() <-chan HubFrame
	AddLifecycleListener(func(), func(error))
	Connected() bool
}

type Multiplexer struct {
	hub      relayHub
	mu       sync.RWMutex
	channels map[string]*VirtualChannel
	// retired 记「这条通道关掉的时刻」,到期即失效,见 retiredChannelTTL。
	retired   map[string]time.Time
	now       func() time.Time
	accept    chan *VirtualChannel
	connected bool
	closed    bool
	stop      chan struct{}
	stopOnce  sync.Once
}

func NewMultiplexer(link *HubLink) *Multiplexer { return newMultiplexer(link) }
func newMultiplexer(hub relayHub) *Multiplexer {
	m := &Multiplexer{
		hub:       hub,
		channels:  map[string]*VirtualChannel{},
		retired:   map[string]time.Time{},
		now:       time.Now,
		accept:    make(chan *VirtualChannel, acceptBacklog),
		connected: hub.Connected(),
		stop:      make(chan struct{}),
	}
	hub.AddLifecycleListener(m.onDial, m.onDisconnect)
	go m.receive()
	return m
}

func (m *Multiplexer) Open() (*VirtualChannel, error) {
	for {
		id, err := newRelayChannelID()
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, ErrClosed
		}
		_, active := m.channels[id]
		if active || m.isRetiredLocked(id) {
			m.mu.Unlock()
			continue
		}
		channel := newVirtualChannel(m, id)
		m.channels[id] = channel
		m.mu.Unlock()
		return channel, nil
	}
}

func (m *Multiplexer) Accept() <-chan *VirtualChannel { return m.accept }
func (m *Multiplexer) Close() {
	m.stopOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		channels := m.takeChannelsLocked()
		m.mu.Unlock()
		for _, channel := range channels {
			channel.markClosed()
		}
		close(m.stop)
	})
}

func (m *Multiplexer) receive() {
	frames := m.hub.Receive()
	for {
		select {
		case <-m.stop:
			return
		case frame, ok := <-frames:
			if !ok {
				m.onDisconnect(io.EOF)
				return
			}
			m.dispatch(frame)
		}
	}
}

func (m *Multiplexer) dispatch(frame HubFrame) {
	if frame.MessageType != websocket.BinaryMessage {
		return
	}
	id, payload, err := relayenvelope.Unwrap(frame.Payload)
	if err != nil {
		return
	}
	m.mu.Lock()
	if m.closed || !m.connected {
		m.mu.Unlock()
		return
	}
	if m.isRetiredLocked(id) {
		m.mu.Unlock()
		return
	}
	if len(payload) == 0 {
		channel := m.channels[id]
		m.mu.Unlock()
		if channel != nil {
			m.closeChannelSilently(channel)
		}
		return
	}
	channel := m.channels[id]
	created := channel == nil
	if created {
		channel = newVirtualChannel(m, id)
		m.channels[id] = channel
	}
	m.mu.Unlock()
	if created {
		// 交给 Accept() 的消费方同样不能阻塞:这里是 receive() 的最后一条停摆路径,
		// 一停就是 enqueue 注释里那条「整条中继陪葬」的老路。积压说明没人在
		// Accept,新通道此刻也无从服务 —— 关掉它,而不是拖垮所有已建好的通道。
		select {
		case m.accept <- channel:
		case <-m.stop:
			_ = channel.Close()
			return
		default:
			m.dropChannel(channel)
			return
		}
	}
	channel.enqueue(payload)
}

func (m *Multiplexer) onDial() {
	m.mu.Lock()
	if !m.closed {
		m.connected = true
	}
	m.mu.Unlock()
}
func (m *Multiplexer) onDisconnect(error) {
	m.mu.Lock()
	m.connected = false
	channels := m.takeChannelsLocked()
	// 断线之后是全新的一批通道 id,旧记号一条都不作数。
	m.retired = map[string]time.Time{}
	m.mu.Unlock()
	for _, channel := range channels {
		channel.markClosed()
	}
}

// closeChannel 关掉一条通道,并告诉对端这条通道没了 —— 一帧空载荷,与对端关通道时
// 用的是同一个约定(agentre-server relay_ctr 的 clientChannels.handle:载荷为空 = 关这条通道)。
//
// 这一帧不是可有可无的礼貌。目标在通道级、两端各一条常驻物理连接,通道的关闭没有
// 别的信号可依。不发的话,account server 那侧的通道登记(clientChannels.open、帧
// 总线附着、在线登记与它那条定期续期的 goroutine)要等整条常驻连接断掉才回收,而它
// 按设计与登录态等长 —— 每借还一台机器就漏一份。
func (m *Multiplexer) closeChannel(channel *VirtualChannel) {
	if m.detach(channel) {
		m.sendClose(channel.id)
	}
	channel.markClosed()
}

// dropChannel 与 closeChannel 做同一件事,给收帧那条 goroutine 用:通道当场摘掉,告诉对端
// 的那一帧另开 goroutine 去写 —— 写会在对端不收时停住,而收帧一停整条中继跟着停。
func (m *Multiplexer) dropChannel(channel *VirtualChannel) {
	if m.detach(channel) {
		go m.sendClose(channel.id)
	}
	channel.markClosed()
}

// closeChannelSilently 只在本端收尾。对端先发空载荷关的通道走这一条:它已经知道,
// 回一帧只会在两侧之间来回弹。
func (m *Multiplexer) closeChannelSilently(channel *VirtualChannel) {
	m.detach(channel)
	channel.markClosed()
}

// detach 把通道从登记里摘掉,并回答要不要告诉对端。
func (m *Multiplexer) detach(channel *VirtualChannel) (notify bool) {
	m.mu.Lock()
	active := m.channels[channel.id] == channel
	if active {
		delete(m.channels, channel.id)
		m.retireLocked(channel.id)
	}
	// 断线时不发:链路已经没了,而对端那侧的整条连接收尾会一并清掉全部通道。
	connected := m.connected && !m.closed
	m.mu.Unlock()
	// 保留通道只出不进(决策 14):往它写任何东西——包括这一帧关闭信号——服务端都按
	// 协议违例处理,而它本来就是服务端开、服务端关的。
	return active && connected && !strings.HasPrefix(channel.id, ReservedChannelPrefix)
}

func (m *Multiplexer) sendClose(channelID string) {
	if envelope, err := relayenvelope.Wrap(channelID, nil); err == nil {
		_ = m.hub.Send(websocket.BinaryMessage, envelope)
	}
}

// isRetiredLocked 回答「这个 id 此刻还算不算刚关掉的」。过期的当场删掉:一条再也
// 不会被问到的记号总得有人清,这里顺手清掉被问到的那些。
func (m *Multiplexer) isRetiredLocked(id string) bool {
	at, ok := m.retired[id]
	if !ok {
		return false
	}
	if m.now().Sub(at) < retiredChannelTTL {
		return true
	}
	delete(m.retired, id)
	return false
}

// retireLocked 记下一条通道关掉的时刻,并在记号攒够门槛时顺带清一遍过期的。
func (m *Multiplexer) retireLocked(id string) {
	now := m.now()
	if len(m.retired) >= retiredSweepThreshold {
		for key, at := range m.retired {
			if now.Sub(at) >= retiredChannelTTL {
				delete(m.retired, key)
			}
		}
	}
	m.retired[id] = now
}

// retiredLen 交回此刻**仍然有效**的记号条数。过期的顺带清掉,所以它同时是那条
// 「不会无界增长」的可观测判据。
func (m *Multiplexer) retiredLen() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for id, at := range m.retired {
		if now.Sub(at) >= retiredChannelTTL {
			delete(m.retired, id)
		}
	}
	return len(m.retired)
}

func (m *Multiplexer) write(channel *VirtualChannel, payload []byte) error {
	m.mu.RLock()
	active := !m.closed && m.channels[channel.id] == channel
	connected := m.connected
	m.mu.RUnlock()
	if !active {
		return ErrClosed
	}
	if !connected {
		return ErrHubUnavailable
	}
	envelope, err := relayenvelope.Wrap(channel.id, payload)
	if err != nil {
		return err
	}
	return m.hub.Send(websocket.BinaryMessage, envelope)
}
func (m *Multiplexer) takeChannelsLocked() []*VirtualChannel {
	channels := make([]*VirtualChannel, 0, len(m.channels))
	for _, channel := range m.channels {
		channels = append(channels, channel)
	}
	m.channels = map[string]*VirtualChannel{}
	return channels
}

type VirtualChannel struct {
	mux       *Multiplexer
	id        string
	done      chan struct{}
	writeMu   sync.Mutex
	closeOnce sync.Once

	// inbound 是收到了、读者还没取走的帧;ready 在它非空时有一格信号。
	inboundMu    sync.Mutex
	inbound      [][]byte
	inboundBytes int
	ready        chan struct{}
}

var _ PayloadChannel = (*VirtualChannel)(nil)

func newVirtualChannel(mux *Multiplexer, id string) *VirtualChannel {
	return &VirtualChannel{mux: mux, id: id, ready: make(chan struct{}, 1), done: make(chan struct{})}
}
func (c *VirtualChannel) ID() string { return c.id }
func (c *VirtualChannel) WritePayload(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	return c.mux.write(c, payload)
}
func (c *VirtualChannel) ReadPayload() ([]byte, error) {
	for {
		if payload, ok := c.take(); ok {
			return payload, nil
		}
		select {
		case <-c.ready:
		case <-c.done:
			// 两个 case 同时就绪时 select 随机挑:对端「先写错误帧、再关通道」,错误帧
			// 已经在缓冲里,不先取走它就把关闭的原因换成了一句 EOF。
			if payload, ok := c.take(); ok {
				return payload, nil
			}
			return nil, io.EOF
		}
	}
}

// take 取走最早的一帧,没有就交 false。
func (c *VirtualChannel) take() ([]byte, bool) {
	c.inboundMu.Lock()
	defer c.inboundMu.Unlock()
	if len(c.inbound) == 0 {
		return nil, false
	}
	payload := c.inbound[0]
	c.inbound[0] = nil
	c.inbound = c.inbound[1:]
	c.inboundBytes -= len(payload) + bufferedFrameOverhead
	if len(c.inbound) > 0 {
		c.signalReady()
	}
	return payload, true
}

func (c *VirtualChannel) signalReady() {
	select {
	case c.ready <- struct{}{}:
	default:
	}
}
func (c *VirtualChannel) Close() error          { c.mux.closeChannel(c); return nil }
func (c *VirtualChannel) Done() <-chan struct{} { return c.done }

// enqueue 投一帧给这条通道的读者。**永不阻塞**。
//
// 调用它的是 Multiplexer.receive() 这条单 goroutine,而 receive() 又是 HubLink.frames
// 唯一的 drainer。在这里阻塞一下,后果是整条中继:frames 填满后 HubLink.serve 停下来等,
// 所有通道一起收不到帧,等满读期限整条链路断开 —— 一条通道的读者慢,全体分摊。
//
// 缓冲满说明这条通道的读者已经跟不上了(常见成因:它背后那台桌面端的 protorpc 读循环
// 卡住了)。此时关掉**这一条**:既给「不阻塞」封了顶(中继是网络入口,无上限缓冲等于
// 让对面猛灌就能撑爆 daemon),又把代价留在闯祸的通道自己身上。同一条纪律见
// remote runtime 的 per-Run 事件缓冲:溢出取消那一个 generation,不是整条连接。
func (c *VirtualChannel) enqueue(payload []byte) {
	select {
	case <-c.done:
		return
	default:
	}
	c.inboundMu.Lock()
	size := len(payload) + bufferedFrameOverhead
	fits := c.inboundBytes+size <= virtualChannelBufferBytes
	if fits {
		c.inbound = append(c.inbound, append([]byte(nil), payload...))
		c.inboundBytes += size
		c.signalReady()
	}
	c.inboundMu.Unlock()
	if !fits {
		c.mux.dropChannel(c)
	}
}

// markClosed 不等在写的人:收帧那条 goroutine 也会走到这里,而一次写可能停很久。
func (c *VirtualChannel) markClosed() {
	c.closeOnce.Do(func() { close(c.done) })
}

func newRelayChannelID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
