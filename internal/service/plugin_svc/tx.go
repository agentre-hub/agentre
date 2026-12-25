package plugin_svc

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
)

// TxRunner 把停用旧占用者与启用/保存新插件收进一个原子事务；单测注入假实现不连真实数据库。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// dbTxRunner 是 TxRunner 的真实现：开启 GORM 事务并经 db.WithContextDB 透传给 repo 层，
// 同一批 repo 方法在事务内外共用一份实现。
type dbTxRunner struct{}

func (dbTxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(db.WithContextDB(ctx, tx))
	})
}
