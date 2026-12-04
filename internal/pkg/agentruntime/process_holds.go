package agentruntime

import "sync"

// ProcessHolds 记宿主对每个本机 agent 进程还有几份消费没处理完(一轮用户轮的收尾、自主续轮 /
// 后台活动的转发或 watcher),桌面端与 agentred 共用。键由宿主定(会话 + 进程)。零值可用,
// 可并发使用。
//
// 用法:每份消费在开始处理之前 Hold(或 HoldExisting),处理完调交回的 release。第一份登记会
// 交回 awaitIdle:宿主为它起一个协程,等进程退出、它的流交完(ProcessExitSource.Done)后调
// awaitIdle,等登记过的消费全部处理完,再按归属收尾这个进程的任务。awaitIdle 返回时条目已摘出
// 表:此后才开始处理的消费(一轮在这次收尾之后才处理)建新条目、各自再收尾一次。
type ProcessHolds[K comparable] struct {
	mu      sync.Mutex
	entries map[K]*processHold
}

type processHold struct {
	holds int
	// idle 在 holds 归零时关闭;再有消费登记时换一个新的。
	idle chan struct{}
}

// Hold 给 key 登记一份消费,交回撤销它的函数(重复调用只算一次)。key 还没有条目时新建,并交回
// awaitIdle(见类型注释);已有条目时 awaitIdle 为 nil —— 已经有人在等这个进程退出。
func (h *ProcessHolds[K]) Hold(key K) (release func(), awaitIdle func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.entries == nil {
		h.entries = map[K]*processHold{}
	}
	e, ok := h.entries[key]
	if !ok {
		e = &processHold{}
		h.entries[key] = e
	}
	e.holdLocked()
	if ok {
		return h.releaser(e), nil
	}
	return h.releaser(e), func() { h.awaitIdle(key, e) }
}

// HoldExisting 只在 key 已有条目时登记一份消费(watcher / 转发由已登记的那一轮带起来),否则
// 什么都不做。交回撤销它的函数,重复调用只算一次。
func (h *ProcessHolds[K]) HoldExisting(key K) func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.entries[key]
	if !ok {
		return func() {}
	}
	e.holdLocked()
	return h.releaser(e)
}

func (e *processHold) holdLocked() {
	if e.holds == 0 {
		e.idle = make(chan struct{})
	}
	e.holds++
}

func (h *ProcessHolds[K]) releaser(e *processHold) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			e.holds--
			if e.holds == 0 {
				close(e.idle)
			}
		})
	}
}

// awaitIdle 等 e 上的消费全部处理完,随即把条目摘出表。
func (h *ProcessHolds[K]) awaitIdle(key K, e *processHold) {
	for {
		h.mu.Lock()
		if e.holds == 0 {
			if h.entries[key] == e {
				delete(h.entries, key)
			}
			h.mu.Unlock()
			return
		}
		idle := e.idle
		h.mu.Unlock()
		<-idle
	}
}
