// Package bgwork 记一个 agent 进程此刻还在跑的后台工作清单:主对话那一轮之外,仍在跑的
// 子代理与命令(规格 2026-12-22-background-work-status)。各引擎的协议包把自己的消息翻成
// 对清单的改动,宿主只看清单。
package bgwork

import (
	"slices"
	"sync"
	"time"
)

// Kind 区分后台工作是谁在推进。
type Kind string

const (
	// Agent 是 AI 在干活:它会自己推进,最后交出结果。
	Agent Kind = "agent"
	// Command 是一条还开着的命令:可能是测试,也可能是永远不结束的常驻服务。
	Command Kind = "command"
)

// Item 是一件后台工作。ID 在同一个进程内唯一。
type Item struct {
	ID        string
	Kind      Kind
	Title     string
	StartedAt time.Time
}

// Counts 是一份清单按类计数的结果。
type Counts struct {
	// Agents 是还在干活的 AI:大于 0 时会话算在运行。
	Agents int
	// Commands 是还开着的命令,不算运行。
	Commands int
}

// CountOf 数一份清单。
func CountOf(items []Item) Counts {
	var c Counts
	for _, it := range items {
		c.Add(it.Kind)
	}
	return c
}

// Add 计入一件 kind 类的工作。
func (c *Counts) Add(kind Kind) {
	if kind == Agent {
		c.Agents++
	} else {
		c.Commands++
	}
}

// Plus 交回两份计数之和。
func (c Counts) Plus(o Counts) Counts {
	return Counts{Agents: c.Agents + o.Agents, Commands: c.Commands + o.Commands}
}

// Any 报告有没有后台工作。
func (c Counts) Any() bool { return c != Counts{} }

// Book 是一个进程的清单,零值可用。观察者总是收到完整清单:漏掉一次变化,下一次就会补正。
type Book struct {
	// notifyMu 让「改清单 + 通知」成为一步,观察者收到的次序与改动的次序一致。
	notifyMu sync.Mutex
	mu       sync.Mutex
	items    []Item
	closed   bool
	observer func([]Item)
}

// Observe 登记观察者(只留最后登记的那一个),并立刻把当前清单交给它。fn 在改动清单的
// goroutine 里同步调用,不得阻塞,也不得再调本 Book。
func (b *Book) Observe(fn func([]Item)) {
	b.notifyMu.Lock()
	defer b.notifyMu.Unlock()
	b.mu.Lock()
	b.observer = fn
	items := slices.Clone(b.items)
	b.mu.Unlock()
	if fn != nil {
		fn(items)
	}
}

// Replace 用引擎报出的完整清单覆盖当前清单。
func (b *Book) Replace(items []Item) {
	b.update(func([]Item) []Item { return slices.Clone(items) })
}

// Add 加入一件工作;ID 已在清单里时不变。
func (b *Book) Add(item Item) {
	b.update(func(cur []Item) []Item {
		if item.ID == "" || slices.ContainsFunc(cur, func(it Item) bool { return it.ID == item.ID }) {
			return cur
		}
		return append(slices.Clone(cur), item)
	})
}

// Remove 移除一件工作。
func (b *Book) Remove(id string) {
	b.update(func(cur []Item) []Item {
		return slices.DeleteFunc(slices.Clone(cur), func(it Item) bool { return it.ID == id })
	})
}

// Close 在进程退出时清空清单;此后的改动一律无效。
func (b *Book) Close() {
	b.apply(func([]Item) []Item { return nil }, true)
}

// Empty 报告此刻有没有后台工作。
func (b *Book) Empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items) == 0
}

func (b *Book) update(change func([]Item) []Item) { b.apply(change, false) }

// apply 改清单并在有变化时通知;final 表示这是最后一次改动。
func (b *Book) apply(change func([]Item) []Item, final bool) {
	b.notifyMu.Lock()
	defer b.notifyMu.Unlock()
	b.mu.Lock()
	next := change(b.items)
	closed := b.closed
	b.closed = closed || final
	if closed || slices.Equal(next, b.items) {
		b.mu.Unlock()
		return
	}
	b.items = next
	fn, items := b.observer, slices.Clone(next)
	b.mu.Unlock()
	if fn != nil {
		fn(items)
	}
}
