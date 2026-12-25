package sync_svc

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
)

// TxRunner 把 server 给出的一行与调用方随它做的改动收进一个原子单元；单测顶一个直接调用
// 回调的假实现（同 project_svc）。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// dbTxRunner 是 TxRunner 的真实现：repo 层一律 db.Ctx(ctx)，同一批方法在事务内外是同一份代码。
type dbTxRunner struct{}

func (dbTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}
