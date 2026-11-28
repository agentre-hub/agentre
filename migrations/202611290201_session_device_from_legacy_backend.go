package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// migration202611290201 在删掉旧执行模型（202611290202）之前，把会话钉住的设备从旧执行目标档上
// 落到会话自己那一列（spec 2026-11-25「迁移」规则 6：钉住的设备不变）。
//
// 旧派发路径只写 chat_sessions.exec_agent_backend_id，设备由那一档 agent_backends 行的
// device_fingerprint 读出；exec_device_fingerprint 只有真正借过远端连接的会话才有。旧列一删，
// 只钉了档、没写过设备列的会话就会被当成本机会话。这里把那一档的设备补进设备列：
//
//   - 只补 exec_device_fingerprint 为空、钉了档、那一档行还在且设备非空的会话；
//   - 本机指纹的档照样补成本机指纹（派发与会话作用域把本机指纹读作本机，与空串同义）；
//   - exec_device_id / event_cursor 不动（配对行 ID 与游标在下一次借连接时由 UpdateExecDaemon 写）。
//
// 影响的数据：符合上面条件的会话的 exec_device_fingerprint。不可逆的部分：无（旧列此时还在）。
func migration202611290201() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611290201",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`UPDATE chat_sessions
SET exec_device_fingerprint = (
	SELECT b.device_fingerprint FROM agent_backends b WHERE b.id = chat_sessions.exec_agent_backend_id
)
WHERE exec_device_fingerprint = ''
	AND exec_agent_backend_id > 0
	AND EXISTS (
		SELECT 1 FROM agent_backends b
		WHERE b.id = chat_sessions.exec_agent_backend_id AND b.device_fingerprint != ''
	)`).Error
		},
	}
}
