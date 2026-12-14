package review_svc

import (
	"context"
	"sync"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
)

// TxRunner 把一次审阅动作的全部表写入收进一个事务。服务单测注入直通实现而不连库。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type dbTxRunner struct{}

func (dbTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}

// reviewLockEntry 是按审阅 ID 串行化并发写操作的引用计数互斥锁。
type reviewLockEntry struct {
	mu   sync.Mutex
	refs int
}

// reviewLockManager 确保同一篇审阅上的两个并发写动作严格串行，防止丢失更新；
// 最后一个持有者释放后自动从映射移除，避免长期运行内存增长。
type reviewLockManager struct {
	mu    sync.Mutex
	locks map[int64]*reviewLockEntry
}

func newReviewLockManager() *reviewLockManager {
	return &reviewLockManager{locks: make(map[int64]*reviewLockEntry)}
}

func (m *reviewLockManager) lock(reviewID int64) func() {
	m.mu.Lock()
	entry, ok := m.locks[reviewID]
	if !ok {
		entry = &reviewLockEntry{}
		m.locks[reviewID] = entry
	}
	entry.refs++
	m.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		m.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(m.locks, reviewID)
		}
		m.mu.Unlock()
	}
}
