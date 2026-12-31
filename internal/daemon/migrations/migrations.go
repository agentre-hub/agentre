// Package migrations 汇总并执行 agentred 自己的 SQLite 数据库迁移。
//
// 与桌面端 migrations/ 各自独立、互不引用——agentred 是独立进程,有自己的库文件
// (见 daemon.New),不共享桌面端的 chat_sessions 等表。
//
// 规范同桌面端:
//   - 文件名前缀 = 时间戳排序键(YYYYMMDDNNNN),调用顺序按时间升序。
//   - 每个迁移返回一个 *gormigrate.Migration,DDL 优先使用原生 SQL。
//   - 每份迁移建一个领域的表;公开发布之前,新表、新列直接写进所属领域的那一份。
//   - 公开发布之后只追加:新增迁移取当天日期编号,追加到 migrationList 末尾,已有的不再修改。
package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// RunMigrations 执行全部迁移。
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

// migrationList 按编号升序列出全部迁移。
func migrationList() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		migration202612010101(),
		migration202612010102(),
		migration202612220101(),
	}
}
