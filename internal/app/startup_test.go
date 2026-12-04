package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/internal/service/chat_svc"
)

func TestResetStaleSessionsOnStartup(t *testing.T) {
	called := 0
	orig := resetStaleActiveSessions
	resetStaleActiveSessions = func(context.Context) error {
		called++
		return nil
	}
	t.Cleanup(func() { resetStaleActiveSessions = orig })

	a := &App{}
	a.resetStaleSessionsOnStartup(context.Background())

	if called != 1 {
		t.Fatalf("resetStaleActiveSessions called %d times, want 1", called)
	}
}

// 重启后仍 running/waiting 的本机 agrctl 卡随进程一起成了孤儿:收尾排在会话重置之后,
// 但跑在后台、聊天服务就绪之后 —— 大库上它要几十秒,聊天绑定不能等它。重置失败不挡它,
// 两者各管各的行。
func TestRunStartupRecovery_SettlesOrphanedAgrctlCardsInBackgroundAfterReset(t *testing.T) {
	var mu sync.Mutex
	var order []string
	record := func(step string) {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, step)
	}
	origReset, origSettle := resetStaleActiveSessions, settleOrphanedAgrctlCards
	resetStaleActiveSessions = func(context.Context) error {
		record("reset")
		return errors.New("reset failed")
	}
	settleDone := make(chan struct{})
	release := make(chan struct{})
	var gotCutoff time.Time
	settleOrphanedAgrctlCards = func(_ context.Context, cutoff time.Time) (int, error) {
		record("settle")
		gotCutoff = cutoff
		<-release
		close(settleDone)
		return 1, errors.New("settle failed")
	}
	t.Cleanup(func() { resetStaleActiveSessions, settleOrphanedAgrctlCards = origReset, origSettle })

	before := time.Now()
	returned := make(chan struct{})
	go func() {
		(&App{}).runStartupRecovery(context.Background(), func() { record("register") })
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("启动被慢的 agrctl 卡收尾按住了:聊天服务注册要等它跑完")
	}
	close(release)
	select {
	case <-settleDone:
	case <-time.After(2 * time.Second):
		t.Fatal("agrctl 卡收尾没有在后台跑起来")
	}

	mu.Lock()
	defer mu.Unlock()
	if want := []string{"reset", "register", "settle"}; len(order) != 3 || order[0] != want[0] || order[1] != want[1] || order[2] != want[2] {
		t.Fatalf("startup order = %v, want %v", order, want)
	}
	if gotCutoff.Before(before) || gotCutoff.After(time.Now()) {
		t.Fatalf("settle cutoff %v is not the startup instant (started %v)", gotCutoff, before)
	}
}

// stubStartupRecovery 把启动清理的三步换成记录器:重置什么都不做,agrctl 卡收尾跑完时往
// agrctlDone 报一声(用例收尾前要等它,替身才能安全换回),原生卡收尾把它拿到的 cutoff 送进
// settled。
func stubStartupRecovery(t *testing.T) (settled <-chan time.Time, agrctlDone <-chan struct{}) {
	t.Helper()
	native := make(chan time.Time, 4)
	agrctl := make(chan struct{}, 4)
	origReset, origAgrctl, origNative := resetStaleActiveSessions, settleOrphanedAgrctlCards, settleUnfinishedNativeCards
	resetStaleActiveSessions = func(context.Context) error { return nil }
	settleOrphanedAgrctlCards = func(context.Context, time.Time) (int, error) {
		agrctl <- struct{}{}
		return 0, nil
	}
	settleUnfinishedNativeCards = func(_ context.Context, cutoff time.Time) (int, error) {
		native <- cutoff
		return 0, errors.New("one card failed")
	}
	t.Cleanup(func() {
		resetStaleActiveSessions, settleOrphanedAgrctlCards, settleUnfinishedNativeCards = origReset, origAgrctl, origNative
	})
	return native, agrctl
}

func waitAgrctlSettled(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("agrctl 卡收尾没有跑起来")
	}
}

// 规格 2026-12-01「桌面端启动时」:原生卡的启动清理只在主实例上跑。Linux 上 Wails 先起
// OnStartup、后抢单实例锁,第二个实例在页面加载之前就退出了 —— 页面加载完(DomReady)才证明
// 本进程是主实例。清理跑在后台,不挡启动;界限是启动那一刻,不是确认主实例那一刻。
func TestRunStartupRecovery_SettlesUnfinishedNativeCardsOnlyOnceConfirmedPrimary(t *testing.T) {
	settled, agrctlDone := stubStartupRecovery(t)
	a := &App{}
	ctx := context.Background()

	before := time.Now()
	registered := false
	a.runStartupRecovery(ctx, func() { registered = true })
	startedBy := time.Now()
	if !registered {
		t.Fatal("chat service was not registered")
	}
	waitAgrctlSettled(t, agrctlDone)

	select {
	case <-settled:
		t.Fatal("原生卡清理在确认主实例之前就跑了:Linux 上将要退出的第二个实例会改掉主实例正在跑的卡")
	case <-time.After(100 * time.Millisecond):
	}

	time.Sleep(5 * time.Millisecond)
	a.DomReady(ctx)
	select {
	case cutoff := <-settled:
		if cutoff.Before(before) || cutoff.After(startedBy) {
			t.Fatalf("cleanup cutoff %v is not the startup instant (%v .. %v)", cutoff, before, startedBy)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("确认主实例之后原生卡清理没有在后台跑起来")
	}

	// 页面重新加载会再报一次 DomReady:清理每次启动只跑一次。
	a.DomReady(ctx)
	select {
	case <-settled:
		t.Fatal("原生卡清理随第二次 DomReady 又跑了一次")
	case <-time.After(100 * time.Millisecond):
	}
}

// Linux 上 OnStartup 跑在 goroutine 里,DomReady 可能先到:清理仍要等聊天服务就绪之后才跑。
func TestRunStartupRecovery_SettlesUnfinishedNativeCardsWhenPrimaryConfirmedFirst(t *testing.T) {
	settled, agrctlDone := stubStartupRecovery(t)
	a := &App{}
	ctx := context.Background()

	a.DomReady(ctx)
	a.runStartupRecovery(ctx, func() {})
	waitAgrctlSettled(t, agrctlDone)
	select {
	case <-settled:
	case <-time.After(2 * time.Second):
		t.Fatal("DomReady 先于启动清理到达时,原生卡清理再没跑起来")
	}
}

// catchUpChatSvc 只实现补齐那一个方法;其余靠嵌入接口占位(测试里不会被调到)。
type catchUpChatSvc struct {
	chat_svc.ChatSvc
	devices chan int64
}

func (f *catchUpChatSvc) CatchUpRemoteDevice(_ context.Context, deviceID int64) error {
	f.devices <- deviceID
	return nil
}

// 启动补齐只在 Startup 跑一次:开机自启早于 Wi-Fi/VPN 就绪、或 daemon 正在重启时那一次
// 必然拨不通,而设备重新上线时没有任何东西重跑它 —— 该设备上的会话此后再不会被补齐或
// 接管。设备监视本来就在报上线/下线(usage ticker 已经挂在这条信号上),补齐挂上去即可。
func TestOnRemoteDeviceOnline_DrivesCatchUpForThatDevice(t *testing.T) {
	fake := &catchUpChatSvc{devices: make(chan int64, 4)}
	prev := chat_svc.Chat()
	chat_svc.RegisterChat(fake)
	t.Cleanup(func() { chat_svc.RegisterChat(prev) })

	a := &App{}
	a.onRemoteDeviceOnline(7, true)

	select {
	case got := <-fake.devices:
		if got != 7 {
			t.Fatalf("caught up device %d, want 7", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("设备重新上线后没有重跑补齐:那一次拨号失败就是终局")
	}

	// 掉线是另一半信号:那时拨号必失败,补齐没有意义。
	a.onRemoteDeviceOnline(7, false)
	select {
	case got := <-fake.devices:
		t.Fatalf("device %d went offline but catch-up ran anyway", got)
	case <-time.After(100 * time.Millisecond):
	}
}
