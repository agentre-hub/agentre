package usage

import (
	"context"
	"sync"
)

// Series 标识一条累计计数:哪条会话、会话里的哪一路(例如某个模型)。
type Series struct {
	Session string
	Name    string
}

// Baselines 存每条累计计数上次读到的值。要跨进程重启的落库,活得和进程一样长的用
// MemoryBaselines。
type Baselines interface {
	// Load 交回上次的值;false 表示这条计数还没有记过。
	Load(ctx context.Context, key Series) (Tokens, bool, error)
	Save(ctx context.Context, key Series, total Tokens) error
}

// First 决定一条累计计数**第一次**被读到时怎么算。
type First int

const (
	// FirstIsBaseline 之前可能已经花过、但不知道多少:这次只记下累计值,不产生用量。
	FirstIsBaseline First = iota
	// FirstFromZero 确知这条计数从零开始(新建的会话):这次的累计值就是用量。
	FirstFromZero
)

// Advance 用新读到的累计值 total 推进 key 的基线,交回自上次以来新花掉的部分。
//
//   - 合计比上次小:计数重新开始了,total 本身就是新花掉的;
//   - 合计没变小而某一格变小:那一格按 0;
//   - 基线读不出或存不下:交回错误且不交出差额,这部分留给下一次读数补上。
//
// 同一个 key 的调用由使用方串行。
func Advance(ctx context.Context, store Baselines, key Series, total Tokens, first First) (Tokens, error) {
	prev, known, err := store.Load(ctx, key)
	if err != nil {
		return Tokens{}, err
	}
	if err := store.Save(ctx, key, total); err != nil {
		return Tokens{}, err
	}
	if !known && first == FirstIsBaseline {
		return Tokens{}, nil
	}
	if total.Total() < prev.Total() {
		prev = Tokens{}
	}
	return total.growthOver(prev), nil
}

// Grow 推进消息与上下文条上**显示**的计数,交回比上次读数多出的部分;第一次读到时从 0 算起。
// 它与 Advance 只差一处:变小不当作重新计数,变小的那格按 0,从新的读数接着算。显示的数字不
// 随记账规则改变,记账一律用 Advance。
func Grow(ctx context.Context, store Baselines, key Series, now Tokens) (Tokens, error) {
	prev, _, err := store.Load(ctx, key)
	if err != nil {
		return Tokens{}, err
	}
	if err := store.Save(ctx, key, now); err != nil {
		return Tokens{}, err
	}
	return now.growthOver(prev), nil
}

// growthOver 逐格相减,负的按 0。
func (t Tokens) growthOver(prev Tokens) Tokens {
	d := t.minus(prev)
	return Tokens{
		Input: max(d.Input, 0), Output: max(d.Output, 0), CacheRead: max(d.CacheRead, 0),
		CacheWrite5m: max(d.CacheWrite5m, 0), CacheWrite1h: max(d.CacheWrite1h, 0),
	}
}

// MemoryBaselines 是进程内的 Baselines,可并发使用。
type MemoryBaselines struct {
	mu     sync.Mutex
	totals map[Series]Tokens
}

// NewMemoryBaselines 建一份空的。
func NewMemoryBaselines() *MemoryBaselines {
	return &MemoryBaselines{totals: map[Series]Tokens{}}
}

// Load 实现 Baselines。
func (m *MemoryBaselines) Load(_ context.Context, key Series) (Tokens, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	total, ok := m.totals[key]
	return total, ok, nil
}

// Save 实现 Baselines。
func (m *MemoryBaselines) Save(_ context.Context, key Series, total Tokens) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.totals[key] = total
	return nil
}
