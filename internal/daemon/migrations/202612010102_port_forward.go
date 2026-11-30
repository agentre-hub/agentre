package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010102 是 agentred 首发基线(两份,按领域划分)的第二份:端口转发。
//
// port_forwards 记着 agentred 作为被访问设备时声明过的端口转发映射(规格 2026-09-06
// 「设备端口转发」的「数据」一节,以及 2026-09-21「端口转发子域」的「映射与目标」一节)。
// DDL 逐字取自桌面端(migrations/202612010103_devices.go)——两个宿主共用同一份实体
// (port_forward_entity)与仓储(port_forward_repo)代码,表结构错一格就是同一行代码在两台
// 机器上写出两种结果。两个进程各一个库,所以这里同样是**复制 DDL** 而不是共享一张表(同形由
// port_forward_parity_test.go 钉住)。
//
// 不设「所有者标识」列:表本身整张落在这一台设备的库上,任何一个有权连上这台设备的客户端
// 看到的都是同一份声明——见 port_forward_entity 包注释的详细说明。
//
// 唯一性的判据是「规范化后的目标」(协议、主机、端口)而不是端口:主机不同的两个目标可以共用
// 同一个端口号,所以唯一索引建在 target 上。insecure 默认 0(false),即不忽略证书错误。
func migration202612010102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010102",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE port_forwards (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	port INTEGER NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	target TEXT NOT NULL DEFAULT '',
	insecure BOOLEAN NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX ux_port_forwards_target ON port_forwards(target)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
