// Package migrations 汇总并执行 agentred 自己的 SQLite 数据库迁移。
//
// 与桌面端 migrations/ 各自独立、互不引用——agentred 是独立进程,有自己的库文件
// (见 daemon.New),不共享桌面端的 chat_sessions 等表。
//
// 规范同桌面端:
//   - 文件名前缀 = 时间戳排序键(YYYYMMDDNNNN),调用顺序按时间升序。
//   - 每个迁移返回一个 *gormigrate.Migration,包含 Migrate 与可选的 Rollback。
//   - 一次迁移只做一件事;DDL 优先使用原生 SQL,避免依赖 GORM AutoMigrate 的隐式行为。
//   - 迁移只追加:新增迁移追加到 migrationList 末尾,已发布过的迁移不再修改。
//     2026-11-30 的首个版本基线是这条规则唯一的一次例外(首发前把旧链合并成两份,
//     见 docs/architecture.md「Database and migrations」)。
package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// RunMigrations 执行全部迁移。新增迁移时把构造函数追加到 migrationList 末尾。
//
// 整轮迁移(含 migrations 表里的每条记录)跑在同一个事务里,中途失败时表结构、数据与记录
// 一起回滚。否则会留下已经建好、却没有迁移记录的表,下次启动再建就报「已经存在」,
// agentred 从此起不来。
func RunMigrations(db *gorm.DB) error {
	options := *gormigrate.DefaultOptions
	options.UseTransaction = true
	m := gormigrate.New(db, &options, migrationList())
	return m.Migrate()
}

// migrationList 按时间升序列出全部迁移构造函数。新增迁移取当天日期编号,追加在末尾。
//
// 首个版本基线(两份,按领域划分):会话与转录、端口转发。它们用全新编号,旧库的迁移记录里
// 一个都找不到,于是旧库启动时会在第一条建表语句失败。
func migrationList() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		migration202612010101(),
		migration202612010102(),
		migration202612220101(),
	}
}
