package usage_view_svc

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/internal/repository/usage_repo"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// ledgerPageSize 是一次从账本读多少笔,限住第一次读整本账时的内存。
const ledgerPageSize = 20_000

// buckets 是账本按(天 × 维度)合并的结果,常驻内存、只读新增的各笔往上加。账本只增不改,
// 主键次序就是提交次序(SQLite 同时只有一个写事务),所以续读与从头读结果相同;唯一会改旧账的
// 合并项目走 reset。
//
// 桶里的 ProjectSyncID 填的是本机项目主键:本机页面按它归项目,见 usage_entity.Record.ProjectID。
type buckets struct {
	mu     sync.Mutex
	lastID int64
	// sums 的键是去掉 Tokens 的 usagekit.Bucket。
	sums map[usagekit.Bucket]usagekit.Tokens
}

// each 先读进新记下的用量,再逐桶调用 fn(次序不定)。loc 决定按哪个时区分日,同一个 buckets
// 只能用同一个。
func (b *buckets) each(ctx context.Context, loc *time.Location, pageSize int, fn func(usagekit.Bucket)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		rows, err := usage_repo.Stats().ListForStats(ctx, b.lastID, pageSize)
		if err != nil {
			return fmt.Errorf("list usage records after %d: %w", b.lastID, err)
		}
		if len(rows) == 0 {
			break
		}
		records := make([]usagekit.Record, 0, len(rows))
		for _, r := range rows {
			records = append(records, usagekit.Record{
				At: r.Createtime, AgentSyncID: r.AgentSyncID, ProviderKey: r.ProviderKey, ModelKey: r.Model,
				ProjectSyncID: strconv.FormatInt(r.ProjectID, 10), Subagent: r.Subagent,
				Tokens: usagekit.Tokens{
					Input: r.InputTokens, Output: r.OutputTokens, CacheRead: r.CacheReadTokens,
					CacheWrite5m: r.CacheWrite5mTokens, CacheWrite1h: r.CacheWrite1hTokens,
				},
			})
		}
		if b.sums == nil {
			b.sums = make(map[usagekit.Bucket]usagekit.Tokens)
		}
		for _, bucket := range usagekit.Rollup(records, loc) {
			tokens := bucket.Tokens
			bucket.Tokens = usagekit.Tokens{}
			b.sums[bucket] = b.sums[bucket].Add(tokens)
		}
		b.lastID = rows[len(rows)-1].ID
		if len(rows) < pageSize {
			break
		}
	}
	for bucket, tokens := range b.sums {
		bucket.Tokens = tokens
		fn(bucket)
	}
	return nil
}

func (b *buckets) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastID, b.sums = 0, nil
}
