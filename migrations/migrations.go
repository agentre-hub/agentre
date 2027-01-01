// Package migrations 汇总并执行 Agentre 桌面端 SQLite 数据库的全部迁移。
//
// 规范：
//   - 文件名前缀 = 时间戳排序键（YYYYMMDDNNNN），调用顺序按时间升序。
//   - 每个迁移返回一个 *gormigrate.Migration，包含 Migrate。
//   - 每份迁移建一个领域的表；公开发布之前，新表、新列直接写进所属领域的那一份。
//   - DDL 优先使用原生 SQL，避免依赖 GORM AutoMigrate 的隐式行为。
//   - 公开发布之后只追加：新增迁移取当天日期编号，追加到 migrationList 末尾，已有的不再修改。
package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// RunMigrations 执行全部迁移。
//
// 整轮迁移（含每一份迁移在 migrations 表里的记录）跑在同一个事务里：gormigrate 的
// DefaultOptions 默认 UseTransaction=false，一旦中途失败就会留下半套表 / 列和缺半截的
// 迁移记录，下次启动再跑同一句 DDL 直接撞「已经存在」，永远起不来。SQLite 的 DDL 可以
// 进事务，所以这里显式打开；失败时表结构、数据与迁移记录一起回滚。
func RunMigrations(db *gorm.DB) error {
	options := *gormigrate.DefaultOptions
	options.UseTransaction = true
	m := gormigrate.New(db, &options, migrationList())
	return m.Migrate()
}

// HasPending 报告是否还有没跑过的迁移，供启动页决定是否显示「正在升级本地数据」。
// 读不出迁移记录时按「有」处理：随后的 RunMigrations 会给出真正的错误。
func HasPending(db *gorm.DB) bool {
	options := *gormigrate.DefaultOptions
	if !db.Migrator().HasTable(options.TableName) {
		return true
	}
	var applied []string
	if err := db.Table(options.TableName).Pluck(options.IDColumnName, &applied).Error; err != nil {
		return true
	}
	done := make(map[string]struct{}, len(applied))
	for _, id := range applied {
		done[id] = struct{}{}
	}
	for _, m := range migrationList() {
		if _, ok := done[m.ID]; !ok {
			return true
		}
	}
	return false
}

// migrationList 按编号升序列出全部迁移。
func migrationList() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		migration202612010101(),
		migration202612010102(),
		migration202612010103(),
		migration202612010104(),
		migration202612010105(),
		migration202612010106(),
		migration202612010107(),
		migration202612150101(),
		migration202612160101(),
		migration202612170101(),
		migration202612220101(),
	}
}
