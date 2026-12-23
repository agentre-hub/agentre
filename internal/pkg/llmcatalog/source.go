package llmcatalog

import (
	"reflect"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

// CatalogSource 持有当前这份模型资料(官方价与上下文长度)。桌面端与 agentred 各有一份,默认是
// 随程序分发的内置资料;从 server 取到新的就 Replace。可以并发读写。
type CatalogSource struct {
	current atomic.Pointer[snapshot]

	mu        sync.Mutex // 护住 listeners,并串行化 Replace
	listeners []*func()
}

// snapshot 是一份不再改动的资料。查一次长度要扫整张表(约 0.1 毫秒),而列模型时一家供应商
// 就有几百个名字,所以记住查过的。
type snapshot struct {
	catalog usagekit.Catalog
	lengths sync.Map // 模型名 → int
}

func (s *snapshot) contextLength(model string) int {
	if n, ok := s.lengths.Load(model); ok {
		return n.(int)
	}
	m, _ := s.catalog.Context(model)
	s.lengths.Store(model, m.Length)
	return m.Length
}

// NewCatalogSource 建一份以内置资料起头的来源。
func NewCatalogSource() *CatalogSource {
	s := &CatalogSource{}
	s.current.Store(&snapshot{catalog: builtin.BuiltinCatalog()})
	return s
}

// Current 交回当前资料。返回值是共享的只读快照,不要改其中的切片。
func (s *CatalogSource) Current() usagekit.Catalog { return s.current.Load().catalog }

// Replace 换上新的一份。内容有变时依登记次序通知;通知到达时 Current 已经是新的。
func (s *CatalogSource) Replace(next usagekit.Catalog) {
	next = clone(next)
	s.mu.Lock()
	if reflect.DeepEqual(s.current.Load().catalog, next) {
		s.mu.Unlock()
		return
	}
	s.current.Store(&snapshot{catalog: next})
	listeners := slices.Clone(s.listeners)
	s.mu.Unlock()
	for _, fn := range listeners {
		(*fn)()
	}
}

// OnChange 登记一个资料变化的回调,交回撤销它的函数。回调在调用 Replace 的 goroutine 上跑。
func (s *CatalogSource) OnChange(fn func()) (stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, &fn)
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.listeners = slices.DeleteFunc(s.listeners, func(l *func()) bool { return l == &fn })
	}
}

func clone(c usagekit.Catalog) usagekit.Catalog {
	c.Models = slices.Clone(c.Models)
	for i := range c.Models {
		c.Models[i].Prices = slices.Clone(c.Models[i].Prices)
	}
	c.Custom = slices.Clone(c.Custom)
	return c
}

var defaultSource = NewCatalogSource()

// Default 是本进程的模型资料。
func Default() *CatalogSource { return defaultSource }

// ContextWindow 是「用户填的 → 模型资料 → 不知道」这两级:configured 是供应商模型上填的上下文
// 窗口,0 = 留空跟随资料。不知道时为 0,不猜。后端实际上报的那一级在它之前,由持有会话的一方判断。
func ContextWindow(configured int, model string) int {
	if configured > 0 {
		return configured
	}
	return defaultSource.current.Load().contextLength(model)
}
