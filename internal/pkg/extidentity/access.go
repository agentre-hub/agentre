package extidentity

import (
	"context"
	"slices"
	"sync"
	"time"
)

const (
	// AccessRequestTimeout 是应用首次请求使用 agent 时等待用户确认的最长时间。
	AccessRequestTimeout = 10 * time.Minute
	// AccessDenyCooldown 是用户拒绝应用请求后不再弹窗的冷却时长。
	AccessDenyCooldown = 24 * time.Hour
)

// AccessDecision 是用户对应用使用 agent 请求的回答结果。
type AccessDecision struct {
	Allow        bool
	AgentSyncIDs []string
	// DeniedUntil 在拒绝时记录冷却截止时间（unix 毫秒），由宿主持久化并在下次请求时传入。
	DeniedUntil int64
}

type pendingAccess struct {
	done     chan struct{}
	deadline time.Time
	waiters  int
	decision AccessDecision
}

// AccessRequests 协调应用首次请求使用 agent 时的阻塞等待：
// 同一应用的并发请求合并为一次弹窗提示，超时返回 ErrNotGranted，拒绝后在冷却期内直接拒绝不弹窗。
type AccessRequests struct {
	mu      sync.Mutex
	now     func() time.Time
	timeout time.Duration
	pending map[string]*pendingAccess
}

// NewAccessRequests 创建应用授权请求协调器；now 为 nil 时使用 time.Now，timeout <= 0 时使用 AccessRequestTimeout。
func NewAccessRequests(now func() time.Time, timeout time.Duration) *AccessRequests {
	if now == nil {
		now = time.Now
	}
	if timeout <= 0 {
		timeout = AccessRequestTimeout
	}
	return &AccessRequests{
		now:     now,
		timeout: timeout,
		pending: make(map[string]*pendingAccess),
	}
}

// Request 在应用未获授权时发起或复用一次用户确认弹窗，并阻塞等待结果、超时或上下文取消。
// deniedUntil 为宿主持久化的拒绝冷却截止时间（unix 毫秒）；仍在冷却期内时直接返回 ErrNotGranted 且不调用 onPrompt。
func (a *AccessRequests) Request(ctx context.Context, appID string, deniedUntil int64, onPrompt func()) (AccessDecision, error) {
	if appID == "" {
		return AccessDecision{}, ErrNotAllowed
	}
	if err := ctx.Err(); err != nil {
		return AccessDecision{}, err
	}
	now := a.now()
	if deniedUntil > 0 && now.UnixMilli() < deniedUntil {
		return AccessDecision{}, ErrNotGranted
	}

	a.mu.Lock()
	p, exists := a.pending[appID]
	shouldPrompt := false
	if !exists {
		p = &pendingAccess{
			done:     make(chan struct{}),
			deadline: now.Add(a.timeout),
			waiters:  1,
		}
		a.pending[appID] = p
		shouldPrompt = true
	} else {
		p.waiters++
	}
	remaining := p.deadline.Sub(now)
	a.mu.Unlock()

	if shouldPrompt && onPrompt != nil {
		onPrompt()
	}

	if remaining <= 0 {
		a.leaveWaiter(appID, p)
		return AccessDecision{}, ErrNotGranted
	}

	timer := time.NewTimer(remaining)
	defer timer.Stop()

	select {
	case <-p.done:
		dec := p.decision
		dec.AgentSyncIDs = slices.Clone(dec.AgentSyncIDs)
		if dec.Allow {
			return dec, nil
		}
		return dec, ErrNotGranted
	case <-timer.C:
		a.leaveWaiter(appID, p)
		return AccessDecision{}, ErrNotGranted
	case <-ctx.Done():
		a.leaveWaiter(appID, p)
		return AccessDecision{}, ctx.Err()
	}
}

// Answer 写入用户对指定应用授权弹窗的回答，并唤醒全部共享该弹窗的等待者。
// 若当前没有待回答的请求，返回 false。
func (a *AccessRequests) Answer(appID string, allow bool, agentSyncIDs []string) (AccessDecision, bool) {
	a.mu.Lock()
	p, ok := a.pending[appID]
	if !ok {
		a.mu.Unlock()
		return AccessDecision{}, false
	}
	delete(a.pending, appID)

	dec := AccessDecision{
		Allow:        allow,
		AgentSyncIDs: slices.Clone(agentSyncIDs),
	}
	if !allow {
		dec.DeniedUntil = a.now().Add(AccessDenyCooldown).UnixMilli()
	}
	p.decision = dec
	close(p.done)
	a.mu.Unlock()

	return dec, true
}

// Pending 返回指定应用当前是否存在等待用户回答的授权请求。
func (a *AccessRequests) Pending(appID string) bool {
	a.mu.Lock()
	_, ok := a.pending[appID]
	a.mu.Unlock()
	return ok
}

func (a *AccessRequests) leaveWaiter(appID string, p *pendingAccess) {
	a.mu.Lock()
	p.waiters--
	if p.waiters <= 0 && a.pending[appID] == p {
		delete(a.pending, appID)
	}
	a.mu.Unlock()
}
