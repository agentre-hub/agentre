package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010103 是首发基线的第三份：设备域 —— 已配对的 agentred、设备偏好、
// 按运行时的 CLI 路径覆盖、端口转发。
//
// 只建结构，不写任何「本机」行：合并前 202611280103 回填的设备顺序 / CLI 路径只是旧数据
// 的补齐，全新安装没有这些数据。设备页在缺行时按「没有位置、没有标签」处理。
//
// port_forwards 与 agentred 一侧（internal/daemon/migrations）逐列同形，由
// internal/daemon/migrations/port_forward_parity_test.go 钉住。
func migration202612010103() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010103",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE paired_agentreds (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	daemon_fingerprint TEXT NOT NULL,
	instance_uuid TEXT NOT NULL,
	tls_mode TEXT NOT NULL DEFAULT 'default',
	tls_cert_pem TEXT NOT NULL DEFAULT '',
	origin TEXT NOT NULL DEFAULT 'manual',
	direct_urls_json TEXT NOT NULL DEFAULT '[]',
	paired_at INTEGER NOT NULL DEFAULT 0,
	last_seen_at INTEGER NOT NULL DEFAULT 0,
	last_error TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_paired_agentreds_url
ON paired_agentreds(url) WHERE status = 1 AND url != ''`,
				`CREATE UNIQUE INDEX uniq_paired_agentreds_fingerprint
ON paired_agentreds(daemon_fingerprint) WHERE status = 1 AND daemon_fingerprint != ''`,

				`CREATE TABLE device_prefs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	labels_json TEXT NOT NULL DEFAULT '[]',
	sort_order INTEGER NOT NULL DEFAULT 0,
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_device_prefs_fingerprint ON device_prefs(device_fingerprint) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_device_prefs_sync_id ON device_prefs(sync_id) WHERE sync_id != ''`,

				`CREATE TABLE device_cli_paths (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	runtime_type TEXT NOT NULL DEFAULT '',
	device_fingerprint TEXT NOT NULL DEFAULT '',
	cli_path TEXT NOT NULL DEFAULT '',
	status INTEGER NOT NULL DEFAULT 1,
	createtime INTEGER NOT NULL DEFAULT 0,
	updatetime INTEGER NOT NULL DEFAULT 0,
	sync_id TEXT NOT NULL DEFAULT '',
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	sync_version BIGINT NOT NULL DEFAULT 0,
	sync_updated_at BIGINT NOT NULL DEFAULT 0,
	sync_origin_fingerprint TEXT NOT NULL DEFAULT '',
	sync_deleted_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX uniq_device_cli_paths_natural ON device_cli_paths(runtime_type, device_fingerprint) WHERE status = 1`,
				`CREATE UNIQUE INDEX uniq_device_cli_paths_sync_id ON device_cli_paths(sync_id) WHERE sync_id != ''`,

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
