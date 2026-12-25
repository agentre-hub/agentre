package portforward

import (
	"context"
	"net/netip"
	"time"
)

// SetClock 换掉票据、会话与解析结果缓存用的时钟。
func SetClock(l *Listeners, now func() time.Time) { l.now, l.lookup.now = now, now }

// SetLookup 换掉解析 *.localhost 的那一问。selfResolving 为假就是 macOS:系统答不了就是打不开。
func SetLookup(l *Listeners, selfResolving bool, addresses func(ctx context.Context, host string) ([]netip.Addr, error)) {
	l.lookup.forget()
	l.lookup.selfResolving, l.lookup.addresses = selfResolving, addresses
}

var ListenLoopback = listenLoopback

// Settled 报告入口上没有还没收尾的请求。应答到了客户端,处理它的那一段未必已经走完。
func Settled(l *Listeners) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, entry := range l.open {
		if entry.app == nil {
			continue
		}
		entry.app.mu.Lock()
		for _, session := range entry.app.sessions {
			if session.active > 0 {
				entry.app.mu.Unlock()
				return false
			}
		}
		entry.app.mu.Unlock()
	}
	return true
}

// PendingTickets 是还记着的票据数。
func PendingTickets(l *Listeners) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := 0
	for _, entry := range l.open {
		if entry.app != nil {
			entry.app.mu.Lock()
			count += len(entry.app.tickets)
			entry.app.mu.Unlock()
		}
	}
	return count
}
