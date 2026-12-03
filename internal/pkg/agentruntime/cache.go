package agentruntime

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

// ctxCloser 是缓存条目能关闭子进程的最小接口。
// cago claudecode.Session / codex.Session / claudecode.Runner / codex.Runner 都满足。
type ctxCloser interface {
	Close(context.Context) error
}

// ctxKiller 是缓存条目可选实现的硬杀口:Close 过了宽限期还没返回时,由 closeWithTimeout
// 升级到它。claudecode / ACP 的会话条目实现了它(底层是整组 SIGKILL)。
type ctxKiller interface {
	Kill(context.Context) error
}

type CLISessionState string

const (
	CLISessionActive  CLISessionState = "active"
	CLISessionWaiting CLISessionState = "waiting"
	CLISessionIdle    CLISessionState = "idle"
)

const DefaultCLISessionIdleCap = 8

var defaultCLISessionPool = NewCLISessionPool(DefaultCLISessionIdleCap)

// DefaultCLISessionPool returns the process-wide CLI session pool shared by
// claudecode and codex runtimes. The desktop app has one instance; each
// agentred daemon process has its own instance.
func DefaultCLISessionPool() *CLISessionPool { return defaultCLISessionPool }

// CLISessionPool keeps persistent CLI subprocess sessions across turns.
// Only idle sessions count toward the cap. Active/waiting sessions are never
// evicted by cap pruning, so busy turns cannot be killed by unrelated sessions.
type CLISessionPool struct {
	mu      sync.Mutex
	idleCap int
	ll      *list.List
	index   map[string]*list.Element
	// closeGrace 是优雅关闭的宽限期,超时后升级到硬杀。它随池而不是包级变量:关闭跑在
	// 后台 goroutine 里,会活过触发它的那次调用,随时改得动的全局值与它之间没有同步。
	closeGrace time.Duration
}

type cliSessionEntry struct {
	key   string
	val   ctxCloser
	state CLISessionState
	// beforeWaiting 是转入 waiting 之前的状态,回答送达后回到它(见 MarkAnswered)。
	beforeWaiting CLISessionState
	// identity 是这条会话被 spawn 时的启动身份串,identitySet 记它到底有没有被记过。
	// 由 PutWithIdentity 写入、GetWithIdentity 比对;条目一被摘掉,身份跟着一起没。
	identity    string
	identitySet bool
	// idleAt 是这条会话转入 idle 的时刻(非 idle 时为零值)。按时间清扫只看它,
	// 所以正在跑一轮 / 正在等审批的会话永远不会被清扫碰到。
	idleAt time.Time
}

func NewCLISessionPool(idleCap int) *CLISessionPool {
	if idleCap <= 0 {
		idleCap = 1
	}
	return &CLISessionPool{
		idleCap:    idleCap,
		ll:         list.New(),
		index:      map[string]*list.Element{},
		closeGrace: defaultCloseGrace,
	}
}

func (p *CLISessionPool) Get(key string) (ctxCloser, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	el, ok := p.index[key]
	if !ok {
		return nil, false
	}
	p.ll.MoveToFront(el)
	return el.Value.(*cliSessionEntry).val, true
}

func (p *CLISessionPool) Put(key string, v ctxCloser) {
	p.put(key, v, "", false)
}

// PutWithIdentity 放入一条会话并记下它的启动身份(见 GetWithIdentity)。
func (p *CLISessionPool) PutWithIdentity(key, identity string, v ctxCloser) {
	p.put(key, v, identity, true)
}

func (p *CLISessionPool) put(key string, v ctxCloser, identity string, identitySet bool) {
	ent := &cliSessionEntry{key: key, val: v, state: CLISessionActive, identity: identity, identitySet: identitySet}
	p.mu.Lock()
	if el, ok := p.index[key]; ok {
		old := el.Value.(*cliSessionEntry).val
		el.Value = ent
		p.ll.MoveToFront(el)
		p.mu.Unlock()
		go p.closeWithTimeout(old)
		return
	}
	el := p.ll.PushFront(ent)
	p.index[key] = el
	p.mu.Unlock()
}

// GetWithIdentity 为新一轮取出这条会话,但只在它的启动身份与 identity 一致时才交出来;
// 不一致(含从未记过身份)则当场驱逐并关掉它,返回 (nil, false),由调用方重新 spawn。
//
// 取出与标成在用是一步:中间没有一格能让闲置清扫或数量上限把它关掉。这一轮要是没能开始,
// 由调用方用 MarkIdle 归还或用 Remove 收掉,否则它一直算在用,再也不会被回收。
//
// 「启动身份」指那些在 spawn 时烤进子进程、运行时改不掉的参数(--model / --effort /
// 供应商 base_url 之类)。哪些字段算身份由各后端自己决定 —— pi 关心 cwd/thinking/
// mcpServers,claudecode 关心 ReasoningEffort ——共享的是「身份变了就重开」这条规则,
// 而不是一个固定字段集,所以池只收一个身份串。身份由池随条目持有:条目被 LRU 上限或
// 闲置清扫淘汰时身份一起消失,不需要任何后端再维护一张会漏回收的旁路表。
//
// 未记过身份的池键按「已变」处理:误判为变化的代价是多起一次进程,误判为未变化的代价
// 是整轮跑在上一个供应商或模型上而无人发觉(spec 2026-08-26 决策 4)。
func (p *CLISessionPool) GetWithIdentity(key, identity string) (ctxCloser, bool) {
	p.mu.Lock()
	el, ok := p.index[key]
	if !ok {
		p.mu.Unlock()
		return nil, false
	}
	ent := el.Value.(*cliSessionEntry)
	if !ent.identitySet || ent.identity != identity {
		p.ll.Remove(el)
		delete(p.index, key)
		p.mu.Unlock()
		go p.closeWithTimeout(ent.val)
		return nil, false
	}
	p.ll.MoveToFront(el)
	ent.setState(CLISessionActive)
	p.mu.Unlock()
	return ent.val, true
}

// Claim 在池里那一条仍是 v 时把它标成在用;已经出池、或这个键下换成了别的会话时什么都
// 不动,返回 false。
func (p *CLISessionPool) Claim(key string, v ctxCloser) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	el, ok := p.index[key]
	if !ok || el.Value.(*cliSessionEntry).val != v {
		return false
	}
	p.ll.MoveToFront(el)
	el.Value.(*cliSessionEntry).setState(CLISessionActive)
	return true
}

// MarkWaiting 标记会话在等用户回答。
func (p *CLISessionPool) MarkWaiting(key string) {
	p.update(key, func(ent *cliSessionEntry) {
		if ent.state != CLISessionWaiting {
			ent.beforeWaiting = ent.state
		}
		ent.setState(CLISessionWaiting)
	})
}

// MarkAnswered 在回答送达后让会话回到等待之前的状态;不在等待中的会话不受影响。
//
// 不能一律标成在用:回答可能迟到(那一轮已经收尾),也可能属于 CLI 自己续的一轮 —— 两种
// 情况都没有人会再把它标回闲置,它的进程就再也不会被回收。
func (p *CLISessionPool) MarkAnswered(key string) {
	p.update(key, func(ent *cliSessionEntry) {
		if ent.state == CLISessionWaiting {
			ent.setState(ent.beforeWaiting)
		}
	})
}

// MarkIdle 把会话还给池。
func (p *CLISessionPool) MarkIdle(key string) {
	p.update(key, func(ent *cliSessionEntry) { ent.setState(CLISessionIdle) })
}

// setState 换状态;转入 idle 时重新起算闲置时长。
func (e *cliSessionEntry) setState(state CLISessionState) {
	e.state = state
	e.idleAt = time.Time{}
	if state == CLISessionIdle {
		e.idleAt = time.Now()
	}
}

// update 在锁内改一条会话的状态,再按上限淘汰多出来的闲置会话。
func (p *CLISessionPool) update(key string, change func(*cliSessionEntry)) {
	p.mu.Lock()
	if el, ok := p.index[key]; ok {
		change(el.Value.(*cliSessionEntry))
		p.ll.MoveToFront(el)
	}
	closing := p.pruneLocked()
	p.mu.Unlock()
	for _, old := range closing {
		go p.closeWithTimeout(old)
	}
}

func (p *CLISessionPool) pruneLocked() []ctxCloser {
	var closing []ctxCloser
	for p.idleLenLocked() > p.idleCap {
		var victim *list.Element
		for el := p.ll.Back(); el != nil; el = el.Prev() {
			ent := el.Value.(*cliSessionEntry)
			if ent.state == CLISessionIdle && !entryBusy(ent) {
				victim = el
				break
			}
		}
		if victim == nil {
			break
		}
		ent := victim.Value.(*cliSessionEntry)
		p.ll.Remove(victim)
		delete(p.index, ent.key)
		closing = append(closing, ent.val)
	}
	return closing
}

// CLISessionInfo 描述池里的一条常驻会话,供排查用。
type CLISessionInfo struct {
	// Key 是会话键(<backend>:<sessionID>,daemon 上是按对端隔离后的那个)。
	Key string
	// State 是它此刻算 active / waiting 还是 idle。
	State CLISessionState
	// IdleSince 是转入 idle 的时刻;非 idle 条目为零值。
	IdleSince time.Time
	// PID 是底层 CLI 子进程号;拿不到(条目不认领这一口 / 进程已退)时为 0。
	// 有它才能把「机器上这堆 claude 进程」和「界面上这些会话」对上。
	PID int
}

// Snapshot 交回池内每条会话的描述,顺序按 LRU 的新到旧。
//
// 排查「机器上怎么多了一堆 CLI 进程」「这个会话是不是卡住了」靠它,不必翻日志。
func (p *CLISessionPool) Snapshot() []CLISessionInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]CLISessionInfo, 0, p.ll.Len())
	for el := p.ll.Front(); el != nil; el = el.Next() {
		ent := el.Value.(*cliSessionEntry)
		info := CLISessionInfo{Key: ent.key, State: ent.state, IdleSince: ent.idleAt}
		if provider, ok := ent.val.(sessionPIDProvider); ok {
			info.PID = provider.PID()
		}
		out = append(out, info)
	}
	return out
}

// describeSessions 把快照压成一行行「会话键/pid/状态(/闲置时长)」,供 Debug 日志用。
// 它是排查「机器上这堆 CLI 进程分别是谁」的唯一入口。
func describeSessions(sessions []CLISessionInfo) []string {
	out := make([]string, 0, len(sessions))
	for _, s := range sessions {
		line := fmt.Sprintf("%s pid=%d %s", s.Key, s.PID, s.State)
		if !s.IdleSince.IsZero() {
			line += fmt.Sprintf(" idleFor=%s", time.Since(s.IdleSince).Truncate(time.Second))
		}
		out = append(out, line)
	}
	return out
}

// sessionPIDProvider 是缓存条目可选实现的进程号口。
type sessionPIDProvider interface {
	PID() int
}

// sessionBusyReporter 是缓存条目可选实现的「此刻在不在跑」口,补池自己的 state 覆盖
// 不到的那一块:CLI 自己发起的带外轮(后台任务完成后的自主续轮 / 后台 subagent 活动
// 轮)不经过 acquireSession,没有任何人替它标成在用 —— 条目整轮停在上一个用户轮
// 结束时标下的 idle,闲置计时接着涨。清扫只看 state 就会在这种轮子中途把 stdin 关掉
// (sess-3244:子进程照常跑完,宿主再也收不到一帧,界面永远停在最后一个 tool_use)。
type sessionBusyReporter interface {
	Busy() bool
}

// entryBusy 报告一条条目是不是自报正忙。不实现这一口的条目一律按不忙处理。
func entryBusy(ent *cliSessionEntry) bool {
	r, ok := ent.val.(sessionBusyReporter)
	return ok && r.Busy()
}

// DefaultIdleSessionTTL 是一条 idle 会话在被清扫之前允许闲置的时长。
//
// 池的条数上限管的是「同时留着几个」,管不了「留多久」:一个开过一次就再没碰过的
// 会话只要 idle 条数不到上限,就能把 CLI 连同它的 MCP server 一直挂到宿主退出。
// 跨轮复用的价值集中在用户连续对话的那几分钟内,这之后留着的只是常驻内存。
const DefaultIdleSessionTTL = 15 * time.Minute

// PruneIdleOlderThan 关掉闲置超过 ttl 的会话,返回清掉的条数。
// 只看 idle 条目:正在跑一轮(active)和正在等审批(waiting)的一个都不动;自报正忙的
// (sessionBusyReporter:带外轮在飞,或挂着后台任务)不但不动,还就地把 idleAt 重新打点
// —— 它们的 state 停在 idle 只是因为没人替它们标成在用,闲置计时也就一直从上一个
// 用户轮结束时刻往上涨。只做「在飞豁免」不够:忙一结束,条目立刻带着那份超龄闲置时长落进
// 下一次 tick 的射程(sess-3321)。打点也不能只给已超龄的条目打:没超龄就跳过的话,
// 早先某次 tick 打下的起点会一直留着,忙完之后剩下的寿命只有零头(sess-4629,6 分半)。
// 每次见它忙都打点,闲置计时就从最后一次见它忙(误差一个清扫间隔)重新起算。
func (p *CLISessionPool) PruneIdleOlderThan(ttl time.Duration) int {
	now := time.Now()
	deadline := now.Add(-ttl)
	var closing []ctxCloser
	p.mu.Lock()
	var next *list.Element
	for el := p.ll.Front(); el != nil; el = next {
		next = el.Next()
		ent := el.Value.(*cliSessionEntry)
		if ent.state != CLISessionIdle {
			continue
		}
		if entryBusy(ent) {
			ent.idleAt = now
			continue
		}
		if ent.idleAt.After(deadline) {
			continue
		}
		p.ll.Remove(el)
		delete(p.index, ent.key)
		closing = append(closing, ent.val)
	}
	p.mu.Unlock()
	for _, old := range closing {
		go p.closeWithTimeout(old)
	}
	return len(closing)
}

// StartIdleSweeper 起一个后台清扫,按 interval 反复调用 PruneIdleOlderThan(ttl),
// ctx 结束即退出。宿主(桌面 App 启动 / agentred Run)各起一个。
func (p *CLISessionPool) StartIdleSweeper(ctx context.Context, ttl, interval time.Duration) {
	if ttl <= 0 || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				released := p.PruneIdleOlderThan(ttl)
				live := p.Snapshot()
				if released > 0 {
					logger.Ctx(ctx).Info("agentruntime.CLISessionPool.sweep: released idle CLI sessions",
						zap.Int("released", released), zap.Int("remaining", len(live)))
				}
				if len(live) > 0 {
					logger.Ctx(ctx).Debug("agentruntime.CLISessionPool.sweep: live CLI sessions",
						zap.Strings("sessions", describeSessions(live)))
				}
			}
		}
	}()
}

// Remove 删除一个 key 并关闭其 session；不存在则 no-op。
func (p *CLISessionPool) Remove(key string) {
	p.mu.Lock()
	el, ok := p.index[key]
	if !ok {
		p.mu.Unlock()
		return
	}
	ent := el.Value.(*cliSessionEntry)
	p.ll.Remove(el)
	delete(p.index, key)
	p.mu.Unlock()
	go p.closeWithTimeout(ent.val)
}

// RemoveIf 只在池里这个键下仍是 v 时摘掉并关闭它;键已空、或已换成别的会话(新进程顶替了
// 退出的旧进程)时什么都不动,返回 false。进程自己退出的那条路径用它,不会误伤顶替者。
func (p *CLISessionPool) RemoveIf(key string, v ctxCloser) bool {
	p.mu.Lock()
	el, ok := p.index[key]
	if !ok || el.Value.(*cliSessionEntry).val != v {
		p.mu.Unlock()
		return false
	}
	p.ll.Remove(el)
	delete(p.index, key)
	p.mu.Unlock()
	go p.closeWithTimeout(v)
	return true
}

// ExitWatches 给每个进程的退出信号只挂一个等待者。池里的进程跨轮复用,每一轮都要在它退出时
// 做同一件事(把它逐出池);每轮各挂一个的话,等待者(连同它们捕获的那一轮的请求)随轮数累积,
// 直到进程退出才放掉。零值可用,可并发使用。
type ExitWatches struct {
	mu    sync.Mutex
	armed map[<-chan struct{}]struct{}
}

// Arm 在 exited 关闭时调一次 fn;同一个 exited 已经挂着等待者时什么都不做。exited 为 nil 时不挂。
func (w *ExitWatches) Arm(exited <-chan struct{}, fn func()) {
	if exited == nil || fn == nil {
		return
	}
	w.mu.Lock()
	if _, ok := w.armed[exited]; ok {
		w.mu.Unlock()
		return
	}
	if w.armed == nil {
		w.armed = map[<-chan struct{}]struct{}{}
	}
	w.armed[exited] = struct{}{}
	w.mu.Unlock()
	go func() {
		<-exited
		w.mu.Lock()
		delete(w.armed, exited)
		w.mu.Unlock()
		fn()
	}()
}

// RemoveAll 摘空池并在后台关闭每个条目,不等收尾。需要「收干净了」的保证时用 CloseAll。
func (p *CLISessionPool) RemoveAll() {
	for _, v := range p.drainAll() {
		go p.closeWithTimeout(v)
	}
}

// CloseAll 同步收掉全部条目:每个条目走与 evict 相同的「优雅关闭 → 超时硬杀」路径,
// 全部收尾后才返回。ctx 是关机路径的上界 —— 到期就如实回错,绝不让一个不认领硬杀口的
// 卡死条目把关机挂住。
//
// 与 RemoveAll 的区别就是这一句保证:RemoveAll 是 fire-and-forget,宿主进程紧接着退出
// 时那些 goroutine 连同子进程一起被留下。
func (p *CLISessionPool) CloseAll(ctx context.Context) error {
	olds := p.drainAll()
	if len(olds) == 0 {
		return nil
	}
	var wg sync.WaitGroup
	for _, v := range olds {
		wg.Add(1)
		go func(c ctxCloser) {
			defer wg.Done()
			p.closeWithTimeout(c)
		}(v)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// 上界到了就撒手不管等于把「关机有上界」变成「关机会漏进程」:还没收尾的条目
		// 在这里当场硬杀,收尾留给后台跑着的 closeWithTimeout。
		for _, v := range olds {
			if killer, ok := v.(ctxKiller); ok {
				_ = killer.Kill(context.Background())
			}
		}
		return ctx.Err()
	}
}

// drainAll 原子地摘空池并交回原来的条目。
func (p *CLISessionPool) drainAll() []ctxCloser {
	p.mu.Lock()
	defer p.mu.Unlock()
	olds := make([]ctxCloser, 0, p.ll.Len())
	for el := p.ll.Front(); el != nil; el = el.Next() {
		olds = append(olds, el.Value.(*cliSessionEntry).val)
	}
	p.ll.Init()
	p.index = map[string]*list.Element{}
	return olds
}

func (p *CLISessionPool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ll.Len()
}

func (p *CLISessionPool) IdleLen() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.idleLenLocked()
}

func (p *CLISessionPool) idleLenLocked() int {
	n := 0
	for el := p.ll.Front(); el != nil; el = el.Next() {
		if el.Value.(*cliSessionEntry).state == CLISessionIdle {
			n++
		}
	}
	return n
}

// defaultCloseGrace 是池默认的宽限期(见 CLISessionPool.closeGrace):Close 过了它还没
// 返回就升级到硬杀。
//
// 它只是兜底,必须长过条目自己的关闭时限:Claude / ACP 的 Close 是「关 stdin → 3 秒 →
// SIGTERM → 最多 5 秒 → 强杀」,池若更早下手,agent 就没机会收拾自己启动的命令。
const defaultCloseGrace = 10 * time.Second

// closeWithTimeout 关掉一个被 evict 的 session,Close 过了宽限期还没返回时升级到硬杀。
//
// 条目的 Close 自己会在时限后强杀(见 defaultCloseGrace),这里的硬杀只兜它之外卡住的
// 情形 —— 不设兜底的话,goroutine 连同它的整棵子进程树会被永久留下。宽限期一到就调
// Kill(整组 SIGKILL):进程死亡后 Close 那一路自然收尾。
//
// 不实现 ctxKiller 的实现体(测试替身、纯内存 Runner)只等 Close 自己返回,不做别的。
func (p *CLISessionPool) closeWithTimeout(c ctxCloser) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = c.Close(context.Background())
	}()
	killer, canKill := c.(ctxKiller)
	if !canKill {
		<-done
		return
	}
	timer := time.NewTimer(p.closeGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = killer.Kill(context.Background())
		<-done
	}
}
