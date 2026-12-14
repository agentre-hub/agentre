package supervise

import (
	"sync"
	"testing"
	"time"
)

// fakeClock 让退避不必真的等:每次 After 都把「释放」通道交给测试,由测试决定什么时候
// 到期,同时也能随意拨动崩溃窗口看到的当前时间。
type fakeClock struct {
	mu      sync.Mutex
	now     time.Time
	timers  chan chan struct{}
	pending chan struct{}
	done    chan struct{}
}

func newFakeClock(t *testing.T) *fakeClock {
	c := &fakeClock{
		now:    time.Unix(1_700_000_000, 0),
		timers: make(chan chan struct{}, 8),
		done:   make(chan struct{}),
	}
	t.Cleanup(func() { close(c.done) })
	return c
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(time.Duration) <-chan time.Time {
	release := make(chan struct{})
	ch := make(chan time.Time, 1)
	c.timers <- release
	go func() {
		select {
		case <-release:
			ch <- c.Now()
		case <-c.done:
		}
	}()
	return ch
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// waitTimer 等守护进程来等退避,并把它挂住。
func (c *fakeClock) waitTimer(t *testing.T) {
	t.Helper()
	select {
	case c.pending = <-c.timers:
	case <-time.After(10 * time.Second):
		t.Fatal("等了 10 秒也没等到退避定时器")
	}
}

// release 让被挂住的退避到期。
func (c *fakeClock) release(t *testing.T) {
	t.Helper()
	if c.pending == nil {
		t.Fatal("没有挂住的退避定时器可以释放")
	}
	close(c.pending)
	c.pending = nil
}
