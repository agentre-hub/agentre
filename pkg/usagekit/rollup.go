package usagekit

import (
	"cmp"
	"slices"
	"time"
)

// Record 是一笔已记账的用量。
type Record struct {
	// At 是记账时刻(Unix 毫秒),决定它落在哪一天;0 表示没有时刻,不计。
	At            int64  `json:"at"`
	AgentSyncID   string `json:"agentSyncId"`
	BackendType   string `json:"backendType"`
	ProviderKey   string `json:"providerKey"`
	ModelKey      string `json:"modelKey"`
	ProjectSyncID string `json:"projectSyncId"`
	Subagent      bool   `json:"subagent"`
	Tokens        Tokens `json:"tokens"`
}

// Bucket 是某一天、某个维度组合下的用量合计。
type Bucket struct {
	Day           string `json:"day"`
	AgentSyncID   string `json:"agentSyncId"`
	BackendType   string `json:"backendType"`
	ProviderKey   string `json:"providerKey"`
	ModelKey      string `json:"modelKey"`
	ProjectSyncID string `json:"projectSyncId"`
	Subagent      bool   `json:"subagent"`
	Tokens        Tokens `json:"tokens"`
}

// dayLayout 是日界的字面形式,与官方价生效日期同一写法。
const dayLayout = "2006-01-02"

// Rollup 把用量按(天 × 维度)合并。「哪一天」按 loc 切分,nil 视作 UTC。主线与子代理
// 分开;每笔只落进一个桶,因此按任意维度子集求和都等于总量。
//
// 结果按 (Day, Agent, Backend, Provider, Model, Project, 主线在前) 升序,与输入顺序无关。
func Rollup(records []Record, loc *time.Location) []Bucket {
	if loc == nil {
		loc = time.UTC
	}
	// 键是去掉 Tokens 的 Bucket。
	sums := make(map[Bucket]Tokens)
	for _, r := range records {
		if r.At <= 0 {
			continue
		}
		key := Bucket{
			Day:           time.UnixMilli(r.At).In(loc).Format(dayLayout),
			AgentSyncID:   r.AgentSyncID,
			BackendType:   r.BackendType,
			ProviderKey:   r.ProviderKey,
			ModelKey:      r.ModelKey,
			ProjectSyncID: r.ProjectSyncID,
			Subagent:      r.Subagent,
		}
		sums[key] = sums[key].Add(r.Tokens)
	}
	out := make([]Bucket, 0, len(sums))
	for bucket, tokens := range sums {
		bucket.Tokens = tokens
		out = append(out, bucket)
	}
	slices.SortFunc(out, compareBuckets)
	return out
}

func compareBuckets(a, b Bucket) int {
	sub := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	return cmp.Or(
		cmp.Compare(a.Day, b.Day),
		cmp.Compare(a.AgentSyncID, b.AgentSyncID),
		cmp.Compare(a.BackendType, b.BackendType),
		cmp.Compare(a.ProviderKey, b.ProviderKey),
		cmp.Compare(a.ModelKey, b.ModelKey),
		cmp.Compare(a.ProjectSyncID, b.ProjectSyncID),
		cmp.Compare(sub(a.Subagent), sub(b.Subagent)),
	)
}
