package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202612010106 是首发基线的第六份：账号与同步 —— 当前 Server 连接状态、
// 同步失效记录与进出站队列、本机的账号代理键。
//
// server_state 建完立即写进唯一的 id=1 行：业务代码总是 Save() 更新它，不留
// 「record not found」的特例分支。其余表不 seed。
func migration202612010106() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612010106",
		Migrate: func(tx *gorm.DB) error {
			for _, stmt := range []string{
				`CREATE TABLE server_state (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	singleton INTEGER NOT NULL DEFAULT 1 CHECK (singleton = 1) UNIQUE,
	server_url TEXT NOT NULL DEFAULT '',
	device_id INTEGER NOT NULL DEFAULT 0,
	device_fingerprint TEXT NOT NULL DEFAULT '',
	server_user_id INTEGER NOT NULL DEFAULT 0,
	keychain_account TEXT NOT NULL DEFAULT '',
	updatetime INTEGER NOT NULL DEFAULT 0
)`,
				`INSERT INTO server_state (id, singleton) VALUES (1, 1)`,

				`CREATE TABLE sync_lost_changes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	entity_type TEXT NOT NULL,
	entity_sync_id TEXT NOT NULL,
	base_version BIGINT NOT NULL DEFAULT 0,
	reason TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '',
	origin_device TEXT NOT NULL DEFAULT '',
	scope_sync_id TEXT NOT NULL DEFAULT '',
	agentred_fingerprint TEXT NOT NULL DEFAULT '',
	occurred_at BIGINT NOT NULL DEFAULT 0,
	createtime BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_sync_lost_changes_account
ON sync_lost_changes(sync_account_id, createtime)`,

				`CREATE TABLE sync_outbound_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	entity_type TEXT NOT NULL,
	local_id BIGINT NOT NULL DEFAULT 0,
	entity_sync_id TEXT NOT NULL DEFAULT '',
	op TEXT NOT NULL,
	base_version BIGINT NOT NULL DEFAULT 0,
	queued_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_sync_outbound_queue_account
ON sync_outbound_queue(sync_account_id, queued_at)`,

				`CREATE TABLE sync_inbound_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	sync_account_id BIGINT NOT NULL DEFAULT 0,
	entity_type TEXT NOT NULL,
	entity_sync_id TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '',
	received_at BIGINT NOT NULL DEFAULT 0
)`,
				`CREATE INDEX idx_sync_inbound_queue_account
ON sync_inbound_queue(sync_account_id, received_at)`,

				`CREATE TABLE sync_accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	server_url TEXT NOT NULL DEFAULT '',
	remote_user_id BIGINT NOT NULL DEFAULT 0,
	createtime INTEGER NOT NULL DEFAULT 0
)`,
				`CREATE UNIQUE INDEX idx_sync_accounts_pair
	ON sync_accounts (server_url, remote_user_id)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
