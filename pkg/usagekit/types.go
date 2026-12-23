// Package usagekit 是 token 用量的共用规则:模型名整理与系列匹配、取价算账、上下文长度、
// 按日与维度分桶。全部是纯函数,不碰数据库与界面,桌面端、agentred 与 agentre-server
// 引用同一实现。
package usagekit

// Tokens 是一次或多次模型调用的五格用量。Input 只含未命中缓存的输入。
type Tokens struct {
	Input        int64 `json:"input"`
	Output       int64 `json:"output"`
	CacheRead    int64 `json:"cacheRead"`
	CacheWrite5m int64 `json:"cacheWrite5m"`
	CacheWrite1h int64 `json:"cacheWrite1h"`
}

// Total 返回总量 = 输入 + 输出 + 缓存读取 + 两档缓存写入。
func (t Tokens) Total() int64 {
	return t.Input + t.Output + t.CacheRead + t.CacheWrite5m + t.CacheWrite1h
}

// Add 返回两份用量逐格相加的结果。
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{
		Input:        t.Input + o.Input,
		Output:       t.Output + o.Output,
		CacheRead:    t.CacheRead + o.CacheRead,
		CacheWrite5m: t.CacheWrite5m + o.CacheWrite5m,
		CacheWrite1h: t.CacheWrite1h + o.CacheWrite1h,
	}
}
