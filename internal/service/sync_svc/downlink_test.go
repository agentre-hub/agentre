package sync_svc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	localsync "github.com/agentre-hub/agentre/internal/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本文件守的是账号级实时通道这个**第二个**下行触发源（规格「账号级实时通道 ·
// 失败处理」与「同步传播」）：
//
//	a 收到信号立刻 Pull；
//	b 建连与每一次重连各自主动 Pull 一次，不等服务端补发；
//	d 重复、乱序、不认识的信号都无害——版本号只用于「该拉了」，拉哪些由本端游标定。
//
// 「把通道整个关掉仍然正确」那条（c）在 svc_test.go。
//
// 这些测试全都走 Start：轮询周期保持生产的 30 秒（newHarness 不注入更短的周期），
// 因此测试里观察到的每一次 Pull **只可能**来自通道——毫秒级的用例里那个 ticker
// 一次都不会响。

// channelTransport 给 fakeTransport 接上账号级实时通道：每一次拨号取一份脚本
// （连不连得上、连上了给哪条信号流），每一次 SyncPull 的游标另投一个 channel
// 供断言——直接读 fakeTransport.pulledAt 会与后台 goroutine 抢同一个切片。
type channelTransport struct {
	*fakeTransport
	dial     func(attempt int) (<-chan localsync.AccountChannelFrame, error)
	attempts atomic.Int64
	// dialErrs 记下每一次拨号的结果，供「通道确实一次都没连上」这类断言。
	dialErrs atomic.Int64
	pulls    chan int64
}

func (c *channelTransport) DialAccountChannel(context.Context) (<-chan localsync.AccountChannelFrame, error) {
	signals, err := c.dial(int(c.attempts.Add(1)))
	if err != nil {
		c.dialErrs.Add(1)
	}
	return signals, err
}

func (c *channelTransport) SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	page, err := c.fakeTransport.SyncPull(ctx, cursor, limit)
	// 满了就丢：断言只看「该来的来了」，丢掉多余的那些好过让被测 goroutine
	// 卡在这个 channel 上（那会让 Stop 永远等不到它退出）。
	select {
	case c.pulls <- cursor:
	default:
	}
	return page, err
}

// withAccountChannel 把引擎的出入口换成带通道的那一个。必须在 Start 之前调用。
func (h *harness) withAccountChannel(dial func(attempt int) (<-chan localsync.AccountChannelFrame, error)) *channelTransport {
	tr := &channelTransport{fakeTransport: h.transport, dial: dial, pulls: make(chan int64, 256)}
	h.svc.transport = tr
	return tr
}

// awaitPull 等下一次下行，返回它用的游标。
func awaitPull(t *testing.T, pulls <-chan int64, why string) int64 {
	t.Helper()
	select {
	case cursor := <-pulls:
		return cursor
	case <-time.After(3 * time.Second):
		t.Fatalf("等不到下行：%s", why)
		return 0
	}
}

// expectNoPull 断言这段时间内没有下行——用来证明某一帧**没有**触发拉取。
func expectNoPull(t *testing.T, pulls <-chan int64, why string) {
	t.Helper()
	select {
	case cursor := <-pulls:
		t.Fatalf("不该有下行（游标 %d）：%s", cursor, why)
	case <-time.After(100 * time.Millisecond):
	}
}

// openChannel 给出一条「连上了就不断」的信号流：拨号成功，帧由测试自己塞。
func openChannel(signals chan localsync.AccountChannelFrame) func(int) (<-chan localsync.AccountChannelFrame, error) {
	return func(int) (<-chan localsync.AccountChannelFrame, error) { return signals, nil }
}

// TestStart_GivenAccountChannelSignal_PullsImmediately （a）通道在时收到信号立刻
// Pull，而不是等下一个 30 秒周期。
func TestStart_GivenAccountChannelSignal_PullsImmediately(t *testing.T) {
	h := newHarness(t, true)
	require.Equal(t, PollInterval, h.svc.tickEvery(),
		"轮询周期保持 30 秒——本用例里看到的 Pull 都不可能是它带来的")
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)

	// 建连本身那一次先消化掉（b 在下一个用例里单独守）。
	awaitPull(t, tr.pulls, "建连之后应当主动拉一次")

	signals <- localsync.AccountChannelFrame{
		Type: localsync.AccountChannelSyncVersion, Version: 42,
	}
	assert.Equal(t, int64(0), awaitPull(t, tr.pulls, "信号到达之后应当立刻拉一次"),
		"拉哪些由本端游标决定，与信号里的版本号无关")
}

// TestStart_GivenAccountChannelReconnect_PullsOnEveryConnect （b）首次建连与每一次
// 重连都主动 Pull 一次：通道不保存未送达的信号，断线期间的变更由这一次补齐。
func TestStart_GivenAccountChannelReconnect_PullsOnEveryConnect(t *testing.T) {
	h := newHarness(t, true)
	// 第一次拨号给一条**当场就断**的流，第二次给一条常连的；两次都一帧不发。
	first := make(chan localsync.AccountChannelFrame)
	close(first)
	second := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(func(attempt int) (<-chan localsync.AccountChannelFrame, error) {
		if attempt == 1 {
			return first, nil
		}
		return second, nil
	})
	h.svc.channelRetryWait = immediateRetry

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)

	awaitPull(t, tr.pulls, "首次建连之后应当主动拉一次")
	awaitPull(t, tr.pulls, "重连之后应当再主动拉一次，而不是等服务端补发")
	assert.GreaterOrEqual(t, tr.attempts.Load(), int64(2), "断开之后应当重连")
}

// TestStart_GivenDuplicateAndOutOfOrderSignals_PullsFromTheLocalCursor （d）重复与
// 乱序的信号都无害：版本号只用于「该拉了」的判断，拉哪些由本端自己的游标决定，
// 落地因此不会被跳过、也不会重复。
func TestStart_GivenDuplicateAndOutOfOrderSignals_PullsFromTheLocalCursor(t *testing.T) {
	h := newHarness(t, true)
	h.transport.pages = []*syncwire.PullPage{{
		Items: []syncwire.PullItem{{
			Kind: "project", SyncID: "p-1", Version: 11, Payload: []byte(`{"name":"A","default_device_fingerprint":""}`),
		}},
		NextCursor: 11,
	}}
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)

	// 建连那一轮把唯一一页拉下来，游标推到 11。
	for awaitPull(t, tr.pulls, "建连之后应当主动拉一次") != 11 { //nolint:revive // 见下
		// 一轮下行可能翻多页，等到游标真的推进为止。
	}

	// 乱序（比已见过的版本还旧）、重复：每一条都照常触发一次拉取，且都从**本端
	// 游标 11** 继续——拿信号里的版本号当游标会把 11 之后的变更整段跳过。
	for _, version := range []int64{5, 11, 11} {
		signals <- localsync.AccountChannelFrame{
			Type: localsync.AccountChannelSyncVersion, Version: version,
		}
		assert.Equal(t, int64(11), awaitPull(t, tr.pulls, "重复/乱序信号也照常拉一次"))
	}
	expectNoPull(t, tr.pulls, "没有新信号就不该再拉——30 秒的 ticker 在毫秒级用例里不响")

	h.svc.Stop()
	assert.Equal(t, []string{"p-1@A"}, h.adapter.applied, "重复信号没有让同一条重复落地")
	st, err := h.svc.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(11), st.Cursor, "乱序信号没有把游标拖回去")
}

// TestStart_GivenUnknownSignalType_IgnoresIt 通道日后会承载别的通知（server 的
// accountchan_svc.Frame 就是为此带类型标记的）：不认识的种类一律忽略，既不拉取
// 也不断连。
func TestStart_GivenUnknownSignalType_IgnoresIt(t *testing.T) {
	h := newHarness(t, true)
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)
	awaitPull(t, tr.pulls, "建连之后应当主动拉一次")

	signals <- localsync.AccountChannelFrame{Type: "some_future_notification", Version: 9}
	expectNoPull(t, tr.pulls, "不认识的信号种类不该触发下行")

	// 连接还在：随后的正经信号照常生效。
	signals <- localsync.AccountChannelFrame{
		Type: localsync.AccountChannelSyncVersion, Version: 9,
	}
	awaitPull(t, tr.pulls, "忽略未知种类之后，通道仍然可用")
}

// immediateRetry 是重连等待的测试时钟：立刻返回，ctx 结束时收工。
func immediateRetry(ctx context.Context) bool { return ctx.Err() == nil }

// ── 登录身份变了，实时通道必须跟着换 ────────────────────────────────────────
//
// 通道在建连那一刻就把服务端地址与设备凭据钉死了（server_svc.DialAccountChannel
// 拨的是当时的 baseURL、带的是当时的 access token）。登录状态变了却不断开，这条
// 常连就一直挂在**上一套 server** 上：新 server 的通道永远拨不起来，实时下行静默
// 退化成 30 秒轮询，而界面上一切正常。
//
// 它与中继登记（app/peer.go 在 logged_in/logged_out 上停掉重建）是同一个道理，
// 只是这条一直漏着。
//
// 注意本用例**不**注入 immediateRetry：重连等待保持生产的 30 秒，因此这里看到的
// 第二次拨号只可能来自 Drop 本身，而不是等到了下一个重连窗口。
func TestDropAccountChannel_GivenIdentityChanged_RedialsWithoutWaiting(t *testing.T) {
	h := newHarness(t, true)
	first := make(chan localsync.AccountChannelFrame)
	second := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(func(attempt int) (<-chan localsync.AccountChannelFrame, error) {
		if attempt == 1 {
			return first, nil
		}
		return second, nil
	})

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)
	awaitPull(t, tr.pulls, "首次建连之后应当主动拉一次")

	h.svc.DropAccountChannel()

	awaitPull(t, tr.pulls, "换了身份之后应当立刻重连并补拉一次，而不是等 30 秒的重连窗口")
	assert.GreaterOrEqual(t, tr.attempts.Load(), int64(2),
		"旧连接必须被真的断开，否则新 server 的通道永远拨不起来")
}

// 没有连接时 Drop 也必须是安全的：登出事件可能落在通道正在重试的空窗里。
func TestDropAccountChannel_GivenNoLiveChannel_IsSafe(t *testing.T) {
	h := newHarness(t, true)
	h.svc.DropAccountChannel()
	h.svc.DropAccountChannel()
}

// TestStart_GivenAccountChannelConnects_NotifiesConnectListeners 连上账号中继(首次与
// 每一次重连)要告诉旁听者:设备情况据此整份上报一次(规格「上报时机」)。拨号失败
// 不算连上。
func TestStart_GivenAccountChannelConnects_NotifiesConnectListeners(t *testing.T) {
	h := newHarness(t, true)
	first := make(chan localsync.AccountChannelFrame)
	close(first)
	second := make(chan localsync.AccountChannelFrame)
	h.withAccountChannel(func(attempt int) (<-chan localsync.AccountChannelFrame, error) {
		switch attempt {
		case 1:
			return nil, errors.New("relay unreachable")
		case 2:
			return first, nil
		}
		return second, nil
	})
	h.svc.channelRetryWait = immediateRetry
	connects := make(chan struct{}, 8)
	h.svc.OnAccountChannelConnected(func(context.Context) { connects <- struct{}{} })

	h.svc.Start(context.Background())
	t.Cleanup(h.svc.Stop)

	for i, why := range []string{"首次连上", "重连之后"} {
		select {
		case <-connects:
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 次连上没有通知旁听者(%s)", i+1, why)
		}
	}
	select {
	case <-connects:
		t.Fatal("拨号失败那一次不该算连上")
	case <-time.After(100 * time.Millisecond):
	}
}

// blockingTransport 第一次 SyncPull 停在 gate 上，模拟一次很慢的下行。
type blockingTransport struct {
	*fakeTransport
	once    sync.Once
	gate    chan struct{}
	entered chan struct{}
}

func (b *blockingTransport) SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	b.once.Do(func() {
		close(b.entered)
		<-b.gate
	})
	return b.fakeTransport.SyncPull(ctx, cursor, limit)
}

// 设备上线通知只要求重读设备清单：它既不能触发一次下行，也要告诉界面。
func TestConsumeAccountSignals_GivenDevicePresence_ThenNotifiesWithoutPulling(t *testing.T) {
	h := newHarness(t, true)
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	notified := make(chan struct{}, 1)
	h.svc.OnDevicePresence(func() { notified <- struct{}{} })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()
	t.Cleanup(func() { cancel(); close(signals); <-done })

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence},
		"设备上线通知没有让界面重读设备清单")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("设备上线通知没有让界面重读设备清单")
	}
	expectNoPull(t, tr.pulls, "设备上线通知只让界面重读清单，不该触发同步下行")

	// 通道仍然可用：随后那条 sync_version 照常拉一次。
	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 9},
		"上线通知之后通道仍然可用")
	awaitPull(t, tr.pulls, "上线通知之后通道仍然可用")
}

// sendFrame 送一帧，消费循环卡住时让用例失败而不是挂住整包。
func sendFrame(t *testing.T, signals chan localsync.AccountChannelFrame, frame localsync.AccountChannelFrame, why string) {
	t.Helper()
	select {
	case signals <- frame:
	case <-time.After(3 * time.Second):
		t.Fatal(why)
	}
}

// 一次慢的下行不能挡住紧随其后的设备上线通知：刷新设备页与同步是两件事。
func TestConsumeAccountSignals_GivenASlowSync_ThenDevicePresenceStillNotifies(t *testing.T) {
	h := newHarness(t, true)
	h.svc.background = func(f func()) { go f() }
	h.svc.transport = &blockingTransport{
		fakeTransport: h.transport,
		gate:          make(chan struct{}),
		entered:       make(chan struct{}),
	}
	bt := h.svc.transport.(*blockingTransport)
	releaseSync := sync.OnceFunc(func() { close(bt.gate) })
	t.Cleanup(releaseSync)
	notified := make(chan struct{}, 1)
	h.svc.OnDevicePresence(func() { notified <- struct{}{} })

	signals := make(chan localsync.AccountChannelFrame)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.consume(ctx, signals)
	}()

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 1},
		"sync_version 没有开始下行")
	select {
	case <-bt.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("sync_version 没有开始下行")
	}

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence},
		"慢的下行把设备上线通知挡在了后面")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("慢的下行把设备上线通知挡在了后面")
	}

	t.Cleanup(func() { releaseSync(); cancel(); close(signals); <-done })
}

// 刚连上时的那次同步很慢也一样：上线通知不能等它。
func TestStart_GivenASlowSyncOnConnect_ThenDevicePresenceStillNotifies(t *testing.T) {
	h := newHarness(t, true)
	h.svc.background = func(f func()) { go f() }
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	bt := &blockingChannelTransport{channelTransport: tr, entered: make(chan struct{}), gate: make(chan struct{})}
	h.svc.transport = bt
	release := sync.OnceFunc(func() { close(bt.gate) })
	notified := make(chan struct{}, 1)
	h.svc.OnDevicePresence(func() { notified <- struct{}{} })

	h.svc.Start(context.Background())
	t.Cleanup(func() { release(); h.svc.Stop() })
	select {
	case <-bt.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("连上之后没有开始同步")
	}

	sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelDevicePresence},
		"连上时的同步把设备上线通知挡在了后面")
	select {
	case <-notified:
	case <-time.After(3 * time.Second):
		t.Fatal("连上时的同步把设备上线通知挡在了后面")
	}
}

// 同步慢的时候来了一串 sync_version：在跑的那次之后只再跑一次，它看得到之前的全部变化。
func TestConsumeAccountSignals_GivenABurstDuringASlowSync_ThenOnlyOneMoreSyncRuns(t *testing.T) {
	h := newHarness(t, true)
	h.svc.background = func(f func()) { go f() }
	signals := make(chan localsync.AccountChannelFrame)
	tr := h.withAccountChannel(openChannel(signals))
	bt := &blockingChannelTransport{channelTransport: tr, entered: make(chan struct{}), gate: make(chan struct{})}
	h.svc.transport = bt
	requestSync, finishSyncs := h.svc.startSignalSyncs()
	consumed := make(chan struct{})
	go func() {
		defer close(consumed)
		h.svc.consumeAccountSignals(context.Background(), signals, requestSync)
	}()

	send := func() {
		sendFrame(t, signals, localsync.AccountChannelFrame{Type: localsync.AccountChannelSyncVersion, Version: 1}, "循环卡住了")
	}
	send()
	<-bt.entered
	for range 20 {
		send()
	}
	// 通道无缓冲：发送返回只说明最后一条已被收到。等循环退出、每条都处理完再放行，否则最后
	// 一条可能落在第二次同步开始之后，那时本来就该再跑一次。
	close(signals)
	<-consumed
	close(bt.gate)
	finishSyncs() // 在跑和在等的都已结束

	assert.Len(t, tr.pulls, 2)
}

// blockingChannelTransport 第一次 SyncPull 停在 gate 上，模拟一次很慢的下行。
type blockingChannelTransport struct {
	*channelTransport
	once    sync.Once
	entered chan struct{}
	gate    chan struct{}
}

func (b *blockingChannelTransport) SyncPull(ctx context.Context, cursor int64, limit int) (*syncwire.PullPage, error) {
	b.once.Do(func() {
		close(b.entered)
		<-b.gate
	})
	return b.channelTransport.SyncPull(ctx, cursor, limit)
}

// consume 跑一条信号流，直到它断开或收工。
func (h *harness) consume(ctx context.Context, signals <-chan localsync.AccountChannelFrame) {
	requestSync, finishSyncs := h.svc.startSignalSyncs()
	defer finishSyncs()
	h.svc.consumeAccountSignals(ctx, signals, requestSync)
}
